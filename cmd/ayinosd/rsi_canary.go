package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"ayinos/axis"
	"ayinos/lens"
)

type activePilot struct {
	latched            bool
	matter, diff, gate string
	contract           axis.EvolutionContract
	before, candidate  axis.WeightSnapshot
}

func (r *rsiController) activePilot(ctx context.Context, space string) (activePilot, error) {
	var p activePilot
	var contract, before, candidate []byte
	err := r.app.cockpitDB.QueryRowContext(ctx, `SELECT matter,diff,gate,contract,prior,candidate,EXISTS(SELECT 1 FROM canary_receipts WHERE evolution_id=p.id AND breach!='') FROM pilot_active p WHERE space=?`, space).Scan(&p.matter, &p.diff, &p.gate, &contract, &before, &candidate, &p.latched)
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(contract, &p.contract); err != nil {
		return p, err
	}
	if err = json.Unmarshal(before, &p.before); err != nil {
		return p, err
	}
	err = json.Unmarshal(candidate, &p.candidate)
	return p, err
}

func (r *rsiController) activate(ctx context.Context, p activePilot) error {
	contract, err := json.Marshal(p.contract)
	if err != nil {
		return err
	}
	prior, err := json.Marshal(p.before)
	if err != nil {
		return err
	}
	candidate, err := json.Marshal(p.candidate)
	if err != nil {
		return err
	}
	_, err = r.app.cockpitDB.ExecContext(ctx, "INSERT INTO pilot_active(space,id,matter,contract,prior,candidate,diff,gate) VALUES(?,?,?,?,?,?,?,?)", p.contract.SpaceID, p.contract.EvolutionID, p.matter, contract, prior, candidate, p.diff, p.gate)
	return err
}

// Candidate weights are learned only from pre-freeze telemetry. Both arms
// keep their immutable policies for the entire trial, including after restart.
func (r *rsiController) candidatePolicy(ctx context.Context, c axis.EvolutionContract, prior axis.WeightSnapshot) (axis.WeightSnapshot, error) {
	signals, err := r.app.traces.QueryBucketSignals(ctx, c.SpaceID, c.FrozenAt.Add(-7*24*time.Hour))
	if err != nil {
		return axis.WeightSnapshot{}, err
	}
	reworked := map[string]bool{}
	for _, signal := range signals {
		if signal.StepSignalID != "" && !signal.RecordedAt.After(c.FrozenAt) && signal.ReworkDelaySec != nil && *signal.ReworkDelaySec <= 86400 {
			reworked[signal.StepSignalID] = true
		}
	}
	var samples []axis.BanditSample
	for _, signal := range signals {
		if signal.StepSignalID != "" || !signal.RecordedAt.Before(c.FrozenAt) {
			continue
		}
		s, err := axis.DecodeCanaryProxy(signal.ProxySignalsJSON)
		if err != nil {
			continue
		} // Historical telemetry may predate the SLO wire schema.
		samples = append(samples, axis.BanditSample{ContextBucket: c.SpaceID, ModelID: signal.ModelRoute, FirstPass: s.FirstPass, SecurityVeto: signal.SecurityVeto || s.SecurityOrRedactionFailure || s.CrashOrTimeout, HumanRework: reworked[signal.SignalID], LatencyMs: s.LatencyMs, TokenCost: s.TokenCost, BaselineLatencyMs: c.BaselineMetrics.MedianLatencyMs, BaselineTokenCost: c.BaselineMetrics.AvgTokenCost})
	}
	var models []string
	for id := range prior.Weights {
		models = append(models, id)
	}
	slices.Sort(models)
	return axis.RecomputeBucketWeights(prior, samples, models, c.FrozenAt, c.EvolutionID)
}

func (r *rsiController) canaryPolicy(ctx context.Context, space, run string, qualifies bool, now time.Time) (axis.WeightSnapshot, string, string, error) {
	if qualifies {
		p, err := r.activePilot(ctx, space)
		if err == nil {
			c := p.contract
			if !p.latched && !now.Before(c.FrozenAt) && now.Before(c.FrozenAt.Add(time.Duration(c.ObservationWindowHours)*time.Hour)) {
				digest := sha256.Sum256([]byte(c.EvolutionID + "\x00" + space + "\x00" + run))
				draw := float64(binary.BigEndian.Uint64(digest[:8])>>11) / float64(uint64(1)<<53)
				if draw < c.CanaryRatio {
					return p.candidate, c.EvolutionID, "canary", nil
				}
				return p.before, c.EvolutionID, "control", nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return axis.WeightSnapshot{}, "", "", err
		}
	}
	prior, err := r.head(ctx, space)
	return prior, "", "", err
}

// Never retain a cockpit or Lens transaction while calling the Axis writer.
func (r *rsiController) EvaluateCanaries(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.reconcile(ctx); err != nil {
		return err
	}
	rows, err := r.app.cockpitDB.QueryContext(ctx, "SELECT space FROM pilot_active ORDER BY space")
	if err != nil {
		return err
	}
	spaces, err := func() ([]string, error) {
		defer rows.Close()
		var spaces []string
		for rows.Next() {
			var space string
			if err := rows.Scan(&space); err != nil {
				return nil, err
			}
			spaces = append(spaces, space)
		}
		return spaces, rows.Err()
	}()
	if err != nil {
		return err
	}
	for _, space := range spaces {
		p, err := r.activePilot(ctx, space)
		if err != nil {
			return err
		}
		if _, err = r.evaluateCanary(ctx, p); err != nil && !errors.Is(err, axis.ErrObservationWindowOpen) {
			return err
		}
	}
	return nil
}

type cohortStep struct{ run, step string }

// Fold immutable Lens receipts through the dispatch identity. Repeated samples
// cannot improve an earlier result and a delayed rework receipt only sets a bit.

func (r *rsiController) cumulative(ctx context.Context, c axis.EvolutionContract, now time.Time, cohorts []axis.CanaryCohort, signals []lens.StepSignal) ([]axis.SLOSample, int, string, error) {
	bound := map[cohortStep]axis.CanaryCohort{}
	for _, row := range cohorts {
		if row.SpaceID == c.SpaceID && row.TreatmentArm == "canary" {
			bound[cohortStep{row.RunID, row.StepID}] = row
		}
	}
	end := c.FrozenAt.Add(time.Duration(c.ObservationWindowHours) * time.Hour)
	if now.Before(end) {
		end = now
	}
	tx, err := r.app.cockpitDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, "", err
	}
	defer tx.Rollback()
	observed, err := storedObservations(ctx, tx, c.EvolutionID)
	if err != nil {
		return nil, 0, "", err
	}
	// Pre-hardening databases can contain provisional passing observations.
	for key := range observed {
		if bound[key].StepOutcome == "" {
			delete(observed, key)
		}
	}
	var breach string
	if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(breach),'') FROM canary_receipts WHERE evolution_id=?", c.EvolutionID).Scan(&breach); err != nil {
		return nil, 0, "", err
	}
	measured := map[cohortStep]bool{}
	sources := map[string]bool{}
	for _, sig := range signals {
		key := cohortStep{sig.RunID, sig.StepID}
		row, ok := bound[key]
		if !ok || sig.ModelRoute != row.ModelRoute || sig.RecordedAt.Before(row.AssignedAt) || sig.RecordedAt.After(end) {
			continue
		}
		if row.StepOutcome == "" {
			// Active physical failures can veto early. Passing observations are
			// reconsidered from immutable telemetry after Axis settles the step.
			sample, decodeErr := axis.DecodeCanaryProxy(sig.ProxySignalsJSON)
			if sig.StepSignalID != "" || (!sig.SecurityVeto && (decodeErr != nil || !sample.CrashOrTimeout && !sample.SecurityOrRedactionFailure)) {
				continue
			}
			sample.SecurityOrRedactionFailure = sample.SecurityOrRedactionFailure || sig.SecurityVeto
			crossed, err := axis.CheckCanaryGuardrails(c, append(slices.Collect(maps.Values(observed)), sample))
			if err != nil {
				return nil, 0, "", err
			}
			if !crossed {
				continue
			}
			breach = "an active step breached a frozen guardrail"
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO canary_receipts VALUES(?,?,?)", c.EvolutionID, sig.SignalID, breach); err != nil {
				return nil, 0, "", err
			}
			break
		}
		if sig.StepSignalID == "" {
			sources[sig.SignalID] = true
			measured[key] = true
		} else if !sources[sig.StepSignalID] {
			continue
		}
		var seen bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM canary_receipts WHERE evolution_id=? AND signal_id=?)", c.EvolutionID, sig.SignalID).Scan(&seen); err != nil {
			return nil, 0, "", err
		}
		if seen {
			continue
		}
		sample, ok := observed[key]
		if sig.StepSignalID != "" {
			if !ok {
				continue
			} // The original malformed receipt already latched rollback.
			sample.HumanRework = true
		} else {
			next, err := axis.DecodeCanaryProxy(sig.ProxySignalsJSON)
			if err != nil {
				breach = "assigned telemetry was incomplete or malformed"
			} else {
				if row.StepOutcome == "failed" {
					next.FirstPass, next.CrashOrTimeout = false, true
				}
				next.RunID, next.StepID, next.ObservedAt = key.run, key.step, sig.RecordedAt
				next.SecurityOrRedactionFailure = next.SecurityOrRedactionFailure || sig.SecurityVeto
				if ok {
					next = mergeCanary(sample, next)
				}
				sample, ok = next, true
			}
		}
		if ok {
			observed[key] = sample
			if err := storeObservation(ctx, tx, c.EvolutionID, key, sample); err != nil {
				return nil, 0, "", err
			}
			if breach == "" {
				crossed, err := axis.CheckCanaryGuardrails(c, slices.Collect(maps.Values(observed)))
				if err != nil {
					return nil, 0, "", err
				}
				if crossed {
					breach = "a frozen guardrail was breached"
				}
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO canary_receipts VALUES(?,?,?)", c.EvolutionID, sig.SignalID, breach); err != nil {
			return nil, 0, "", err
		}
		if breach != "" {
			break
		}
	}
	// Axis can settle before the Lens failure receipt is written. This also
	// corrects passing observations persisted by an older daemon.
	for key, row := range bound {
		if row.StepOutcome != "failed" {
			continue
		}
		sample, ok := observed[key]
		if ok && !sample.FirstPass && sample.CrashOrTimeout {
			continue
		}
		if !ok {
			sample = axis.SLOSample{RunID: key.run, StepID: key.step, ObservedAt: row.AssignedAt}
		}
		sample.FirstPass, sample.CrashOrTimeout = false, true
		observed[key] = sample
		if err := storeObservation(ctx, tx, c.EvolutionID, key, sample); err != nil {
			return nil, 0, "", err
		}
	}
	return slices.Collect(maps.Values(observed)), len(bound) - len(measured), breach, tx.Commit()
}

func storeObservation(ctx context.Context, tx *sql.Tx, id string, key cohortStep, sample axis.SLOSample) error {
	data, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO canary_observations(evolution_id,run_id,step_id,sample) VALUES(?,?,?,?)
   ON CONFLICT(evolution_id,run_id,step_id) DO UPDATE SET sample=excluded.sample`, id, key.run, key.step, data)
	return err
}

func storedObservations(ctx context.Context, tx *sql.Tx, id string) (map[cohortStep]axis.SLOSample, error) {
	rows, err := tx.QueryContext(ctx, "SELECT sample FROM canary_observations WHERE evolution_id=?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[cohortStep]axis.SLOSample{}
	for rows.Next() {
		var data []byte
		var s axis.SLOSample
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, err
		}
		out[cohortStep{s.RunID, s.StepID}] = s
	}
	return out, rows.Err()
}

func mergeCanary(old, next axis.SLOSample) axis.SLOSample {
	next.ObservedAt = old.ObservedAt
	next.FirstPass = old.FirstPass && next.FirstPass
	next.SecurityOrRedactionFailure = old.SecurityOrRedactionFailure || next.SecurityOrRedactionFailure
	next.CrashOrTimeout = old.CrashOrTimeout || next.CrashOrTimeout
	next.HumanRework = old.HumanRework || next.HumanRework
	next.LatencyMs = max(old.LatencyMs, next.LatencyMs)
	next.TokenCost = max(old.TokenCost, next.TokenCost)
	return next
}
