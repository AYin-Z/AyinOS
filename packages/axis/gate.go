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
