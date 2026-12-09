package axis

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// GateApproval binds one human-reviewed digest to the Axis checkpoint which
// requested it. StepID is the dispatch step (or blocked DAG node) at that gate.
type GateApproval struct {
	StepID              string    `json:"step_id,omitempty"`
	ExpectedWriterEpoch int64     `json:"expected_writer_epoch,omitempty"`
	ID                  string    `json:"approval_id"`
	Run                 string    `json:"-"`
	Digest              string    `json:"action_digest"`
	Level               string    `json:"level"`
	Title               string    `json:"title"`
	Host                string    `json:"target_host"`
	Path                string    `json:"target_path"`
	Rollback            string    `json:"rollback_plan"`
	Expires             time.Time `json:"expires_at"`
}

// Older ledgers required a matter-space projection for every decision. Retain
// their existing foreign keys and clear historical mixed-source summaries.
func migrateGateApprovals(tx *sql.Tx) error {
	var legacy bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='l2_approvals' AND instr(sql,?)>0)", "(decision='')=(receipt IS NULL)").Scan(&legacy); err != nil {
		return err
	}
	if !legacy {
		_, err := tx.Exec(gateApprovalSchema)
		return err
	}
	_, err := tx.Exec(`ALTER TABLE l2_approvals RENAME TO legacy_l2_approvals;` + gateApprovalSchema + `
 INSERT INTO l2_approvals SELECT * FROM legacy_l2_approvals;
 DROP TABLE legacy_l2_approvals;
UPDATE blackboard_entries SET summary='' WHERE kind='gate_receipt' AND summary!=''
 AND EXISTS(SELECT 1 FROM run_input_spaces i WHERE i.run_id=blackboard_entries.producer_run_id AND i.space_id!=blackboard_entries.space_id);
`)
	return err
}

func (k *Kernel) RegisterGateApproval(ctx context.Context, a GateApproval) error {
	return k.submit(ctx, func(tx *sql.Tx) error { return k.registerGateApprovalTx(ctx, tx, a) })
}
func (k *Kernel) registerGateApprovalTx(ctx context.Context, tx *sql.Tx, a GateApproval) error {
	if a.StepID == "" || a.ExpectedWriterEpoch < 1 || a.Level != "L2" || !validDigest(a.Digest) || a.ID == "" || a.Host == "" || a.Path == "" || a.Rollback == "" {
		return ErrTransition
	}

	var repo, goal string
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(plan,'$.single.repository'),''),coalesce(json_extract(plan,'$.goal'),'') FROM strategy_runs WHERE run=?`, a.Run).Scan(&repo, &goal); err != nil {
		return err
	}
	if repo != "" && (a.Title != goal || a.Path != repo || a.Host != "S1" || a.Rollback != CodexRollback || a.Digest != CodexActionDigest(repo, goal, a.StepID, a.ExpectedWriterEpoch)) {
		return ErrAccessDenied
	}
	if a.Expires.UnixMilli() <= k.clock.Now().UnixMilli() {
		return ErrTransition
	}
	// Older built-in checkpoints predate RequestGate.StepID. Their state blob
	// contains the same single-agent step ID or blocked DAG node.
	return changed(tx.ExecContext(ctx, `INSERT INTO l2_approvals(id,run,matter,gate,step,revision,writer_epoch,digest,title,host,path,rollback,expires_ms)
 SELECT ?,g.run,g.matter,g.gate,g.step,g.revision,g.writer_epoch,?,?,?,?,?,? FROM current_approval_gates g
 WHERE g.run=? AND g.step=? AND g.writer_epoch=? AND NOT EXISTS (SELECT 1 FROM l2_approvals a WHERE a.run=g.run AND a.gate=g.gate
 AND a.revision=g.revision AND a.writer_epoch=g.writer_epoch AND a.decision='' AND a.expires_ms>?)`,
		a.ID, a.Digest, a.Title, a.Host, a.Path, a.Rollback, a.Expires.UnixMilli(), a.Run, a.StepID, a.ExpectedWriterEpoch, k.clock.Now().UnixMilli()))
}

func (k *Kernel) PendingGateApprovals(ctx context.Context, run string) ([]GateApproval, error) {
	var out []GateApproval
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT a.id,a.run,a.step,a.writer_epoch,a.digest,a.title,a.host,a.path,a.rollback,a.expires_ms
 FROM l2_approvals a JOIN current_approval_gates g USING (run,matter,gate,step,revision,writer_epoch)
 WHERE a.decision='' AND a.expires_ms>? AND (?='' OR a.run=?) ORDER BY a.expires_ms,a.id`, k.clock.Now().UnixMilli(), run, run)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a := GateApproval{Level: "L2"}
			var ms int64
			if err := rows.Scan(&a.ID, &a.Run, &a.StepID, &a.ExpectedWriterEpoch, &a.Digest, &a.Title, &a.Host, &a.Path, &a.Rollback, &ms); err != nil {
				return err
			}
			a.Expires = time.UnixMilli(ms).UTC()
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

type GateApprovalDecision struct {
	ID, Digest, Decision, DeliveryID string
	Actor                            Identity
}

// DecideGateApproval takes the exclusive delivery fence because advancing a
// strategy may promote taint. The caller checks transport authority under that
// fence and holds its live session until commit returns.
func (k *Kernel) DecideGateApproval(ctx context.Context, d GateApprovalDecision, authorize func(run string, epoch int64, commit func() error) error) error {
	if !d.Actor.human() || (d.Decision != "approve" && d.Decision != "reject") || authorize == nil {
		return ErrAccessDenied
	}
	k.delivery.Lock()
	defer k.delivery.Unlock()
	var run string
	var epoch int64
	err := k.submit(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT a.run,i.grant_epoch FROM l2_approvals a,iam_meta i WHERE a.id=? AND a.digest=? AND i.singleton=1", d.ID, d.Digest).Scan(&run, &epoch)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccessDenied
	}
	if err != nil {
		return err
	}
	return authorize(run, epoch, func() error {
		return k.orchestrationWithinDelivery(ctx, func(t transition) error {
			return t.applyGateApproval(run, d)
		})
	})
}

func (t transition) applyGateApproval(run string, d GateApprovalDecision) error {
	ctx, k := t.ctx, t.k
	var gate, matter, step, decision, actor, delivery string
	var rev, writer, expires int64
	err := t.tx.QueryRowContext(ctx, `SELECT gate,matter,step,revision,writer_epoch,decision,actor,delivery_id,expires_ms FROM l2_approvals WHERE id=? AND run=? AND digest=?`, d.ID, run, d.Digest).Scan(&gate, &matter, &step, &rev, &writer, &decision, &actor, &delivery, &expires)
	if err != nil {
		return err
	}
	var space string
	var rank EgressRank
	if err := t.tx.QueryRowContext(ctx, "SELECT space_id,max_egress_rank FROM matters WHERE id=?", matter).Scan(&space, &rank); err != nil {
		return err
	}
	if err := requireGrant(ctx, t.tx, GrantKey{PrincipalID: d.Actor.id, SpaceID: space, Role: "write"}, rank); err != nil {
		return err
	}
	if decision != "" {
		if d.DeliveryID != "" && delivery == d.DeliveryID && decision == d.Decision && actor == d.Actor.id {
			return nil
		}
		return ErrTransition
	}
	if expires <= k.clock.Now().UnixMilli() {
		return ErrTransition
	}
	var live bool
	if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM current_approval_gates WHERE run=? AND matter=? AND revision=? AND writer_epoch=? AND gate=? AND step=? AND NOT EXISTS (SELECT 1 FROM strategy_events WHERE run=? AND kind='gate_decided' AND source=?))`, run, matter, rev, writer, gate, step, run, gate).Scan(&live); err != nil {
		return err
	}
	if !live {
		return ErrTransition
	}
	if strings.HasSuffix(gate, "/authorize") {
		var plan string
		if err := t.tx.QueryRowContext(ctx, "SELECT plan FROM strategy_runs WHERE run=?", run).Scan(&plan); err != nil {
			return err
		}
		var p RunPlan
		if err := json.Unmarshal([]byte(plan), &p); err != nil {
			return err
		}
		if p.Single.Repository == "" && d.Decision == "approve" {
			key := GrantKey{d.Actor.id, space, "read_full"}
			acl, err := evaluateGrant(ctx, t.tx, key, rank)
			if err != nil {
				return err
			}
			if !acl.Allowed {
				return ErrAccessDenied
			}
			if err := t.delegateRead(HumanGrant{Actor: d.Actor, Epoch: acl.GrantEpoch}, run, space, rank); err != nil {
				return err
			}
		}
		if repo := p.Single.Repository; repo != "" {
			source, ok := k.RepositorySource(repo)
			if !ok || d.Actor != AuthenticatedIdentity("owner", "human") || d.Digest != CodexActionDigest(repo, p.Goal, step, writer) {
				return ErrAccessDenied
			}
			if d.Decision == "approve" {
				key := GrantKey{d.Actor.id, source.SourceSpaceID, "read_full"}
				acl, err := evaluateGrant(ctx, t.tx, key, source.MinEgressRank)
				if err != nil {
					return err
				}
				if !acl.Allowed {
					return ErrAccessDenied
				}
				if err = t.delegateRead(HumanGrant{Actor: d.Actor, Epoch: acl.GrantEpoch}, run, source.SourceSpaceID, source.MinEgressRank); err != nil {
					return err
				}
			}
		}
	}
	payload, err := json.Marshal(GateDecision{Approved: d.Decision == "approve"})
	if err != nil {
		return err
	}
	if err := t.event(run, StrategyEvent{Kind: GateDecided, SourceID: gate, Payload: payload}, true); err != nil {
		return err
	}
	ref := "gate-receipt-" + ArtifactDigest(d.ID)
	// A mixed-source decision has only its authoritative L2 receipt.
	result, err := t.tx.ExecContext(ctx, `INSERT INTO blackboard_entries(ref_id,matter_id,producer_run_id,kind,space_id,egress_rank,summary,created_at)
 SELECT ?,r.matter_id,r.id,'gate_receipt',m.space_id,max(m.max_egress_rank,r.taint_egress_rank),?,? FROM v2_runs r JOIN matters m ON m.id=r.matter_id WHERE r.id=? AND NOT EXISTS(SELECT 1 FROM run_input_spaces i WHERE i.run_id=r.id AND i.space_id!=m.space_id)`, ref, d.Decision+" "+d.Digest, k.timestamp(), run)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	projection := sql.NullString{String: ref, Valid: rows == 1}
	return changed(t.tx.ExecContext(ctx, `UPDATE l2_approvals SET decision=?,actor=?,delivery_id=?,receipt=?,applied_at_ms=? WHERE id=? AND decision=''`, d.Decision, d.Actor.id, d.DeliveryID, projection, k.clock.Now().UnixMilli(), d.ID))
}

const CodexRollback = "独立 git worktree，保留源仓库 HEAD"

func CodexActionDigest(repo, task, step string, epoch int64) string {
	raw, err := json.Marshal([]string{"codex", repo, task, step, strconv.FormatInt(epoch, 10)})
	if err != nil {
		panic(err)
	}
	return ArtifactDigest(string(raw))
}
