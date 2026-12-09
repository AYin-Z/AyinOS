package axis

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Initialize the built-in owner space once. A restart must preserve revoked
// grants and any narrower permissions on an existing installation.
func (k *Kernel) EnsureOwnerSpace(ctx context.Context) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "INSERT INTO spaces(id,kind,max_egress_rank,created_at) VALUES('owner:personal','owner',3,?) ON CONFLICT(id) DO NOTHING", k.timestamp())
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO space_grants(principal_id,space_id,role,max_egress_rank,grant_epoch)
 SELECT 'owner','owner:personal',value,3,grant_epoch FROM iam_meta,json_each('["read_full","write"]')`)
		return err
	})
}

func (k *Kernel) GetMatter(ctx context.Context, id string) (Matter, error) {
	m := Matter{ID: id}
	err := k.submit(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT state,title,domain,asset_domain,space_id,max_egress_rank,budget_limit_microusd,token_limit,token_spent,budget_spent_microusd FROM matters WHERE id=? AND space_id!='system:legacy'", id).Scan(&m.State, &m.Title, &m.Domain, &m.AssetDomain, &m.SpaceID, &m.MaxEgressRank, &m.BudgetLimitMicrousd, &m.TokenLimit, &m.TokensSpent, &m.SpentMicrousd)
	})
	return m, err
}

// Bind a surface mutation to the checked human grant. Recheck inside the
// orchestration transaction so revocation during filesystem I/O wins.
type HumanGrant struct {
	Actor   Identity
	SpaceID string
	Rank    EgressRank
	Epoch   int64
}
type humanGrantKey struct{}

func (g HumanGrant) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, humanGrantKey{}, g)
}

// HumanGrantFrom carries the original authorization into asynchronous work.
func HumanGrantFrom(ctx context.Context) (HumanGrant, bool) {
	g, ok := ctx.Value(humanGrantKey{}).(HumanGrant)
	return g, ok
}

func (g HumanGrant) check(ctx context.Context, tx *sql.Tx) error {
	if !g.Actor.human() {
		return ErrAccessDenied
	}
	d, err := evaluateGrant(ctx, tx, GrantKey{g.Actor.id, g.SpaceID, "write"}, g.Rank)
	if err != nil {
		return err
	}
	if !d.Allowed || d.GrantEpoch != g.Epoch {
		return ErrAccessDenied
	}
	return nil
}

func (k *Kernel) StartMatterRun(ctx context.Context, m Matter, in StartRunInput) error {
	if m.ID != in.MatterID || in.ParentRunID != "" {
		return ErrTransition
	}
	return k.orchestrationTx(ctx, func(t transition) error {
		if err := k.createMatterTx(ctx, t.tx, m); err != nil {
			return err
		}
		return t.start(in)
	})
}

// BlackboardRecord is the read projection. Source manifests are resolved separately.
type BlackboardRecord struct {
	EvolutionVerdict SLOVerdict `json:"evolution_verdict,omitempty"`
	RefID            string     `json:"ref_id"`
	MatterID         string     `json:"matter_id"`
	ProducerRunID    string     `json:"producer_run_id,omitempty"`
	Kind             string     `json:"kind"`
	SpaceID          string     `json:"space_id"`
	EgressRank       EgressRank `json:"egress_rank"`
	Summary          string     `json:"summary"`
	ContentURI       string     `json:"content_uri,omitempty"`
	ContentSHA256    string     `json:"content_sha256,omitempty"`
	SupersedesRef    string     `json:"supersedes_ref,omitempty"`
}

// HumanAuthored reports only coordinator- or human-authenticated entry kinds.
func (b BlackboardRecord) HumanAuthored() bool {
	return b.Kind == "human_message" || b.Kind == "human_override" || b.Kind == "human_worktree_delta"
}

// Blackboard summaries require read_summary or read_full at the entry rank.
// Only a full reader receives content references.
func (k *Kernel) ListBlackboard(ctx context.Context, actor Identity, matter string, ceiling EgressRank) ([]BlackboardRecord, error) {
	return k.listBlackboard(ctx, actor, matter, ceiling, false)
}

// FirstHumanSummary uses the same clearance and sequence as the full blackboard.
func (k *Kernel) FirstHumanSummary(ctx context.Context, actor Identity, matter string, ceiling EgressRank) (string, error) {
	entries, err := k.listBlackboard(ctx, actor, matter, ceiling, true)
	if len(entries) == 0 {
		return "", err
	}
	return entries[0].Summary, err
}

func (k *Kernel) listBlackboard(ctx context.Context, actor Identity, matter string, ceiling EgressRank, firstHuman bool) ([]BlackboardRecord, error) {
	out := []BlackboardRecord{}
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var space string
		var maxRank EgressRank
		if err := tx.QueryRowContext(ctx, "SELECT space_id,max_egress_rank FROM matters WHERE id=?", matter).Scan(&space, &maxRank); err != nil {
			return err
		}
		if !actor.valid() || !ceiling.valid() {
			return ErrAccessDenied
		}
		cap := min(ceiling, maxRank)
		highest := func(role string) (EgressRank, error) {
			for rank := cap; rank >= 0; rank-- {
				d, err := evaluateGrant(ctx, tx, GrantKey{actor.id, space, role}, rank)
				if err != nil {
					return -1, err
				}
				if d.Allowed {
					return rank, nil
				}
			}
			return -1, nil
		}
		full, err := highest("read_full")
		if err != nil {
			return err
		}
		summary, err := highest("read_summary")
		if err != nil {
			return err
		}
		if max(full, summary) < 0 {
			return ErrAccessDenied
		}
		query := `SELECT b.ref_id,b.kind,b.summary,b.egress_rank,coalesce(b.producer_run_id,''),b.content_uri,b.content_sha256,coalesce(b.supersedes_ref,''),coalesce(b.evolution_verdict,'') FROM blackboard_entries b JOIN blackboard_sequence s ON s.ref=b.ref_id WHERE matter_id=? AND space_id=? AND egress_rank<=?`
		if firstHuman {
			query += ` AND b.kind IN ('human_message','human_override') ORDER BY s.seq LIMIT 1`
		} else {
			query += ` ORDER BY s.seq`
		}
		rows, err := tx.QueryContext(ctx, query, matter, space, max(full, summary))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b := BlackboardRecord{SpaceID: space, MatterID: matter}
			if err := rows.Scan(&b.RefID, &b.Kind, &b.Summary, &b.EgressRank, &b.ProducerRunID, &b.ContentURI, &b.ContentSHA256, &b.SupersedesRef, &b.EvolutionVerdict); err != nil {
				return err
			}
			if b.EgressRank > full {
				b.ContentURI = ""
				b.ContentSHA256 = ""
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

const unresolvedRunAction = `EXISTS(SELECT 1 FROM actions WHERE state IN ('unknown','dispatched') AND id IN (SELECT action FROM action_run_bindings WHERE run=?))`

func requireSettledActions(ctx context.Context, tx *sql.Tx, run string) error {
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT "+unresolvedRunAction, run).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return fmt.Errorf("%w: reconcile unknown or dispatched actions", ErrTransition)
	}
	return nil
}

func (k *Kernel) HasUnknownAction(ctx context.Context, run string) (bool, error) {
	var unresolved bool
	err := k.submit(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT "+unresolvedRunAction, run).Scan(&unresolved)
	})
	return unresolved, err
}

// Delegate summary access for an explicitly human-started run, within the
// request, matter, plan and human's own read ceilings. Existing IAM wins.
func (t transition) delegateSummary(g HumanGrant, run, space string, cap EgressRank) error {
	if space != g.SpaceID {
		return ErrAccessDenied
	}
	for rank := min(g.Rank, cap); rank >= 0; rank-- {
		for _, role := range []string{"read_full", "read_summary"} {
			d, err := evaluateGrant(t.ctx, t.tx, GrantKey{g.Actor.id, space, role}, rank)
			if err != nil {
				return err
			}
			if d.Allowed {
				_, err = t.tx.ExecContext(t.ctx, `INSERT INTO space_grants(principal_id,space_id,role,max_egress_rank,grant_epoch) VALUES(?,?,'read_summary',?,?) ON CONFLICT DO NOTHING`, "run:"+run, space, rank, d.GrantEpoch)
				return err
			}
		}
	}
	return ErrAccessDenied
}

func (k *Kernel) WorktreeForRun(ctx context.Context, run string) (string, error) {
	var path string
	err := k.submit(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT json_extract(w.manifest,'$.repo_path') FROM worktree_baselines w JOIN blackboard_entries b ON b.ref_id=w.ref JOIN v2_runs r ON r.matter_id=b.matter_id WHERE r.id=?`, run).Scan(&path)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return path, err
}

// Prefer the assigned writer. Without one, require the named lease or
// exactly one outstanding dispatch, so the CLI cannot stop a sibling writer.
func (k *Kernel) CheckpointLease(ctx context.Context, run, requested string) (Lease, error) {
	var l Lease
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var writer string
		err := tx.QueryRowContext(ctx, `SELECT w.lease_id FROM run_writers w JOIN leases l ON l.id=w.lease_id WHERE w.run_id=? AND l.state='running'`, run).Scan(&writer)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if writer != "" {
			if requested != "" && writer != requested {
				return ErrTransition
			}
			requested = writer
		}
		rows, err := tx.QueryContext(ctx, `SELECT l.id,l.step_id,l.kind,l.state,l.cgroup_path,EXISTS(SELECT 1 FROM pre_cgroup_leases WHERE lease=l.id) FROM leases l JOIN steps s ON s.id=l.step_id WHERE s.run_id=? AND l.state!='released' AND (?='' OR l.id=?) LIMIT 2`, run, requested, requested)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if l.ID != "" {
				return ErrTransition
			}
			if err := rows.Scan(&l.ID, &l.StepID, &l.Kind, &l.State, &l.CgroupPath, &l.PreCgroup); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if l.ID == "" {
			return sql.ErrNoRows
		}
		return nil
	})
	return l, err
}

// CockpitSpaces enumerates space identities for the trusted host's ACL projection.
func (k *Kernel) CockpitSpaces(ctx context.Context) ([]string, error) {
	var spaces []string
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id FROM spaces WHERE id!='system:legacy' ORDER BY id")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			spaces = append(spaces, id)
		}
		return rows.Err()
	})
	return spaces, err
}

type RunNode struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	RunID       string `json:"run_id"`
	ParentID    string `json:"parent_id,omitempty"`
	WriterEpoch int64  `json:"writer_epoch,omitempty"`
	LeaseID     string `json:"lease_id,omitempty"`
}

func (k *Kernel) MatterNodes(ctx context.Context, matter string, cap EgressRank) ([]RunNode, error) {
	nodes := []RunNode{}
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,'run',state,id,coalesce(parent_run_id,''),writer_epoch,'' FROM v2_runs WHERE matter_id=?1 AND taint_egress_rank<=?2
 UNION ALL SELECT s.id,'step',s.status,r.id,r.id,0,coalesce(l.id,'') FROM steps s JOIN v2_runs r ON r.id=s.run_id LEFT JOIN leases l ON l.step_id=s.id AND l.state!='released' WHERE r.matter_id=?1 AND max(s.egress_rank,r.taint_egress_rank)<=?2 ORDER BY 2,1`, matter, cap)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n RunNode
			if err := rows.Scan(&n.ID, &n.Kind, &n.State, &n.RunID, &n.ParentID, &n.WriterEpoch, &n.LeaseID); err != nil {
				return err
			}
			nodes = append(nodes, n)
		}
		return rows.Err()
	})
	return nodes, err
}

func (k *Kernel) SpaceMatters(ctx context.Context, space string, cap EgressRank) ([]string, error) {
	var ids []string
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id FROM matters WHERE space_id=? AND max_egress_rank<=? ORDER BY id", space, cap)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids, err
}

// Under a caller-held delivery fence, append the adoption receipt without
// promoting taint or changing any writer. Bind to the current run and rank.
func (k *Kernel) AdoptPreview(ctx context.Context, actor Identity, run, preview string, rank EgressRank) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		g, ok := ctx.Value(humanGrantKey{}).(HumanGrant)
		if !ok || g.Actor != actor {
			return ErrAccessDenied
		}
		if err := g.check(ctx, tx); err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, `INSERT INTO blackboard_entries(ref_id,matter_id,kind,space_id,egress_rank,summary,created_at)
 SELECT ?,m.id,'human_override',m.space_id,r.taint_egress_rank,?,? FROM v2_runs r JOIN matters m ON m.id=r.matter_id
 WHERE r.id=? AND m.space_id=? AND r.taint_egress_rank=? AND r.state='running'`, "preview-"+preview, "Adopted preview "+preview, k.timestamp(), run, g.SpaceID, rank))
	})
}

func (k *Kernel) RunInputSpaces(ctx context.Context, run string) ([]string, error) {
	var out []string
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT space_id FROM run_input_spaces WHERE run_id=? ORDER BY space_id", run)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	return out, err
}

// delegateRead derives an attempt grant from an authenticated human's existing full-read grant.
func (t transition) delegateRead(g HumanGrant, run, space string, cap EgressRank) error {
	for rank := cap; rank >= 0; rank-- {
		d, err := evaluateGrant(t.ctx, t.tx, GrantKey{g.Actor.id, space, "read_full"}, rank)
		if err != nil {
			return err
		}
		if d.GrantEpoch != g.Epoch {
			return ErrAccessDenied
		}
		if d.Allowed {
			_, err = t.tx.ExecContext(t.ctx, `INSERT INTO space_grants(principal_id,space_id,role,max_egress_rank,grant_epoch) VALUES(?,?,'read_full',?,?) ON CONFLICT DO NOTHING`, "run:"+run, space, rank, d.GrantEpoch)
			return err
		}
	}
	return nil
}

// QuarantineLiveChat records a local classification without admitting content
// above the Matter ceiling. Only the authenticated owner's current chat lease
// can be restricted this way. No read grant or clearance changes.
func (k *Kernel) QuarantineLiveChat(ctx context.Context, run, step, lease string, g HumanGrant) error {
	if g.Actor != AuthenticatedIdentity("owner", "human") {
		return ErrAccessDenied
	}
	return k.orchestrationTx(ctx, func(t transition) error {
		d, err := evaluateGrant(ctx, t.tx, GrantKey{"owner", g.SpaceID, "read_full"}, T0LocalOnly)
		if err != nil {
			return err
		}
		if !d.Allowed || d.GrantEpoch != g.Epoch {
			return ErrAccessDenied
		}
		var active bool
		err = t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM live_chat_leases c JOIN leases l ON l.id=c.lease JOIN steps s ON s.id=l.step_id JOIN v2_runs r ON r.id=s.run_id JOIN matters m ON m.id=r.matter_id WHERE r.id=? AND r.writer_epoch=1 AND r.state='running' AND s.id=? AND l.id=? AND l.state='running' AND m.space_id=?)`, run, step, lease, g.SpaceID).Scan(&active)
		if err != nil {
			return err
		}
		if !active {
			return ErrTransition
		}
		if err := releaseLeaseTx(ctx, t.tx, lease, "failed", k.timestamp()); err != nil {
			return err
		}
		if err := t.event(run, StrategyEvent{Kind: StepFailed, SourceID: step}, false); err != nil {
			return err
		}
		if err := changed(t.tx.ExecContext(ctx, "UPDATE v2_runs SET taint_egress_rank=3 WHERE id=? AND state IN ('failed','waiting_children')", run)); err != nil {
			return err
		}
		if k.beforePromotion != nil {
			return k.beforePromotion(ctx, run, T0LocalOnly)
		}
		return nil
	})
}
