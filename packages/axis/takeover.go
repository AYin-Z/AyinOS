package axis

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

type AttachRequest struct {
	Actor                          Identity
	RunID, LeaseID, RefID, Summary string
	ExpectedWriterEpoch            int64
}

func (k *Kernel) AttachHuman(ctx context.Context, q AttachRequest) (int64, error) {
	if !q.Actor.human() || q.Summary == "" {
		return 0, ErrAccessDenied
	}
	var epoch int64
	err := k.orchestrationTx(ctx, func(t transition) error {
		var b BlackboardEntry
		var mixed, unknown bool
		err := t.tx.QueryRowContext(ctx, `SELECT m.id,m.space_id,r.taint_egress_rank,
 EXISTS(SELECT 1 FROM run_input_spaces WHERE run_id=r.id AND space_id!=m.space_id),
 EXISTS(SELECT 1 FROM actions WHERE state='unknown' AND id IN
 (SELECT action FROM action_run_bindings WHERE run=r.id))
 FROM v2_runs r JOIN matters m ON m.id=r.matter_id WHERE r.id=?`, q.RunID).Scan(&b.MatterID, &b.SpaceID, &b.EgressRank, &mixed, &unknown)
		if err != nil {
			return err
		}
		if unknown {
			return fmt.Errorf("%w: reconcile unknown actions before attach", ErrTransition)
		}
		if mixed {
			return ErrAccessDenied
		}
		var differentLease bool
		if err = t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_writers w JOIN leases l ON l.id=w.lease_id WHERE w.run_id=? AND l.state!='released' AND l.id!=?)`, q.RunID, q.LeaseID).Scan(&differentLease); err != nil {
			return err
		}
		if differentLease {
			return ErrTransition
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
	RepoPath    string         `json:"repo_path"`
	HeadSHA     string         `json:"head_sha"`
	TargetEnvoy string         `json:"target_envoy"`
	Strategy    string         `json:"strategy"`
	DirtyFiles  []FileSnapshot `json:"dirty_files"`
}
type AdoptRequest struct {
	Actor    Identity
	Matter   Matter
	Run      StartRunInput
	RefID    string
	Baseline WorktreeBaseline
}

func (k *Kernel) AdoptWorktree(ctx context.Context, q AdoptRequest) error {
	b := q.Baseline
	if !q.Actor.human() {
		return ErrAccessDenied
	}
	if !filepath.IsAbs(b.RepoPath) || filepath.Clean(b.RepoPath) != b.RepoPath || b.TargetEnvoy == "" || b.Strategy != q.Run.Strategy ||
		(len(b.HeadSHA) != 40 && len(b.HeadSHA) != 64) || len(b.DirtyFiles) == 0 || q.Run.MatterID != q.Matter.ID || q.Run.ParentRunID != "" {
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
	b.DirtyFiles = files
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return k.orchestrationTx(ctx, func(t transition) error {
		if err := k.createMatterTx(ctx, t.tx, q.Matter); err != nil {
			return err
		}
		entry := BlackboardEntry{RefID: q.RefID, MatterID: q.Matter.ID, SpaceID: q.Matter.SpaceID, EgressRank: q.Run.TaintEgressRank, Kind: "human_worktree_delta",
			Summary: fmt.Sprintf("Adopt %s at %s (%d dirty files) for %s / %s", b.RepoPath, b.HeadSHA, len(files), b.TargetEnvoy, b.Strategy), ContentURI: "axis:worktree/" + q.RefID, ContentSHA256: ArtifactDigest(string(data))}
		if err := k.writeBlackboardTx(ctx, t.tx, q.Actor, entry, ""); err != nil {
			return err
		}
		if _, err := t.tx.ExecContext(ctx, "INSERT INTO worktree_baselines VALUES(?,?)", q.RefID, string(data)); err != nil {
			return err
		}
		return t.start(q.Run)
	})
}
