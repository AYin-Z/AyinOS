package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/lens"
)

func installTestHead(t *testing.T, a *application, weights map[string]float64) {
	t.Helper()
	s := axis.WeightSnapshot{ContextBucket: "fixture", Rev: "candidate", Weights: weights}
	raw, err := json.Marshal(s)
	requireOK(t, err)
	_, err = a.cockpitDB.Exec("INSERT INTO pilot_heads(space,snapshot) VALUES(?,?) ON CONFLICT(space) DO UPDATE SET snapshot=excluded.snapshot", "fixture", raw)
	requireOK(t, err)
}

func routeRun(t *testing.T, a *application, id, model string, refs []string) error {
	t.Helper()
	return a.kernel.StartOrchestratedRun(t.Context(), axis.StartRunInput{
		RunInput: axis.RunInput{MatterID: "m", ID: id, Strategy: "single_agent"},
		Plan:     axis.RunPlan{Single: axis.SingleAgentConfig{Model: model}, ContextRefs: refs},
	})
}

func TestRouteInputs(t *testing.T) {
	a, _ := fixtureRun(t)
	ctx := t.Context()
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "write"}, MaxEgressRank: 3}))
	requireOK(t, a.kernel.WriteBlackboard(ctx, axis.AuthenticatedIdentity("owner", "human"), axis.BlackboardEntry{
		RefID: "override", MatterID: "m", SpaceID: "fixture", Kind: axis.HumanOverride, Summary: "fixture", EgressRank: axis.T0LocalOnly,
	}))
	installTestHead(t, a, map[string]float64{"openai-official": 0.9, "local-gpu": 0.1})
	for _, tc := range []struct {
		id   string
		refs []string
	}{{"inherited", nil}, {"explicit", []string{"override"}}} {
		requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:" + tc.id, SpaceID: "fixture", Role: "read_summary"}, MaxEgressRank: 3}))
		requireOK(t, routeRun(t, a, tc.id, "", tc.refs))
		run, err := a.kernel.GetRun(ctx, tc.id)
		requireOK(t, err)
		cmds, err := a.kernel.StrategyCommands(ctx, run.ID, 0)
		requireOK(t, err)
		if len(cmds) != 1 || cmds[0].Kind != "DispatchStep" {
			t.Fatalf("commands: %+v", cmds)
		}
		var step axis.DispatchStep
		requireOK(t, json.Unmarshal(cmds[0].Arguments, &step))
		if run.TaintEgressRank != axis.T0LocalOnly || step.Model != "local-gpu" || step.DestClearance != axis.T0LocalOnly {
			t.Fatalf("taint=%d step=%+v", run.TaintEgressRank, step)
		}
	}
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:low-reader", SpaceID: "fixture", Role: "read_summary"}, MaxEgressRank: 1}))
	if err := routeRun(t, a, "low-reader", "local", nil); !errors.Is(err, axis.ErrAccessDenied) {
		t.Fatalf("inherited input above summary grant: %v", err)
	}
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:uncleared", SpaceID: "fixture", Role: "read_summary"}, MaxEgressRank: 3}))
	if err := routeRun(t, a, "uncleared", "openai-official", nil); !errors.Is(err, axis.ErrNoRouteCandidate) {
		t.Fatalf("under-cleared explicit dispatch: %v", err)
	}
	if _, err := a.kernel.GetRun(ctx, "uncleared"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("denied dispatch left run: %v", err)
	}
}

func TestRouteBreakerRestart(t *testing.T) {
	ctx := t.Context()
	c := testConfig(t, "prod")
	clock := axis.NewVirtualClock(time.Now().UTC())
	c.domainClock = clock
	c.sandboxOptions.AllowPGIDFallbackForTest = true
	a, err := start(c)
	requireOK(t, err)
	defer func() {
		if a != nil {
			requireOK(t, a.close())
		}
	}()
	requireOK(t, a.kernel.CreateSpace(ctx, axis.Space{ID: "fixture", Kind: "project", MaxEgressRank: 3}))
	requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "m", SpaceID: "fixture", Domain: "user.task", Title: "fixture", MaxEgressRank: 3}))
	requireOK(t, a.traces.RecordStepSignal(ctx, lens.StepSignal{SignalID: "veto", RunID: "old", StepID: "one", ContextBucket: "fixture", ModelRoute: "local-gpu", ProxySignalsJSON: json.RawMessage(`{}`), SecurityVeto: true, RecordedAt: clock.Now().Add(-4 * time.Minute)}))
	blocked := func(id, model string) {
		t.Helper()
		if err := routeRun(t, a, id, model, nil); !errors.Is(err, axis.ErrNoRouteCandidate) {
			t.Fatalf("%s: %v", id, err)
		}
		if _, err := a.kernel.GetRun(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s committed despite breaker: %v", id, err)
		}
	}
	blocked("baseline", "")
	blocked("named", "local-gpu")
	blocked("envoy", a.registry.Envoys[0].Persona.DefaultModelRoute)
	installTestHead(t, a, map[string]float64{"local-gpu": 1})
	blocked("bandit", "")
	requireOK(t, a.close())
	a = nil
	clock.Advance(5*time.Minute - time.Nanosecond)
	a, err = start(c)
	requireOK(t, err)
	blocked("restarted", "")
	clock.Advance(time.Nanosecond)
	requireOK(t, routeRun(t, a, "after-cooldown", "local", nil))
}
