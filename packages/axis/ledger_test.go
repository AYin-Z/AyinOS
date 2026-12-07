package axis

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentPrepareDispatchAndRecovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.InitBudget(ctx, 10); err != nil {
		t.Fatal(err)
	}
	a := Action{Key: "key", Hash: "hash", Principal: "owner", ActorType: "human", Source: "test", Authorization: "v1", Policy: "v1", Level: "L0", Epoch: 1, Amount: 10}
	const count = 8
	ids := make([]string, count)
	errs := make([]error, count)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range count {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-start; got, e := l.Prepare(ctx, a); ids[i] = got.ID; errs[i] = e }(i)
	}
	close(start)
	wg.Wait()
	for i := range count {
		if errs[i] != nil || ids[i] != ids[0] || ids[i] == "" {
			t.Fatalf("prepare %d: %q %v", i, ids[i], errs[i])
		}
	}
	a.Hash = "different"
	if _, err = l.Prepare(ctx, a); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict: %v", err)
	}
	if err = l.Approve(ctx, "key", "v1", false); err != nil {
		t.Fatal(err)
	}
	claimed := make([]bool, count)
	start = make(chan struct{})
	for i := range count {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-start; claimed[i], errs[i] = l.ClaimDispatch(ctx, "key", 1, "v1") }(i)
	}
	close(start)
	wg.Wait()
	n := 0
	for i := range count {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if claimed[i] {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("claims: %d", n)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = l.RecoverUncertain(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := l.Get(ctx, "key")
	if err != nil || got.State != "unknown" {
		t.Fatalf("recovery: %+v %v", got, err)
	}
	if ok, err := l.ClaimDispatch(ctx, "key", 1, "v1"); err != nil || ok {
		t.Fatalf("duplicate dispatch: %v %v", ok, err)
	}
	if err = l.Resolve(ctx, "key", "confirmed", "receipt"); err != nil {
		t.Fatal(err)
	}
}

func TestResolveSettlesReservationAtomically(t *testing.T) {
	for _, outcome := range []string{"confirmed", "failed"} {
		t.Run(outcome, func(t *testing.T) {
			ctx := context.Background()
			l, err := Open(filepath.Join(t.TempDir(), "ledger.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			if err = l.InitBudget(ctx, 10); err != nil {
				t.Fatal(err)
			}
			a := Action{Key: "key", Hash: "hash", Principal: "owner", ActorType: "human", Source: "test", Authorization: "v1", Policy: "v1", Level: "L0", Epoch: 1, Amount: 10}
			if _, err = l.Prepare(ctx, a); err != nil {
				t.Fatal(err)
			}
			if err = l.Approve(ctx, a.Key, a.Policy, false); err != nil {
				t.Fatal(err)
			}
			if ok, err := l.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization); err != nil || !ok {
				t.Fatalf("claim: %v %v", ok, err)
			}
			if err = l.Resolve(ctx, a.Key, "unknown", ""); err != nil {
				t.Fatal(err)
			}
			var reserved, spent int64
			check := func(wantReserved, wantSpent int64) {
				t.Helper()
				if err := l.db.QueryRowContext(ctx, `SELECT reserved,spent FROM budget WHERE id=1`).Scan(&reserved, &spent); err != nil {
					t.Fatal(err)
				}
				if reserved != wantReserved || spent != wantSpent {
					t.Fatalf("budget = %d/%d, want %d/%d", reserved, spent, wantReserved, wantSpent)
				}
			}
			check(10, 0)
			if err = l.Resolve(ctx, a.Key, outcome, "receipt"); err != nil {
				t.Fatal(err)
			}
			wantSpent := int64(0)
			if outcome == "confirmed" {
				wantSpent = 10
			}
			check(0, wantSpent)
			if err = l.Resolve(ctx, a.Key, outcome, "receipt"); !errors.Is(err, ErrTransition) {
				t.Fatalf("duplicate resolve: %v", err)
			}
			check(0, wantSpent)
		})
	}
}

func TestPrepareRejectsChangedAuthorizationContext(t *testing.T) {
	ctx := context.Background()
	l, err := Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.InitBudget(ctx, 100); err != nil {
		t.Fatal(err)
	}
	a := Action{Key: "key", Hash: "hash", Principal: "owner", ActorType: "human", Source: "test", Authorization: "v1", Policy: "v1", Level: "L0", Epoch: 1, Amount: 10}
	if _, err := l.Prepare(ctx, a); err != nil {
		t.Fatal(err)
	}
	changes := []func(*Action){
		func(a *Action) { a.ActorType = "agent" },
		func(a *Action) { a.Authorization = "v2" },
		func(a *Action) { a.Epoch++ },
		func(a *Action) { a.Amount++ },
		func(a *Action) { a.Policy = "v2" },
		func(a *Action) { a.Level = "L2" },
	}
	for i, change := range changes {
		changed := a
		change(&changed)
		if _, err := l.Prepare(ctx, changed); !errors.Is(err, ErrConflict) {
			t.Errorf("change %d: %v", i, err)
		}
	}
	var reserved int64
	if err := l.db.QueryRowContext(ctx, `SELECT reserved FROM budget WHERE id=1`).Scan(&reserved); err != nil {
		t.Fatal(err)
	}
	if reserved != 10 {
		t.Fatalf("reserved = %d, want 10", reserved)
	}
}

func TestStopReleasesOnlyUnsentActions(t *testing.T) {
	ctx := context.Background()
	l, e := Open(filepath.Join(t.TempDir(), "ledger.db"))
	must(t, e)
	defer l.Close()
	must(t, l.InitBudget(ctx, 100))
	must(t, l.CreateTask(ctx, "task", "owner"))
	must(t, l.StartRun(ctx, "task", "run", 10))
	must(t, l.MarkRunStarted(ctx, "run"))
	a := Action{Run: "run", Key: "unsent", Hash: "intent", Principal: "owner", ActorType: "human", Source: "test", Authorization: "v1", Policy: "v1", Level: "L0", Epoch: 1, Amount: 7}
	_, e = l.Prepare(ctx, a)
	must(t, e)
	must(t, l.StopRun(ctx, "run"))
	got, e := l.Get(ctx, a.Key)
	must(t, e)
	if got.State != "rejected" {
		t.Fatal(got.State)
	}
	actual := int64(3)
	must(t, l.CompleteRun(ctx, "run", "stopped_verified", "", &actual))
	var reserved, spent int64
	must(t, l.db.QueryRow("SELECT reserved,spent FROM budget").Scan(&reserved, &spent))
	if reserved != 0 || spent != 3 {
		t.Fatalf("reserved=%d spent=%d", reserved, spent)
	}
}
