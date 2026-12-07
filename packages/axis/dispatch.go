package axis

import (
	"context"
	"database/sql"
	"errors"
)

// Provider queries and executes by the same immutable business key. An empty
// receipt denotes an uncertain result and keeps the reservation outstanding.
type Provider interface {
	Execute(context.Context, string) (string, error)
	Query(context.Context, string) (string, error)
}

type DispatchStatus string

const (
	NotClaimed       DispatchStatus = "not_claimed"
	AwaitingReceipt  DispatchStatus = "awaiting_receipt"
	Confirmed        DispatchStatus = "confirmed"
	DispatchRejected DispatchStatus = "rejected"
)

type DispatchResult struct {
	Status  DispatchStatus
	Receipt string
}

var ErrDispatchCredentials = errors.New("DISPATCH_CREDENTIALS_MISMATCH")

// Dispatch preserves the error-only interface. Use DispatchWithResult to
// distinguish a confirmed receipt from an unresolved or unclaimed action.
func (l *Ledger) Dispatch(ctx context.Context, key string, epoch int64, grant string, p Provider) error {
	_, err := l.DispatchWithResult(ctx, key, epoch, grant, p)
	return err
}

func (l *Ledger) DispatchWithResult(ctx context.Context, key string, epoch int64, grant string, p Provider) (DispatchResult, error) {
	a, err := l.Get(ctx, key)
	if err != nil {
		return DispatchResult{}, err
	}
	if a.Epoch != epoch || a.Authorization != grant {
		return DispatchResult{Status: DispatchRejected}, ErrDispatchCredentials
	}
	if a.State == "unknown" {
		return l.reconcile(ctx, a, p)
	}
	if a.State != "pending" || a.Decision != "approved" {
		return dispatchResult(a), nil
	}
	claimed, err := l.ClaimDispatch(ctx, key, epoch, grant)
	if err != nil {
		return DispatchResult{}, err
	}
	if !claimed {
		current, err := l.Get(ctx, key)
		if err != nil {
			return DispatchResult{}, err
		}
		return dispatchResult(current), nil
	}
	receipt, callErr := p.Execute(ctx, key)
	if callErr != nil || receipt == "" {
		err = l.Resolve(ctx, key, "unknown", "")
		return DispatchResult{Status: AwaitingReceipt}, errors.Join(callErr, err)
	}
	return l.confirmReceipt(ctx, key, receipt)
}

func (l *Ledger) Reconcile(ctx context.Context, key string, p Provider) error {
	_, err := l.ReconcileWithResult(ctx, key, p)
	return err
}

func (l *Ledger) ReconcileWithResult(ctx context.Context, key string, p Provider) (DispatchResult, error) {
	a, err := l.Get(ctx, key)
	if err != nil {
		return DispatchResult{}, err
	}
	return l.reconcile(ctx, a, p)
}

func (l *Ledger) reconcile(ctx context.Context, a Action, p Provider) (DispatchResult, error) {
	if a.State != "unknown" {
		return dispatchResult(a), nil
	}
	receipt, err := p.Query(ctx, a.Key)
	if err != nil || receipt == "" {
		return DispatchResult{Status: AwaitingReceipt}, err
	}
	return l.confirmReceipt(ctx, a.Key, receipt)
}

func (l *Ledger) confirmReceipt(ctx context.Context, key, receipt string) (DispatchResult, error) {
	err := l.Resolve(ctx, key, "confirmed", receipt)
	if errors.Is(err, ErrTransition) {
		// A concurrent reconciliation may already have persisted this receipt.
		current, readErr := l.Get(ctx, key)
		if readErr == nil && current.State == "confirmed" && current.Receipt == receipt {
			return dispatchResult(current), nil
		}
		err = errors.Join(err, readErr)
	}
	if err != nil {
		return DispatchResult{Status: AwaitingReceipt}, err
	}
	return DispatchResult{Status: Confirmed, Receipt: receipt}, nil
}

func dispatchResult(a Action) DispatchResult {
	switch a.State {
	case "confirmed":
		return DispatchResult{Status: Confirmed, Receipt: a.Receipt}
	case "dispatched", "unknown":
		return DispatchResult{Status: AwaitingReceipt}
	default:
		return DispatchResult{Status: NotClaimed}
	}
}

// RevokePending is a coordinator operation. It compares the revision from Get
// against the authoritative pending row before cancelling and releasing funds.
func (l *Ledger) RevokePending(ctx context.Context, key string, expectedRevision int64) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var amount int64
	err = tx.QueryRowContext(ctx, `UPDATE actions SET state='rejected' WHERE business_key=? AND state='pending'
 AND (SELECT revision FROM action_versions WHERE action=actions.id)=? RETURNING amount`, key, expectedRevision).Scan(&amount)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTransition
	}
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE budget SET reserved=reserved-? WHERE id=1 AND reserved>=?`, amount, amount)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil {
		return err
	} else if count != 1 {
		return errors.New("inconsistent budget reservation")
	}
	return tx.Commit()
}
