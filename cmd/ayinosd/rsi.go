package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ayinos/axis"
	"ayinos/lens"
	"ayinos/vessel"
)

var ErrCoolingDown = errors.New("hypothesis inside rollback cooldown")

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
			weights[id] = 0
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

// The committed step always names the Ring-0 provider. "local" is the
// historic Envoy registry alias for the loopback GPU provider.
func (a *application) selectDispatch(ctx context.Context, view axis.StrategyReadView, in axis.RunInput, space string, step axis.DispatchStep) (axis.DispatchRoute, error) {
	var route axis.DispatchRoute
	now := view.Clock.Now()
	s, evolution, arm, err := a.rsi.canaryPolicy(ctx, space, in.ID, step.Model == "", now)
	if err != nil {
		return route, err
	}
	in.ContextBucket = space
	var models []string
	switch {
	case step.Model == "local":
		models = []string{"local-gpu"}
	case step.Model != "":
		models = []string{step.Model}
	case s.Rev == "baseline":
		if a.kernel.Profile() == axis.ProfileDemo {
			models = []string{"cassette"}
		} else {
			models = []string{"local-gpu"}
		}
	default:
		for id := range s.Weights {
			models = append(models, id)
		}
	}
	router := axis.ContextualBanditRouter{Buckets: map[string]axis.WeightSnapshot{space: s}}
	var eligible []axis.RouteCandidate
	for _, id := range models {
		clearance, err := a.sentinel.DestinationClearance(id)
		if err != nil || axis.EgressRank(clearance) < max(in.TaintEgressRank, in.MaxEgressRank) {
			continue
		}
		health, err := a.traces.CheckRouteHealth(ctx, id, now, 5*time.Minute, 0.5, 4)
		if err != nil {
			return route, err
		}
		if !health.Tripped {
			eligible = append(eligible, axis.RouteCandidate{ModelID: id, Clearance: axis.EgressRank(clearance)})
		}
	}
	route.RouteCandidate, err = router.Select(view, in, eligible)
	route.EvolutionID, route.TreatmentArm = evolution, arm
	return route, err
}

func (r *rsiController) ProposeAndEvaluateRing2(ctx context.Context, matter string, c axis.EvolutionContract, diff, gate string) (axis.SLOVerdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.reconcile(ctx); err != nil {
		return "", err
	}
	if r.app.kernel.Profile() == axis.ProfilePrivateBench || c.Ring != axis.Ring2Declarative || !c.FrozenAt.IsZero() || strings.TrimSpace(diff) == "" || strings.TrimSpace(gate) == "" {
		return "", axis.ErrTransition
	}
	now := r.app.kernel.DomainClock().Now().UTC()
	// Validate without lending the proposer authority over the first freeze.
	c.FrozenAt = now
	if err := c.Validate(); err != nil {
		return "", err
	}
	c.FrozenAt = time.Time{}
	m, err := r.app.kernel.GetMatter(ctx, matter)
	if err != nil {
		return "", err
	}
	if m.Domain != "system.evolution" || m.SpaceID != c.SpaceID {
		return "", axis.ErrAccessDenied
	}
	existing, err := r.app.kernel.GetEvolutionContract(ctx, matter)
	if err == nil {
		c.FrozenAt = existing.FrozenAt
		if !reflect.DeepEqual(existing, c) {
			return "", axis.ErrEvolutionFrozen
		}
		var v axis.SLOVerdict
		err = r.app.cockpitDB.QueryRowContext(ctx, "SELECT verdict FROM pilot_outcomes WHERE id=? ORDER BY rowid DESC LIMIT 1", c.EvolutionID).Scan(&v)
		if err == nil {
			return v, nil
		}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	cool, err := r.app.traces.IsHypothesisCoolingDown(ctx, c.HypothesisHash, now)
	if err != nil {
		return "", err
	}
	if cool {
		return "", ErrCoolingDown
	}
	active, err := r.activePilot(ctx, c.SpaceID)
	if err == nil {
		if active.contract.EvolutionID != c.EvolutionID {
			return "", axis.ErrTransition
		}
		return r.evaluateCanary(ctx, active)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	before, err := r.head(ctx, c.SpaceID)
	if err != nil {
		return "", err
	}
	if before.Rev != c.RollbackTargetRev {
		return "", axis.ErrTransition
	}
	// Axis contracts can predate the daemon's Lens namespace reservation.
	owner, err := r.app.kernel.EvolutionMatter(ctx, c.EvolutionID)
	if err == nil && owner.ID != matter {
		return "", axis.ErrEvolutionFrozen
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err = r.app.traces.ClaimPilotID(ctx, c.EvolutionID, matter, c.SpaceID); err != nil {
		return "", err
	}
	if c.FrozenAt.IsZero() {
		c, err = r.app.kernel.FreezeEvolutionContract(ctx, matter, c)
		if err != nil {
			return "", err
		}
	}
	candidate, err := r.candidatePolicy(ctx, c, before)
	if err != nil {
		return "", err
	}
	active = activePilot{matter: matter, contract: c, before: before, candidate: candidate, diff: diff, gate: gate}
	if err = r.activate(ctx, active); err != nil {
		return "", err
	}
	return r.evaluateCanary(ctx, active)
}

func (r *rsiController) evaluateCanary(ctx context.Context, p activePilot) (axis.SLOVerdict, error) {
	now := r.app.kernel.DomainClock().Now().UTC()
	cohorts, err := r.app.kernel.CanaryCohorts(ctx, p.contract.EvolutionID)
	if err != nil {
		return "", err
	}
	var verdict axis.SLOVerdict
	err = r.app.traces.WithSignalSnapshot(ctx, func(snapshot lens.SignalSnapshot) error {
		signals, err := snapshot.CanarySignals(ctx, p.contract.SpaceID, p.contract.FrozenAt)
		if err != nil {
			return err
		}
		verdict, err = r.decideCanary(ctx, p, now, cohorts, signals, snapshot)
		return err
	})
	if err != nil {
		return verdict, err
	}
	return verdict, r.reconcile(ctx)
}
func (r *rsiController) decideCanary(ctx context.Context, p activePilot, now time.Time, cohorts []axis.CanaryCohort, signals []lens.StepSignal, snapshot lens.SignalSnapshot) (axis.SLOVerdict, error) {
	c, before := p.contract, p.before
	observed, missing, breach, err := r.cumulative(ctx, c, now, cohorts, signals)
	if err != nil {
		return "", err
	}
	events := make([]axis.StrategyEvent, 0, len(observed))
	for _, s := range observed {
		data, err := json.Marshal(s)
		if err != nil {
			return "", err
		}
		events = append(events, axis.StrategyEvent{Kind: "slo.sample", Payload: data})
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	verdict, err := (axis.DefaultSLOEvaluator{}).Evaluate(axis.NewVirtualClock(now), raw, events)
	reason := fmt.Sprintf("%s after %d in-window observations under the frozen SLO", verdict, len(observed))
	if breach != "" {
		verdict, err = axis.SLORolledBack, nil
		reason = "ROLLED_BACK because " + breach
	} else if err != nil {
		return "", err
	} else if verdict == axis.SLOPromoted && missing > 0 {
		verdict = axis.SLOInconclusive
		reason = fmt.Sprintf("INCONCLUSIVE because %d assigned steps lack in-window telemetry", missing)
	}
	after := before
	if verdict == axis.SLOPromoted {
		after = p.candidate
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
	audit := lens.EvolutionAudit{EvolutionID: c.EvolutionID, MatterID: p.matter, SpaceID: c.SpaceID, Ring: lens.AuditRing2, Verdict: lens.LessonVerdict(verdict), Hypothesis: c.Hypothesis, HypothesisHash: c.HypothesisHash, TriggerEvidence: c.TriggerEvidence, DiffSummary: p.diff, RollbackTargetRev: c.RollbackTargetRev, GateSummary: p.gate, VerdictReason: reason, BaselineJSON: baseline, ObservedJSON: obs, TargetJSON: target, AuditPath: filepath.Join(r.app.evolutionLogDir, c.EvolutionID+".md"), RollbackCommand: "POST /api/v1/evolutions/" + c.EvolutionID + "/rollback", CreatedAt: now.UTC()}
	if err := snapshot.ValidateLesson(ctx, pilotLesson(audit)); err != nil {
		return "", err
	}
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
	if _, err := tx.ExecContext(ctx, "DELETE FROM pilot_active WHERE id=?", audit.EvolutionID); err != nil {
		return err
	}
	return tx.Commit()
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
func (r *rsiController) RollbackEvolution(ctx context.Context, id, actor string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.app.kernel.DomainClock().Now()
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
	var active bool
	if err := r.app.cockpitDB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pilot_active WHERE space=?)", a.SpaceID).Scan(&active); err != nil {
		return err
	}
	if active {
		return axis.ErrTransition
	}
	if a.Verdict != lens.LessonPromoted || current.Rev != id || target.Rev != a.RollbackTargetRev || now.Before(a.CreatedAt) {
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
	if err := r.app.traces.ProjectPilotLesson(ctx, pilotLesson(a), true); err != nil {
		return err
	}
	if err := r.commit(ctx, current, target, a); err != nil {
		return err
	}
	return r.reconcile(ctx)
}
