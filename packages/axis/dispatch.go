package axis

import (
	"context"
)

// Provider queries and executes by the same immutable business key. An empty
// receipt denotes an uncertain result and keeps the reservation outstanding.
type Provider interface {
	Execute(context.Context, string) (string, error)
	Query(context.Context, string) (string, error)
}

func (l *Ledger) Dispatch(ctx context.Context, key string, epoch int64, grant string, p Provider) error {
	a, e := l.Get(ctx, key)
	if e != nil {
		return e
	}
	if a.State == "unknown" {
		return l.Reconcile(ctx, key, p)
	}
	if a.State != "pending" || a.Decision != "approved" {
		return nil
	}
	if a.Epoch != epoch || a.Authorization != grant {
		return l.rejectPending(ctx, key)
	}
	claimed, e := l.ClaimDispatch(ctx, key, epoch, grant)
	if e != nil || !claimed {
		return e
	}
	receipt, callErr := p.Execute(ctx, key)
	if callErr != nil || receipt == "" {
		if e = l.Resolve(ctx, key, "unknown", ""); e != nil {
			return e
		}
		return callErr
	}
	return l.Resolve(ctx, key, "confirmed", receipt)
}
func (l *Ledger) Reconcile(ctx context.Context, key string, p Provider) error {
	a, e := l.Get(ctx, key)
	if e != nil {
		return e
	}
	if a.State != "unknown" {
		return nil
	}
	receipt, e := p.Query(ctx, key)
	if e != nil || receipt == "" {
		return e
	}
	return l.Resolve(ctx, key, "confirmed", receipt)
}
func (l *Ledger) rejectPending(ctx context.Context, key string) error {
	tx, e := l.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, `UPDATE budget SET reserved=reserved-coalesce((SELECT amount FROM actions WHERE business_key=? AND state='pending'),0) WHERE id=1`, key); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE actions SET state='rejected' WHERE business_key=? AND state='pending'`, key); e != nil {
		return e
	}
	return tx.Commit()
}
