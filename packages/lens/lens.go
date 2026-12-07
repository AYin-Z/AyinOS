// Package lens stores bounded telemetry separately from authoritative ledgers.
package lens

import (
	"context"
	"database/sql"
	"errors"
	"time"

	_ "modernc.org/sqlite"
)

type Trace struct {
	ID         string
	Domain     string
	Reference  string
	RecordedAt time.Time
	Detail     string
}

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	if path == "" || path == ":memory:" {
		return nil, errors.New("persistent database required")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; CREATE TABLE IF NOT EXISTS traces(id TEXT PRIMARY KEY, domain TEXT NOT NULL, ref TEXT NOT NULL, recorded_at TEXT NOT NULL, detail TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS fault_incidents(service TEXT, kind TEXT, version TEXT, last INTEGER NOT NULL, attempts INTEGER NOT NULL, PRIMARY KEY(service,kind,version));
 CREATE TABLE IF NOT EXISTS fault_admissions(at INTEGER NOT NULL)`)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}
func (s *Store) Close() error { return s.db.Close() }
func (s *Store) Put(ctx context.Context, t Trace) error {
	if t.ID == "" || t.Domain == "" || t.Reference == "" || t.RecordedAt.IsZero() {
		return errors.New("invalid trace")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO traces VALUES(?,?,?,?,?)`, t.ID, t.Domain, t.Reference, t.RecordedAt.UTC().Format(time.RFC3339Nano), t.Detail)
	return err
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
