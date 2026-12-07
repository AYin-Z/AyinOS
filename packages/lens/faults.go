package lens

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// FaultKey consists of catalogued producer metadata. Error messages, trace IDs
// and task payloads are never part of this key or the maintenance admission API.
type FaultKey struct {
	Service, Kind, Version string
}

const (
	faultCooldown     = 10 * time.Minute
	faultAttempts     = 3
	faultGlobalLimit  = 8
	faultGlobalWindow = time.Hour
	faultKeyLimit     = 256
)

// AdmitFault reserves one maintenance attempt. Count each reservation even if
// the worker subsequently fails to start. A recovery must be verified by the
// trusted coordinator before it can retire the incident with ClearFault.
func (s *Store) AdmitFault(ctx context.Context, key FaultKey, maintenanceOrigin bool, now time.Time) (bool, error) {
	if maintenanceOrigin {
		return false, nil
	}
	if !validFaultKey(key) || now.IsZero() {
		return false, errors.New("invalid fault metadata")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	stamp := now.Unix()
	var last int64
	var attempts int
	err = tx.QueryRowContext(ctx, "SELECT last,attempts FROM fault_incidents WHERE service=? AND kind=? AND version=?", key.Service, key.Kind, key.Version).Scan(&last, &attempts)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if attempts >= faultAttempts || (attempts > 0 && stamp-last < int64(faultCooldown/time.Second)) {
		return false, nil
	}
	if attempts == 0 {
		var keys int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM fault_incidents").Scan(&keys); err != nil || keys >= faultKeyLimit {
			return false, err
		}
	}
	cutoff := stamp - int64(faultGlobalWindow/time.Second)
	var recent int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM fault_admissions WHERE at>?", cutoff).Scan(&recent); err != nil || recent >= faultGlobalLimit {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM fault_admissions WHERE at<=?", cutoff); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO fault_admissions(at) VALUES(?)", stamp); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO fault_incidents VALUES(?,?,?,?,1)
 ON CONFLICT(service,kind,version) DO UPDATE SET last=excluded.last,attempts=attempts+1`, key.Service, key.Kind, key.Version, stamp); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func validFaultKey(key FaultKey) bool {
	for _, value := range []string{key.Service, key.Kind, key.Version} {
		if len(value) == 0 || len(value) > 64 {
			return false
		}
		for _, c := range value {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
				return false
			}
		}
	}
	return true
}

func (s *Store) ClearFault(ctx context.Context, key FaultKey) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM fault_incidents WHERE service=? AND kind=? AND version=?", key.Service, key.Kind, key.Version)
	return err
}
