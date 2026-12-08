// Package lens stores bounded telemetry separately from authoritative ledgers.
package lens

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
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

type Store struct{ db *sql.DB }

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
