package lens

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestRejectInvalidNewTraces(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "lens.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	for _, tc := range []struct {
		name string
		edit func(*Trace)
	}{
		{"oversized ID", func(t *Trace) { t.ID = strings.Repeat("a", 129) }},
		{"oversized reference", func(t *Trace) { t.Reference = strings.Repeat("a", 129) }},
		{"detail bytes", func(t *Trace) { t.Detail = strings.Repeat("é", 33) }},
		{"free-form detail", func(t *Trace) { t.Detail = "error body" }},
		{"reference detail", func(t *Trace) { t.Domain, t.Detail = "public-reference-v1", "unexpected" }},
		{"unknown domain", func(t *Trace) { t.Domain = "unknown" }},
		{"legacy domain", func(t *Trace) { t.Domain = "offline-reference" }},
		{"fixture limit", func(t *Trace) {
			t.Domain, t.Reference, t.Detail = "fixture", "pressure", pressureFixture+" "
		}},
		{"fixture arbitrary payload", func(t *Trace) {
			t.Domain, t.Reference, t.Detail = "fixture", "pressure", "error body"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := Trace{ID: "trace-1", Domain: "strata", Reference: "event-1", RecordedAt: time.Now()}
			tc.edit(&trace)
			if err := s.Put(ctx, trace); !errors.Is(err, ErrInvalidTrace) {
				t.Fatalf("Put error = %v", err)
			}
			if _, err := s.Get(ctx, trace.ID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("rejected trace reached storage: %v", err)
			}
		})
	}
}

func TestLegacyTraceRemainsReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lens.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	want := Trace{ID: "legacy", Domain: "offline-reference", Reference: "event-1",
		RecordedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Detail:     `["local","event-1","` + strings.Repeat("v", 128) + `"]`}
	_, err = s.db.ExecContext(ctx, "INSERT INTO traces VALUES(?,?,?,?,?)", want.ID, want.Domain,
		want.Reference, want.RecordedAt.Format(time.RFC3339Nano), want.Detail)
	if err != nil {
		s.Close()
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
	got, err := s.Get(ctx, want.ID)
	if err != nil || got != want {
		t.Fatalf("legacy trace = %+v, error = %v", got, err)
	}
}

func TestLiteralQuestionMarkPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tenant?mode=memory")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "lens.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.db.SetMaxIdleConns(0)
	for pragma, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "5000", "synchronous": "2", "foreign_keys": "1"} {
		var got string
		if err := store.db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
			t.Fatalf("%s=%q: %v", pragma, got, err)
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
