package axis

import (
	"context"
	"database/sql"
	"errors"
)

var ErrTaskNotStartable = errors.New("TASK_NOT_STARTABLE")

// CreateTask registers a task before any run is started.
func (l *Ledger) CreateTask(ctx context.Context, task, owner string) error {
	if task == "" || owner == "" {
		return ErrTransition
	}
	_, err := l.db.ExecContext(ctx, `INSERT INTO tasks(id,owner,state) VALUES(?,?,'ready')`, task, owner)
	return err
}

// StartRun reserves its budget in the same transaction as the state transition.
func (l *Ledger) StartRun(ctx context.Context, task, run string, reserve int64) error {
	return l.startRun(ctx, task, run, reserve, nil)
}

// StartRunAtVersion compares the command revision inside the reservation transaction.
func (l *Ledger) StartRunAtVersion(ctx context.Context, task, run string, reserve, version int64) error {
	return l.startRun(ctx, task, run, reserve, &version)
}

func (l *Ledger) startRun(ctx context.Context, task, run string, reserve int64, version *int64) error {
	if task == "" || run == "" || reserve < 0 {
		return ErrTransition
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	err = tx.QueryRowContext(ctx, `SELECT state FROM tasks WHERE id=?`, task).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTaskNotStartable
	}
	if err != nil {
		return err
	}
	if version != nil {
		var current int64
		if err = tx.QueryRowContext(ctx, `SELECT revision FROM task_versions WHERE task=?`, task).Scan(&current); err != nil {
			return err
		}
		if *version != current {
			return errors.New("VERSION_CONFLICT")
		}
	}
	if state != "ready" {
		return ErrTaskNotStartable
	}
	res, err := tx.ExecContext(ctx, `UPDATE budget SET reserved=reserved+? WHERE id=1 AND NOT EXISTS(SELECT 1 FROM terminal_receipts WHERE excess>0) AND limit_units-spent-reserved>=?`, reserve, reserve)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrBudget
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO runs(id,task,state,reserved) VALUES(?,?,'start_pending',?)`, run, task, reserve); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET state='running' WHERE id=?`, task); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkRunStarted records acknowledgement of a pending run start.
func (l *Ledger) MarkRunStarted(ctx context.Context, run string) error {
	return l.advanceHandoff(ctx, `UPDATE runs SET state='running' WHERE id=? AND state='start_pending'`, run)
}

// StopRun records a stop request without releasing the run's reservation.
func (l *Ledger) StopRun(ctx context.Context, run string) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var task string
	err = tx.QueryRowContext(ctx, `SELECT task FROM runs WHERE id=? AND state IN ('running','start_pending')`, run).Scan(&task)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTransition
	}
	if err != nil {
		return err
	}
	// Pending actions have no external attempt. Retire them before closing
	// the run to dispatch, leaving dispatched and unknown obligations intact.
	if _, err = tx.ExecContext(ctx, `UPDATE budget SET reserved=reserved-(SELECT coalesce(sum(amount),0) FROM actions JOIN run_actions ON action=id WHERE run=? AND state='pending') WHERE id=1`, run); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE actions SET state='rejected' WHERE state='pending' AND id IN (SELECT action FROM run_actions WHERE run=?)`, run); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE runs SET state='stop_requested' WHERE id=?`, run); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tasks SET state='cancel_pending' WHERE id=? AND state='running'`, task); err != nil {
		return err
	}
	return tx.Commit()
}
