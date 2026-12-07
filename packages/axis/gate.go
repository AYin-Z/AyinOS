package axis

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

var ErrSelfReview = errors.New("HTTP_403")

var ErrGateEvidence = errors.New("RUN_GATE_EVIDENCE_REQUIRED")

var gateStages = [...]string{"review", "test", "build", "publish", "verify"}

type GateTarget struct {
	Run        string
	Generation int64
	Digest     string
}

// ArtifactDigest hashes the exact artifact payload passed to CompleteRun.
func ArtifactDigest(artifact string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(artifact)))
}

func validDigest(digest string) bool {
	data, err := hex.DecodeString(digest)
	return err == nil && len(data) == sha256.Size && hex.EncodeToString(data) == digest
}

// PassRunGate records the next stage from a transport-authenticated actor.
// Review independence uses the executor identity fixed at run creation.
func (l *Ledger) PassRunGate(ctx context.Context, target GateTarget, stage string, actor Identity) error {
	if !actor.valid() {
		return ErrTransition
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var executor string
	var count int
	err = tx.QueryRowContext(ctx, `SELECT p.executor,
 (SELECT count(*) FROM run_gate_evidence WHERE run=p.run AND generation=p.generation AND digest=p.digest)
 FROM run_gate_policies p JOIN runs r ON r.id=p.run JOIN task_versions v ON v.task=r.task
 WHERE p.run=? AND p.generation=? AND p.digest=? AND v.revision=p.generation AND r.state IN ('running','unknown')`,
		target.Run, target.Generation, target.Digest).Scan(&executor, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGateEvidence
	}
	if err != nil {
		return err
	}
	if stage == "review" && actor.id == executor {
		return ErrSelfReview
	}
	if count >= len(gateStages) || gateStages[count] != stage {
		return ErrTransition
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO run_gate_evidence(run,generation,digest,stage,actor) VALUES(?,?,?,?,?)`,
		target.Run, target.Generation, target.Digest, stage, actor.id); err != nil {
		return err
	}
	return tx.Commit()
}

// PassGate records historical task-level observations for compatibility.
// Gated runs use PassRunGate and persist their evidence separately.
func (l *Ledger) PassGate(ctx context.Context, task, executor, stage, actor string) error {
	if task == "" || executor == "" || actor == "" {
		return ErrTransition
	}
	if stage == "review" && actor == executor {
		return ErrSelfReview
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM gates WHERE task=?`, task).Scan(&count); err != nil {
		return err
	}
	if count >= len(gateStages) || gateStages[count] != stage {
		return ErrTransition
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO gates(task,stage,actor) VALUES(?,?,?)`, task, stage, actor); err != nil {
		return err
	}
	return tx.Commit()
}

// ApprovalPolicy is loaded by the trusted coordinator. Routine grants bind
// the authorized principal and intent digest to the current policy version.
type ApprovalPolicy struct {
	Version, Owner string
	Routine        map[string]map[string]bool
}

// ApplyPolicy leaves L2 pending until the configured owner confirms it.
func (l *Ledger) ApplyPolicy(ctx context.Context, key string, policy ApprovalPolicy, decider Identity) error {
	a, e := l.Get(ctx, key)
	if e != nil {
		return e
	}
	if a.Policy != policy.Version || a.Source == SourceExternalGroup || (a.Source == SourceWebContent && a.Level != "L2") {
		return ErrTransition
	}
	switch a.Level {
	case "L0":
	case "L1":
		if !policy.Routine[a.Principal][a.Hash] {
			return ErrTransition
		}
	case "L2":
		if !decider.human() || decider.id != policy.Owner {
			return ErrTransition
		}
	default:
		return ErrTransition
	}
	tx, e := l.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r, e := tx.ExecContext(ctx, `UPDATE actions SET decision='approved' WHERE id=? AND state='pending' AND decision='pending'`, a.ID)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return ErrTransition
	}
	if a.Level == "L2" {
		if _, e = tx.ExecContext(ctx, "UPDATE approval_bindings SET decider=? WHERE action=?", decider.id, a.ID); e != nil {
			return e
		}
	}
	return tx.Commit()
}
