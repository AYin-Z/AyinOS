package axis

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestExplorationCapacity(t *testing.T) {
	models := make([]string, 11)
	for i := range models {
		models[i] = fmt.Sprint("model-", i)
	}
	now := time.Unix(1, 0)
	ten, err := RecomputeBucketWeights(WeightSnapshot{}, nil, models[:10], now, "ten")
	must(t, err)
	for _, w := range ten.Weights {
		if w < 0.10 {
			t.Fatal(w)
		}
	}
	if _, err := RecomputeBucketWeights(WeightSnapshot{}, nil, models, now, "eleven"); err == nil {
		t.Fatal("eleven enabled routes accepted")
	}
	ten.Weights[models[10]] = 0
	router := ContextualBanditRouter{Buckets: map[string]WeightSnapshot{"s": ten}}
	_, err = router.Select(StrategyReadView{Clock: NewVirtualClock(now)}, RunInput{ContextBucket: "s"}, []RouteCandidate{{ModelID: models[0], Clearance: T0LocalOnly}})
	if err == nil {
		t.Fatal("oversized persisted bucket selected a route")
	}
}

func TestDispatchClearanceRecheckedAtCommit(t *testing.T) {
	ctx := t.Context()
	var sawInput bool
	selector := func(_ context.Context, view StrategyReadView, in RunInput, _ string, _ DispatchStep) (DispatchRoute, error) {
		sawInput = len(view.Inputs) == 1 && view.Inputs[0].RefID == "override" && in.TaintEgressRank == T0LocalOnly
		return DispatchRoute{RouteCandidate: RouteCandidate{ModelID: "cloud", Clearance: T1OwnerCloud}}, nil
	}
	k := testKernel(t, KernelOptions{SelectDispatch: selector})
	setupRun(t, k)
	grant(t, k, "owner", "project:a", "write", 3)
	grant(t, k, "run:checked", "project:a", "read_summary", 3)
	must(t, k.WriteBlackboard(ctx, AuthenticatedIdentity("owner", "human"), BlackboardEntry{RefID: "override", MatterID: "m", SpaceID: "project:a", Kind: HumanOverride, EgressRank: T0LocalOnly}))
	err := k.StartOrchestratedRun(ctx, StartRunInput{RunInput: RunInput{ID: "checked", MatterID: "m", Strategy: "single_agent"}})
	if !sawInput || !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("reader saw inherited input=%v, commit error=%v", sawInput, err)
	}
	cmds, err := k.StrategyCommands(ctx, "checked", 0)
	must(t, err)
	if len(cmds) != 0 {
		t.Fatal("committed under-cleared dispatch", cmds)
	}
}
