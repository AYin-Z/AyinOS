package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ayinos/axis"
	"ayinos/lens"
	"ayinos/vessel"
)

var ErrCoolingDown = errors.New("hypothesis inside rollback cooldown")

type pilotSample struct {
	axis.SLOSample
	ModelID string `json:"model_id"`
}
type rsiController struct {
	app    *application
	mu     sync.Mutex
	routes map[string]vessel.EgressRank
}

func (r *rsiController) matter(ctx context.Context, id string) (axis.Matter, error) {
	return r.app.kernel.EvolutionMatter(ctx, id)
}
func (r *rsiController) head(ctx context.Context, space string) (axis.WeightSnapshot, error) {
	var raw []byte
	var s axis.WeightSnapshot
	err := r.app.cockpitDB.QueryRowContext(ctx, "SELECT snapshot FROM pilot_heads WHERE space=?", space).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		weights := map[string]float64{}
		for id := range r.routes {
			if _, err := r.app.sentinel.DestinationClearance(id); err == nil {
				weights[id] = 0
			}
		}
		for id := range weights {
			weights[id] = 1 / float64(len(weights))
		}
		return axis.WeightSnapshot{Rev: "baseline", ContextBucket: space, Weights: weights}, nil
	}
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(raw, &s)
	return s, err
}
func (r *rsiController) selectModel(ctx context.Context, in axis.RunInput, space string) (string, error) {
	s, err := r.head(ctx, space)
	if err != nil || s.Rev == "baseline" {
		return "", err
	}
	in.ContextBucket = space
	now := time.Now()
	router := axis.ContextualBanditRouter{Buckets: map[string]axis.WeightSnapshot{space: s}, TrippedModels: map[string]time.Time{}}
	var candidates []axis.RouteCandidate
	for id := range s.Weights {
		cap, err := r.app.sentinel.DestinationClearance(id)
		if err != nil {
			continue
		}
		h, err := r.app.traces.CheckRouteHealth(ctx, id, now, 5*time.Minute, 0.5, 4)
		if err != nil {
			return "", err
		}
		if h.Tripped {
			router.TrippedModels[id] = h.CooldownUntil
		}
		candidates = append(candidates, axis.RouteCandidate{ModelID: id, Clearance: axis.EgressRank(cap)})
	}
	choice, err := router.Select(axis.StrategyReadView{Clock: axis.NewVirtualClock(now)}, in, candidates)
	return choice.ModelID, err
}

func (r *rsiController) ProposeAndEvaluateRing2(ctx context.Context, matter string, c axis.EvolutionContract, samples []pilotSample, diff, gate string, now time.Time) (axis.SLOVerdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.reconcile(ctx); err != nil {
		return "", err
	}
	if r.app.kernel.Profile() == axis.ProfilePrivateBench || c.Ring != axis.Ring2Declarative || strings.TrimSpace(diff) == "" || strings.TrimSpace(gate) == "" || now.IsZero() {
		return "", axis.ErrTransition
	}
	existing, lookupErr := r.app.kernel.GetEvolutionContract(ctx, matter)
	if c.FrozenAt.IsZero() {
		c.FrozenAt = now
		if lookupErr == nil {
			c.FrozenAt = existing.FrozenAt
		}
	}
	c.FrozenAt = c.FrozenAt.UTC()
	if err := c.Validate(); err != nil {
		return "", err
	}
	cool, err := r.app.traces.IsHypothesisCoolingDown(ctx, c.HypothesisHash, now)
	if err != nil {
		return "", err
	}
	if cool {
		return "", ErrCoolingDown
	}
	before, err := r.head(ctx, c.SpaceID)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	err = lookupErr
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if before.Rev != c.RollbackTargetRev {
			return "", axis.ErrTransition
		}
		m, err := r.app.kernel.GetMatter(ctx, matter)
		if err != nil {
			return "", err
		}
		if m.Domain != "system.evolution" || m.SpaceID != c.SpaceID {
			return "", axis.ErrAccessDenied
		}
		if err := r.app.traces.ClaimPilotID(ctx, c.EvolutionID, matter, c.SpaceID, func() error {
			_, err := r.app.kernel.FreezeEvolutionContract(ctx, matter, c)
			return err
		}); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	default:
		frozen, err := json.Marshal(existing)
		if err != nil {
			return "", err
		}
		if !bytes.Equal(raw, frozen) {
			return "", axis.ErrEvolutionFrozen
		}
		var v axis.SLOVerdict
		err = r.app.cockpitDB.QueryRowContext(ctx, "SELECT verdict FROM pilot_outcomes WHERE id=? ORDER BY rowid DESC LIMIT 1", c.EvolutionID).Scan(&v)
		if err == nil {
			return v, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		// Track 3 can have a frozen contract predating the daemon pilot.
		if err := r.app.traces.ClaimPilotID(ctx, c.EvolutionID, matter, c.SpaceID, nil); err != nil {
			return "", err
		}
	}
	if before.Rev != c.RollbackTargetRev {
		return "", axis.ErrTransition
	}
	var events []axis.StrategyEvent
	var rewards []axis.BanditSample
	var observed []axis.SLOSample
	end := c.FrozenAt.Add(time.Duration(c.ObservationWindowHours) * time.Hour)
	for _, s := range samples {
		data, err := json.Marshal(s.SLOSample)
		if err != nil {
			return "", err
		}
		events = append(events, axis.StrategyEvent{Kind: "slo.sample", Payload: data})
		if s.ObservedAt.After(end) {
			continue
		}
		if _, ok := before.Weights[s.ModelID]; !ok {
			return "", errors.New("unknown sampled model route")
		}
		observed = append(observed, s.SLOSample)
		rewards = append(rewards, axis.BanditSample{ModelID: s.ModelID, ContextBucket: c.SpaceID, FirstPass: s.FirstPass, SecurityVeto: s.SecurityOrRedactionFailure, HumanRework: s.HumanRework, LatencyMs: s.LatencyMs, TokenCost: s.TokenCost, BaselineLatencyMs: c.BaselineMetrics.MedianLatencyMs, BaselineTokenCost: c.BaselineMetrics.AvgTokenCost})
	}
	verdict, err := (axis.DefaultSLOEvaluator{}).Evaluate(axis.NewVirtualClock(now), raw, events)
	if err != nil {
		return "", err
	}
	after := before
	if verdict == axis.SLOPromoted {
		var models []string
		for id := range before.Weights {
			models = append(models, id)
		}
		slices.Sort(models)
		after, err = axis.RecomputeBucketWeights(before, rewards, models, now, c.EvolutionID)
		if err != nil {
			return "", err
		}
	}
	baseline, err := json.Marshal(c.BaselineMetrics)
	if err != nil {
		return "", err
	}
	metrics := axis.ObservedMetrics(observed)
	if c.BaselineMetrics.AvgTokenCost > 0 {
		metrics["avg_token_cost_ratio_vs_baseline"] = metrics["avg_token_cost"] / c.BaselineMetrics.AvgTokenCost
	}
	obs, err := json.Marshal(metrics)
	if err != nil {
		return "", err
	}
	target, err := json.Marshal(c.TargetSLO)
	if err != nil {
		return "", err
	}
	audit := lens.EvolutionAudit{EvolutionID: c.EvolutionID, MatterID: matter, SpaceID: c.SpaceID, Ring: lens.AuditRing2, Verdict: lens.LessonVerdict(verdict), Hypothesis: c.Hypothesis, HypothesisHash: c.HypothesisHash, TriggerEvidence: c.TriggerEvidence, DiffSummary: diff, RollbackTargetRev: c.RollbackTargetRev, GateSummary: gate, VerdictReason: fmt.Sprintf("%s after %d in-window observations under the frozen SLO", verdict, len(observed)), BaselineJSON: baseline, ObservedJSON: obs, TargetJSON: target, AuditPath: filepath.Join(r.app.evolutionLogDir, c.EvolutionID+".md"), RollbackCommand: "POST /api/v1/evolutions/" + c.EvolutionID + "/rollback", CreatedAt: now.UTC()}
	return verdict, r.commit(ctx, before, after, audit)
}

func pilotLesson(a lens.EvolutionAudit) lens.EvolutionLesson {
	return lens.EvolutionLesson{LessonID: a.EvolutionID + "-" + string(a.Verdict), HypothesisHash: a.HypothesisHash, Ring: 2, Verdict: a.Verdict, Summary: a.VerdictReason, CreatedAt: a.CreatedAt}
}

// Serialize proposals and rollbacks. The policy pointer and the immutable
// delivery journal change in one SQLite transaction. Failed projections replay
// in order at startup and before admitting the next proposal.
func (r *rsiController) commit(ctx context.Context, before, after axis.WeightSnapshot, audit lens.EvolutionAudit) error {
	if err := audit.Validate(); err != nil {
		return err
	}
	if !utf8.ValidString(audit.VerdictReason) || strings.ContainsRune(audit.VerdictReason, 0) || utf8.RuneCountInString(audit.VerdictReason) > 800 {
		return axis.ErrTransition
	}
	if err := r.app.traces.ProjectPilotLesson(ctx, pilotLesson(audit), true); err != nil {
		return err
	}
	prior, err := json.Marshal(before)
	if err != nil {
		return err
	}
	next, err := json.Marshal(after)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(audit)
	if err != nil {
		return err
	}
	tx, err := r.app.cockpitDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO pilot_outcomes(id,verdict,matter,space,before,after,audit) VALUES(?,?,?,?,?,?,?)", audit.EvolutionID, audit.Verdict, audit.MatterID, audit.SpaceID, prior, next, payload); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO pilot_heads(space,snapshot) VALUES(?,?) ON CONFLICT(space) DO UPDATE SET snapshot=excluded.snapshot", audit.SpaceID, next); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return r.reconcile(ctx)
}
func (r *rsiController) reconcile(ctx context.Context) error {
	for {
		var raw []byte
		err := r.app.cockpitDB.QueryRowContext(ctx, "SELECT audit FROM pilot_outcomes WHERE projected=0 ORDER BY rowid LIMIT 1").Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var a lens.EvolutionAudit
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		dir := filepath.Dir(a.AuditPath)
		path, err := lens.WriteEvolutionAuditMarkdown(dir, a)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = r.app.kernel.RecordEvolutionOutcome(ctx, a.MatterID, axis.SLOVerdict(a.Verdict), a.VerdictReason, path, axis.ArtifactDigest(string(data)))
		if err != nil {
			return err
		}
		if err = r.app.traces.ProjectPilotAudit(ctx, a); err != nil {
			return err
		}
		if err = r.app.traces.ProjectPilotLesson(ctx, pilotLesson(a), false); err != nil {
			return err
		}
		if _, err = r.app.cockpitDB.ExecContext(ctx, "UPDATE pilot_outcomes SET projected=1 WHERE id=? AND verdict=?", a.EvolutionID, a.Verdict); err != nil {
			return err
		}
	}
}
func (r *rsiController) RollbackEvolution(ctx context.Context, id, actor string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.app.kernel.Profile() == axis.ProfilePrivateBench || actor == "" || now.IsZero() {
		return axis.ErrAccessDenied
	}
	if err := r.reconcile(ctx); err != nil {
		return err
	}
	var raw, prior []byte
	err := r.app.cockpitDB.QueryRowContext(ctx, "SELECT audit,before FROM pilot_outcomes WHERE id=? ORDER BY rowid DESC LIMIT 1", id).Scan(&raw, &prior)
	if err != nil {
		return err
	}
	var a lens.EvolutionAudit
	var target axis.WeightSnapshot
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	if err := json.Unmarshal(prior, &target); err != nil {
		return err
	}
	if a.Verdict == lens.LessonRolledBack {
		return nil
	}
	current, err := r.head(ctx, a.SpaceID)
	if err != nil {
		return err
	}
	if a.Verdict != lens.LessonPromoted || current.Rev != id || target.Rev != a.RollbackTargetRev || !now.After(a.CreatedAt) {
		return axis.ErrTransition
	}
	a.Verdict = lens.LessonRolledBack
	a.VerdictReason = "Rollback requested by " + actor
	a.CreatedAt = now.UTC()
	dir := filepath.Join(r.app.evolutionLogDir, "rollbacks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := privateDirectory(dir); err != nil {
		return err
	}
	a.AuditPath = filepath.Join(dir, id+".md")
	return r.commit(ctx, current, target, a)
}
