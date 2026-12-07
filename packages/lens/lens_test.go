package lens

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestTracePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lens.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	want := Trace{ID: "trace-1", Domain: "strata", Reference: "event-1", RecordedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Detail: "synthetic"}
	if err := s.Put(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Get(context.Background(), want.ID)
	if err != nil || got != want {
		t.Fatalf("trace = %+v, error = %v", got, err)
	}
}
