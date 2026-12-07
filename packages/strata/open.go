package strata

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var ErrDomainMismatch = errors.New("database domain mismatch")

func Open(path, root, domain string) (*Store, error) {
	if path == "" || path == ":memory:" || root == "" || (domain != "user" && domain != "system") {
		return nil, errors.New("persistent database, object directory and domain required")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	root, err := canonicalPath(root)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(path, "file:") {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		location := url.URL{Scheme: "file", Path: absolute}
		path = location.String()
	}
	location, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	options := location.Query()
	if options.Get("mode") == "memory" || location.Opaque == ":memory:" {
		return nil, errors.New("persistent database required")
	}
	options.Add("_pragma", "busy_timeout(5000)")
	options.Add("_pragma", "synchronous(FULL)")
	options.Add("_pragma", "foreign_keys(ON)")
	options.Set("_txlock", "immediate")
	location.RawQuery = options.Encode()
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initialize(db, domain); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, root: root, domain: domain}, nil
}

func initialize(db *sql.DB, domain string) error {
	// Switching a fresh database into WAL can return BUSY without invoking
	// SQLite's busy handler when another connection is also opening it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := db.Exec("PRAGMA journal_mode=WAL")
		if err == nil {
			break
		}
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}

	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := bindDomain(tx, domain); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS events(
			space TEXT NOT NULL,id TEXT NOT NULL,instance TEXT NOT NULL,epoch INTEGER NOT NULL,
			source_key TEXT NOT NULL,version TEXT NOT NULL,body BLOB NOT NULL,text TEXT NOT NULL,
			PRIMARY KEY(space,id),UNIQUE(instance,epoch,source_key,version));
		CREATE VIRTUAL TABLE IF NOT EXISTS search USING fts5(space UNINDEXED,id UNINDEXED,text);
		CREATE TABLE IF NOT EXISTS objects(id TEXT PRIMARY KEY,receipt TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS storage_targets(
			root TEXT PRIMARY KEY NOT NULL,failure_domain TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS replica_proofs(
			object_id TEXT NOT NULL REFERENCES objects(id),
			target_id TEXT NOT NULL,
			location TEXT NOT NULL,
			failure_domain TEXT NOT NULL,
			verified_at TEXT NOT NULL,
			independent_from TEXT,
			PRIMARY KEY(object_id,target_id));`); err != nil {
		return err
	}
	if err := migrateReplicas(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func bindDomain(tx *sql.Tx, domain string) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS archive_domain(
		id INTEGER PRIMARY KEY CHECK(id=1), domain TEXT NOT NULL CHECK(domain IN ('user','system')))`); err != nil {
		return err
	}
	var legacy bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='metadata')").Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		var mismatch bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM metadata WHERE domain IS NOT ?)", domain).Scan(&mismatch); err != nil {
			return err
		}
		if mismatch {
			return ErrDomainMismatch
		}
		if _, err := tx.Exec("DROP TABLE metadata"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO archive_domain VALUES (1,?) ON CONFLICT(id) DO NOTHING", domain); err != nil {
		return err
	}
	var existing string
	if err := tx.QueryRow("SELECT domain FROM archive_domain WHERE id=1").Scan(&existing); err != nil {
		return err
	}
	if existing != domain {
		return ErrDomainMismatch
	}
	return nil
}

func migrateReplicas(tx *sql.Tx) error {
	var legacy bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('objects') WHERE name='replicas')").Scan(&legacy); err != nil {
		return err
	}
	if !legacy {
		return nil
	}
	if _, err := tx.Exec(`
		INSERT INTO replica_proofs(object_id,target_id,location,failure_domain,verified_at)
		SELECT objects.id,'path:' || (item.value ->> 'location_ref'),
		       item.value ->> 'location_ref',?,max(item.value ->> 'verified_at')
		FROM objects, json_each(CAST(objects.replicas AS TEXT)) AS item
		GROUP BY objects.id,item.value ->> 'location_ref'`, unknownFailureDomain); err != nil {
		return err
	}
	_, err := tx.Exec(`
		UPDATE objects SET receipt='local_durable' WHERE receipt='independent_replica_verified';
		ALTER TABLE objects DROP COLUMN replicas;`)
	return err
}
