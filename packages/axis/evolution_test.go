package axis

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var evolutionStart = time.Date(2026, 12, 8, 9, 0, 0, 300, time.UTC)

func pilotContract() EvolutionContract {
	return EvolutionContract{EvolutionID: "EVO-01", Ring: Ring2Declarative, SpaceID: "project:a", TriggerEvidence: []string{"trace://lens/t1"},
		Hypothesis: "Reduce   TOKEN cost", BaselineWindow: "7d", BaselineMetrics: EvolutionBaselineMetrics{0.8, 10, 8},
		TargetSLO: SLOCondition{"first_pass_rate", ">=", 0.75, 2}, GuardrailSLOs: []SLOCondition{
			{"security_or_redaction_failures", "==", 0, 0}, {"crash_or_timeout_rate", "<=", 0.05, 0}, {"avg_token_cost_ratio_vs_baseline", "<=", 1.25, 0}},
		ObservationWindowHours: 1, CanaryRatio: 0.25, RollbackTargetRev: "rev1", FrozenAt: evolutionStart}
}

func TestEvolutionContractValidation(t *testing.T) {
	c := pilotContract()
	must(t, c.Validate())
	want := fmt.Sprintf("%x", sha256.Sum256([]byte("ring2_declarative|project:a|reduce token cost")))
	if c.HypothesisHash != want {
		t.Fatalf("hash = %s", c.HypothesisHash)
	}
	for _, ring := range []EvolutionRing{Ring1Adapter, Ring0Kernel} {
		c := pilotContract()
		c.Ring = ring
		must(t, c.Validate())
	}
	for name, change := range map[string]func(*EvolutionContract){
		"id": func(c *EvolutionContract) { c.EvolutionID = "../bad" }, "ring": func(c *EvolutionContract) { c.Ring = "ring3" },
		"evidence": func(c *EvolutionContract) { c.TriggerEvidence = []string{" "} }, "rollback": func(c *EvolutionContract) { c.RollbackTargetRev = "" },
		"hash": func(c *EvolutionContract) { c.HypothesisHash = "bad" }, "window": func(c *EvolutionContract) { c.ObservationWindowHours = 0 },
		"duration overflow": func(c *EvolutionContract) { c.ObservationWindowHours = int(math.MaxInt64/int64(time.Hour)) + 1 },
		"ratio":             func(c *EvolutionContract) { c.CanaryRatio = math.NaN() }, "base": func(c *EvolutionContract) { c.BaselineMetrics.MedianLatencyMs = math.Inf(1) },
		"zero denominator": func(c *EvolutionContract) { c.BaselineMetrics.AvgTokenCost = 0 },
		"threshold":        func(c *EvolutionContract) { c.TargetSLO.Threshold = math.Inf(-1) }, "target count": func(c *EvolutionContract) { c.TargetSLO.MinSampleSize = 0 },
		"op": func(c *EvolutionContract) { c.GuardrailSLOs[0].Op = "!=" }, "metric": func(c *EvolutionContract) { c.GuardrailSLOs[0].Metric = "self_rating" },
	} {
		t.Run(name, func(t *testing.T) {
			c := pilotContract()
			change(&c)
			if c.Validate() == nil {
				t.Fatal("accepted invalid contract")
			}
		})
	}
}

func TestEvolutionKernelFreezeAndOutcome(t *testing.T) {
	ctx := t.Context()
	clock := NewVirtualClock(evolutionStart)
	dir := t.TempDir()
	k := testKernel(t, KernelOptions{DataDir: dir, DomainClock: clock})
	setupRun(t, k)
	m := Matter{ID: "pilot", Domain: "system.evolution", Title: "pilot", SpaceID: "project:a", MaxEgressRank: 2}
	must(t, k.CreateMatter(ctx, m))
	c := pilotContract()
	c.FrozenAt = evolutionStart.Add(-time.Hour)
	if _, err := k.FreezeEvolutionContract(ctx, m.ID, c); err == nil {
		t.Fatal("accepted backdated first freeze")
	}
	c.FrozenAt = time.Time{}
	for _, matter := range []string{"missing", "m"} {
		if _, err := k.FreezeEvolutionContract(ctx, matter, c); err == nil {
			t.Fatal("accepted", matter)
		}
	}
	bad := c
	bad.SpaceID = "project:b"
	if _, err := k.FreezeEvolutionContract(ctx, m.ID, bad); err == nil {
		t.Fatal("wrong space")
	}
	for _, ring := range []EvolutionRing{Ring0Kernel, Ring1Adapter} {
		bad := c
		bad.Ring = ring
		if _, err := k.FreezeEvolutionContract(ctx, m.ID, bad); err == nil {
			t.Fatal("automatic freeze", ring)
		}
	}
	record := func(ctx context.Context, summary string) (BlackboardEntry, error) {
		return k.RecordEvolutionOutcome(ctx, m.ID, SLOPromoted, summary, "artifact://audit", strings.Repeat("a", 64))
	}
	if _, err := record(ctx, "premature"); err == nil {
		t.Fatal("outcome without contract")
	}
	run := RunInput{ID: "pilot-run", MatterID: m.ID, Strategy: "single_agent", ContextBucket: "go", MaxEgressRank: 2}
	if err := k.CreateRun(ctx, run); err == nil {
		t.Fatal("started before freeze")
	}
	errs := make(chan error, 8)
	for range cap(errs) {
		go func() { _, err := k.FreezeEvolutionContract(ctx, m.ID, c); errs <- err }()
	}
	successes := 0
	for range cap(errs) {
		err := <-errs
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrEvolutionFrozen) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatal("successful freezes", successes)
	}
	must(t, k.CreateRun(ctx, run))
	if _, err := k.db.Exec("UPDATE matters SET evolution_json=NULL WHERE id=?", m.ID); err == nil {
		t.Fatal("SQL cleared freeze")
	}
	must(t, k.Close())
	k = testKernel(t, KernelOptions{DataDir: dir, DomainClock: clock})
	loaded, err := k.GetRun(ctx, run.ID)
	must(t, err)
	if loaded.ContextBucket != "go" || loaded.MaxEgressRank != 2 || loaded.TaintEgressRank != 2 {
		t.Fatal("reloaded routing constraints", loaded)
	}
	if _, err := (ContextualBanditRouter{}).Select(StrategyReadView{Clock: clock}, loaded.RunInput, []RouteCandidate{{"public", 0}}); !errors.Is(err, ErrNoRouteCandidate) {
		t.Fatal("reloaded run lost clearance", err)
	}
	must(t, k.CreateRun(ctx, RunInput{ID: "child", MatterID: m.ID, ParentRunID: run.ID, Strategy: "single_agent"}))
	child, err := k.GetRun(ctx, "child")
	must(t, err)
	if child.ContextBucket != loaded.ContextBucket || child.MaxEgressRank != loaded.MaxEgressRank {
		t.Fatal("child lost routing constraints", child)
	}
	frozen, err := k.GetEvolutionContract(ctx, m.ID)
	must(t, err)
	if !frozen.FrozenAt.Equal(evolutionStart) || frozen.HypothesisHash == "" {
		t.Fatal(frozen)
	}
	summary := strings.Repeat("证", 800)
	entry, err := record(ctx, summary)
	must(t, err)
	if entry.Kind != "evolution_log" || entry.EvolutionVerdict != SLOPromoted || entry.SpaceID != m.SpaceID || entry.EgressRank != m.MaxEgressRank || entry.Summary != summary {
		t.Fatal(entry)
	}
	if _, err = record(ctx, summary+"!"); err == nil {
		t.Fatal("oversized summary")
	}
	if _, err = k.RecordEvolutionOutcome(ctx, m.ID, SLORolledBack, "summary", "uri", "wrong"); err == nil {
		t.Fatal("invalid digest")
	}
	if _, err = k.db.Exec("DELETE FROM blackboard_entries WHERE ref_id=?", entry.RefID); err == nil {
		t.Fatal("deleted outcome")
	}
	if _, err = k.db.Exec("UPDATE blackboard_entries SET summary='' WHERE ref_id=?", entry.RefID); err == nil {
		t.Fatal("edited outcome")
	}
	grant(t, k, "viewer", m.SpaceID, "read_summary", 2)
	entries, err := k.ListBlackboard(ctx, AuthenticatedIdentity("viewer", "human"), m.ID, 2)
	must(t, err)
	if len(entries) != 1 || entries[0].EvolutionVerdict != SLOPromoted || entries[0].ContentURI != "" {
		t.Fatal(entries)
	}
	matters, err := k.ListEvolutionMatters(ctx, m.SpaceID)
	must(t, err)
	if len(matters) != 1 || matters[0].ID != m.ID {
		t.Fatal(matters)
	}
	matters, err = k.ListEvolutionMatters(ctx, "other")
	must(t, err)
	if len(matters) != 0 {
		t.Fatal("space leak")
	}
	m.ID = "second"
	must(t, k.CreateMatter(ctx, m))
	if _, err := k.FreezeEvolutionContract(ctx, m.ID, c); err == nil {
		t.Fatal("duplicate evolution ID")
	}
}

func TestEvolutionMigratesPopulatedV3(t *testing.T) {
	path := filepath.Join(t.TempDir(), "axis.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer db.Close()
	oldBoard := strings.Replace(blackboardSchema, ",\n evolution_verdict TEXT CHECK(evolution_verdict IN ('PROMOTED','ROLLED_BACK','INCONCLUSIVE'))", "", 1)
	oldBoard = strings.Replace(oldBoard, ",'evolution_log'", "", 1)
	schema := strings.Replace(kernelSchema, blackboardSchema, oldBoard, 1)
	schema = strings.Replace(schema, " route_floor INTEGER NOT NULL DEFAULT 0 CHECK(typeof(route_floor)='integer' AND route_floor BETWEEN 0 AND 3),\n context_bucket TEXT NOT NULL DEFAULT '',\n", "", 1)
	schema = strings.Replace(schema, " evolution_json TEXT CHECK(evolution_json IS NULL OR json_valid(evolution_json)),\n", "", 1)
	_, err = db.Exec("PRAGMA foreign_keys=ON;" + ledgerSchema + controlSchema + schema + legacyProjection + orchestrationSchema + `
 PRAGMA user_version=3;
 INSERT INTO spaces(id,kind,max_egress_rank,created_at) VALUES('a','project',2,'now');
 INSERT INTO matters(id,title,domain,space_id,max_egress_rank,created_at,updated_at) VALUES('m','x','system.evolution','a',2,'now','now');
 INSERT INTO blackboard_entries(ref_id,matter_id,kind,space_id,egress_rank,summary,created_at) VALUES('z','m','human_override','a',2,'before','now');
 INSERT INTO blackboard_entries(ref_id,matter_id,kind,space_id,egress_rank,summary,created_at,supersedes_ref) VALUES('a','m','human_override','a',2,'after','now','z');
 INSERT INTO worktree_baselines VALUES('a','{}');
 INSERT INTO declassification_sources VALUES('a','z','human','receipt');`)
	must(t, err)
	for range 2 {
		must(t, migrateAxis(db))
	}
	var count int
	must(t, db.QueryRow(`SELECT COUNT(*) FROM blackboard_entries b JOIN blackboard_sequence s ON b.ref_id=s.ref JOIN worktree_baselines w ON w.ref=b.ref_id JOIN declassification_sources d ON d.ref_id=b.ref_id WHERE b.supersedes_ref=d.source_ref AND s.seq=2`).Scan(&count))
	if count != 1 {
		t.Fatal("migration lost provenance or ordering")
	}
}

func TestSLOEvaluatorWindowsAndRawSamples(t *testing.T) {
	c := pilotContract()
	clock := NewVirtualClock(c.FrozenAt.Add(time.Minute))
	samples := []SLOSample{{RunID: "a", FirstPass: true, LatencyMs: 2, TokenCost: 6, ObservedAt: evolutionStart}, {RunID: "b", FirstPass: true, LatencyMs: 6, TokenCost: 10, ObservedAt: clock.Now()}}
	evaluate := func(c EvolutionContract, ss []SLOSample) (SLOVerdict, error) {
		t.Helper()
		raw, err := json.Marshal(c)
		must(t, err)
		events := []StrategyEvent{{Kind: "ignore"}}
		for _, s := range ss {
			b, err := json.Marshal(s)
			must(t, err)
			events = append(events, StrategyEvent{Kind: "slo.sample", Payload: b})
		}
		return (DefaultSLOEvaluator{}).Evaluate(clock, raw, events)
	}
	for _, change := range []func(*SLOSample){func(s *SLOSample) { s.CrashOrTimeout = true }, func(s *SLOSample) { s.SecurityOrRedactionFailure = true }, func(s *SLOSample) { s.TokenCost = 20 }} {
		s := samples[0]
		change(&s)
		v, err := evaluate(c, []SLOSample{s})
		if err != nil || v != SLORolledBack {
			t.Fatal(v, err)
		}
	}
	if v, err := evaluate(c, samples); !errors.Is(err, ErrObservationWindowOpen) || v != "" {
		t.Fatal(v, err)
	}
	clock.Advance(59 * time.Minute)
	one := samples[0]
	one.SecurityOrRedactionFailure = true
	largeMin := pilotContract()
	largeMin.TargetSLO.MinSampleSize = 1
	largeMin.GuardrailSLOs[0].MinSampleSize = 5
	if v, err := evaluate(largeMin, []SLOSample{one}); v != SLORolledBack || err != nil {
		t.Fatal("guardrail minimum masked security breach", v, err)
	}
	overflow := pilotContract()
	overflow.BaselineMetrics.AvgTokenCost = math.SmallestNonzeroFloat64
	if _, err := evaluate(overflow, samples); err == nil {
		t.Fatal("accepted non-finite cost ratio")
	}
	for _, ss := range [][]SLOSample{nil, samples[:1]} {
		v, err := evaluate(c, ss)
		if err != nil || v != SLOInconclusive {
			t.Fatal(v, err)
		}
	}
	for _, target := range []SLOCondition{{"first_pass_rate", "==", 1, 2}, {"median_latency_ms", "==", 4, 2}, {"avg_token_cost", "==", 8, 2}, {"avg_token_cost_ratio_vs_baseline", "==", 1, 2}, {"crash_or_timeout_rate", "<", 1, 2}, {"human_rework_rate", "<=", 0, 2}, {"security_or_redaction_failures", ">", -1, 2}} {
		c.TargetSLO = target
		slices.Reverse(samples)
		v, err := evaluate(c, samples)
		if err != nil || v != SLOPromoted {
			t.Fatal(target, v, err)
		}
	}
	c.TargetSLO = SLOCondition{"first_pass_rate", "<", 1, 2}
	if v, err := evaluate(c, samples); v != SLORolledBack || err != nil {
		t.Fatal(v, err)
	}
	if _, err := evaluate(c, []SLOSample{samples[0], samples[0]}); err == nil {
		t.Fatal("duplicate run counted twice")
	}
	for _, at := range []time.Time{evolutionStart.Add(-1), clock.Now().Add(1)} {
		s := samples[0]
		s.ObservedAt = at
		if _, err := evaluate(c, []SLOSample{s}); err == nil {
			t.Fatal("invalid sample timestamp", at)
		}
	}
	clock.Advance(time.Hour)
	s := samples[1]
	s.ObservedAt = clock.Now()
	if v, err := evaluate(c, []SLOSample{samples[0], s}); v != SLOInconclusive || err != nil {
		t.Fatal("post-window evidence changed verdict", v, err)
	}
	raw, err := json.Marshal(c)
	must(t, err)
	for _, p := range []string{`{}`, `{"sample_count":100,"metrics":{"first_pass_rate":1}}`, `{"run_id":"a","run_id":"b"}`} {
		if _, err := (DefaultSLOEvaluator{}).Evaluate(clock, raw, []StrategyEvent{{Kind: "slo.sample", Payload: json.RawMessage(p)}}); err == nil {
			t.Fatal("accepted", p)
		}
	}
	for _, bad := range []string{strings.Replace(string(raw), `"threshold":1`, `"threshold":null`, 1), strings.Replace(string(raw), `"first_pass_rate":0.8,`, "", 1), string(raw) + "{}", strings.Replace(string(raw), `"op":"=="`, `"op":"==","op":">"`, 1)} {
		if _, err := (DefaultSLOEvaluator{}).Evaluate(clock, []byte(bad), nil); err == nil {
			t.Fatal("accepted invalid contract", bad)
		}
	}
}

func TestBanditRewardsAndBoundedSnapshots(t *testing.T) {
	good := BanditSample{ModelID: "a", FirstPass: true, LatencyMs: 10, BaselineLatencyMs: 10, TokenCost: 5, BaselineTokenCost: 5}
	for _, tc := range []struct {
		veto, rework bool
		delay        time.Duration
		want         float64
	}{{false, false, 0, 0.8}, {false, true, 24 * time.Hour, 0.6}, {false, true, 24*time.Hour + 1, 0.8}, {true, false, 0, 0}} {
		s := good
		s.SecurityVeto = tc.veto
		s.HumanRework = tc.rework
		s.ReworkDelay = tc.delay
		if v := ComputeStepReward(s); math.Abs(v-tc.want) > 1e-12 {
			t.Fatal(v, tc)
		}
	}
	for _, n := range []int{1, 2, 5, 10} {
		models := make([]string, n)
		for i := range models {
			models[i] = fmt.Sprintf("m%d", i)
		}
		prev := WeightSnapshot{ContextBucket: "bucket"}
		for i := range 12 {
			good.ModelID = models[0]
			ss := []BanditSample{good}
			for _, m := range models[1:] {
				ss = append(ss, BanditSample{ModelID: m, SecurityVeto: true})
			}
			rev := fmt.Sprint(i)
			next, err := RecomputeBucketWeights(prev, ss, models, evolutionStart, rev)
			must(t, err)
			slices.Reverse(ss)
			slices.Reverse(models)
			replay, err := RecomputeBucketWeights(prev, ss, models, evolutionStart, rev)
			must(t, err)
			if !reflect.DeepEqual(next, replay) {
				t.Fatal("unstable recomputation")
			}
			if next.PreviousRev != prev.Rev || next.ContextBucket != "bucket" || !next.UpdatedAt.Equal(evolutionStart) {
				t.Fatal(next)
			}
			sum := 0.0
			for m, w := range next.Weights {
				sum += w
				if w < 0.10-1e-12 || (i != 0 && math.Abs(w-prev.Weights[m]) > 0.15+1e-12) || next.SampleCounts[m] != 1 {
					t.Fatal(m, w, next)
				}
			}
			if math.Abs(sum-1) > 1e-12 {
				t.Fatal(sum)
			}
			prev = next
		}
	}
	prev := WeightSnapshot{Weights: map[string]float64{"a": 0.9, "b": 0.1}}
	if _, err := RecomputeBucketWeights(prev, nil, []string{"b"}, evolutionStart, "r"); err == nil {
		t.Fatal("infeasible model set")
	}
}

func TestBanditTaintBreakerAndReplay(t *testing.T) {
	clock := NewVirtualClock(evolutionStart)
	view := StrategyReadView{Clock: clock, Inputs: []BlackboardEntry{{EgressRank: 2}}}
	input := RunInput{MatterID: "m", ContextBucket: "go", MaxEgressRank: 1}
	router := ContextualBanditRouter{Buckets: map[string]WeightSnapshot{"go": {Weights: map[string]float64{"a": 0.8, "b": 0.2}}}, TrippedModels: map[string]time.Time{"tripped": evolutionStart.Add(time.Minute)}}
	candidates := []RouteCandidate{{"public", 1}, {"tripped", 3}, {"a", 2}, {"b", 2}}
	count := 0
	for seq := range 500 {
		view.CheckpointSeq = int64(seq)
		c, err := router.Select(view, input, candidates)
		must(t, err)
		if c.ModelID == "a" {
			count++
		} else if c.ModelID != "b" {
			t.Fatal(c)
		}
		slices.Reverse(candidates)
		again, err := router.Select(view, input, candidates)
		must(t, err)
		if again != c {
			t.Fatal("non-deterministic selection")
		}
	}
	if count < 375 || count > 475 {
		t.Fatal("exploit count", count)
	}
	if _, err := router.Select(view, input, []RouteCandidate{{"public", 1}, {"tripped", 3}}); !errors.Is(err, ErrNoRouteCandidate) {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	c, err := router.Select(view, input, []RouteCandidate{{"tripped", 3}})
	must(t, err)
	if c.ModelID != "tripped" {
		t.Fatal(c)
	}
	view.Inputs = nil
	input.TaintEgressRank = 3
	if _, err := router.Select(view, input, []RouteCandidate{{"a", 2}}); !errors.Is(err, ErrNoRouteCandidate) {
		t.Fatal(err)
	}
	input.TaintEgressRank = 0
	input.MaxEgressRank = 3
	if _, err := router.Select(view, input, []RouteCandidate{{"a", 2}}); !errors.Is(err, ErrNoRouteCandidate) {
		t.Fatal(err)
	}
}

func TestCanaryRawTelemetry(t *testing.T) {
	c := pilotContract()
	raw, err := json.Marshal(c)
	must(t, err)
	if _, err = DecodeEvolutionProposal(raw); err == nil {
		t.Fatal("accepted pre-stamped proposal")
	}
	c.FrozenAt = time.Time{}
	raw, err = json.Marshal(c)
	must(t, err)
	_, err = DecodeEvolutionProposal(raw)
	must(t, err)
	raw = []byte(strings.Replace(string(raw), `"median_latency_ms":10,`, "", 1))
	if _, err = DecodeEvolutionProposal(raw); err == nil {
		t.Fatal("accepted missing baseline measurement")
	}
	good := `{"first_pass":false,"latency_ms":0,"token_cost":0,"crash_or_timeout":false}`
	_, err = DecodeCanaryProxy([]byte(good))
	must(t, err)
	for _, payload := range []string{
		strings.Replace(good, `"first_pass":false,`, "", 1), strings.Replace(good, `"token_cost":0,`, "", 1),
		strings.Replace(good, `"latency_ms":0`, `"latency_ms":null`, 1),
		strings.Replace(good, `"crash_or_timeout":false`, `"crash_or_timeout":true,"crash_or_timeout":false`, 1),
	} {
		if _, err := DecodeCanaryProxy([]byte(payload)); err == nil {
			t.Fatal("accepted incomplete or ambiguous telemetry", payload)
		}
	}
}
