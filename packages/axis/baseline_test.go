package axis

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

type baselineCase struct {
	ID            string                     `json:"case_id"`
	Provenance    string                     `json:"provenance"`
	Preconditions map[string]json.RawMessage `json:"preconditions"`
	Commands      []struct {
		Op    string `json:"op"`
		Count int    `json:"count"`
	} `json:"command_sequence"`
	State   map[string]json.RawMessage `json:"expected_state"`
	Errors  []string                   `json:"expected_errors"`
	Effects map[string]json.RawMessage `json:"expected_side_effects"`
}

// Unimplemented operations fail explicitly: loading vectors alone is not replay.
func TestControlCoreBaselineReplay(t *testing.T) {
	data, err := os.ReadFile("../../tests/baselines/control-core-v0.1-baseline.json")
	if err != nil {
		t.Fatal(err)
	}
	var baseline struct {
		Cases []baselineCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &baseline); err != nil {
		t.Fatal(err)
	}
	if len(baseline.Cases) != 30 {
		t.Fatalf("expected 30 vectors, got %d", len(baseline.Cases))
	}
	seen := make(map[string]bool)
	for _, c := range baseline.Cases {
		if seen[c.ID] {
			t.Fatalf("duplicate case %s", c.ID)
		}
		seen[c.ID] = true
		t.Run(c.ID, func(t *testing.T) {
			if c.Provenance != "legacy" && c.Provenance != "target" {
				t.Fatalf("unknown provenance %q", c.Provenance)
			}
			if len(c.Commands) != 1 || (c.Commands[0].Op != "prepare_parallel" && c.ID != "lock_concurrent") {
				t.Fatalf("%s baseline: replay not implemented for operations %v", c.Provenance, c.Commands)
			}
			if len(c.Errors) != 0 {
				t.Fatal("unexpected expected errors")
			}
			ctx := context.Background()
			ledger, err := Open(filepath.Join(t.TempDir(), "ledger.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer ledger.Close()
			if err := ledger.InitBudget(ctx, 100); err != nil {
				t.Fatal(err)
			}
			a := Action{Key: "key", Hash: "intent-1", Principal: "owner", ActorType: "human", Source: "baseline", Authorization: "v1", Policy: "v1", Level: "L0", Epoch: 1, Amount: 10}
			count := c.Commands[0].Count
			if count < 2 {
				t.Fatalf("invalid parallel count: %d", count)
			}
			if c.ID == "lock_concurrent" {
				if _, err := ledger.Prepare(ctx, a); err != nil {
					t.Fatal(err)
				}
				if err := ledger.Approve(ctx, a.Key, a.Policy, false); err != nil {
					t.Fatal(err)
				}
			}
			ids := make([]string, count)
			errs := make([]error, count)
			var executes atomic.Int64
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := 0; i < count; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					if c.ID == "idem_prepare" {
						got, e := ledger.Prepare(ctx, a)
						ids[i], errs[i] = got.ID, e
						return
					}
					claimed, e := ledger.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization)
					if e != nil {
						errs[i] = e
						return
					}
					if claimed {
						executes.Add(1)
						errs[i] = ledger.Resolve(ctx, a.Key, "confirmed", "synthetic-receipt")
					}
				}(i)
			}
			close(start)
			wg.Wait()
			for _, e := range errs {
				if e != nil {
					t.Fatal(e)
				}
			}
			actualState := map[string]any{}
			actualEffects := map[string]any{}
			if c.ID == "idem_prepare" {
				var n int
				if err := ledger.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM actions").Scan(&n); err != nil {
					t.Fatal(err)
				}
				same := ids[0] != ""
				for _, id := range ids {
					same = same && id == ids[0]
				}
				actualState["action_count"] = n
				actualEffects["same_action_id"] = same
			} else {
				got, e := ledger.Get(ctx, a.Key)
				if e != nil {
					t.Fatal(e)
				}
				if got.State == "confirmed" {
					actualState["action"] = "settled"
				} else {
					actualState["action"] = got.State
				}
				actualEffects["execute_calls"] = executes.Load()
			}
			compareBaseline(t, "state", c.State, actualState)
			compareBaseline(t, "side effects", c.Effects, actualEffects)
		})
	}
}

func compareBaseline(t *testing.T, label string, expected map[string]json.RawMessage, actual map[string]any) {
	t.Helper()
	for key, want := range expected {
		got, ok := actual[key]
		if !ok {
			t.Errorf("%s.%s has no observation", label, key)
			continue
		}
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if err = json.Unmarshal(encoded, &a); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(want, &b); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(a) != fmt.Sprint(b) {
			t.Errorf("%s.%s = %s, want %s", label, key, encoded, want)
		}
	}
}
