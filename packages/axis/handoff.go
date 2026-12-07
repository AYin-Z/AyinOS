package axis

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// Inventory is the complete snapshot verified by the incoming executor.
type Inventory struct {
	Actions       []InventoryItem `json:"actions"`
	Processes     []InventoryItem `json:"processes"`
	Files         []FileSnapshot  `json:"files"`
	ActionSource  string          `json:"action_source"`
	ProcessSource string          `json:"process_source"`
	FileSource    string          `json:"file_source"`
}
type InventoryItem struct {
	Ref   string `json:"ref"`
	State string `json:"state"`
}
type FileSnapshot struct {
	Path string `json:"path"`
	Hash string `json:"hash"`
}
type Handoff struct {
	ID, Session, OldExecutor, NewExecutor, Phase, RevocationReceipt, TakeoverReceipt string
	OldEpoch, NewEpoch                                                               int64
	Inventory                                                                        Inventory
}

// CreateSession establishes the initial writer for a session.
func (l *Ledger) CreateSession(ctx context.Context, session, executor string, epoch int64) error {
	if session == "" || executor == "" || epoch < 0 {
		return ErrTransition
	}
	_, err := l.db.ExecContext(ctx, `INSERT INTO sessions(id,executor,epoch,active) VALUES(?,?,?,1)`, session, executor, epoch)
	return err
}

// CheckWriter verifies both the current executor and its active epoch.
func (l *Ledger) CheckWriter(ctx context.Context, session, executor string, epoch int64) error {
	var count int
	err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE id=? AND executor=? AND epoch=? AND active=1`, session, executor, epoch).Scan(&count)
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrTransition
	}
	return nil
}

func (l *Ledger) BeginHandoff(ctx context.Context, h Handoff) error {
	if h.ID == "" || h.Session == "" || h.OldExecutor == "" || h.NewExecutor == "" || h.OldExecutor == h.NewExecutor || h.OldEpoch < 0 || h.NewEpoch <= h.OldEpoch {
		return ErrTransition
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET active=0 WHERE id=? AND executor=? AND epoch=? AND active=1`, h.Session, h.OldExecutor, h.OldEpoch)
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
	_, err = tx.ExecContext(ctx, `INSERT INTO handoffs(id,session,old_executor,new_executor,old_epoch,new_epoch,phase) VALUES(?,?,?,?,?,?,'quiescing')`, h.ID, h.Session, h.OldExecutor, h.NewExecutor, h.OldEpoch, h.NewEpoch)
	if err != nil {
		return err
	}
	return tx.Commit()
}

const (
	InventoryLedgerSource   = "axis-session-actions"
	InventoryExecutorSource = "executor-observation"
)

func canonicalInventory(i Inventory) (Inventory, error) {
	if i.Actions == nil || i.Processes == nil || i.Files == nil {
		return Inventory{}, ErrTransition
	}
	itemFields := func(v InventoryItem) (string, string) { return v.Ref, v.State }
	var err error
	if i.Actions, err = sortedInventory(i.Actions, itemFields); err != nil {
		return Inventory{}, err
	}
	if i.Processes, err = sortedInventory(i.Processes, itemFields); err != nil {
		return Inventory{}, err
	}
	if i.Files, err = sortedInventory(i.Files, func(v FileSnapshot) (string, string) { return v.Path, v.Hash }); err != nil {
		return Inventory{}, err
	}
	if (i.ActionSource != "" && i.ActionSource != InventoryLedgerSource) ||
		(i.ProcessSource != "" && i.ProcessSource != InventoryExecutorSource) ||
		(i.FileSource != "" && i.FileSource != InventoryExecutorSource) {
		return Inventory{}, ErrTransition
	}
	i.ActionSource = InventoryLedgerSource
	i.ProcessSource = InventoryExecutorSource
	i.FileSource = InventoryExecutorSource
	return i, nil
}

func sortedInventory[T any](items []T, fields func(T) (string, string)) ([]T, error) {
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b T) int {
		first, _ := fields(a)
		second, _ := fields(b)
		return cmp.Compare(first, second)
	})
	var previous string
	for _, item := range items {
		key, value := fields(item)
		if key == "" || value == "" || key == previous {
			return nil, ErrTransition
		}
		previous = key
	}
	return items, nil
}

// matchSessionActions compares all outstanding actions for the session,
// including obligations created by executors from earlier epochs.
func matchSessionActions(ctx context.Context, tx *sql.Tx, session string, actions []InventoryItem) error {
	rows, err := tx.QueryContext(ctx, `SELECT a.business_key,a.state FROM session_actions sa JOIN actions a ON a.id=sa.action
 WHERE sa.session=? AND a.state IN ('pending','dispatched','unknown') ORDER BY a.business_key`, session)
	if err != nil {
		return err
	}
	defer rows.Close()
	index := 0
	for rows.Next() {
		var item InventoryItem
		if err = rows.Scan(&item.Ref, &item.State); err != nil {
			return err
		}
		if index >= len(actions) || item != actions[index] {
			return ErrTransition
		}
		index++
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if index != len(actions) {
		return ErrTransition
	}
	return nil
}

// InventoryHandoff also refreshes the snapshot if an action settles before
// takeover. An existing revocation receipt remains bound to the same epoch.
func (l *Ledger) InventoryHandoff(ctx context.Context, id string, inventory Inventory) error {
	inventory, err := canonicalInventory(inventory)
	if err != nil {
		return err
	}
	data, err := json.Marshal(inventory)
	if err != nil {
		return err
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var session, phase, snapshot string
	err = tx.QueryRowContext(ctx, `SELECT session,phase,inventory FROM handoffs WHERE id=? AND phase IN ('quiescing','inventoried','revoked')`, id).Scan(&session, &phase, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTransition
	}
	if err != nil {
		return err
	}
	if err = matchSessionActions(ctx, tx, session, inventory.Actions); err != nil {
		return err
	}
	if phase != "quiescing" {
		stored, err := decodeInventory(snapshot)
		if err != nil {
			return err
		}
		if !sameExecutorEvidence(stored, inventory) {
			return ErrTransition
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE handoffs SET phase=CASE WHEN phase='quiescing' THEN 'inventoried' ELSE phase END,inventory=? WHERE id=?`, string(data), id); err != nil {
		return err
	}
	return tx.Commit()
}
func (l *Ledger) RevokeHandoff(ctx context.Context, id, receipt string) error {
	if receipt == "" {
		return ErrTransition
	}
	return l.advanceHandoff(ctx, `UPDATE handoffs SET phase='revoked',revocation_receipt=? WHERE id=? AND phase='inventoried'`, receipt, id)
}
func (l *Ledger) advanceHandoff(ctx context.Context, query string, args ...any) error {
	res, err := l.db.ExecContext(ctx, query, args...)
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

// TakeOver requires the exact inventoried snapshot and a verified takeover receipt.
func (l *Ledger) TakeOver(ctx context.Context, id string, inventory Inventory, receipt string) error {
	if receipt == "" {
		return ErrTransition
	}
	inventory, err := canonicalInventory(inventory)
	if err != nil {
		return err
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var session, oldExec, newExec, snapshot string
	var oldEpoch, newEpoch int64
	err = tx.QueryRowContext(ctx, `SELECT session,old_executor,new_executor,old_epoch,new_epoch,inventory FROM handoffs WHERE id=? AND phase='revoked'`, id).Scan(&session, &oldExec, &newExec, &oldEpoch, &newEpoch, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTransition
	}
	if err != nil {
		return err
	}
	stored, err := decodeInventory(snapshot)
	if err != nil {
		return err
	}
	if !slices.Equal(stored.Actions, inventory.Actions) || !sameExecutorEvidence(stored, inventory) {
		return ErrTransition
	}
	if err = matchSessionActions(ctx, tx, session, inventory.Actions); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE sessions SET executor=?,epoch=?,active=1 WHERE id=? AND executor=? AND epoch=? AND active=0`, newExec, newEpoch, session, oldExec, oldEpoch)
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
	_, err = tx.ExecContext(ctx, `UPDATE handoffs SET phase='taken_over',takeover_receipt=? WHERE id=?`, receipt, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func decodeInventory(snapshot string) (Inventory, error) {
	var inventory Inventory
	if err := json.Unmarshal([]byte(snapshot), &inventory); err != nil {
		return Inventory{}, err
	}
	return canonicalInventory(inventory)
}

func sameExecutorEvidence(a, b Inventory) bool {
	return slices.Equal(a.Processes, b.Processes) && slices.Equal(a.Files, b.Files)
}
