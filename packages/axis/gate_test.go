package axis

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestGateOrderAndIndependentReviewPersist(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.PassGate(ctx, "task", "executor", "review", "executor"); !errors.Is(err, ErrSelfReview) {
		t.Fatalf("self review: %v", err)
	}
	if err := l.PassGate(ctx, "task", "executor", "test", "checker"); !errors.Is(err, ErrTransition) {
		t.Fatalf("out of order: %v", err)
	}
	if err := l.PassGate(ctx, "task", "executor", "review", "reviewer"); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, stage := range []string{"test", "build", "publish", "verify"} {
		if err := l.PassGate(ctx, "task", "executor", stage, "checker"); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM gates WHERE task=?`, "task").Scan(&count); err != nil || count != 5 {
		t.Fatalf("gates = %d, %v", count, err)
	}
}

func TestApprovalPolicy(t *testing.T) {
	ctx := context.Background()
	l, e := Open(filepath.Join(t.TempDir(), "ledger.db"))
	must(t, e)
	defer l.Close()
	must(t, l.InitBudget(ctx, 10))
	p := ApprovalPolicy{Version: "v1", Owner: "owner"}
	for _, level := range []string{"L0", "L1", "L2"} {
		a := Action{Key: level, Hash: "intent", Principal: "worker", ActorType: "agent", Source: "test", Authorization: "grant", Policy: "v1", Level: level, Epoch: 1, Amount: 1}
		_, e = l.Prepare(ctx, a)
		must(t, e)
		if level != "L0" {
			if e = l.ApplyPolicy(ctx, a.Key, p, Identity{}); !errors.Is(e, ErrTransition) {
				t.Fatalf("%s unrestricted approval: %v", level, e)
			}
		}
		p.Routine = map[string]map[string]bool{"worker": {"intent": true}}
		must(t, l.ApplyPolicy(ctx, a.Key, p, AuthenticatedIdentity("owner", "human")))
		if level == "L2" {
			var decider string
			must(t, l.db.QueryRow("SELECT decider FROM approval_bindings JOIN actions ON actions.id=approval_bindings.action WHERE business_key=?", a.Key).Scan(&decider))
			if decider != "owner" {
				t.Fatal(decider)
			}
		}
		p.Routine = nil
	}
}

func TestWebContentRequiresIndependentHumanDecision(t *testing.T) {
	ctx := context.Background()
	l, err := Open(filepath.Join(t.TempDir(), "axis"))
	must(t, err)
	defer l.Close()
	must(t, l.InitBudget(ctx, 1))
	a := Action{Key: "web-send", Hash: "actual-target-and-content", Principal: "owner", ActorType: "human",
		Source: SourceWebContent, Authorization: "send", Policy: "v1", Level: "L0"}
	stored, err := l.Prepare(ctx, a)
	must(t, err)
	if stored.Level != "L2" {
		t.Fatalf("web source retained %s", stored.Level)
	}
	policy := ApprovalPolicy{Version: "v1", Owner: "owner", Routine: map[string]map[string]bool{"owner": {a.Hash: true}}}
	for _, decider := range []Identity{{}, AuthenticatedIdentity("owner", "service"), AuthenticatedIdentity("other", "human")} {
		if err := l.ApplyPolicy(ctx, a.Key, policy, decider); !errors.Is(err, ErrTransition) {
			t.Fatalf("untrusted identity approved web content: %v", err)
		}
	}
	if err := l.Approve(ctx, a.Key, a.Policy); !errors.Is(err, ErrTransition) {
		t.Fatalf("legacy path approved web content: %v", err)
	}
	must(t, l.ApplyPolicy(ctx, a.Key, policy, AuthenticatedIdentity("owner", "human")))
	claimed, err := l.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization)
	must(t, err)
	if !claimed {
		t.Fatal("confirmed action did not dispatch")
	}
	a.Key, a.Source = "group-send", SourceExternalGroup
	if _, err := l.Prepare(ctx, a); !errors.Is(err, ErrTransition) {
		t.Fatalf("external group prepared an action: %v", err)
	}
}

func TestGatedCompletionRequiresCurrentCandidateEvidence(t *testing.T) {
	const artifact = "candidate-payload"
	for _, scenario := range []string{"missing-stage", "wrong-artifact", "old-run", "self-review", "verified-stop", "valid"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "axis")
			l, err := Open(path)
			must(t, err)
			defer func() { must(t, l.Close()) }()
			must(t, l.InitBudget(ctx, 10))
			executor := AuthenticatedIdentity("worker", "agent")
			reviewer := AuthenticatedIdentity("reviewer", "service")
			must(t, l.CreateTask(ctx, "task", "owner"))
			start := func(run string) GateTarget {
				t.Helper()
				target, err := l.StartGatedRun(ctx, "task", run, 4, ArtifactDigest(artifact), executor)
				must(t, err)
				must(t, l.MarkRunStarted(ctx, run))
				return target
			}
			pass := func(target GateTarget, count int) {
				t.Helper()
				for _, stage := range gateStages[:count] {
					must(t, l.PassRunGate(ctx, target, stage, reviewer))
				}
			}
			var old GateTarget
			if scenario == "old-run" {
				old = start("previous")
				pass(old, len(gateStages))
				must(t, l.StopRun(ctx, old.Run))
				unused := int64(0)
				must(t, l.CompleteRun(ctx, old.Run, "stopped_verified", "", &unused))
				// Fixture re-arms the task because the public API has no restart command.
				_, err = l.db.ExecContext(ctx, `UPDATE tasks SET state='ready' WHERE id='task'`)
				must(t, err)
			}
			target := start("current")
			outcome, delivered := "succeeded", artifact
			switch scenario {
			case "missing-stage":
				pass(target, 4)
				// Task-wide historical verification cannot satisfy the run policy.
				for _, stage := range gateStages {
					must(t, l.PassGate(ctx, "task", "worker", stage, "reviewer"))
				}
			case "wrong-artifact":
				wrong := target
				wrong.Digest = ArtifactDigest("different")
				if err := l.PassRunGate(ctx, wrong, "review", reviewer); !errors.Is(err, ErrGateEvidence) {
					t.Fatalf("wrong candidate evidence: %v", err)
				}
				pass(target, len(gateStages))
				delivered = "different"
			case "old-run":
				if err := l.PassRunGate(ctx, old, "review", reviewer); !errors.Is(err, ErrGateEvidence) {
					t.Fatalf("old run: %v", err)
				}
				stale := target
				stale.Generation = old.Generation
				if err := l.PassRunGate(ctx, stale, "review", reviewer); !errors.Is(err, ErrGateEvidence) {
					t.Fatalf("stale generation: %v", err)
				}
			case "self-review":
				if err := l.PassRunGate(ctx, target, "review", AuthenticatedIdentity("worker", "service")); !errors.Is(err, ErrSelfReview) {
					t.Fatalf("self review: %v", err)
				}
				if err := l.PassRunGate(ctx, target, "review", Identity{}); !errors.Is(err, ErrTransition) {
					t.Fatalf("unauthenticated review: %v", err)
				}
			case "verified-stop":
				must(t, l.StopRun(ctx, target.Run))
				outcome, delivered = "stopped_verified", ""
			case "valid":
				if err := l.PassRunGate(ctx, target, "test", reviewer); !errors.Is(err, ErrTransition) {
					t.Fatalf("out-of-order stage: %v", err)
				}
				pass(target, len(gateStages))
				must(t, l.Close())
				l, err = Open(path)
				must(t, err)
			}
			actual := int64(2)
			err = l.CompleteRun(ctx, target.Run, outcome, delivered, &actual)
			var state string
			var receipts, deliveries int
			must(t, l.db.QueryRowContext(ctx, `SELECT state,
 (SELECT count(*) FROM terminal_receipts WHERE run=r.id), (SELECT count(*) FROM deliveries WHERE run=r.id)
 FROM runs r WHERE id=?`, target.Run).Scan(&state, &receipts, &deliveries))
			switch scenario {
			case "valid", "verified-stop":
				must(t, err)
				if state != outcome || receipts != 1 || (deliveries == 1) != (scenario == "valid") {
					t.Fatalf("state=%s receipts=%d deliveries=%d", state, receipts, deliveries)
				}
				checkBudget(t, l, 0, 2)
			default:
				if !errors.Is(err, ErrGateEvidence) || state != "running" || receipts != 0 || deliveries != 0 {
					t.Fatalf("error=%v state=%s receipts=%d deliveries=%d", err, state, receipts, deliveries)
				}
				checkBudget(t, l, 4, 0)
			}
		})
	}
}
