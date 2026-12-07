package axis

import (
	"database/sql"
	"errors"
	"testing"
)

func TestPrepareWithReferenceIsAtomicAndImmutable(t *testing.T) {
	l, lookup := dispatchFixture(t)
	ctx := t.Context()
	must(t, l.CreateTask(ctx, "task", "owner"))
	must(t, l.StartRun(ctx, "task", "run", 0))
	must(t, l.MarkRunStarted(ctx, "run"))
	lookup.Key, lookup.Run, lookup.Level, lookup.Authorization, lookup.Amount = "lookup", "run", "L1", "local-search", 0
	lookup, err := l.Prepare(ctx, lookup)
	must(t, err)
	action := lookup
	action.Key, action.Level, action.Authorization, action.Amount = "publish", "L2", "publish", 3
	action.Hash = ArtifactDigest("reference")
	binding := ReferenceBinding{QueryActionID: lookup.ID, Digest: action.Hash}
	if _, err := l.PrepareWithReference(ctx, action, binding); !errors.Is(err, ErrTransition) {
		t.Fatalf("unconfirmed lookup accepted: %v", err)
	}
	if _, err := l.Get(ctx, action.Key); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("failed prepare left an action: %v", err)
	}
	checkBudget(t, l, 4, 0)
	must(t, l.Approve(ctx, lookup.Key, lookup.Policy))
	must(t, l.Dispatch(ctx, lookup.Key, lookup.Epoch, lookup.Authorization, &dispatchProvider{receipt: "citation"}))
	prepared, err := l.PrepareWithReference(ctx, action, binding)
	must(t, err)
	stored, err := l.GetReferenceBinding(ctx, prepared.ID)
	must(t, err)
	if stored != binding {
		t.Fatalf("binding=%+v", stored)
	}
	retried, err := l.PrepareWithReference(ctx, action, binding)
	must(t, err)
	if retried.ID != prepared.ID {
		t.Fatalf("retry created a new action: %+v", retried)
	}
	if _, err := l.Prepare(ctx, action); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry omitted binding: %v", err)
	}
	binding.QueryActionID = prepared.ID
	if _, err := l.PrepareWithReference(ctx, action, binding); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry changed query action: %v", err)
	}
	checkBudget(t, l, 7, 0)
}
