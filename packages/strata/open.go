package strata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var ErrDomainMismatch = errors.New("database domain mismatch")

// OpenDual opens independent user and system archives with dedicated CAS roots.
// The caller owns both returned stores on success.
func OpenDual(dir string) (*Store, *Store, error) {
	if dir == "" {
		return nil, nil, errors.New("archive directory required")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	userRoot := filepath.Join(dir, "cas-user")
	systemRoot := filepath.Join(dir, "cas-system")
	for _, root := range []string{userRoot, systemRoot} {
		if err := os.MkdirAll(root, 0700); err != nil {
			return nil, nil, err
		}
	}
	userInfo, err := os.Stat(userRoot)
	if err != nil {
		return nil, nil, err
	}
	systemInfo, err := os.Stat(systemRoot)
	if err != nil {
		return nil, nil, err
	}
	if os.SameFile(userInfo, systemInfo) {
		return nil, nil, errors.New("archive CAS roots must be distinct")
	}
	userPath := filepath.Join(dir, "strata-user.db")
	systemPath := filepath.Join(dir, "strata-system.db")
	user, err := Open(userPath, userRoot, "user")
	if err != nil {
		return nil, nil, fmt.Errorf("open user archive: %w", err)
	}
	if err := checkDistinctDatabases(userPath, systemPath); err != nil {
		return nil, nil, errors.Join(err, user.Close())
	}
	system, err := Open(systemPath, systemRoot, "system")
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("open system archive: %w", err), user.Close())
	}
	return user, system, nil
}

// OpenSnapshot accepts a launcher-provided, frozen and checkpointed archive.
// immutable prevents SQLite from creating WAL/SHM sidecars on a read.
func OpenSnapshot(dir, domain string) (*Reader, error) {
	if dir == "" || (domain != "user" && domain != "system") {
		return nil, errors.New("frozen Strata snapshot directory and domain required")
	}
	path, err := filepath.Abs(filepath.Join(dir, "strata-"+domain+".db"))
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("snapshot requires a regular database file")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			return nil, errors.New("snapshot must be offline and checkpointed")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	location := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=temp_store(MEMORY)&_pragma=query_only(ON)"}
	return openArchiveReader(location, domain, "")
}

// OpenUserReader reads the current WAL and participates in the live delivery fence.
func OpenUserReader(dir string) (*Reader, error) {
	if dir == "" {
		return nil, errors.New("archive directory required")
	}
	path, err := filepath.Abs(filepath.Join(dir, "strata-user.db"))
	if err != nil {
		return nil, err
	}
	location := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(5000)"}
	return openArchiveReader(location, "user", path+".delivery.lock")
}
func openArchiveReader(location url.URL, domain, fence string) (*Reader, error) {
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var stored string
	if err := db.QueryRow("SELECT domain FROM archive_domain WHERE id=1").Scan(&stored); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if stored != domain {
		return nil, errors.Join(ErrDomainMismatch, db.Close())
	}
	return &Reader{db: db, fencePath: fence}, nil
}

func checkDistinctDatabases(userPath, systemPath string) error {
	system, err := os.Stat(systemPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	user, err := os.Stat(userPath)
	if err != nil {
		return err
	}
	if os.SameFile(user, system) {
		return errors.New("archive database files must be distinct")
	}
	return nil
}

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
	var filename string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&filename); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Store{Reader: &Reader{db: db, fencePath: filename + ".delivery.lock"}, root: root, domain: domain}, nil
}

const sourceFamilyExpr = `CASE WHEN instr(source_key,'#part')>0 THEN substr(source_key,1,instr(source_key,'#part')-1) ELSE source_key END`

func initialize(db *sql.DB, domain string) error {
	// Switching a fresh database into WAL can return BUSY without invoking
	// SQLite's busy handler when another connection is also opening it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var mode string
		err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode)
		if err == nil {
			if mode != "wal" {
				return fmt.Errorf("archive journal mode is %q, expected WAL", mode)
			}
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
		CREATE INDEX IF NOT EXISTS events_ingest_family ON events(space,` + sourceFamilyExpr + `);
        CREATE TABLE IF NOT EXISTS ingest_aliases(space TEXT NOT NULL,source_key TEXT NOT NULL,alias TEXT NOT NULL,PRIMARY KEY(space,source_key,alias));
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
			PRIMARY KEY(object_id,target_id));
		CREATE TABLE IF NOT EXISTS revocations(
			watermark_seq INTEGER PRIMARY KEY AUTOINCREMENT, space TEXT NOT NULL,
			target_event_id TEXT NOT NULL, source_instance TEXT NOT NULL DEFAULT '',
			source_key TEXT NOT NULL DEFAULT '', stage TEXT NOT NULL
				CHECK(stage IN ('blocked_read','online_purged','key_or_media_disposed','backup_expired')),
			reason TEXT NOT NULL, created_at TEXT NOT NULL);
		CREATE UNIQUE INDEX IF NOT EXISTS revocations_target ON revocations(space,target_event_id);
		CREATE TABLE IF NOT EXISTS event_meta(
			space TEXT NOT NULL, id TEXT NOT NULL, egress_rank INTEGER NOT NULL
				CHECK(typeof(egress_rank)='integer' AND egress_rank IN (0,1,2,3)),
			authority_rank INTEGER NOT NULL, corrects_version TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(space,id));`); err != nil {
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
