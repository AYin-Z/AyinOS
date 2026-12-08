package axis

import (
	"context"
	"encoding/hex"
	"encoding/json"

	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type AttachRequest struct {
	Actor                          Identity
	RunID, LeaseID, RefID, Summary string
	ExpectedWriterEpoch            int64
	// A confirmed stopped executor can be replaced by a fresh human lease.
	StoppedLeaseID string
}

func (k *Kernel) AttachHuman(ctx context.Context, q AttachRequest) (int64, error) {
	if !q.Actor.human() || q.Summary == "" {
		return 0, ErrAccessDenied
	}
	var epoch int64
	err := k.orchestrationTx(ctx, func(t transition) error {
		var b BlackboardEntry
		var mixed bool
		err := t.tx.QueryRowContext(ctx, `SELECT m.id,m.space_id,r.taint_egress_rank,
 EXISTS(SELECT 1 FROM run_input_spaces WHERE run_id=r.id AND space_id!=m.space_id)
 FROM v2_runs r JOIN matters m ON m.id=r.matter_id WHERE r.id=?`, q.RunID).Scan(&b.MatterID, &b.SpaceID, &b.EgressRank, &mixed)
		if err != nil {
			return err
		}
		if err := requireSettledActions(ctx, t.tx, q.RunID); err != nil {
			return err
		}
		if mixed {
			return ErrAccessDenied
		}
		if q.StoppedLeaseID != "" {
			if q.LeaseID != "" {
				return ErrTransition
			}
			if err := changed(t.tx.ExecContext(ctx, `UPDATE leases SET state='released',updated_at=? WHERE id=? AND state IN ('reserved','running') AND step_id IN (SELECT id FROM steps WHERE run_id=?) AND NOT EXISTS(SELECT 1 FROM run_writers w JOIN leases l ON l.id=w.lease_id WHERE w.run_id=? AND l.state!='released' AND w.lease_id!=?)`, k.timestamp(), q.StoppedLeaseID, q.RunID, q.RunID, q.StoppedLeaseID)); err != nil {
				return err
			}
			if err := changed(t.tx.ExecContext(ctx, "UPDATE steps SET status='canceled',finished_at=? WHERE id=(SELECT step_id FROM leases WHERE id=?)", k.timestamp(), q.StoppedLeaseID)); err != nil {
				return err
			}
		}
		// Only a physically fenced subprocess may have been released above.
		// Reject ambiguous or newly reserved attempts in the CAS transaction.
		var outstanding bool
		if err = t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM leases l JOIN steps s ON s.id=l.step_id WHERE s.run_id=? AND l.state!='released')`, q.RunID).Scan(&outstanding); err != nil {
			return err
		}
		if outstanding || q.LeaseID != "" {
			return ErrTransition
		}
		step := q.RefID + "/human"
		if _, err = t.tx.ExecContext(ctx, `INSERT INTO steps(id,run_id,kind,adapter_kind,egress_rank) VALUES(?,?,'takeover','human',?)`, step, q.RunID, b.EgressRank); err != nil {
			return err
		}
		lease, err := k.reserveLeaseTx(ctx, t.tx, step, "in_process", time.Hour)
		if err != nil {
			return err
		}
		if _, err = t.tx.ExecContext(ctx, "UPDATE leases SET state='running' WHERE id=?", lease.ID); err != nil {
			return err
		}
		if _, err = t.tx.ExecContext(ctx, "UPDATE steps SET status='running',started_at=? WHERE id=?", k.timestamp(), step); err != nil {
			return err
		}
		q.LeaseID = lease.ID
		// The strategy event below reinstates any durable join or gate.
		if _, err = t.tx.ExecContext(ctx, `UPDATE v2_runs SET state='running' WHERE id=? AND state IN ('waiting_children','waiting_gate') AND EXISTS(SELECT 1 FROM strategy_runs WHERE run=?)`, q.RunID, q.RunID); err != nil {
			return err
		}
		epoch, err = k.assignWriterTx(ctx, t.tx, q.RunID, q.Actor.id, q.LeaseID, q.ExpectedWriterEpoch)
		if err != nil {
			return err
		}
		b.RefID = q.RefID
		b.Kind = HumanOverride
		b.Summary = q.Summary
		if err = k.writeBlackboardTx(ctx, t.tx, q.Actor, b, ""); err != nil {
			return err
		}
		var orchestrated bool
		if err = t.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM strategy_runs WHERE run=?)", q.RunID).Scan(&orchestrated); err != nil {
			return err
		}
		if orchestrated {
			return t.event(q.RunID, StrategyEvent{Kind: HumanOverride, SourceID: q.RefID}, true)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return epoch, nil
}

type WorktreeBaseline struct {
	SourceSpaceID string         `json:"source_space_id,omitempty"`
	MinEgressRank EgressRank     `json:"min_egress_rank"`
	RepoPath      string         `json:"repo_path"`
	HeadSHA       string         `json:"head_sha"`
	TargetEnvoy   string         `json:"target_envoy"`
	Strategy      string         `json:"strategy"`
	DeletedPaths  []string       `json:"deleted_paths,omitempty"`
	DirtyFiles    []FileSnapshot `json:"dirty_files"`
}
type AdoptRequest struct {
	Actor    Identity
	Matter   Matter
	Run      StartRunInput
	RefID    string
	Baseline WorktreeBaseline
}

// RepositorySource resolves only exact, registered canonical roots.
func (k *Kernel) RepositorySource(path string) (RepositoryBinding, bool) {
	b, ok := k.repositories[path]
	return b, ok && filepath.IsAbs(path) && filepath.Clean(path) == path && b.SourceSpaceID != "" && b.MinEgressRank.valid()
}

func (k *Kernel) AdoptWorktree(ctx context.Context, q AdoptRequest) error {
	b := q.Baseline
	source, ok := k.RepositorySource(b.RepoPath)
	if !q.Actor.human() || !ok || q.Run.TaintEgressRank < source.MinEgressRank {
		return ErrAccessDenied
	}
	if !filepath.IsAbs(b.RepoPath) || filepath.Clean(b.RepoPath) != b.RepoPath || b.TargetEnvoy == "" || b.Strategy != q.Run.Strategy ||
		(len(b.HeadSHA) != 40 && len(b.HeadSHA) != 64) || len(b.DirtyFiles)+len(b.DeletedPaths) == 0 || q.Run.MatterID != q.Matter.ID || q.Run.ParentRunID != "" {
		return ErrTransition
	}
	if _, err := hex.DecodeString(b.HeadSHA); err != nil {
		return ErrTransition
	}
	files, err := sortedInventory(b.DirtyFiles, func(f FileSnapshot) (string, string) { return f.Path, f.Hash })
	if err != nil {
		return err
	}
	for _, f := range files {
		if !filepath.IsLocal(f.Path) || filepath.Clean(f.Path) != f.Path || strings.ContainsRune(f.Path, 0) || !validDigest(f.Hash) {
			return ErrTransition
		}
	}
	b.DeletedPaths = slices.Clone(b.DeletedPaths)
	slices.Sort(b.DeletedPaths)
	for i, p := range b.DeletedPaths {
		if !filepath.IsLocal(p) || filepath.Clean(p) != p || strings.ContainsRune(p, 0) || i > 0 && b.DeletedPaths[i-1] == p {
			return ErrTransition
		}
	}
	b.DirtyFiles = files
	b.SourceSpaceID, b.MinEgressRank = source.SourceSpaceID, source.MinEgressRank
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return k.orchestrationTx(ctx, func(t transition) error {
		d, err := evaluateGrant(ctx, t.tx, GrantKey{q.Actor.id, source.SourceSpaceID, "read_full"}, q.Run.TaintEgressRank)
		if err != nil {
			return err
		}
		if !d.Allowed {
			return ErrAccessDenied
		}
		if err := k.createMatterTx(ctx, t.tx, q.Matter); err != nil {
			return err
		}
		entry := BlackboardEntry{RefID: q.RefID, MatterID: q.Matter.ID, SpaceID: q.Matter.SpaceID, EgressRank: q.Run.TaintEgressRank, Kind: "human_worktree_delta",
			Summary: fmt.Sprintf("Adopt %s at %s (%d dirty files) for %s / %s", b.RepoPath, b.HeadSHA, len(files)+len(b.DeletedPaths), b.TargetEnvoy, b.Strategy), ContentURI: "axis:worktree/" + q.RefID, ContentSHA256: ArtifactDigest(string(data))}
		if err := k.writeBlackboardTx(ctx, t.tx, q.Actor, entry, ""); err != nil {
			return err
		}
		if _, err := t.tx.ExecContext(ctx, "INSERT INTO worktree_baselines VALUES(?,?)", q.RefID, string(data)); err != nil {
			return err
		}
		return t.start(q.Run)
	})
}
