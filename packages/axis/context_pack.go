package axis

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// SpaceACL and MaxEgressRank are ceilings from the trusted dispatch grant.
// Assembly intersects both with live IAM, the Matter and the Run.
type ContextPackRequest struct {
	RunID, StepID, Goal    string
	Scopes, UpstreamRunIDs []string
	SpaceACL               map[string]EgressRank
	MaxEgressRank          EgressRank
	RuneBudget             int
}
type ContextPack struct {
	Text, SHA256    string
	GrantEpoch      int64
	TaintEgressRank EgressRank
}
type ContextPackAssembler interface {
	Assemble(context.Context, ContextPackRequest) (ContextPack, error)
}
type DefaultContextPackAssembler struct{ Kernel *Kernel }

var _ ContextPackAssembler = DefaultContextPackAssembler{}
var ErrContextBudget = errors.New("mandatory context exceeds rune budget")

type packScope struct {
	matter, space  string
	floor, ceiling EgressRank
	refs           []string
}

func (t transition) packScope(q *ContextPackRequest) (packScope, error) {
	var s packScope
	var plan string
	err := t.tx.QueryRowContext(t.ctx, `SELECT r.matter_id,m.space_id,r.taint_egress_rank,coalesce(s.ceiling,m.max_egress_rank),coalesce(s.plan,'{}')
 FROM v2_runs r JOIN matters m ON m.id=r.matter_id LEFT JOIN strategy_runs s ON s.run=r.id WHERE r.id=? AND r.state='running'`, q.RunID).Scan(&s.matter, &s.space, &s.floor, &s.ceiling, &plan)
	if err != nil {
		return s, err
	}
	spaceCap, ok := q.SpaceACL[s.space]
	if !ok || !q.MaxEgressRank.valid() || !spaceCap.valid() {
		return s, ErrAccessDenied
	}
	s.ceiling = min(s.ceiling, spaceCap, q.MaxEgressRank)
	if s.floor > s.ceiling {
		return s, ErrAccessDenied
	}
	var p RunPlan
	if err = json.Unmarshal([]byte(plan), &p); err != nil {
		return s, err
	}
	s.refs = p.ContextRefs
	if q.StepID != "" {
		var kind, meta string
		if err = t.tx.QueryRowContext(t.ctx, "SELECT kind,metadata_json FROM steps WHERE run_id=? AND id=?", q.RunID, q.StepID).Scan(&kind, &meta); err != nil {
			return s, err
		}
		if kind == "strategy" {
			var d DispatchStep
			if err = json.Unmarshal([]byte(meta), &d); err != nil {
				return s, err
			}
			q.Goal = d.Goal
			s.ceiling = min(s.ceiling, d.DestClearance)
			if s.floor > s.ceiling {
				return s, ErrAccessDenied
			}
			if s.refs != nil || d.ContextRefs != nil {
				s.refs = d.ContextRefs
				if s.refs == nil {
					s.refs = []string{}
				}
			}
			q.Scopes = p.Scopes
		}
	}
	return s, nil
}

func summaryClearance(ctx context.Context, tx *sql.Tx, run, space string, ceiling EgressRank) (EgressRank, error) {
	for rank := ceiling; rank >= 0; rank-- {
		for _, role := range []string{"read_summary", "read_full"} {
			d, err := evaluateGrant(ctx, tx, GrantKey{"run:" + run, space, role}, rank)
			if err != nil {
				return -1, err
			}
			if d.Allowed {
				return rank, nil
			}
		}
	}
	return -1, nil
}

// RecentChatHistory resolves the committed step's context whitelist and reads
// the most recent six exchanges in chronological order. Only summaries cross
// this boundary. The caller sends them under the dispatch grant/taint fence.
func (k *Kernel) RecentChatHistory(ctx context.Context, run, step, matter, space string, rank EgressRank) ([]BlackboardRecord, error) {
	var history []BlackboardRecord
	err := k.submit(ctx, func(tx *sql.Tx) error {
		t := transition{k: k, ctx: ctx, tx: tx}
		scope, err := t.packScope(&ContextPackRequest{RunID: run, StepID: step, SpaceACL: map[string]EgressRank{space: rank}, MaxEgressRank: rank})
		if err != nil {
			return err
		}
		if scope.matter != matter || scope.space != space {
			return ErrAccessDenied
		}
		cap, err := summaryClearance(ctx, tx, run, space, scope.ceiling)
		if err != nil {
			return err
		}
		if cap < scope.floor {
			return ErrAccessDenied
		}
		refs, err := json.Marshal(scope.refs)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT kind,summary FROM blackboard_entries b JOIN blackboard_sequence s ON s.ref=b.ref_id
   WHERE matter_id=? AND space_id=? AND egress_rank<=? AND (?='null' OR ref_id IN (SELECT value FROM json_each(?))) ORDER BY s.seq DESC LIMIT 12`, matter, space, cap, string(refs), string(refs))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var entry BlackboardRecord
			if err := rows.Scan(&entry.Kind, &entry.Summary); err != nil {
				return err
			}
			history = append(history, entry)
		}
		return rows.Err()
	})
	slices.Reverse(history)
	return history, err
}

type packEntry struct {
	ref, kind, producer, summary, digest string
	rank                                 EgressRank
}

func (a DefaultContextPackAssembler) Assemble(ctx context.Context, q ContextPackRequest) (ContextPack, error) {
	if a.Kernel == nil || q.RuneBudget <= 0 {
		return ContextPack{}, ErrContextBudget
	}
	var pack ContextPack
	k := a.Kernel
	k.delivery.Lock()
	defer k.delivery.Unlock()
	err := k.submit(ctx, func(tx *sql.Tx) error {
		t := transition{k: k, ctx: ctx, tx: tx}
		s, err := t.packScope(&q)
		if err != nil {
			return err
		}
		allowed, err := summaryClearance(ctx, tx, q.RunID, s.space, s.ceiling)
		if err != nil {
			return err
		}
		if allowed < s.floor {
			return ErrAccessDenied
		}
		rows, err := tx.QueryContext(ctx, `SELECT b.ref_id,b.kind,coalesce(b.producer_run_id,''),b.summary,b.content_sha256,b.egress_rank
 FROM blackboard_entries b JOIN blackboard_sequence s ON s.ref=b.ref_id WHERE b.matter_id=? AND b.space_id=? ORDER BY s.seq DESC`, s.matter, s.space)
		if err != nil {
			return err
		}
		defer rows.Close()
		var human, upstream, index []packEntry
		var gate []packEntry
		seen := map[string]bool{}
		for rows.Next() {
			var e packEntry
			if err = rows.Scan(&e.ref, &e.kind, &e.producer, &e.summary, &e.digest, &e.rank); err != nil {
				return err
			}
			if e.kind == "human_override" || e.kind == "human_worktree_delta" {
				if seen[e.kind] {
					continue
				}
				seen[e.kind] = true
				if e.rank > allowed {
					return ErrAccessDenied
				}
				human = append(human, e)
				continue
			}
			if e.rank > allowed || (s.refs != nil && !slices.Contains(s.refs, e.ref)) {
				continue
			}
			switch {
			case e.kind == "gate_failure" && !seen[e.kind]:
				seen[e.kind] = true
				gate = append(gate, e)
			case e.kind == "summary" && (slices.Contains(q.UpstreamRunIDs, e.producer) || slices.Contains(s.refs, e.ref)):
				upstream = append(upstream, e)
			default:
				index = append(index, e)
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
		scopes, err := json.Marshal(q.Scopes)
		if err != nil {
			return err
		}
		var buf strings.Builder
		fmt.Fprintf(&buf, "Goal\n%s\nScopes\n%s\n", q.Goal, scopes)
		rank := s.floor
		var refs []string
		for _, e := range human {
			fmt.Fprintf(&buf, "%s | %s\n%s\n", e.kind, e.ref, e.summary)
			rank = max(rank, e.rank)
			refs = append(refs, e.ref)
		}
		left := q.RuneBudget - utf8.RuneCountInString(buf.String())
		if left < 0 {
			return ErrContextBudget
		}
		for _, e := range append(gate, upstream...) {
			prefix := e.kind + " | " + e.ref + "\n"
			room := left - utf8.RuneCountInString(prefix) - 1
			if room < 1 {
				left = 0
				break
			}
			summary := []rune(e.summary)
			if len(summary) > room {
				if e.kind == "gate_failure" {
					summary = summary[len(summary)-room:]
				} else {
					summary = summary[:room]
				}
			}
			buf.WriteString(prefix)
			buf.WriteString(string(summary))
			buf.WriteByte('\n')
			left -= utf8.RuneCountInString(prefix) + len(summary) + 1
			rank = max(rank, e.rank)
			refs = append(refs, e.ref)
		}
		for _, e := range index {
			title, _, _ := strings.Cut(e.summary, "\n")
			line := strings.Join([]string{e.ref, e.kind, strings.Join(strings.Fields(title), " "), e.digest}, " | ") + "\n"
			n := utf8.RuneCountInString(line)
			if n > left {
				continue
			}
			buf.WriteString(line)
			left -= n
			rank = max(rank, e.rank)
			refs = append(refs, e.ref)
		}
		if err = k.promote(ctx, tx, q.RunID, rank); err != nil {
			return err
		}
		if err = tx.QueryRowContext(ctx, "SELECT grant_epoch FROM iam_meta WHERE singleton=1").Scan(&pack.GrantEpoch); err != nil {
			return err
		}
		pack.TaintEgressRank = rank
		pack.Text = buf.String()
		pack.SHA256 = ArtifactDigest(pack.Text)
		versions, err := json.Marshal(refs)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO context_pack_inputs(run,step,pack_sha256,refs) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, q.RunID, q.StepID, pack.SHA256, string(versions))
		return err
	})
	if err != nil {
		return ContextPack{}, err
	}
	return pack, nil
}

// ReadContextRef is the Tier 4 gateway read port. External content stays at
// its immutable URI. Adopted manifests are local and can be paged in runes.
type ContextRefPage struct {
	Entry        BlackboardEntry
	ManifestPage string
}

func (a DefaultContextPackAssembler) ReadContextRef(ctx context.Context, q ContextPackRequest, ref string, offset, limit int) (ContextRefPage, error) {
	var out ContextRefPage
	if a.Kernel == nil || offset < 0 || limit < 1 || limit > 8192 {
		return out, ErrTransition
	}
	k := a.Kernel
	k.delivery.Lock()
	defer k.delivery.Unlock()
	err := k.submit(ctx, func(tx *sql.Tx) error {
		s, err := (transition{k: k, ctx: ctx, tx: tx}).packScope(&q)
		if err != nil {
			return err
		}
		e := &out.Entry
		e.RefID = ref
		e.MatterID = s.matter
		e.SpaceID = s.space
		err = tx.QueryRowContext(ctx, `SELECT coalesce(producer_run_id,''),kind,egress_rank,summary,content_uri,content_sha256,coalesce(supersedes_ref,'')
 FROM blackboard_entries WHERE ref_id=? AND matter_id=? AND space_id=? AND egress_rank<=?`, ref, s.matter, s.space, s.ceiling).Scan(&e.ProducerRunID, &e.Kind, &e.EgressRank, &e.Summary, &e.ContentURI, &e.ContentSHA256, &e.SupersedesRef)
		if err != nil {
			return err
		}
		if s.refs != nil && !slices.Contains(s.refs, ref) {
			if e.Kind != HumanOverride && e.Kind != "human_worktree_delta" {
				return ErrAccessDenied
			}
			var latest string
			if err = tx.QueryRowContext(ctx, `SELECT b.ref_id FROM blackboard_entries b JOIN blackboard_sequence s ON s.ref=b.ref_id WHERE b.matter_id=? AND b.space_id=? AND b.kind=? ORDER BY s.seq DESC LIMIT 1`, s.matter, s.space, e.Kind).Scan(&latest); err != nil {
				return err
			}
			if latest != ref {
				return ErrAccessDenied
			}
		}
		if err = requireGrant(ctx, tx, GrantKey{"run:" + q.RunID, s.space, "read_full"}, max(s.floor, e.EgressRank)); err != nil {
			return err
		}
		if err = k.promote(ctx, tx, q.RunID, e.EgressRank); err != nil {
			return err
		}
		if offset == math.MaxInt {
			return ErrTransition
		}
		err = tx.QueryRowContext(ctx, "SELECT substr(manifest,?,?) FROM worktree_baselines WHERE ref=?", offset+1, limit, ref).Scan(&out.ManifestPage)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return ContextRefPage{}, err
	}
	return out, nil
}
