package lens

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func requireEvolution(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestUncollapsedSignalsAndDelayedRework(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "lens.db")
	s, err := Open(path)
	requireEvolution(t, err)
	t.Cleanup(func() { requireEvolution(t, s.Close()) })
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.FixedZone("fixture", 8*60*60))
	step := StepSignal{
		SignalID: "s1", RunID: "r1", StepID: "step1", ContextBucket: "go_coding,go,medium", ModelRoute: "route-a",
		ProxySignalsJSON: json.RawMessage(`{ "first_pass": false, "latency_ms": 123, "token_usage": {"input": 7, "output": 3} }`),
		SecurityVeto:     true,
		RecordedAt:       at,
	}
	requireEvolution(t, s.RecordStepSignal(ctx, step))
	other := step
	other.SignalID, other.ContextBucket = "s2", "log_triage,ops,low"
	requireEvolution(t, s.RecordStepSignal(ctx, other))
	invalid := step
	invalid.SignalID, invalid.ProxySignalsJSON = "bad", json.RawMessage(`{"missing":`)
	if err := s.RecordStepSignal(ctx, invalid); err == nil {
		t.Fatal("accepted malformed proxy JSON")
	}
	instant := ReworkSignal{SignalID: "instant", StepSignalID: step.SignalID, ReworkKind: "override", RecordedAt: at.Add(time.Nanosecond)}
	delayed := ReworkSignal{SignalID: "delayed", StepSignalID: step.SignalID, ReworkDelaySec: 3600, ReworkKind: "human_edit", RecordedAt: at.Add(time.Hour)}
	requireEvolution(t, s.RecordReworkSignal(ctx, delayed))
	requireEvolution(t, s.RecordReworkSignal(ctx, instant))
	dangling := delayed
	dangling.SignalID, dangling.StepSignalID = "dangling", "missing"
	if err := s.RecordReworkSignal(ctx, dangling); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unattributed rework result = %v", err)
	}
	dangling.StepSignalID = delayed.SignalID
	if err := s.RecordReworkSignal(ctx, dangling); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rework attached to another rework result = %v", err)
	}
	dangling.StepSignalID, dangling.ReworkDelaySec = step.SignalID, -1
	if err := s.RecordReworkSignal(ctx, dangling); err == nil {
		t.Fatal("accepted negative rework delay")
	}

	// A different handle sees the stored observations and the source linkage.
	reader, err := Open(path)
	requireEvolution(t, err)
	t.Cleanup(func() { requireEvolution(t, reader.Close()) })
	rows, err := reader.QueryBucketSignals(ctx, step.ContextBucket, at)
	requireEvolution(t, err)
	if len(rows) != 3 {
		t.Fatalf("bucket has %d observations, want 3", len(rows))
	}
	proxy := rows[0]
	if proxy.SignalID != step.SignalID || string(proxy.ProxySignalsJSON) != string(step.ProxySignalsJSON) ||
		proxy.SecurityVeto != step.SecurityVeto || proxy.ReworkDelaySec != nil || !proxy.RecordedAt.Equal(at) {
		t.Fatalf("proxy observation changed: %+v", proxy)
	}
	for i, want := range []ReworkSignal{instant, delayed} {
		row := rows[i+1]
		if row.SignalID != want.SignalID || row.StepSignalID != step.SignalID || row.RunID != step.RunID || row.StepID != step.StepID ||
			row.ContextBucket != step.ContextBucket || row.ModelRoute != step.ModelRoute || row.ReworkDelaySec == nil ||
			*row.ReworkDelaySec != want.ReworkDelaySec || row.ReworkKind != want.ReworkKind || row.ProxySignalsJSON != nil ||
			!row.RecordedAt.Equal(want.RecordedAt) {
			t.Fatalf("rework observation changed: %+v", row)
		}
	}
	filtered, err := reader.QueryBucketSignals(ctx, step.ContextBucket, instant.RecordedAt)
	requireEvolution(t, err)
	if len(filtered) != 2 || filtered[0].SignalID != instant.SignalID || filtered[1].SignalID != delayed.SignalID {
		t.Fatalf("subsecond cutoff produced %+v", filtered)
	}
	filtered, err = reader.QueryBucketSignals(ctx, other.ContextBucket, time.Time{})
	requireEvolution(t, err)
	if len(filtered) != 1 || filtered[0].SignalID != other.SignalID {
		t.Fatalf("bucket selection produced %+v", filtered)
	}
}

func TestLessonCooldownDeduplication(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "lens.db")
	s, err := Open(path)
	requireEvolution(t, err)
	t.Cleanup(func() { requireEvolution(t, s.Close()) })
	other, err := Open(path)
	requireEvolution(t, err)
	t.Cleanup(func() { requireEvolution(t, other.Close()) })
	at := time.Date(2026, 1, 1, 10, 0, 0, 275, time.UTC)
	lesson := EvolutionLesson{LessonID: "l1", HypothesisHash: "hash-a", Ring: 2,
		Verdict: LessonRolledBack, Summary: "synthetic regression", CreatedAt: at}
	assertCooling := func(hash string, now time.Time, want bool) {
		t.Helper()
		got, err := s.IsHypothesisCoolingDown(ctx, hash, now)
		if err != nil || got != want {
			t.Fatalf("cooling down at %s = %t, %v, want %t", now, got, err, want)
		}
	}
	assertCooling(lesson.HypothesisHash, at, false)
	var workers sync.WaitGroup
	for _, store := range []*Store{s, other} {
		workers.Go(func() {
			if err := store.RecordLesson(ctx, lesson); err != nil {
				t.Errorf("identical concurrent lesson write: %v", err)
			}
		})
	}
	workers.Wait()
	duplicate := lesson
	duplicate.LessonID, duplicate.CreatedAt, duplicate.Verdict = "l2", at.Add(time.Hour), LessonPromoted
	if err := s.RecordLesson(ctx, duplicate); !errors.Is(err, ErrLessonConflict) {
		t.Fatalf("competing verdict bypassed cooldown: %v", err)
	}
	expiry := at.Add(DefaultLessonCooldown)
	assertCooling(lesson.HypothesisHash, expiry.Add(-time.Nanosecond), true)
	assertCooling(lesson.HypothesisHash, expiry, false)
	assertCooling("other-hypothesis", at, false)
	duplicate.CreatedAt, duplicate.Verdict = expiry, LessonRejected
	duplicate.CooldownUntil = expiry.Add(2 * time.Hour)
	requireEvolution(t, s.RecordLesson(ctx, duplicate))
	assertCooling(lesson.HypothesisHash, expiry.Add(time.Hour), true)
	assertCooling(lesson.HypothesisHash, duplicate.CooldownUntil, false)
	if err := other.RecordLesson(ctx, lesson); !errors.Is(err, ErrLessonConflict) {
		t.Fatalf("stale retry replaced the current verdict: %v", err)
	}
	var count int
	requireEvolution(t, s.db.QueryRowContext(ctx, "SELECT count(*) FROM evolution_lessons").Scan(&count))
	if count != 1 {
		t.Fatalf("hypothesis deduplication left %d rows", count)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO evolution_lessons(lesson_id,hypothesis_hash,ring,verdict,summary,created_at)
		VALUES ('bad','hash-b',1,'UNKNOWN','fixture',?)`, at.Format(evolutionTimestamp)); err == nil {
		t.Fatal("SQLite accepted an unknown verdict")
	}
	for _, verdict := range []LessonVerdict{LessonInconclusive, LessonPromoted} {
		valid := EvolutionLesson{LessonID: string(verdict), HypothesisHash: string(verdict), Ring: 0, Verdict: verdict, CreatedAt: at}
		requireEvolution(t, s.RecordLesson(ctx, valid))
		assertCooling(valid.HypothesisHash, at, false)
	}
}

func TestFeedbackBeforeProxySurvivesRestart(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "lens.db")
	s, err := Open(file)
	requireEvolution(t, err)
	at := time.Now().UTC()
	feedback := Trace{ID: "feedback", Domain: "run.rework", Reference: "run", Detail: "run.rework", RecordedAt: at}
	requireEvolution(t, s.RecordRunRework(ctx, feedback, "step"))
	requireEvolution(t, s.Close())
	s, err = Open(file)
	requireEvolution(t, err)
	defer s.Close()
	requireEvolution(t, s.RecordStepSignal(ctx, StepSignal{SignalID: "proxy", RunID: "run", StepID: "step", ContextBucket: "space", ModelRoute: "route", ProxySignalsJSON: json.RawMessage("{}"), RecordedAt: at.Add(time.Second)}))
	requireEvolution(t, s.RecordRunRework(ctx, feedback, "step"))
	signals, err := s.QueryCanarySignals(ctx, "space", at)
	requireEvolution(t, err)
	if len(signals) != 2 || signals[1].StepSignalID != "proxy" || signals[1].SignalID != "feedback" || signals[1].ReworkDelaySec == nil || *signals[1].ReworkDelaySec != 0 {
		t.Fatal(signals)
	}
}

func TestSignalSnapshotSerializesIndependentStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lens.db")
	reader, err := Open(path)
	requireEvolution(t, err)
	defer reader.Close()
	writer, err := Open(path)
	requireEvolution(t, err)
	defer writer.Close()
	ctx := t.Context()
	fail := StepSignal{SignalID: "failure", RunID: "r", StepID: "s", ContextBucket: "canary", ModelRoute: "route", ProxySignalsJSON: json.RawMessage(`{"crash_or_timeout":true}`), RecordedAt: auditDay}
	_, err = writer.db.Exec("PRAGMA busy_timeout=20")
	requireEvolution(t, err)
	windowCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	requireEvolution(t, reader.WithSignalSnapshot(windowCtx, func(snapshot SignalSnapshot) error {
		rows, err := snapshot.CanarySignals(windowCtx, "canary", auditDay)
		requireEvolution(t, err)
		if len(rows) != 0 {
			t.Fatal(rows)
		}
		cancel() // The cockpit commit may already be in the driver.
		// The independent writer must hit SQLite's own busy handler after the
		// final read and before the callback returns from its terminal decision.
		err = writer.RecordStepSignal(ctx, fail)
		var busy *sqlite.Error
		if !errors.As(err, &busy) || busy.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("expected SQLITE_BUSY, got %v", err)
		}
		return nil
	}))
	requireEvolution(t, writer.RecordStepSignal(ctx, fail))
	requireEvolution(t, reader.WithSignalSnapshot(ctx, func(snapshot SignalSnapshot) error {
		rows, err := snapshot.CanarySignals(ctx, "canary", auditDay)
		if err == nil && (len(rows) != 1 || rows[0].SignalID != "failure") {
			t.Fatal(rows)
		}
		return err
	}))
}
