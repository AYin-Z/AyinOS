// Package strata provides a local, immutable sensory event store.
package strata

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Source struct {
	Instance string `json:"source_instance"`
	Epoch    int64  `json:"reset_epoch"`
	Key      string `json:"source_key"`
	Version  string `json:"source_version"`
}
type Replica struct {
	Location      string `json:"location_ref"`
	FailureDomain string `json:"failure_domain"`
	VerifiedAt    string `json:"verified_at"`
}
type Blob struct {
	ID       string    `json:"blob_id"`
	Checksum string    `json:"checksum"`
	Receipt  string    `json:"receipt_level"`
	Replicas []Replica `json:"replicas"`
}
type Span struct {
	Start string `json:"start"`
	End   string `json:"end"`
}
type Envelope struct {
	SchemaVersion   string `json:"schema_version"`
	SpaceID         string `json:"space_id"`
	EventID         string `json:"event_id"`
	EventType       string `json:"event_type"`
	Source          Source `json:"source"`
	OccurredAt      string `json:"occurred_at"`
	ReceivedAt      string `json:"received_at"`
	CommittedAt     string `json:"committed_at"`
	PrivacyTier     string `json:"privacy_tier"`
	Modality        string `json:"modality"`
	Span            *Span  `json:"span,omitempty"`
	Blobs           []Blob `json:"blobs"`
	CorrectsVersion string `json:"corrects_version,omitempty"`
}
type Store struct {
	db           *sql.DB
	root, domain string
}
type Record struct {
	Envelope Envelope
	Text     string
}

var uuid7 = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var hash = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var ErrConflict = errors.New("immutable event conflict")

func Open(path, root, domain string) (*Store, error) {
	if path == "" || path == ":memory:" || root == "" || (domain != "user" && domain != "system") {
		return nil, errors.New("persistent database, object directory and domain required")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; CREATE TABLE IF NOT EXISTS metadata(domain TEXT NOT NULL); CREATE TABLE IF NOT EXISTS events(space TEXT NOT NULL,id TEXT NOT NULL,instance TEXT NOT NULL,epoch INTEGER NOT NULL,source_key TEXT NOT NULL,version TEXT NOT NULL,body BLOB NOT NULL,text TEXT NOT NULL,PRIMARY KEY(space,id),UNIQUE(instance,epoch,source_key,version)); CREATE VIRTUAL TABLE IF NOT EXISTS search USING fts5(space UNINDEXED,id UNINDEXED,text); CREATE TABLE IF NOT EXISTS objects(id TEXT PRIMARY KEY,receipt TEXT NOT NULL,replicas BLOB NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	var old string
	err = db.QueryRow("SELECT domain FROM metadata LIMIT 1").Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = db.Exec("INSERT INTO metadata VALUES (?)", domain)
	} else if err == nil && old != domain {
		err = errors.New("database domain mismatch")
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db, root, domain}, nil
}
func (s *Store) Close() error { return s.db.Close() }
func validTime(v string) bool { _, err := time.Parse(time.RFC3339Nano, v); return err == nil }
func (s *Store) Put(ctx context.Context, e Envelope, text string) error {
	if e.SchemaVersion != "1.0" || e.SpaceID == "" || !uuid7.MatchString(e.EventID) || !strings.HasPrefix(e.EventType, "env."+s.domain+".") || e.Source.Instance == "" || e.Source.Epoch < 0 || e.Source.Key == "" || e.Source.Version == "" || e.PrivacyTier == "" || e.Modality == "" || e.Blobs == nil || !validTime(e.OccurredAt) || !validTime(e.ReceivedAt) || !validTime(e.CommittedAt) || (e.Span != nil && (e.Span.Start == "" || e.Span.End == "")) {
		return errors.New("invalid envelope")
	}
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old []byte
	var oldText string
	err = tx.QueryRowContext(ctx, `SELECT body,text FROM events WHERE (space=? AND id=?) OR (instance=? AND epoch=? AND source_key=? AND version=?)`, e.SpaceID, e.EventID, e.Source.Instance, e.Source.Epoch, e.Source.Key, e.Source.Version).Scan(&old, &oldText)
	if err == nil {
		if string(old) == string(body) && oldText == text {
			return nil
		}
		return ErrConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if e.CorrectsVersion != "" {
		var n int
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE space=? AND instance=? AND epoch=? AND source_key=? AND version=?`, e.SpaceID, e.Source.Instance, e.Source.Epoch, e.Source.Key, e.CorrectsVersion).Scan(&n)
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("correction target missing")
		}
	}
	for _, b := range e.Blobs {
		if b.ID != b.Checksum || !hash.MatchString(b.ID) || b.Replicas == nil {
			return errors.New("invalid object")
		}
		var receipt string
		var replicas []byte
		err = tx.QueryRowContext(ctx, "SELECT receipt,replicas FROM objects WHERE id=?", b.ID).Scan(&receipt, &replicas)
		if err != nil {
			return err
		}
		want, _ := json.Marshal(b.Replicas)
		if receipt != b.Receipt || string(replicas) != string(want) {
			return errors.New("receipt lacks evidence")
		}
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO events VALUES (?,?,?,?,?,?,?,?)", e.SpaceID, e.EventID, e.Source.Instance, e.Source.Epoch, e.Source.Key, e.Source.Version, body, text)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO search VALUES (?,?,?)", e.SpaceID, e.EventID, text)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func scan(row interface{ Scan(...any) error }) (Record, error) {
	var r Record
	var b []byte
	err := row.Scan(&b, &r.Text)
	if err == nil {
		err = json.Unmarshal(b, &r.Envelope)
	}
	return r, err
}
func (s *Store) Get(ctx context.Context, space, id string) (Record, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT body,text FROM events WHERE space=? AND id=?", space, id))
}
func (s *Store) Search(ctx context.Context, space, query string, limit int) ([]Record, error) {
	if limit <= 0 {
		return nil, errors.New("invalid limit")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.body,e.text FROM search f JOIN events e ON e.space=f.space AND e.id=f.id WHERE search MATCH ? AND e.space=? ORDER BY e.id LIMIT ?`, query, space, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Record
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}
func (s *Store) Versions(ctx context.Context, space, instance string, epoch int64, key string) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT body,text FROM events WHERE space=? AND instance=? AND epoch=? AND source_key=? ORDER BY version,id`, space, instance, epoch, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Record
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}
func (s *Store) Reference(ctx context.Context, id string) error {
	if !hash.MatchString(id) {
		return errors.New("invalid digest")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO objects VALUES (?, 'reference_received', '[]') ON CONFLICT(id) DO NOTHING`, id)
	return err
}

// VerifyBytes records that supplied bytes match the reference without claiming
// that the bytes have been retained on durable storage.
func (s *Store) VerifyBytes(ctx context.Context, id string, data []byte) error {
	sum := sha256.Sum256(data)
	if id != "sha256:"+hex.EncodeToString(sum[:]) {
		return errors.New("checksum mismatch")
	}
	if err := s.Reference(ctx, id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE objects SET receipt='bytes_verified' WHERE id=? AND receipt='reference_received'`, id)
	return err
}
func (s *Store) PutOriginal(ctx context.Context, id string, data []byte) error {
	sum := sha256.Sum256(data)
	if id != "sha256:"+hex.EncodeToString(sum[:]) {
		return errors.New("checksum mismatch")
	}
	if err := s.Reference(ctx, id); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.root, ".object-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, filepath.Join(s.root, id[7:])); err != nil {
		return err
	}
	dir, err := os.Open(s.root)
	if err != nil {
		return err
	}
	err = dir.Sync()
	if e := dir.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE objects SET receipt='local_durable' WHERE id=? AND receipt!='independent_replica_verified'`, id)
	return err
}

// VerifyReplica checks the actual replica bytes; different paths alone do not
// establish independence, so the caller supplies both failure domains.
func (s *Store) VerifyReplica(ctx context.Context, id, path, localDomain, replicaDomain string) error {
	if localDomain == "" || replicaDomain == "" || localDomain == replicaDomain || path == "" {
		return errors.New("distinct failure domains required")
	}
	b, err := s.Status(ctx, id)
	if err != nil {
		return err
	}
	if b.Receipt != "local_durable" && b.Receipt != "independent_replica_verified" {
		return errors.New("local durable original required")
	}
	localInfo, err := os.Stat(filepath.Join(s.root, id[7:]))
	if err != nil {
		return err
	}
	replicaInfo, err := os.Stat(path)
	if err != nil {
		return err
	}
	if os.SameFile(localInfo, replicaInfo) {
		return errors.New("replica is the local original")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if id != "sha256:"+hex.EncodeToString(sum[:]) {
		return errors.New("replica checksum mismatch")
	}
	b.Replicas = append(b.Replicas, Replica{Location: path, FailureDomain: replicaDomain, VerifiedAt: time.Now().UTC().Format(time.RFC3339Nano)})
	replicas, err := json.Marshal(b.Replicas)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE objects SET receipt='independent_replica_verified',replicas=? WHERE id=?`, replicas, id)
	return err
}
func (s *Store) Status(ctx context.Context, id string) (Blob, error) {
	var b Blob
	var replicas []byte
	b.ID = id
	b.Checksum = id
	err := s.db.QueryRowContext(ctx, "SELECT receipt,replicas FROM objects WHERE id=?", id).Scan(&b.Receipt, &replicas)
	if err != nil {
		return b, err
	}
	if err = json.Unmarshal(replicas, &b.Replicas); err != nil {
		return b, err
	}
	if b.Receipt == "local_durable" || b.Receipt == "independent_replica_verified" {
		data, err := os.ReadFile(filepath.Join(s.root, id[7:]))
		if err != nil {
			return b, fmt.Errorf("original unavailable: %w", err)
		}
		sum := sha256.Sum256(data)
		if id != "sha256:"+hex.EncodeToString(sum[:]) {
			return b, errors.New("original corrupt")
		}
	}
	return b, nil
}
