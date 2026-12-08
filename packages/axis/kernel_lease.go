package axis

import (
	"context"
	"database/sql"
	"math"
	"path"
	"time"
)

// Lease identifies one attempt. PID and StartTicks are present together only
// after a subprocess starts. Only use a same-boot path after verifying ownership.
type Lease struct {
	ID, StepID, Kind, State, BootID, OwnerInstanceID string
	CgroupPath                                       *string
	PID, StartTicks                                  *int64
	ExpiresMonoNS                                    int64
}

func (k *Kernel) ReserveLease(ctx context.Context, step, kind string, ttl time.Duration) (Lease, error) {
	leaseID, err := id()
	if err != nil {
		return Lease{}, err
	}
	l := Lease{ID: leaseID, StepID: step, Kind: kind, State: "reserved", BootID: k.bootID, OwnerInstanceID: k.instanceID}
	if kind == "subprocess" {
		p := path.Join("/sys/fs/cgroup/ayinos", ArtifactDigest(step), leaseID)
		l.CgroupPath = &p
	}
	err = k.submit(ctx, func(tx *sql.Tx) error {
		elapsed, err := k.runtime.BootElapsed()
		if err != nil {
			return err
		}
		if elapsed < 0 || ttl <= 0 || elapsed > math.MaxInt64-ttl {
			return ErrTransition
		}
		l.ExpiresMonoNS = int64(elapsed + ttl)
		err = changed(tx.ExecContext(ctx, `UPDATE steps SET status='leased' WHERE id=? AND status='pending'`, step))
		if err != nil {
			return err
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		_, err = tx.ExecContext(ctx, `INSERT INTO leases(id,step_id,kind,state,boot_id,owner_instance_id,cgroup_path,expires_mono_ns,created_at,updated_at)
		 VALUES(?,?,?,'reserved',?,?,?,?,?,?)`, l.ID, step, kind, k.bootID, k.instanceID, l.CgroupPath, l.ExpiresMonoNS, now, now)
		return err
	})
	if err != nil {
		return Lease{}, err
	}
	return l, nil
}

// ActivateLease accepts a verified started event for this instance and attempt.
func (k *Kernel) ActivateLease(ctx context.Context, id string, pid, startTicks *int64) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		now, err := k.runtime.BootElapsed()
		if err != nil {
			return err
		}
		err = changed(tx.ExecContext(ctx, `UPDATE leases SET state='running',pid=?,start_ticks=?,updated_at=?
		 WHERE id=? AND state='reserved' AND boot_id=? AND owner_instance_id=? AND expires_mono_ns>?`,
			pid, startTicks, time.Now().UTC().Format(time.RFC3339Nano), id, k.bootID, k.instanceID, int64(now)))
		if err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, `UPDATE steps SET status='running',started_at=?
		 WHERE id=(SELECT step_id FROM leases WHERE id=?) AND status='leased'`, k.timestamp(), id))
	})
}

// ReleaseLease records the reconciler's confirmed exit/cleanup and step outcome.
// A reserved attempt may have spawned a process before its started event arrived.
func (k *Kernel) ReleaseLease(ctx context.Context, id, outcome string) error {
	switch outcome {
	case "succeeded", "failed", "timed_out", "canceled":
	default:
		return ErrTransition
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		err := changed(tx.ExecContext(ctx, `UPDATE leases SET state='released',updated_at=? WHERE id=?
		 AND (state='running' OR (state='reserved' AND ?!='succeeded'))`, time.Now().UTC().Format(time.RFC3339Nano), id, outcome))
		if err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, `UPDATE steps SET status=?,finished_at=? WHERE id=(SELECT step_id FROM leases WHERE id=?)
		 AND status IN ('running','leased')`, outcome, k.timestamp(), id))
	})
}

// StaleLease retains the original evidence for reconciliation. A previous
// boot's cgroup path and PID must never be used to signal the current boot.
type StaleLease struct {
	Lease
	PreviousBoot bool
}

// ScanStaleLeases returns a recovery inventory without releasing or signaling
// anything. A previous instance's reserved attempt is stale even before expiry.
func (k *Kernel) ScanStaleLeases(ctx context.Context) ([]StaleLease, error) {
	var leases []StaleLease
	err := k.submit(ctx, func(tx *sql.Tx) error {
		now, err := k.runtime.BootElapsed()
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,step_id,kind,state,boot_id,owner_instance_id,cgroup_path,pid,start_ticks,expires_mono_ns
		 FROM leases WHERE state!='released' AND (boot_id!=? OR owner_instance_id!=? OR expires_mono_ns<=?) ORDER BY id`,
			k.bootID, k.instanceID, int64(now))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l Lease
			if err := rows.Scan(&l.ID, &l.StepID, &l.Kind, &l.State, &l.BootID, &l.OwnerInstanceID, &l.CgroupPath, &l.PID, &l.StartTicks, &l.ExpiresMonoNS); err != nil {
				return err
			}
			leases = append(leases, StaleLease{Lease: l, PreviousBoot: l.BootID != k.bootID})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return leases, nil
}
