package lens

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const evolutionSchema = `
	CREATE TABLE IF NOT EXISTS route_breakers(
        model_route TEXT PRIMARY KEY, tripped_at TEXT NOT NULL, cooldown_until TEXT NOT NULL, reason TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS pending_step_rework(
  signal_id TEXT PRIMARY KEY,run_id TEXT NOT NULL,step_id TEXT NOT NULL,recorded_at TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS pending_step_rework_target ON pending_step_rework(run_id,step_id);
 CREATE TABLE IF NOT EXISTS step_signals(
		signal_id TEXT PRIMARY KEY NOT NULL, run_id TEXT NOT NULL, step_id TEXT NOT NULL,
		context_bucket TEXT NOT NULL, model_route TEXT NOT NULL, proxy_signals_json TEXT,
		rework_delay_sec INTEGER, rework_kind TEXT,
		security_veto INTEGER NOT NULL CHECK(security_veto IN (0,1)), recorded_at TEXT NOT NULL,
		step_signal_id TEXT,
		CHECK((step_signal_id IS NULL AND proxy_signals_json IS NOT NULL AND rework_delay_sec IS NULL AND rework_kind IS NULL)
			OR (step_signal_id IS NOT NULL AND proxy_signals_json IS NULL AND rework_delay_sec IS NOT NULL AND rework_delay_sec>=0 AND rework_kind IS NOT NULL)));
	CREATE TRIGGER IF NOT EXISTS immutable_signal_update BEFORE UPDATE ON step_signals BEGIN SELECT RAISE(ABORT,'immutable step signal'); END;
    CREATE TRIGGER IF NOT EXISTS immutable_signal_delete BEFORE DELETE ON step_signals BEGIN SELECT RAISE(ABORT,'immutable step signal'); END;
    CREATE INDEX IF NOT EXISTS step_signals_bucket_time ON step_signals(context_bucket,recorded_at,signal_id);
	CREATE TABLE IF NOT EXISTS evolution_lessons(
		lesson_id TEXT PRIMARY KEY NOT NULL, hypothesis_hash TEXT NOT NULL UNIQUE, ring INTEGER NOT NULL,
		verdict TEXT NOT NULL CHECK(verdict IN ('PROMOTED','ROLLED_BACK','INCONCLUSIVE','REJECTED')),
		summary TEXT NOT NULL, cooldown_until TEXT, created_at TEXT NOT NULL);
	CREATE INDEX IF NOT EXISTS signals_route_time ON step_signals(model_route, recorded_at) WHERE step_signal_id IS NULL;
	CREATE INDEX IF NOT EXISTS signals_rework_source ON step_signals(step_signal_id, recorded_at) WHERE step_signal_id IS NOT NULL;
	CREATE TABLE IF NOT EXISTS evolution_audits(
		evolution_id TEXT PRIMARY KEY NOT NULL, matter_id TEXT NOT NULL, space_id TEXT NOT NULL,
		ring TEXT NOT NULL CHECK(ring IN ('ring2_declarative','ring1_adapter','ring0_kernel')),
		verdict TEXT NOT NULL CHECK(verdict IN ('PROMOTED','ROLLED_BACK','INCONCLUSIVE','PENDING_APPROVAL')), hypothesis TEXT NOT NULL, hypothesis_hash TEXT NOT NULL,
		diff_summary TEXT NOT NULL, rollback_target_rev TEXT NOT NULL, gate_summary TEXT NOT NULL,
		baseline_json TEXT NOT NULL, observed_json TEXT NOT NULL, target_json TEXT NOT NULL, audit_path TEXT NOT NULL,
		forge_url TEXT NOT NULL, created_at TEXT NOT NULL, evidence_json TEXT NOT NULL, verdict_reason TEXT NOT NULL,
		rollback_command TEXT NOT NULL, cleared_summary TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS pilot_audit_claims(
        evolution_id TEXT PRIMARY KEY, matter_id TEXT NOT NULL, space_id TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS pilot_rollbacks(
        evolution_id TEXT PRIMARY KEY REFERENCES evolution_audits(evolution_id),
        verdict_reason TEXT NOT NULL, audit_path TEXT NOT NULL, created_at TEXT NOT NULL);
    CREATE INDEX IF NOT EXISTS audits_space_time ON evolution_audits(space_id,created_at,evolution_id);`

// Fixed-width UTC timestamps keep SQLite range scans correct at subsecond precision.
const evolutionTimestamp = "2006-01-02T15:04:05.000000000Z"

// StepSignal is a raw proxy observation or a delayed rework observation. On
// rework rows StepSignalID identifies the originating proxy observation, and a
// non-nil ReworkDelaySec distinguishes a measured zero from absent feedback.
type StepSignal struct {
	SignalID         string
	RunID            string
	StepID           string
	ContextBucket    string
	ModelRoute       string
	ProxySignalsJSON json.RawMessage
	SecurityVeto     bool
	RecordedAt       time.Time
	StepSignalID     string
	ReworkDelaySec   *int64
	ReworkKind       string
}

type ReworkSignal struct {
	SignalID       string
	StepSignalID   string
	ReworkDelaySec int64
	ReworkKind     string
	RecordedAt     time.Time
}

func validEvolutionTime(at time.Time) bool {
	return !at.IsZero() && at.UTC().Year() >= 0 && at.UTC().Year() <= 9999
}

func (s *Store) RecordStepSignal(ctx context.Context, signal StepSignal) error {
	s.signalMu.Lock()
	defer s.signalMu.Unlock()
	proxy := string(signal.ProxySignalsJSON)
	if signal.SignalID == "" || signal.RunID == "" || signal.StepID == "" || signal.ContextBucket == "" ||
		signal.ModelRoute == "" || !strings.HasPrefix(strings.TrimSpace(proxy), "{") || !json.Valid(signal.ProxySignalsJSON) ||
		signal.StepSignalID != "" || signal.ReworkDelaySec != nil || signal.ReworkKind != "" || !validEvolutionTime(signal.RecordedAt) {
		return errors.New("invalid step signal")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO step_signals
		(signal_id,run_id,step_id,context_bucket,model_route,proxy_signals_json,security_veto,recorded_at)
		VALUES (?,?,?,?,?,?,?,?)`, signal.SignalID, signal.RunID, signal.StepID, signal.ContextBucket, signal.ModelRoute,
		proxy, signal.SecurityVeto, signal.RecordedAt.UTC().Format(evolutionTimestamp))
	if err != nil {
		return err
	}
	// A card can receive feedback before the meter submits its originating
	// observation. Bind it to this run/step once and preserve the raw trace time.
	stamp := signal.RecordedAt.UTC().Format(evolutionTimestamp)
	if _, err = tx.ExecContext(ctx, `INSERT INTO step_signals(signal_id,run_id,step_id,context_bucket,model_route,rework_delay_sec,rework_kind,security_veto,recorded_at,step_signal_id)
 SELECT signal_id,run_id,step_id,?,?,max(0,unixepoch(recorded_at)-unixepoch(?)),'thumbs_down',0,max(recorded_at,?),?
 FROM pending_step_rework WHERE run_id=? AND step_id=?`, signal.ContextBucket, signal.ModelRoute, stamp, stamp, signal.SignalID, signal.RunID, signal.StepID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM pending_step_rework WHERE run_id=? AND step_id=?", signal.RunID, signal.StepID); err != nil {
		return err
	}
	return s.signalCommitted(ctx, tx.Commit())
}

// RecordReworkSignal appends a delayed observation using the bucket and route
// recorded on the original step. Multiple rework observations can reference it.
func (s *Store) RecordReworkSignal(ctx context.Context, signal ReworkSignal) error {
	s.signalMu.Lock()
	defer s.signalMu.Unlock()
	return s.signalCommitted(ctx, recordRework(ctx, s.db, signal))
}

type signalWriter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func recordRework(ctx context.Context, db signalWriter, signal ReworkSignal) error {
	if signal.SignalID == "" || signal.StepSignalID == "" || signal.ReworkDelaySec < 0 ||
		signal.ReworkKind == "" || !validEvolutionTime(signal.RecordedAt) {
		return errors.New("invalid rework signal")
	}
	at := signal.RecordedAt.UTC().Format(evolutionTimestamp)
	var id string
	return db.QueryRowContext(ctx, `INSERT INTO step_signals
		(signal_id,run_id,step_id,context_bucket,model_route,rework_delay_sec,rework_kind,security_veto,recorded_at,step_signal_id)
		SELECT ?,run_id,step_id,context_bucket,model_route,?,?,0,?,signal_id FROM step_signals
		WHERE signal_id=? AND step_signal_id IS NULL AND recorded_at<=? RETURNING signal_id`,
		signal.SignalID, signal.ReworkDelaySec, signal.ReworkKind, at, signal.StepSignalID, at).Scan(&id)
}

// QueryBucketSignals returns proxy and rework observations in recording order
// at or after since. A zero since selects the entire bucket.
func (s *Store) QueryBucketSignals(ctx context.Context, bucket string, since time.Time) ([]StepSignal, error) {
	return bucketSignals(ctx, s.db, bucket, since, "recorded_at,signal_id")
}

// Canary replay follows commit order so a threshold crossed before a later
// passing sample remains visible even after an interruption between stores.
func (s *Store) QueryCanarySignals(ctx context.Context, bucket string, since time.Time) ([]StepSignal, error) {
	return bucketSignals(ctx, s.db, bucket, since, "rowid")
}

// SignalSnapshot owns the exclusive SQLite writer reservation through the
// coordinator's final signal read and terminal cockpit commit.
type SignalSnapshot struct{ conn *sql.Conn }

func (s *Store) WithSignalSnapshot(ctx context.Context, visit func(SignalSnapshot) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer func() {
		// Request cancellation must not release the writer reservation while the
		// cockpit driver is still returning from its independent terminal commit.
		if _, rollbackErr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); rollbackErr != nil {
			err = errors.Join(err, rollbackErr)
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return visit(SignalSnapshot{conn})
}

func (s SignalSnapshot) CanarySignals(ctx context.Context, bucket string, since time.Time) ([]StepSignal, error) {
	return bucketSignals(ctx, s.conn, bucket, since, "rowid")
}

// Validation writes roll back with the snapshot. The durable cockpit journal
// projects the lesson only after the writer reservation is released.
func (s SignalSnapshot) ValidateLesson(ctx context.Context, lesson EvolutionLesson) error {
	return recordLesson(ctx, s.conn, lesson, true)
}
func bucketSignals(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, bucket string, since time.Time, order string) ([]StepSignal, error) {
	if bucket == "" || (!since.IsZero() && !validEvolutionTime(since)) {
		return nil, errors.New("invalid signal query")
	}
	cutoff := ""
	if !since.IsZero() {
		cutoff = since.UTC().Format(evolutionTimestamp)
	}
	rows, err := db.QueryContext(ctx, `SELECT signal_id,run_id,step_id,context_bucket,model_route,proxy_signals_json,
		rework_delay_sec,coalesce(rework_kind,''),security_veto,recorded_at,coalesce(step_signal_id,'')
		FROM step_signals WHERE context_bucket=? AND recorded_at>=? ORDER BY `+order, bucket, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var signals []StepSignal
	for rows.Next() {
		var signal StepSignal
		var proxy sql.NullString
		var at string
		if err := rows.Scan(&signal.SignalID, &signal.RunID, &signal.StepID, &signal.ContextBucket, &signal.ModelRoute, &proxy,
			&signal.ReworkDelaySec, &signal.ReworkKind, &signal.SecurityVeto, &at, &signal.StepSignalID); err != nil {
			return nil, err
		}
		signal.RecordedAt, err = time.Parse(evolutionTimestamp, at)
		if err != nil {
			return nil, err
		}
		if proxy.Valid {
			signal.ProxySignalsJSON = json.RawMessage(proxy.String)
		}
		signals = append(signals, signal)
	}
	return signals, rows.Err()
}

type LessonVerdict string

const (
	LessonPromoted     LessonVerdict = "PROMOTED"
	LessonRolledBack   LessonVerdict = "ROLLED_BACK"
	LessonInconclusive LessonVerdict = "INCONCLUSIVE"
	LessonRejected     LessonVerdict = "REJECTED"
)

const DefaultLessonCooldown = 14 * 24 * time.Hour

// ErrLessonConflict identifies a competing lesson recorded during cooldown or
// an attempt to replace the verdict with older evidence.
var ErrLessonConflict = errors.New("hypothesis already has an active or newer lesson")

type EvolutionLesson struct {
	LessonID       string
	HypothesisHash string
	Ring           int
	Verdict        LessonVerdict
	Summary        string
	CooldownUntil  time.Time
	CreatedAt      time.Time
}

// RecordLesson keeps one verdict per hypothesis. Identical writes are
// idempotent. A later verdict can replace the row after its cooldown expires.
// Rejections and rollbacks default to a 14-day cooldown from CreatedAt.
func (s *Store) RecordLesson(ctx context.Context, lesson EvolutionLesson) error {
	return recordLesson(ctx, s.db, lesson, false)
}

// ProjectPilotLesson allows successive rollbacks of a promoted policy chain
// to extend the same hypothesis cooldown. Validate-only uses the identical
// SQLite constraints before the coordinator commits its new policy pointer.
func (s *Store) ProjectPilotLesson(ctx context.Context, lesson EvolutionLesson, validateOnly bool) error {
	if !validateOnly {
		return recordLesson(ctx, s.db, lesson, true)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return recordLesson(ctx, tx, lesson, true)
}

func recordLesson(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, lesson EvolutionLesson, pilot bool) error {
	if lesson.LessonID == "" || lesson.HypothesisHash == "" || lesson.Ring < 0 || lesson.Ring > 2 || !validEvolutionTime(lesson.CreatedAt) {
		return errors.New("invalid evolution lesson")
	}
	switch lesson.Verdict {
	case LessonRolledBack, LessonRejected:
		if lesson.CooldownUntil.IsZero() {
			lesson.CooldownUntil = lesson.CreatedAt.Add(DefaultLessonCooldown)
		}
	case LessonPromoted, LessonInconclusive:
	default:
		return errors.New("invalid lesson verdict")
	}
	var until sql.NullString
	if !lesson.CooldownUntil.IsZero() {
		if !validEvolutionTime(lesson.CooldownUntil) || lesson.CooldownUntil.Before(lesson.CreatedAt) {
			return errors.New("invalid cooldown deadline")
		}
		until = sql.NullString{String: lesson.CooldownUntil.UTC().Format(evolutionTimestamp), Valid: true}
	}
	var id string
	err := db.QueryRowContext(ctx, `INSERT INTO evolution_lessons(lesson_id,hypothesis_hash,ring,verdict,summary,cooldown_until,created_at)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(hypothesis_hash) DO UPDATE SET
		lesson_id=excluded.lesson_id, ring=excluded.ring, verdict=excluded.verdict, summary=excluded.summary,
		cooldown_until=excluded.cooldown_until, created_at=excluded.created_at
		WHERE ((evolution_lessons.created_at<excluded.created_at OR
            (? AND evolution_lessons.created_at=excluded.created_at AND excluded.verdict='ROLLED_BACK'
               AND evolution_lessons.ring=2 AND excluded.ring=2 AND evolution_lessons.lesson_id!=excluded.lesson_id)) AND
			(evolution_lessons.cooldown_until IS NULL OR evolution_lessons.cooldown_until<=excluded.created_at
			OR (? AND evolution_lessons.verdict='ROLLED_BACK' AND excluded.verdict='ROLLED_BACK'
				AND evolution_lessons.ring=2 AND excluded.ring=2 AND evolution_lessons.cooldown_until<=excluded.cooldown_until)))
		OR (evolution_lessons.lesson_id=excluded.lesson_id AND evolution_lessons.created_at=excluded.created_at
			AND evolution_lessons.ring=excluded.ring AND evolution_lessons.verdict=excluded.verdict
			AND evolution_lessons.summary=excluded.summary AND evolution_lessons.cooldown_until IS excluded.cooldown_until)
		RETURNING lesson_id`, lesson.LessonID, lesson.HypothesisHash, lesson.Ring, lesson.Verdict, lesson.Summary, until,
		lesson.CreatedAt.UTC().Format(evolutionTimestamp), pilot, pilot).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLessonConflict
	}
	return err
}

func (s *Store) IsHypothesisCoolingDown(ctx context.Context, hypothesisHash string, now time.Time) (bool, error) {
	if hypothesisHash == "" || !validEvolutionTime(now) {
		return false, errors.New("hypothesis hash and current time required")
	}
	var cooling bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM evolution_lessons WHERE hypothesis_hash=? AND cooldown_until>?)`,
		hypothesisHash, now.UTC().Format(evolutionTimestamp)).Scan(&cooling)
	return cooling, err
}
