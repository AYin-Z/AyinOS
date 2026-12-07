package lens

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFaultStorm(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "lens.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	key := FaultKey{"runtime", "unavailable", "v1"}
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 256 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.AdmitFault(ctx, key, false, now)
			if err != nil {
				t.Error(err)
			}
			if ok {
				admitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if admitted.Load() != 1 {
		t.Fatalf("same fault admitted %d times", admitted.Load())
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(key FaultKey, causal bool, at time.Time, want bool) {
		t.Helper()
		if ok, err := s.AdmitFault(ctx, key, causal, at); err != nil || ok != want {
			t.Fatalf("%+v at %v admitted %v, want %v: %v", key, at, ok, want, err)
		}
	}
	check(key, false, now, false)
	check(key, true, now.Add(faultCooldown), false)
	check(key, false, now.Add(faultCooldown), true)
	check(key, false, now.Add(2*faultCooldown), true)
	for i := range 100 {
		check(FaultKey{"runtime", fmt.Sprintf("kind-%d", i), "v1"}, false, now.Add(2*faultCooldown), i < faultGlobalLimit-3)
	}
	check(key, false, now.Add(2*faultGlobalWindow), false)
	var rows int
	if err := s.db.QueryRow("SELECT count(*) FROM fault_incidents").Scan(&rows); err != nil || rows != 1+faultGlobalLimit-3 {
		t.Fatalf("storm persisted excess incident rows: %d, %v", rows, err)
	}
	check(FaultKey{"runtime", "new", "v1"}, false, now.Add(2*faultGlobalWindow), true)
}
