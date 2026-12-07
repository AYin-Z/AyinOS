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
