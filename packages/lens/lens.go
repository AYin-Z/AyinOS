// Package lens stores bounded telemetry separately from authoritative ledgers.
package lens

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type Trace struct {
	ID         string
	Domain     string
	Reference  string
	RecordedAt time.Time
	Detail     string
}

// ErrInvalidTrace identifies a trace rejected before it reaches storage.
var ErrInvalidTrace = errors.New("invalid trace")

const maxTraceIdentifierBytes = 128

var traceIdentifier = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// The resilience suite fills a page-limited database with this synthetic value.
const pressureFixtureBytes = 72 * 1024

var pressureFixture = strings.Repeat("pressure ", pressureFixtureBytes/len("pressure "))

type Store struct {
	db       *sql.DB
	signalMu sync.Mutex
	onSignal func(context.Context) error
}

// ObserveSignals installs a post-commit observer. Writers wait for the observer
// before admitting another signal, preserving even short-lived guardrail breaches.
func (s *Store) ObserveSignals(f func(context.Context) error) {
	s.signalMu.Lock()
	defer s.signalMu.Unlock()
	s.onSignal = f
}

// WithSignalSnapshot serializes a window-close decision with signal commits.
// It holds no database connection while the coordinator checks other ledgers.
func (s *Store) WithSignalSnapshot(f func() error) error {
	s.signalMu.Lock()
	defer s.signalMu.Unlock()
	return f()
}
func (s *Store) signalCommitted(ctx context.Context, err error) error {
	if err != nil || s.onSignal == nil {
		return err
	}
	return s.onSignal(ctx)
}

func Open(path string) (*Store, error) {
	if path == "" || path == ":memory:" {
		return nil, errors.New("persistent database required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	return openLocation(&url.URL{Scheme: "file", Path: abs})
}

// OpenDSN is the explicit entry point for trusted SQLite connection options.
func OpenDSN(dsn string) (*Store, error) {
	location, err := url.Parse(dsn)
	if err != nil {
		return nil, err
	}
	if location.Scheme != "file" || !filepath.IsAbs(location.Path) || location.Host != "" || location.Query().Get("mode") == "memory" {
		return nil, errors.New("persistent absolute file URL required")
	}
	return openLocation(location)
}

// OpenMemory keeps both telemetry and SQLite temporary tables in memory.
func OpenMemory() (*Store, error) {
	return openDB(":memory:?_pragma=temp_store(MEMORY)&_pragma=foreign_keys(ON)", false)
}

func openLocation(location *url.URL) (*Store, error) {
	options := location.Query()
	options.Add("_pragma", "busy_timeout(5000)")
	options.Add("_pragma", "synchronous(FULL)")
	options.Add("_pragma", "foreign_keys(ON)")
	location.RawQuery = options.Encode()
	return openDB(location.String(), true)
}

func openDB(dsn string, persistent bool) (*Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if persistent {
		if err := enableWAL(db); err != nil {
			return nil, errors.Join(err, db.Close())
		}
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS traces(id TEXT PRIMARY KEY, domain TEXT NOT NULL, ref TEXT NOT NULL, recorded_at TEXT NOT NULL, detail TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS fault_incidents(service TEXT, kind TEXT, version TEXT, last INTEGER NOT NULL, attempts INTEGER NOT NULL, PRIMARY KEY(service,kind,version));
 CREATE TABLE IF NOT EXISTS fault_admissions(at INTEGER NOT NULL);` + evolutionSchema)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}
func enableWAL(db *sql.DB) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		var mode string
		err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode)
		if err == nil {
			if mode != "wal" {
				return fmt.Errorf("lens journal mode is %q, expected WAL", mode)
			}
			break
		}
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
			return fmt.Errorf("enable lens WAL: %w", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	return nil
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) Put(ctx context.Context, t Trace) error {
	if err := validateTrace(t); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO traces VALUES(?,?,?,?,?)`, t.ID, t.Domain, t.Reference, t.RecordedAt.UTC().Format(time.RFC3339Nano), t.Detail)
	return err
}
func validateTrace(t Trace) error {
	if len(t.ID) > maxTraceIdentifierBytes || len(t.Reference) > maxTraceIdentifierBytes {
		return fmt.Errorf("%w: identifier exceeds %d bytes", ErrInvalidTrace, maxTraceIdentifierBytes)
	}
	if !traceIdentifier.MatchString(t.ID) || !traceIdentifier.MatchString(t.Reference) {
		return fmt.Errorf("%w: expected opaque identifiers", ErrInvalidTrace)
	}
	if t.RecordedAt.IsZero() || t.RecordedAt.UTC().Year() < 0 || t.RecordedAt.UTC().Year() > 9999 {
		return fmt.Errorf("%w: invalid timestamp", ErrInvalidTrace)
	}
	switch t.Domain {
	case "run.rework", "run.dispatch":
		if t.Detail != t.Domain {
			return ErrInvalidTrace
		}
	case "public-reference-v1":
		if t.Detail != "" {
			return fmt.Errorf("%w: public reference requires empty detail", ErrInvalidTrace)
		}
	case "strata":
		const maxDetailBytes = 64
		if len(t.Detail) > maxDetailBytes {
			return fmt.Errorf("%w: strata detail exceeds %d bytes", ErrInvalidTrace, maxDetailBytes)
		}
		if t.Detail != "" && !traceIdentifier.MatchString(t.Detail) {
			return fmt.Errorf("%w: strata detail must be a single label", ErrInvalidTrace)
		}
	case "fixture":
		if len(t.Detail) > pressureFixtureBytes {
			return fmt.Errorf("%w: fixture detail exceeds %d bytes", ErrInvalidTrace, pressureFixtureBytes)
		}
		if t.Reference != "pressure" || t.Detail != pressureFixture {
			return fmt.Errorf("%w: expected synthetic pressure fixture", ErrInvalidTrace)
		}
	default:
		return fmt.Errorf("%w: unsupported domain", ErrInvalidTrace)
	}
	return nil
}

func (s *Store) Get(ctx context.Context, id string) (Trace, error) {
	var t Trace
	var at string
	err := s.db.QueryRowContext(ctx, `SELECT id,domain,ref,recorded_at,detail FROM traces WHERE id=?`, id).Scan(&t.ID, &t.Domain, &t.Reference, &at, &t.Detail)
	if err != nil {
		return t, err
	}
	t.RecordedAt, err = time.Parse(time.RFC3339Nano, at)
	return t, err
}

// Run telemetry deliberately projects only the bounded events with a proven
// run reference. Other trace domains use unrelated reference namespaces.
func (s *Store) RunTrace(ctx context.Context, run string) ([]map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,domain,recorded_at,detail FROM traces WHERE ref=? AND domain IN ('run.rework','run.dispatch')
 UNION ALL SELECT signal_id,'step.signal',recorded_at,CASE WHEN step_signal_id IS NULL THEN 'step observation' ELSE 'delayed rework' END FROM step_signals WHERE run_id=? ORDER BY 3,1`, run, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]string{}
	for rows.Next() {
		var id, kind, at, detail string
		if err := rows.Scan(&id, &kind, &at, &detail); err != nil {
			return nil, err
		}
		out = append(out, map[string]string{"id": id, "type": kind, "at": at, "summary": detail})
	}
	return out, rows.Err()
}

// RecordRunRework commits the feedback trace and any matching delayed step
// observation together. A repeated receipt cannot double count either signal.
func (s *Store) RecordRunRework(ctx context.Context, trace Trace, step string) error {
	if err := validateTrace(trace); err != nil {
		return err
	}
	s.signalMu.Lock()
	defer s.signalMu.Unlock()
	if trace.Domain != "run.rework" || step == "" {
		return ErrInvalidTrace
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "INSERT INTO traces VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING", trace.ID, trace.Domain, trace.Reference, trace.RecordedAt.UTC().Format(time.RFC3339Nano), trace.Detail)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var same bool
		err = tx.QueryRowContext(ctx, "SELECT domain=? AND ref=? AND detail=? FROM traces WHERE id=?", trace.Domain, trace.Reference, trace.Detail, trace.ID).Scan(&same)
		if err != nil {
			return err
		}
		if !same {
			return ErrInvalidTrace
		}
		return tx.Commit()
	}
	var id, stamp string
	err = tx.QueryRowContext(ctx, "SELECT signal_id,recorded_at FROM step_signals WHERE run_id=? AND step_id=? AND step_signal_id IS NULL ORDER BY recorded_at DESC,signal_id LIMIT 1", trace.Reference, step).Scan(&id, &stamp)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, "INSERT INTO pending_step_rework(signal_id,run_id,step_id,recorded_at) VALUES(?,?,?,?)", trace.ID, trace.Reference, step, trace.RecordedAt.UTC().Format(evolutionTimestamp))
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	original, err := time.Parse(evolutionTimestamp, stamp)
	if err != nil {
		return err
	}
	observed := trace.RecordedAt
	if observed.Before(original) {
		observed = original
	}
	if err := recordRework(ctx, tx, ReworkSignal{SignalID: trace.ID, StepSignalID: id, ReworkDelaySec: int64(observed.Sub(original) / time.Second), ReworkKind: "thumbs_down", RecordedAt: observed}); err != nil {
		return err
	}
	return s.signalCommitted(ctx, tx.Commit())
}

type PassRate struct {
	Name string  `json:"name"`
	Rate float64 `json:"pass_rate"`
}

// Filter runs before aggregation so a global route's private samples cannot
// affect the counts a scoped reader sees.
func (s *Store) RunPassRates(ctx context.Context, runs []string, since time.Time) ([]PassRate, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(runs)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT model_route,avg(CASE WHEN security_veto=0 AND json_extract(proxy_signals_json,'$.first_pass')=1 THEN 1.0 ELSE 0.0 END)
 FROM step_signals WHERE run_id IN(SELECT value FROM json_each(?)) AND step_signal_id IS NULL AND recorded_at>=?
 AND json_type(proxy_signals_json,'$.first_pass') IN('true','false') GROUP BY model_route ORDER BY model_route`, string(raw), since.UTC().Format(evolutionTimestamp))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PassRate
	for rows.Next() {
		var v PassRate
		if err := rows.Scan(&v.Name, &v.Rate); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
