// Package axis implements a durable action ledger. Amounts use integer units.
package axis

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var ErrConflict = errors.New("IDEMPOTENCY_CONFLICT")
var ErrBudget = errors.New("BUDGET_EXHAUSTED")
var ErrTransition = errors.New("INVALID_TRANSITION")

type Ledger struct{ db *sql.DB }
type Action struct {
	Run, Session, Executor                                                                              string
	ID, Key, Hash, Principal, ActorType, Source, Authorization, Policy, Level, Decision, State, Receipt string
	Epoch, Amount, Revision                                                                             int64
}

// Open requires a dedicated file, and serializes transactions through one connection.
func Open(path string) (*Ledger, error) {
	if path == "" || path == ":memory:" {
		return nil, errors.New("a dedicated SQLite file is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	location := url.URL{
		Scheme: "file", Path: absolute,
		RawQuery: "_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)&_txlock=immediate",
	}
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := configureLedger(db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err := migrateAxis(db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Ledger{db}, nil
}

func configureLedger(db *sql.DB) error {
	// SQLite can return BUSY without using the busy handler during a WAL switch.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var mode string
		err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode)
		if err == nil {
			if mode != "wal" {
				return fmt.Errorf("ledger journal mode is %q, expected WAL", mode)
			}
			break
		}
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
			return fmt.Errorf("enable ledger WAL: %w", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	for _, setting := range []struct {
		name string
		want int
	}{
		{"busy_timeout", 5000},
		{"synchronous", 2},  // FULL
		{"foreign_keys", 1}, // ON
	} {
		var got int
		if err := db.QueryRow("PRAGMA " + setting.name).Scan(&got); err != nil {
			return fmt.Errorf("read ledger PRAGMA %s: %w", setting.name, err)
		}
		if got != setting.want {
			return fmt.Errorf("ledger PRAGMA %s is %d, expected %d", setting.name, got, setting.want)
		}
	}
	return nil
}

const ledgerSchema = `
CREATE TABLE IF NOT EXISTS gates (task TEXT NOT NULL, stage TEXT NOT NULL, actor TEXT NOT NULL, PRIMARY KEY(task,stage));
CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY, executor TEXT NOT NULL, epoch INTEGER NOT NULL, active INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS handoffs (id TEXT PRIMARY KEY, session TEXT NOT NULL REFERENCES sessions(id), old_executor TEXT NOT NULL, new_executor TEXT NOT NULL, old_epoch INTEGER NOT NULL, new_epoch INTEGER NOT NULL, phase TEXT NOT NULL, inventory TEXT NOT NULL DEFAULT '', revocation_receipt TEXT NOT NULL DEFAULT '', takeover_receipt TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS tasks (id TEXT PRIMARY KEY, owner TEXT NOT NULL, state TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS runs (id TEXT PRIMARY KEY, task TEXT NOT NULL REFERENCES tasks(id), state TEXT NOT NULL, reserved INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS budget (id INTEGER PRIMARY KEY CHECK(id=1), limit_units INTEGER NOT NULL, reserved INTEGER NOT NULL DEFAULT 0, spent INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS actions (id TEXT PRIMARY KEY, business_key TEXT NOT NULL UNIQUE, hash TEXT NOT NULL, principal TEXT NOT NULL, actor_type TEXT NOT NULL, source TEXT NOT NULL, authorization TEXT NOT NULL, epoch INTEGER NOT NULL, amount INTEGER NOT NULL, policy TEXT NOT NULL, level TEXT NOT NULL, decision TEXT NOT NULL, state TEXT NOT NULL, receipt TEXT NOT NULL DEFAULT '');
`

func (l *Ledger) Close() error { return l.db.Close() }
func (l *Ledger) InitBudget(ctx context.Context, limit int64) error {
	if limit < 0 {
		return ErrBudget
	}
	_, err := l.db.ExecContext(ctx, `INSERT INTO budget(id,limit_units) VALUES(1,?)`, limit)
	return err
}
func id() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func scan(row interface{ Scan(...any) error }) (Action, error) {
	var a Action
	err := row.Scan(&a.ID, &a.Key, &a.Hash, &a.Principal, &a.ActorType, &a.Source, &a.Authorization, &a.Epoch, &a.Amount, &a.Policy, &a.Level, &a.Decision, &a.State, &a.Receipt, &a.Run, &a.Session, &a.Executor, &a.Revision)
	return a, err
}

const columns = `id,business_key,hash,principal,actor_type,source,authorization,epoch,amount,policy,level,decision,state,receipt`
const readColumns = columns + `,coalesce((select run from action_run_bindings where action=actions.id),''),coalesce((select session from session_actions where action=actions.id),''),coalesce((select executor from session_actions where action=actions.id),''),(select revision from action_versions where action=actions.id)`

func (l *Ledger) Get(ctx context.Context, key string) (Action, error) {
	return scan(l.db.QueryRowContext(ctx, `SELECT `+readColumns+` FROM actions WHERE business_key=?`, key))
}

// Prepare atomically creates the pending dispatch and its budget reservation.
func (l *Ledger) Prepare(ctx context.Context, a Action) (Action, error) {
	return l.prepare(ctx, a, ReferenceBinding{})
}

func (l *Ledger) prepare(ctx context.Context, a Action, binding ReferenceBinding) (Action, error) {
	if a.Source == SourceExternalGroup {
		return Action{}, ErrTransition
	}
	if a.Source == SourceWebContent {
		a.Level = "L2"
	}
	if a.Key == "" || a.Hash == "" || a.Principal == "" || a.Source == "" || a.Authorization == "" || a.Policy == "" || a.Epoch < 0 || a.Amount < 0 || (a.ActorType != "human" && a.ActorType != "agent" && a.ActorType != "service") || (a.Level != "L0" && a.Level != "L1" && a.Level != "L2") {
		return Action{}, errors.New("invalid action")
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return Action{}, err
	}
	defer tx.Rollback()
	old, err := scan(tx.QueryRowContext(ctx, `SELECT `+readColumns+` FROM actions WHERE business_key=?`, a.Key))
	if err == nil {
		if old.Session != a.Session || old.Executor != a.Executor || old.Run != a.Run || old.Hash != a.Hash || old.Principal != a.Principal || old.ActorType != a.ActorType || old.Source != a.Source || old.Authorization != a.Authorization || old.Epoch != a.Epoch || old.Amount != a.Amount || old.Policy != a.Policy || old.Level != a.Level {
			return Action{}, ErrConflict
		}
		stored, err := readReference(tx.QueryRowContext(ctx, referenceQuery, old.ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Action{}, err
		}
		if stored != binding {
			return Action{}, ErrConflict
		}
		return old, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Action{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE budget SET reserved=reserved+? WHERE id=1 AND NOT EXISTS(SELECT 1 FROM terminal_receipts WHERE excess>0) AND limit_units-spent-reserved>=?`, a.Amount, a.Amount)
	if err != nil {
		return Action{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Action{}, err
	}
	if n != 1 {
		return Action{}, ErrBudget
	}
	a.ID, err = id()
	if err != nil {
		return Action{}, err
	}
	a.State = "pending"
	a.Revision = 1
	a.Receipt = ""
	a.Decision = "pending"
	_, err = tx.ExecContext(ctx, `INSERT INTO actions (`+columns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, a.ID, a.Key, a.Hash, a.Principal, a.ActorType, a.Source, a.Authorization, a.Epoch, a.Amount, a.Policy, a.Level, a.Decision, a.State, "")
	if err != nil {
		return Action{}, err
	}
	if a.Run != "" {
		r, err := tx.ExecContext(ctx, `INSERT INTO run_actions(action,run) SELECT ?,id FROM runs WHERE id=? AND state='running'`, a.ID, a.Run)
		if err != nil {
			return Action{}, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return Action{}, err
		}
		if n != 1 {
			err = changed(tx.ExecContext(ctx, `INSERT INTO orchestration_actions(action,run) SELECT ?,r.id FROM v2_runs r
 WHERE r.id=? AND r.state='running' AND r.writer_epoch=? AND NOT EXISTS(SELECT 1 FROM runs WHERE id=r.id)`, a.ID, a.Run, a.Epoch))
			if err != nil {
				return Action{}, err
			}
		}
	}
	if a.Session != "" || a.Executor != "" {
		r, err := tx.ExecContext(ctx, `INSERT INTO session_actions SELECT ?,id,executor FROM sessions WHERE id=? AND executor=? AND epoch=? AND active=1`, a.ID, a.Session, a.Executor, a.Epoch)
		if err != nil {
			return Action{}, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return Action{}, err
		}
		if n != 1 {
			return Action{}, ErrTransition
		}
	}
	if binding.QueryActionID != "" {
		res, err := tx.ExecContext(ctx, `INSERT INTO action_references(action,query_action,digest)
 SELECT ?,a.id,? FROM actions a JOIN action_run_bindings ra ON ra.action=a.id
 WHERE a.id=? AND ra.run=? AND a.state='confirmed' AND a.receipt!='' AND a.level='L1' AND a.authorization='local-search'`,
			a.ID, binding.Digest, binding.QueryActionID, a.Run)
		if err != nil {
			return Action{}, err
		}
		if count, err := res.RowsAffected(); err != nil {
			return Action{}, err
		} else if count != 1 {
			return Action{}, ErrTransition
		}
	}
	if err = tx.Commit(); err != nil {
		return Action{}, err
	}
	return a, nil
}

// Approve accepts a decision only after the caller has applied the versioned policy.
// L2 decisions use ApplyPolicy with a transport-authenticated identity.
func (l *Ledger) Approve(ctx context.Context, key, policy string) error {
	res, err := l.db.ExecContext(ctx, `UPDATE actions SET decision='approved' WHERE business_key=? AND policy=? AND state='pending' AND decision='pending' AND source NOT IN ('web-content','external-group') AND level!='L2'`, key, policy)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrTransition
	}
	return nil
}

// ClaimDispatch durably claims a single outbound attempt before any external call.
func (l *Ledger) ClaimDispatch(ctx context.Context, key string, epoch int64, authorization string) (bool, error) {
	res, err := l.db.ExecContext(ctx, `UPDATE actions SET state='dispatched' WHERE business_key=? AND state='pending' AND decision='approved' AND epoch=? AND authorization=?
 AND source != 'external-group'
 AND (source != 'web-content' OR (level='L2' AND EXISTS(SELECT 1 FROM approval_bindings WHERE action=actions.id AND decider!='')))
 AND NOT EXISTS(SELECT 1 FROM session_actions sa JOIN sessions s ON s.id=sa.session WHERE sa.action=actions.id AND (s.active=0 OR s.epoch!=actions.epoch OR s.executor!=sa.executor))
 AND NOT EXISTS(SELECT 1 FROM run_actions ra JOIN runs r ON r.id=ra.run JOIN task_versions v ON v.task=r.task
 LEFT JOIN approval_bindings b ON b.action=ra.action WHERE ra.action=actions.id AND (r.state!='running' OR b.revision IS NOT v.revision))`, key, epoch, authorization)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Resolve records a verified provider outcome. Empty outcome marks uncertainty.
func (l *Ledger) Resolve(ctx context.Context, key, outcome, receipt string) error {
	if outcome == "" {
		outcome = "unknown"
	}
	if outcome != "unknown" && outcome != "confirmed" && outcome != "failed" {
		return ErrTransition
	}
	if outcome != "unknown" && receipt == "" {
		return errors.New("receipt required")
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var amount int64
	err = tx.QueryRowContext(ctx, `SELECT amount FROM actions WHERE business_key=? AND state IN ('dispatched','unknown')`, key).Scan(&amount)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: resolve", ErrTransition)
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE actions SET state=?,receipt=? WHERE business_key=?`, outcome, receipt, key); err != nil {
		return err
	}
	if outcome != "unknown" {
		spent := int64(0)
		if outcome == "confirmed" {
			spent = amount
		}
		res, updateErr := tx.ExecContext(ctx, `UPDATE budget SET reserved=reserved-?,spent=spent+? WHERE id=1 AND reserved>=?`, amount, spent, amount)
		if updateErr != nil {
			return updateErr
		}
		n, updateErr := res.RowsAffected()
		if updateErr != nil {
			return updateErr
		}
		if n != 1 {
			return errors.New("inconsistent budget reservation")
		}
	}
	return tx.Commit()
}

// RecoverUncertain runs during exclusive startup before any dispatch.
func (l *Ledger) RecoverUncertain(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `UPDATE actions SET state='unknown' WHERE state='dispatched'`)
	return err
}
