package axis

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Inventory is the complete snapshot verified by the incoming executor.
type Inventory struct {
	Actions   []InventoryItem `json:"actions"`
	Processes []InventoryItem `json:"processes"`
	Files     []FileSnapshot  `json:"files"`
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

func validInventory(i Inventory) bool {
	if i.Actions == nil || i.Processes == nil || i.Files == nil {
		return false
	}
	for _, v := range i.Actions {
		if v.Ref == "" || v.State == "" {
			return false
		}
	}
	for _, v := range i.Processes {
		if v.Ref == "" || v.State == "" {
			return false
		}
	}
	for _, v := range i.Files {
		if v.Path == "" || v.Hash == "" {
			return false
		}
	}
	return true
}
func (l *Ledger) InventoryHandoff(ctx context.Context, id string, inventory Inventory) error {
	if !validInventory(inventory) {
		return ErrTransition
	}
	data, err := json.Marshal(inventory)
	if err != nil {
		return err
	}
	return l.advanceHandoff(ctx, `UPDATE handoffs SET phase='inventoried',inventory=? WHERE id=? AND phase='quiescing'`, string(data), id)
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
	if receipt == "" || !validInventory(inventory) {
		return ErrTransition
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
	var session, oldExec, newExec, snapshot string
	var oldEpoch, newEpoch int64
	err = tx.QueryRowContext(ctx, `SELECT session,old_executor,new_executor,old_epoch,new_epoch,inventory FROM handoffs WHERE id=? AND phase='revoked'`, id).Scan(&session, &oldExec, &newExec, &oldEpoch, &newEpoch, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTransition
	}
	if err != nil {
		return err
	}
	if snapshot != string(data) {
		return ErrTransition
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
