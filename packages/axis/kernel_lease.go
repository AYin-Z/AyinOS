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
	PreCgroup                                        bool
	CgroupPath                                       *string
	PID, StartTicks                                  *int64
	ExpiresMonoNS                                    int64
}

func (k *Kernel) ReserveLease(ctx context.Context, step, kind string, ttl time.Duration) (Lease, error) {
	var l Lease
	err := k.submit(ctx, func(tx *sql.Tx) error { var err error; l, err = k.reserveLeaseTx(ctx, tx, step, kind, ttl); return err })
	if err != nil {
		return Lease{}, err
	}
	return l, nil
}

func (k *Kernel) reserveLeaseTx(ctx context.Context, tx *sql.Tx, step, kind string, ttl time.Duration) (Lease, error) {
	leaseID, err := id()
	if err != nil {
		return Lease{}, err
	}
	l := Lease{ID: leaseID, StepID: step, Kind: kind, State: "reserved", BootID: k.bootID, OwnerInstanceID: k.instanceID}
	if kind == "subprocess" {
		p := path.Join("/sys/fs/cgroup/ayinos", ArtifactDigest(step), leaseID)
		l.CgroupPath = &p
	}

	elapsed, err := k.runtime.BootElapsed()
	if err != nil {
		return Lease{}, err
	}
	if elapsed < 0 || ttl <= 0 || elapsed > math.MaxInt64-ttl {
		return Lease{}, ErrTransition
	}
	l.ExpiresMonoNS = int64(elapsed + ttl)
	err = changed(tx.ExecContext(ctx, `UPDATE steps SET status='leased' WHERE id=? AND status='pending'`, step))
	if err != nil {
		return Lease{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = tx.ExecContext(ctx, `INSERT INTO leases(id,step_id,kind,state,boot_id,owner_instance_id,cgroup_path,expires_mono_ns,created_at,updated_at)
		 VALUES(?,?,?,'reserved',?,?,?,?,?,?)`, l.ID, step, kind, k.bootID, k.instanceID, l.CgroupPath, l.ExpiresMonoNS, now, now)
	if err == nil && kind == "subprocess" {
		_, err = tx.ExecContext(ctx, "INSERT INTO pre_cgroup_leases VALUES(?)", l.ID)
		l.PreCgroup = true
	}
	return l, err
}

// ActivateLease accepts a verified started event for this instance and attempt.
func (k *Kernel) ActivateLease(ctx context.Context, id string, pid, startTicks *int64) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		now, err := k.runtime.BootElapsed()
		if err != nil {
			return err
		}
		err = changed(tx.ExecContext(ctx, `UPDATE leases SET state='running',pid=?,start_ticks=?,updated_at=?
		 WHERE id=? AND state='reserved' AND boot_id=? AND owner_instance_id=? AND expires_mono_ns>?
 AND EXISTS(SELECT 1 FROM steps s JOIN v2_runs r ON r.id=s.run_id WHERE s.id=leases.step_id AND r.state='running')`,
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
	k.writers.Lock()
	defer k.writers.Unlock()
	switch outcome {
	case "succeeded", "failed", "timed_out", "canceled":
	default:
		return ErrTransition
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		return releaseLeaseTx(ctx, tx, id, outcome, k.timestamp())
	})
}

func releaseLeaseTx(ctx context.Context, tx *sql.Tx, id, outcome, timestamp string) error {
	err := changed(tx.ExecContext(ctx, `UPDATE leases SET state='released',updated_at=? WHERE id=?
		 AND (state='running' OR (state='reserved' AND ?!='succeeded'))`, timestamp, id, outcome))
	if err != nil {
		return err
	}
	return changed(tx.ExecContext(ctx, `UPDATE steps SET status=?,finished_at=? WHERE id=(SELECT step_id FROM leases WHERE id=?)
		 AND status IN ('running','leased')`, outcome, timestamp, id))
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
		rows, err := tx.QueryContext(ctx, `SELECT id,step_id,kind,state,boot_id,owner_instance_id,cgroup_path,pid,start_ticks,expires_mono_ns,EXISTS(SELECT 1 FROM pre_cgroup_leases WHERE lease=leases.id)
		 FROM leases WHERE state!='released' AND (boot_id!=? OR owner_instance_id!=? OR expires_mono_ns<=?) ORDER BY id`,
			k.bootID, k.instanceID, int64(now))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l Lease
			if err := rows.Scan(&l.ID, &l.StepID, &l.Kind, &l.State, &l.BootID, &l.OwnerInstanceID, &l.CgroupPath, &l.PID, &l.StartTicks, &l.ExpiresMonoNS, &l.PreCgroup); err != nil {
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

// AssignRunWriter is a trusted dispatch/handoff operation. CAS on the old
// writer epoch prevents a delayed handoff from replacing a newer principal.
func (k *Kernel) AssignRunWriter(ctx context.Context, run, principal, lease string, expected int64) (int64, error) {
	k.writers.Lock()
	defer k.writers.Unlock()
	var epoch int64
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var err error
		epoch, err = k.assignWriterTx(ctx, tx, run, principal, lease, expected)
		return err
	})
	if err != nil {
		return 0, err
	}
	return epoch, nil
}

func (k *Kernel) assignWriterTx(ctx context.Context, tx *sql.Tx, run, principal, lease string, expected int64) (int64, error) {
	if err := requireSettledActions(ctx, tx, run); err != nil {
		return 0, err
	}
	var epoch int64
	now, err := k.runtime.BootElapsed()
	if err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `UPDATE v2_runs SET writer_epoch=writer_epoch+1,state='running' WHERE id=? AND writer_epoch=?
 AND (state='running' OR (state='handoff' AND EXISTS(SELECT 1 FROM strategy_commands c WHERE c.run=v2_runs.id AND c.seq=v2_runs.checkpoint_seq AND c.kind='RequestHandoff' AND json_extract(c.args,'$.principal')=?)))
   AND EXISTS(SELECT 1 FROM steps s JOIN leases l ON l.step_id=s.id WHERE s.run_id=? AND l.id=? AND l.state='running'
    AND l.owner_instance_id=? AND l.boot_id=? AND l.expires_mono_ns>?) RETURNING writer_epoch`, run, expected, principal, run, lease, k.instanceID, k.bootID, int64(now)).Scan(&epoch)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_writers VALUES(?,?,?) ON CONFLICT(run_id) DO UPDATE SET principal=excluded.principal,lease_id=excluded.lease_id`, run, principal, lease)

	if err != nil {
		return 0, err
	}
	return epoch, nil
}

func (k *Kernel) CheckRunWriter(ctx context.Context, run, step, principal, lease string, epoch int64) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		now, err := k.runtime.BootElapsed()
		if err != nil {
			return err
		}
		var active bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_writers w JOIN v2_runs r ON r.id=w.run_id
   JOIN leases l ON l.id=w.lease_id JOIN steps s ON s.id=l.step_id
   WHERE r.id=? AND s.id=? AND s.run_id=r.id AND r.state='running' AND r.writer_epoch=? AND w.principal=? AND l.id=? AND l.state='running'
   AND l.boot_id=? AND l.owner_instance_id=? AND l.expires_mono_ns>?)`, run, step, epoch, principal, lease, k.bootID, k.instanceID, int64(now)).Scan(&active)
		if err != nil {
			return err
		}
		if !active {
			return ErrAccessDenied
		}
		return nil
	})
}

// WithRunWriter keeps the checked lease and writer assignment stable during a
// bounded input delivery. Callers hold the grant epoch fence via WithGrantEpoch.
func (k *Kernel) WithRunWriter(ctx context.Context, run, step, principal, lease string, epoch int64, deliver func() error) error {
	k.writers.RLock()
	defer k.writers.RUnlock()
	if err := k.CheckRunWriter(ctx, run, step, principal, lease, epoch); err != nil {
		return err
	}
	return deliver()
}

// WithWriterEpoch holds the writer-version fence for a read-only subscriber.
func (k *Kernel) WithWriterEpoch(ctx context.Context, run string, epoch int64, send func() error) error {
	k.writers.RLock()
	defer k.writers.RUnlock()
	current, err := k.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if current.WriterEpoch != epoch {
		return ErrAccessDenied
	}
	return send()
}
