package axis

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

type dispatchProvider struct {
	executions, queries int
	receipt             string
	err                 error
}

func (p *dispatchProvider) Execute(context.Context, string) (string, error) {
	p.executions++
	return p.receipt, p.err
}

func (p *dispatchProvider) Query(context.Context, string) (string, error) {
	p.queries++
	return p.receipt, p.err
}

func dispatchFixture(t *testing.T) (*Ledger, Action) {
	t.Helper()
	l, err := Open(filepath.Join(t.TempDir(), "axis"))
	must(t, err)
	t.Cleanup(func() { must(t, l.Close()) })
	must(t, l.InitBudget(t.Context(), 10))
	a, err := l.Prepare(t.Context(), Action{Key: "dispatch", Hash: "intent", Principal: "owner",
		ActorType: "human", Source: "fixture", Authorization: "grant", Policy: "v1", Level: "L0", Epoch: 2, Amount: 4})
	must(t, err)
	return l, a
}

func checkBudget(t *testing.T, l *Ledger, reserved, spent int64) {
	t.Helper()
	var r, s int64
	must(t, l.db.QueryRowContext(t.Context(), `SELECT reserved,spent FROM budget WHERE id=1`).Scan(&r, &s))
	if r != reserved || s != spent {
		t.Fatalf("budget reserved=%d spent=%d, want %d/%d", r, s, reserved, spent)
	}
}

func TestDispatchCredentialMismatchArrivalOrders(t *testing.T) {
	for _, wrongEpoch := range []bool{false, true} {
		for _, wrongFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("wrongEpoch=%t/wrongFirst=%t", wrongEpoch, wrongFirst), func(t *testing.T) {
				l, a := dispatchFixture(t)
				ctx := t.Context()
				must(t, l.Approve(ctx, a.Key, a.Policy))
				p := &dispatchProvider{receipt: "receipt"}
				current, err := l.Get(ctx, a.Key)
				must(t, err)
				wrong := func() {
					t.Helper()
					epoch, grant := a.Epoch, a.Authorization
					if wrongEpoch {
						epoch--
					} else {
						grant = "stale"
					}
					result, err := l.DispatchWithResult(ctx, a.Key, epoch, grant, p)
					if result.Status != DispatchRejected || !errors.Is(err, ErrDispatchCredentials) {
						t.Fatalf("wrong credentials: %+v, %v", result, err)
					}
				}
				right := func() {
					t.Helper()
					result, err := l.DispatchWithResult(ctx, a.Key, a.Epoch, a.Authorization, p)
					must(t, err)
					if result.Status != Confirmed || result.Receipt != p.receipt {
						t.Fatalf("valid credentials: %+v", result)
					}
				}
				if wrongFirst {
					wrong()
					got, err := l.Get(ctx, a.Key)
					must(t, err)
					if got != current {
						t.Fatalf("mismatch changed action: %+v", got)
					}
					checkBudget(t, l, 4, 0)
					right()
				} else {
					right()
					wrong()
				}
				got, err := l.Get(ctx, a.Key)
				must(t, err)
				if got.State != "confirmed" || p.executions != 1 || p.queries != 0 {
					t.Fatalf("action %s, calls execute/query %d/%d", got.State, p.executions, p.queries)
				}
				checkBudget(t, l, 0, 4)
			})
		}
	}
}

func TestRevokePendingChecksRevision(t *testing.T) {
	l, prepared := dispatchFixture(t)
	ctx := t.Context()
	must(t, l.Approve(ctx, prepared.Key, prepared.Policy))
	if err := l.RevokePending(ctx, prepared.Key, prepared.Revision); !errors.Is(err, ErrTransition) {
		t.Fatalf("stale revision: %v", err)
	}
	checkBudget(t, l, 4, 0)
	current, err := l.Get(ctx, prepared.Key)
	must(t, err)
	must(t, l.RevokePending(ctx, current.Key, current.Revision))
	got, err := l.Get(ctx, current.Key)
	must(t, err)
	if got.State != "rejected" {
		t.Fatalf("revoked action: %+v", got)
	}
	if err := l.RevokePending(ctx, got.Key, got.Revision); !errors.Is(err, ErrTransition) {
		t.Fatalf("repeated revocation: %v", err)
	}
	checkBudget(t, l, 0, 0)
}

func TestStructuredDispatchAndReconciliation(t *testing.T) {
	l, a := dispatchFixture(t)
	ctx := t.Context()
	p := &dispatchProvider{}
	check := func(got DispatchResult, status DispatchStatus, state string, reserved, spent int64, executes, queries int) {
		t.Helper()
		current, err := l.Get(ctx, a.Key)
		must(t, err)
		if got.Status != status || got.Receipt != current.Receipt || current.State != state || p.executions != executes || p.queries != queries {
			t.Fatalf("result=%+v action=%+v calls=%d/%d", got, current, p.executions, p.queries)
		}
		checkBudget(t, l, reserved, spent)
	}
	result, err := l.DispatchWithResult(ctx, a.Key, a.Epoch, a.Authorization, p)
	must(t, err)
	check(result, NotClaimed, "pending", 4, 0, 0, 0)
	must(t, l.Approve(ctx, a.Key, a.Policy))
	result, err = l.DispatchWithResult(ctx, a.Key, a.Epoch, a.Authorization, p)
	must(t, err)
	check(result, AwaitingReceipt, "unknown", 4, 0, 1, 0)
	result, err = l.ReconcileWithResult(ctx, a.Key, p)
	must(t, err)
	check(result, AwaitingReceipt, "unknown", 4, 0, 1, 1)
	p.err = errors.New("transport failed")
	result, err = l.ReconcileWithResult(ctx, a.Key, p)
	if !errors.Is(err, p.err) {
		t.Fatalf("missing query error: %v", err)
	}
	check(result, AwaitingReceipt, "unknown", 4, 0, 1, 2)
	p.receipt, p.err = "recovered", nil
	result, err = l.ReconcileWithResult(ctx, a.Key, p)
	must(t, err)
	check(result, Confirmed, "confirmed", 0, 4, 1, 3)
	result, err = l.ReconcileWithResult(ctx, a.Key, p)
	must(t, err)
	check(result, Confirmed, "confirmed", 0, 4, 1, 3)
	if _, err := l.ReconcileWithResult(ctx, "missing", p); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing database error: %v", err)
	}
}

func TestDispatchReturnsTransportAndPersistenceErrors(t *testing.T) {
	l, a := dispatchFixture(t)
	must(t, l.Approve(t.Context(), a.Key, a.Policy))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transportErr := errors.New("transport lost")
	result, err := l.DispatchWithResult(ctx, a.Key, a.Epoch, a.Authorization, failingDispatch{cancel, transportErr})
	if result.Status != AwaitingReceipt || !errors.Is(err, transportErr) || !errors.Is(err, context.Canceled) {
		t.Fatalf("dispatch result=%+v error=%v", result, err)
	}
	got, err := l.Get(t.Context(), a.Key)
	must(t, err)
	if got.State != "dispatched" {
		t.Fatalf("persistence failed but state is %q", got.State)
	}
	checkBudget(t, l, 4, 0)
}

type failingDispatch struct {
	cancel context.CancelFunc
	err    error
}

func (p failingDispatch) Execute(context.Context, string) (string, error) {
	p.cancel()
	return "", p.err
}

func (p failingDispatch) Query(context.Context, string) (string, error) {
	return "", p.err
}
