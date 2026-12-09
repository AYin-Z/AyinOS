// Package strata provides a local, immutable sensory event store.
package strata

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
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

// Reader exposes only the archive operations used for query and delivery.
type Reader struct {
	db        *sql.DB
	fencePath string // empty only for a frozen snapshot
}

type Store struct {
	*Reader
	root, domain string
}
type Record struct {
	Envelope Envelope
	Text     string
}

var uuid7 = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var hash = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var ErrConflict = errors.New("immutable event conflict")

func (s *Reader) Close() error { return s.db.Close() }
func validTime(v string) bool  { _, err := time.Parse(time.RFC3339Nano, v); return err == nil }
func (s *Store) Put(ctx context.Context, e Envelope, text string) error {
	if e.SchemaVersion != "1.0" || e.PrivacyTier == "" || !s.validEnvelope(e) {
		return errors.New("invalid envelope")
	}
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return s.put(ctx, e, body, text, nil)
}

func (s *Store) validEnvelope(e Envelope) bool {
	return e.SpaceID != "" && uuid7.MatchString(e.EventID) && strings.HasPrefix(e.EventType, "env."+s.domain+".") &&
		e.Source.Instance != "" && e.Source.Epoch >= 0 && e.Source.Key != "" && e.Source.Version != "" &&
		e.Modality != "" && e.Blobs != nil && validTime(e.OccurredAt) && validTime(e.ReceivedAt) && validTime(e.CommittedAt) &&
		(e.Span == nil || e.Span.Start != "" && e.Span.End != "")
}

func (s *Store) put(ctx context.Context, e Envelope, body []byte, text string, v2 *EnvelopeV2) error {
	if e.CorrectsVersion != "" {
		lock, err := s.deliveryLock(ctx, true)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.putTx(ctx, tx, e, body, text, v2); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) putTx(ctx context.Context, tx *sql.Tx, e Envelope, body []byte, text string, v2 *EnvelopeV2) error {
	var old []byte
	var oldText string
	err := tx.QueryRowContext(ctx, `SELECT body,text FROM events WHERE (space=? AND id=?) OR (instance=? AND epoch=? AND source_key=? AND version=?)`, e.SpaceID, e.EventID, e.Source.Instance, e.Source.Epoch, e.Source.Key, e.Source.Version).Scan(&old, &oldText)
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
		current, err := objectStatus(ctx, tx, b.ID, s.root)
		if err != nil {
			return err
		}
		if current.Receipt != b.Receipt || !slices.Equal(current.Replicas, b.Replicas) {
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
	if v2 != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_meta(space,id,egress_rank,authority_rank,corrects_version)
			VALUES (?,?,?,?,?)`, e.SpaceID, e.EventID, v2.EgressRank, v2.AuthorityRank, e.CorrectsVersion); err != nil {
			return err
		}
	}
	return nil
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

// Get looks up a legacy record by ID, retaining explicit reads of superseded
// versions for provenance. Use QueryActive for current records of either version.
func (s *Store) Get(ctx context.Context, space, id string) (Record, error) {
	return scan(s.db.QueryRowContext(ctx, `SELECT e.body,e.text FROM events e WHERE e.space=? AND e.id=?`+
		legacyEnvelope+notRevoked, space, id))
}
func (s *Store) Search(ctx context.Context, space, query string, limit int) ([]Record, error) {
	if limit <= 0 {
		return nil, errors.New("invalid limit")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.body,e.text FROM search f JOIN events e ON e.space=f.space AND e.id=f.id
		WHERE search MATCH ? AND e.space=?`+legacyEnvelope+activeEvent+` ORDER BY e.id LIMIT ?`, query, space, limit)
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

// Versions lists the unrevoked legacy history of a source.
func (s *Store) Versions(ctx context.Context, space, instance string, epoch int64, key string) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.body,e.text FROM events e WHERE e.space=? AND e.instance=? AND e.epoch=? AND e.source_key=?`+
		legacyEnvelope+notRevoked+` ORDER BY e.version,e.id`, space, instance, epoch, key)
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
	_, err := s.db.ExecContext(ctx, `INSERT INTO objects(id, receipt) VALUES (?, 'reference_received') ON CONFLICT(id) DO NOTHING`, id)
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
	_, err = s.db.ExecContext(ctx, `UPDATE objects SET receipt='local_durable' WHERE id=?`, id)
	return err
}
