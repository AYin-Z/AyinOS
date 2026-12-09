package axis

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

type Matter struct {
	State                                                       string
	ID, Title, Domain, AssetDomain, SpaceID                     string
	BudgetLimitMicrousd, TokenLimit, TokensSpent, SpentMicrousd int64
	MaxEgressRank                                               EgressRank
}

type RunInput struct {
	ID, MatterID, ParentRunID, Strategy string
	TaintEgressRank                     EgressRank
	MaxEgressRank                       EgressRank `json:",omitempty"`
	ContextBucket                       string     `json:",omitempty"`
	ExperimentID, TreatmentArm          string
	Seed, EpochIdx                      *int64
}

type Step struct {
	ID, RunID, Kind, AdapterKind string
	EgressRank                   EgressRank
	Metadata                     json.RawMessage
}

func (k *Kernel) CreateMatter(ctx context.Context, m Matter) error {
	return k.submit(ctx, func(tx *sql.Tx) error { return k.createMatterTx(ctx, tx, m) })
}

func (k *Kernel) createMatterTx(ctx context.Context, tx *sql.Tx, m Matter) error {
	if strings.HasPrefix(m.ID, "legacy:") || m.SpaceID == "system:legacy" {
		return ErrAccessDenied
	}
	if m.AssetDomain == "" {
		m.AssetDomain = "personal"
	}

	now := k.timestamp()
	return changed(tx.ExecContext(ctx, `INSERT INTO matters
		 (id,title,domain,asset_domain,space_id,budget_limit_microusd,token_limit,max_egress_rank,created_at,updated_at)
		 SELECT ?,?,?,?,id,?,?,?,?,? FROM spaces WHERE id=? AND max_egress_rank>=?`,
		m.ID, m.Title, m.Domain, m.AssetDomain, m.BudgetLimitMicrousd, m.TokenLimit, m.MaxEgressRank, now, now, m.SpaceID, m.MaxEgressRank))
}

func (k *Kernel) FinishMatter(ctx context.Context, id, outcome string) error {
	if outcome != "done" && outcome != "failed" {
		return ErrTransition
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		return changed(tx.ExecContext(ctx, `UPDATE matters SET state=?,updated_at=? WHERE id=? AND state='open'
		 AND NOT EXISTS(SELECT 1 FROM v2_runs WHERE matter_id=matters.id AND state NOT IN ('succeeded','failed','canceled'))`, outcome, k.timestamp(), id))
	})
}

func (k *Kernel) CreateRun(ctx context.Context, r RunInput) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		if r.ParentRunID != "" {
			var managed bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM strategy_runs WHERE run=?)", r.ParentRunID).Scan(&managed); err != nil {
				return err
			}
			if managed {
				return ErrTransition
			} // Managed children need a reservation and an Init checkpoint.
		}
		return k.createRunTx(ctx, tx, r)
	})
}

func (k *Kernel) createRunTx(ctx context.Context, tx *sql.Tx, r RunInput) error {
	if !r.TaintEgressRank.valid() || !r.MaxEgressRank.valid() {
		return ErrTransition
	}

	now := k.timestamp()
	if r.ParentRunID != "" {
		var depth int
		var parentRank, parentFloor EgressRank
		var parentBucket string
		err := tx.QueryRowContext(ctx, `WITH RECURSIVE ancestors(id,parent,rank,floor,bucket,depth) AS (
			 SELECT id,parent_run_id,taint_egress_rank,route_floor,context_bucket,1 FROM v2_runs WHERE id=? AND matter_id=? AND state='running'
			 UNION ALL SELECT r.id,r.parent_run_id,r.taint_egress_rank,r.route_floor,r.context_bucket,a.depth+1 FROM ancestors a JOIN v2_runs r ON r.id=a.parent)
			 SELECT coalesce(max(depth),0),coalesce(max(rank),0),coalesce(max(floor),0),coalesce(max(CASE WHEN depth=1 THEN bucket END),'') FROM ancestors`, r.ParentRunID, r.MatterID).Scan(&depth, &parentRank, &parentFloor, &parentBucket)
		if err != nil {
			return err
		}
		if depth == 0 || depth >= 4 {
			return ErrTransition
		}
		r.TaintEgressRank = max(r.TaintEgressRank, parentRank)
		r.MaxEgressRank = max(r.MaxEgressRank, parentFloor)
		if r.ContextBucket == "" {
			r.ContextBucket = parentBucket
		}
	}
	r.TaintEgressRank = max(r.TaintEgressRank, r.MaxEgressRank)
	err := changed(tx.ExecContext(ctx, `INSERT INTO v2_runs
		 (id,matter_id,parent_run_id,strategy,taint_egress_rank,route_floor,context_bucket,experiment_id,treatment_arm,seed,epoch_idx,created_at,updated_at)
		 SELECT ?,id,nullif(?,''),?,?,?,?,nullif(?,''),nullif(?,''),?,?,?,? FROM matters
		 WHERE id=? AND state='open' AND max_egress_rank>=?`,
		r.ID, r.ParentRunID, r.Strategy, r.TaintEgressRank, r.MaxEgressRank, r.ContextBucket, r.ExperimentID, r.TreatmentArm, r.Seed, r.EpochIdx, now, now, r.MatterID, r.TaintEgressRank))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO run_input_spaces(run_id,space_id)
		 SELECT ?,space_id FROM matters WHERE id=? UNION SELECT ?,space_id FROM run_input_spaces WHERE run_id=?`, r.ID, r.MatterID, r.ID, r.ParentRunID)
	return err
}

// RunSnapshot carries the committed strategy checkpoint and numeric taint floor.
type RunSnapshot struct {
	RunInput
	State                      string
	WriterEpoch, CheckpointSeq int64
	StateBlob                  json.RawMessage
}

func (k *Kernel) GetRun(ctx context.Context, id string) (RunSnapshot, error) {
	var run RunSnapshot
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var state string
		err := tx.QueryRowContext(ctx, `SELECT id,matter_id,coalesce(parent_run_id,''),strategy,taint_egress_rank,route_floor,context_bucket,
		 coalesce(experiment_id,''),coalesce(treatment_arm,''),seed,epoch_idx,state,writer_epoch,checkpoint_seq,state_blob
		 FROM v2_runs WHERE id=?`, id).Scan(&run.ID, &run.MatterID, &run.ParentRunID, &run.Strategy, &run.TaintEgressRank, &run.MaxEgressRank, &run.ContextBucket,
			&run.ExperimentID, &run.TreatmentArm, &run.Seed, &run.EpochIdx, &run.State, &run.WriterEpoch, &run.CheckpointSeq, &state)
		run.StateBlob = json.RawMessage(state)
		return err
	})
	if err != nil {
		return RunSnapshot{}, err
	}
	return run, nil
}

func (k *Kernel) FinishRun(ctx context.Context, id, outcome string) error {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	if outcome != "succeeded" && outcome != "failed" && outcome != "canceled" {
		return ErrTransition
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		return changed(tx.ExecContext(ctx, `UPDATE v2_runs SET state=?,updated_at=? WHERE id=? AND state='running'
		 AND NOT EXISTS(SELECT 1 FROM strategy_runs WHERE run=v2_runs.id)
 AND NOT EXISTS(SELECT 1 FROM steps WHERE run_id=v2_runs.id AND status IN ('pending','leased','running'))
		 AND NOT EXISTS(SELECT 1 FROM v2_runs child WHERE child.parent_run_id=v2_runs.id AND child.state NOT IN ('succeeded','failed','canceled'))`, outcome, k.timestamp(), id))
	})
}

// PromoteRunTaint raises the floor for inputs already bound to the run's space.
// Use RecordRunInput before delivering bytes from another space.
func (k *Kernel) PromoteRunTaint(ctx context.Context, run string, rank EgressRank) error {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	return k.submit(ctx, func(tx *sql.Tx) error { return k.promote(ctx, tx, run, rank) })
}

func (k *Kernel) promote(ctx context.Context, tx *sql.Tx, run string, rank EgressRank) error {
	if !rank.valid() {
		return ErrTransition
	}
	err := changed(tx.ExecContext(ctx, `UPDATE v2_runs SET taint_egress_rank=max(taint_egress_rank,?),updated_at=?
	 WHERE id=? AND state='running' AND ?<=(SELECT max_egress_rank FROM matters WHERE id=matter_id)`, rank, k.timestamp(), run, rank))
	if err == nil && rank > 0 && k.beforePromotion != nil {
		return k.beforePromotion(ctx, run, rank)
	}
	return err
}

// RecordRunInput is called by the trusted delivery layer under its delivery
// fence before exposing any input. Space provenance survives caller restarts.
func (k *Kernel) RecordRunInput(ctx context.Context, run, space string, rank EgressRank) error {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	return k.submit(ctx, func(tx *sql.Tx) error {
		if err := requireGrant(ctx, tx, GrantKey{"run:" + run, space, "read_full"}, rank); err != nil {
			return err
		}
		if err := k.promote(ctx, tx, run, rank); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO run_input_spaces VALUES(?,?) ON CONFLICT DO NOTHING`, run, space)
		return err
	})
}

func (k *Kernel) CreateStep(ctx context.Context, s Step) error {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	if len(s.Metadata) == 0 {
		s.Metadata = json.RawMessage("{}")
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		if err := k.promote(ctx, tx, s.RunID, s.EgressRank); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO steps(id,run_id,kind,adapter_kind,egress_rank,metadata_json)
		 SELECT ?,id,?,?,taint_egress_rank,? FROM v2_runs WHERE id=?`, s.ID, s.Kind, s.AdapterKind, string(s.Metadata), s.RunID)
		return err
	})
}

// InheritStepMount promotes the entire run before its step can see the mount.
func (k *Kernel) InheritStepMount(ctx context.Context, step string, rank EgressRank) (EgressRank, error) {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	var inherited EgressRank
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var run string
		if err := tx.QueryRowContext(ctx, "SELECT run_id FROM steps WHERE id=? AND status IN ('pending','leased','running')", step).Scan(&run); err != nil {
			return err
		}
		if err := k.promote(ctx, tx, run, rank); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT taint_egress_rank FROM v2_runs WHERE id=?", run).Scan(&inherited)
	})
	return inherited, err
}

// AdmitMount binds the trusted mount manifest to the current dispatch attempt.
func (k *Kernel) AdmitMount(ctx context.Context, step, run, lease, space string, epoch int64, rank EgressRank) (EgressRank, error) {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	var inherited EgressRank
	err := k.submit(ctx, func(tx *sql.Tx) error {
		now, err := k.runtime.BootElapsed()
		if err != nil {
			return err
		}
		var valid bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM steps s JOIN leases l ON l.step_id=s.id JOIN v2_runs r ON r.id=s.run_id
   WHERE r.state='running' AND s.id=? AND s.run_id=? AND s.status='leased' AND l.id=? AND l.state='reserved' AND l.kind='subprocess'
   AND l.boot_id=? AND l.owner_instance_id=? AND l.expires_mono_ns>?)`, step, run, lease, k.bootID, k.instanceID, int64(now)).Scan(&valid); err != nil {
			return err
		}
		d, err := evaluateGrant(ctx, tx, GrantKey{"run:" + run, space, "read_full"}, rank)
		if err != nil {
			return err
		}
		if !valid || !d.Allowed || d.GrantEpoch != epoch {
			return ErrAccessDenied
		}
		// Claim admission once while retaining the pre-cgroup recovery marker.
		if err := changed(tx.ExecContext(ctx, "INSERT INTO admitted_pre_cgroup SELECT lease FROM pre_cgroup_leases WHERE lease=? ON CONFLICT DO NOTHING", lease)); err != nil {
			return err
		}
		if err := k.promote(ctx, tx, run, rank); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO run_input_spaces VALUES(?,?) ON CONFLICT DO NOTHING", run, space); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT taint_egress_rank FROM v2_runs WHERE id=?", run).Scan(&inherited)
	})
	return inherited, err
}

// MarkCgroupPrepared commits the launch boundary after the controller has
// created the lease directory and before the host can spawn a process.
func (k *Kernel) MarkCgroupPrepared(ctx context.Context, lease string) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		return changed(tx.ExecContext(ctx, `DELETE FROM pre_cgroup_leases WHERE lease=? AND lease IN
 (SELECT a.lease FROM admitted_pre_cgroup a JOIN leases l ON l.id=a.lease WHERE l.boot_id=? AND l.owner_instance_id=? AND l.state='reserved')`, lease, k.bootID, k.instanceID))
	})
}
