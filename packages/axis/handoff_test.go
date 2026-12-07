package axis

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestHandoffPersistsAndFencesWriters(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.CreateSession(ctx, "session", "old", 1); err != nil {
		t.Fatal(err)
	}
	must(t, l.InitBudget(ctx, 100))
	a := Action{Session: "session", Executor: "old", Key: "old-action", Hash: "intent", Principal: "owner", ActorType: "human", Source: "session", Authorization: "grant", Policy: "v1", Level: "L0", Epoch: 1, Amount: 10}
	_, err = l.Prepare(ctx, a)
	must(t, err)
	must(t, l.ApplyPolicy(ctx, a.Key, ApprovalPolicy{Version: a.Policy}, Identity{}))
	h := Handoff{ID: "handoff", Session: "session", OldExecutor: "old", NewExecutor: "new", OldEpoch: 1, NewEpoch: 2}
	if err = l.BeginHandoff(ctx, h); err != nil {
		t.Fatal(err)
	}
	if err = l.CheckWriter(ctx, "session", "old", 1); !errors.Is(err, ErrTransition) {
		t.Fatalf("old writer: %v", err)
	}
	claimed, err := l.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization)
	must(t, err)
	if claimed {
		t.Fatal("quiesced executor dispatched")
	}
	a.Key = "late-action"
	if _, err = l.Prepare(ctx, a); !errors.Is(err, ErrTransition) {
		t.Fatalf("late prepare: %v", err)
	}
	inv := Inventory{Actions: []InventoryItem{{Ref: "old-action", State: "pending"}}, Processes: []InventoryItem{}, Files: []FileSnapshot{{Path: "file", Hash: "hash"}}}
	if err = l.InventoryHandoff(ctx, h.ID, inv); err != nil {
		t.Fatal(err)
	}
	if err = l.TakeOver(ctx, h.ID, inv, "takeover"); !errors.Is(err, ErrTransition) {
		t.Fatalf("premature takeover: %v", err)
	}
	if err = l.RevokeHandoff(ctx, h.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	changed := inv
	changed.Files = []FileSnapshot{{Path: "file", Hash: "changed"}}
	if err = l.TakeOver(ctx, h.ID, changed, "takeover"); !errors.Is(err, ErrTransition) {
		t.Fatalf("mismatched snapshot: %v", err)
	}
	if err = l.TakeOver(ctx, h.ID, inv, "takeover"); err != nil {
		t.Fatal(err)
	}
	if err = l.CheckWriter(ctx, "session", "new", 2); err != nil {
		t.Fatal(err)
	}
	if err = l.CheckWriter(ctx, "session", "old", 1); !errors.Is(err, ErrTransition) {
		t.Fatalf("old writer after takeover: %v", err)
	}
}

func TestHandoffChecksAuthoritativeActionSet(t *testing.T) {
	ctx := t.Context()
	l, err := Open(filepath.Join(t.TempDir(), "axis"))
	must(t, err)
	defer l.Close()
	must(t, l.CreateSession(ctx, "session", "old", 1))
	must(t, l.InitBudget(ctx, 10))
	a := Action{Session: "session", Executor: "old", Key: "b", Hash: "intent", Principal: "owner", ActorType: "human",
		Source: "fixture", Authorization: "grant", Policy: "v1", Level: "L0", Epoch: 1, Amount: 1}
	_, err = l.Prepare(ctx, a)
	must(t, err)
	must(t, l.Approve(ctx, a.Key, a.Policy))
	claimed, err := l.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization)
	must(t, err)
	if !claimed {
		t.Fatal("fixture was not claimed")
	}
	must(t, l.RecoverUncertain(ctx))
	a.Key = "a"
	_, err = l.Prepare(ctx, a)
	must(t, err)
	h := Handoff{ID: "handoff", Session: a.Session, OldExecutor: a.Executor, NewExecutor: "new", OldEpoch: 1, NewEpoch: 2}
	must(t, l.BeginHandoff(ctx, h))
	inv := Inventory{
		Actions:   []InventoryItem{{"b", "unknown"}, {"a", "pending"}},
		Processes: []InventoryItem{{"p2", "running"}, {"p1", "fenced"}},
		Files:     []FileSnapshot{{"b", "hash-b"}, {"a", "hash-a"}},
	}
	omitted := inv
	omitted.Actions = inv.Actions[1:]
	if err := l.InventoryHandoff(ctx, h.ID, omitted); !errors.Is(err, ErrTransition) {
		t.Fatalf("omitted unknown: %v", err)
	}
	duplicate := inv
	duplicate.Actions = []InventoryItem{inv.Actions[0], inv.Actions[0], inv.Actions[1]}
	if err := l.InventoryHandoff(ctx, h.ID, duplicate); !errors.Is(err, ErrTransition) {
		t.Fatalf("duplicate action: %v", err)
	}
	must(t, l.InventoryHandoff(ctx, h.ID, inv))
	must(t, l.RevokeHandoff(ctx, h.ID, "revocation"))
	if err := l.TakeOver(ctx, h.ID, omitted, "takeover"); !errors.Is(err, ErrTransition) {
		t.Fatalf("takeover omitted unknown: %v", err)
	}
	reordered := Inventory{
		Actions:   []InventoryItem{inv.Actions[1], inv.Actions[0]},
		Processes: []InventoryItem{inv.Processes[1], inv.Processes[0]},
		Files:     []FileSnapshot{inv.Files[1], inv.Files[0]},
	}
	changed := reordered
	changed.Processes = []InventoryItem{{"p1", "changed"}, inv.Processes[0]}
	if err := l.TakeOver(ctx, h.ID, changed, "takeover"); !errors.Is(err, ErrTransition) {
		t.Fatalf("changed process state: %v", err)
	}
	must(t, l.TakeOver(ctx, h.ID, reordered, "takeover"))
}

func TestHandoffRefreshesSettledAction(t *testing.T) {
	ctx := t.Context()
	l, a := dispatchFixture(t)
	must(t, l.CreateSession(ctx, "session", "old", 2))
	a.ID, a.Key, a.Session, a.Executor = "", "session-action", "session", "old"
	_, err := l.Prepare(ctx, a)
	must(t, err)
	must(t, l.Approve(ctx, a.Key, a.Policy))
	result, err := l.DispatchWithResult(ctx, a.Key, a.Epoch, a.Authorization, &dispatchProvider{})
	must(t, err)
	if result.Status != AwaitingReceipt {
		t.Fatalf("dispatch: %+v", result)
	}
	h := Handoff{ID: "handoff", Session: a.Session, OldExecutor: a.Executor, NewExecutor: "new", OldEpoch: 2, NewEpoch: 3}
	must(t, l.BeginHandoff(ctx, h))
	inv := Inventory{Actions: []InventoryItem{{a.Key, "unknown"}}, Processes: []InventoryItem{}, Files: []FileSnapshot{}}
	must(t, l.InventoryHandoff(ctx, h.ID, inv))
	must(t, l.RevokeHandoff(ctx, h.ID, "revocation"))
	_, err = l.ReconcileWithResult(ctx, a.Key, &dispatchProvider{receipt: "receipt"})
	must(t, err)
	if err := l.TakeOver(ctx, h.ID, inv, "takeover"); !errors.Is(err, ErrTransition) {
		t.Fatalf("stale action state: %v", err)
	}
	inv.Actions = []InventoryItem{}
	must(t, l.InventoryHandoff(ctx, h.ID, inv))
	must(t, l.TakeOver(ctx, h.ID, inv, "takeover"))
}
