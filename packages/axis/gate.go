package axis

import (
	"context"
	"errors"
)

var ErrSelfReview = errors.New("HTTP_403")

// PassGate records the next successful verification stage for a task.
// Review must be performed by someone other than the executor.
func (l *Ledger) PassGate(ctx context.Context, task, executor, stage, actor string) error {
	if task == "" || executor == "" || actor == "" {
		return ErrTransition
	}
	stages := []string{"review", "test", "build", "publish", "verify"}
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
	if count >= len(stages) || stages[count] != stage {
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
