// Package vessel exposes a single scoped local action: issue a simulated receipt.
package vessel

import (
	"context"
	"database/sql"
	"errors"
	_ "github.com/mattn/go-sqlite3"
	"net/url"
	"path/filepath"
)

type Local struct {
	db  *sql.DB
	key string
}

func Open(path, key string) (*Local, error) {
	if path == "" || key == "" {
		return nil, errors.New("receipt store and allowed action required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "_busy_timeout=5000"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return nil, err
	}
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS simulated_receipts(action TEXT PRIMARY KEY, receipt TEXT NOT NULL UNIQUE)")
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Local{db, key}, nil
}
func (l *Local) Close() error { return l.db.Close() }
func (l *Local) Execute(ctx context.Context, key string) (string, error) {
	if key != l.key {
		return "", errors.New("action outside adapter scope")
	}
	_, err := l.db.ExecContext(ctx, "INSERT INTO simulated_receipts VALUES(?, 'sim-' || lower(hex(randomblob(16)))) ON CONFLICT(action) DO NOTHING", key)
	if err != nil {
		return "", err
	}
	return l.Query(ctx, key)
}
func (l *Local) Query(ctx context.Context, key string) (string, error) {
	if key != l.key {
		return "", errors.New("action outside adapter scope")
	}
	var receipt string
	err := l.db.QueryRowContext(ctx, "SELECT receipt FROM simulated_receipts WHERE action=?", key).Scan(&receipt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return receipt, err
}
