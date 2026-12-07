package axis

import (
	"context"
	"database/sql"
)

type ReferenceBinding struct {
	QueryActionID string
	Digest        string
}

// PrepareWithReference pins the confirmed local search in the same run and
// the action's reference digest in the action reservation transaction.
func (l *Ledger) PrepareWithReference(ctx context.Context, a Action, binding ReferenceBinding) (Action, error) {
	if a.Run == "" || binding.QueryActionID == "" || !validDigest(binding.Digest) || binding.Digest != a.Hash {
		return Action{}, ErrTransition
	}
	return l.prepare(ctx, a, binding)
}

// GetReferenceBinding reads by the prepared action ID. An unbound action
// returns sql.ErrNoRows.
func (l *Ledger) GetReferenceBinding(ctx context.Context, actionID string) (ReferenceBinding, error) {
	return readReference(l.db.QueryRowContext(ctx, referenceQuery, actionID))
}

const referenceQuery = `SELECT query_action,digest FROM action_references WHERE action=?`

func readReference(row *sql.Row) (ReferenceBinding, error) {
	var binding ReferenceBinding
	err := row.Scan(&binding.QueryActionID, &binding.Digest)
	return binding, err
}
