package strata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type CommitStats struct {
	Committed int            `json:"committed"`
	Chunks    int            `json:"chunks"`
	Skipped   int            `json:"skipped"`
	ByReason  map[string]int `json:"by_reason"`
}

// Read and hash the same bytes that are parsed. No batch data reaches CAS or
// SQLite until the digest and every record have passed validation.
func ReadQuarantineBatch(path string) ([]SanitizedRecord, error) {
	sum, err := os.ReadFile(path + ".sha256")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(sum)) != digest(data) {
		return nil, errors.New("quarantine checksum mismatch")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var records []SanitizedRecord
	for {
		var r SanitizedRecord
		if err := dec.Decode(&r); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		if rejectReason(r.RawMemoryRecord, r.EgressRank) != "" || !validEgressRank(r.EgressRank) || r.EgressRank == 1 || r.EgressRank < privacy(r.RawMemoryRecord) || redact(r.Text) != r.Text || strings.TrimSpace(r.Text) == "" {
			return nil, errors.New("invalid sanitized record")
		}
		for k, v := range r.Metadata {
			if k != "shareable" || v != "true" {
				return nil, errors.New("unexpected staged metadata")
			}
		}
		for _, key := range r.DuplicateKeys {
			if !sourceKey.MatchString(key) || redact(key) != key {
				return nil, errors.New("invalid deduplication key")
			}
		}
		records = append(records, r)
	}
	return records, nil
}

// Publish verified bytes without replacing another publisher's inode.
func putCAS(root, sum string, data []byte) error {
	dir := filepath.Join(root, sum[:2])
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	shard, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer shard.Close()
	// Independent archives can share a CAS root. Serialize existence check and
	// rename in this shard so an immutable object is never replaced on retry.
	if err := syscall.Flock(int(shard.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	path := filepath.Join(dir, sum)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		f, err := os.CreateTemp(dir, ".cas-")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		if _, err = f.Write(data); err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		if err = os.Rename(f.Name(), path); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return errors.New("unsafe CAS object")
	}
	_, matches, err := verifyFile(path, "sha256:"+sum)
	if err != nil {
		return err
	}
	if !matches {
		return errors.New("CAS checksum mismatch")
	}
	if err := shard.Sync(); err != nil {
		return err
	}
	return syncDir(root)
}

func CommitQuarantineBatch(ctx context.Context, store *Store, casDir, batchPath string) (CommitStats, error) {
	stats := CommitStats{ByReason: map[string]int{}}
	if store == nil || store.domain != "user" || casDir == "" {
		return stats, errors.New("user archive and CAS directory required")
	}
	records, err := ReadQuarantineBatch(batchPath)
	if err != nil {
		return stats, err
	}
	for _, r := range records {
		chunks, reason, err := commitSource(ctx, store, casDir, r)
		if err != nil {
			return stats, err
		}
		if reason != "" {
			stats.Skipped++
			stats.ByReason[reason]++
		} else {
			stats.Committed++
			stats.Chunks += chunks
		}
	}
	return stats, nil
}

func sourceEventID(r SanitizedRecord, key, version string) string {
	// UUIDv7 time prefix reflects source time. The remaining bits identify this
	// immutable version even on an empty-archive replay.
	t, err := time.Parse(time.RFC3339Nano, r.CreatedAt)
	var millis int64
	if err == nil {
		millis = t.UnixMilli()
	}
	tail := digest([]byte(strings.Join([]string{r.SpaceID, r.SourceKind, key, version}, "\x00")))
	stamp := fmt.Sprintf("%012x", millis&0xffffffffffff)
	return stamp[:8] + "-" + stamp[8:] + "-7" + tail[:3] + "-8" + tail[3:6] + "-" + tail[6:18]
}

func commitSource(ctx context.Context, s *Store, casDir string, r SanitizedRecord) (int, string, error) {
	// Open configures BEGIN IMMEDIATE. A correction, revoke or second importer
	// cannot slip between the lineage check and the final chunk insertion.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()
	data := []byte(r.Text)
	sum := digest(data)
	blobID := "sha256:" + sum
	version := digest([]byte(r.SpaceID + "\x00" + sum))
	runes := []rune(r.Text)
	n := (len(runes) + MaxChunkRunes - 1) / MaxChunkRunes
	keys := make([]string, n)
	ids := make([]string, n)
	for i := range keys {
		keys[i] = r.SourceKey
		if n > 1 {
			keys[i] = fmt.Sprintf("%s#part%d", r.SourceKey, i+1)
		}
		ids[i] = sourceEventID(r, keys[i], version)
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return 0, "", err
	}
	// Remember both directions, including a newly encountered alias of a
	// protected source. Later batches may contain just one end of the edge.
	for _, alias := range r.DuplicateKeys {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO ingest_aliases(space,source_key,alias) VALUES(?,?,?),(?,?,?)`, r.SpaceID, r.SourceKey, alias, r.SpaceID, alias, r.SourceKey); err != nil {
			return 0, "", err
		}
	}
	const withFamily = `WITH RECURSIVE family(key) AS (VALUES(?) UNION SELECT a.alias FROM ingest_aliases a JOIN family f ON a.source_key=f.key WHERE a.space=?) `
	const family = `(SELECT key FROM family)`
	var revoked bool
	err = tx.QueryRowContext(ctx, withFamily+`SELECT EXISTS(SELECT 1 FROM revocations r WHERE space=? AND
 (target_event_id IN (SELECT value FROM json_each(?)) OR `+sourceFamilyExpr+` IN `+family+` OR EXISTS
 (SELECT 1 FROM events e WHERE e.space=r.space AND e.id=r.target_event_id AND `+sourceFamilyExpr+` IN `+family+`)))`, r.SourceKey, r.SpaceID, r.SpaceID, string(idsJSON)).Scan(&revoked)
	if err != nil {
		return 0, "", err
	}
	if revoked {
		return 0, "revoked", tx.Commit()
	}
	rows, err := tx.QueryContext(ctx, withFamily+`SELECT e.id,coalesce(m.authority_rank,?),coalesce(m.corrects_version,json_extract(CAST(e.body AS TEXT),'$.corrects_version'),''),coalesce(m.egress_rank,3)
 FROM events e LEFT JOIN event_meta m ON e.space=m.space AND e.id=m.id WHERE e.space=? AND `+sourceFamilyExpr+` IN `+family+activeEvent, r.SourceKey, r.SpaceID, LegacyAuthorityRank, r.SpaceID)
	if err != nil {
		return 0, "", err
	}
	count := 0
	reason := ""
	for rows.Next() {
		var id, correction string
		var authority, egress int
		if err := rows.Scan(&id, &authority, &correction, &egress); err != nil {
			rows.Close()
			return 0, "", err
		}
		count++
		if correction != "" || authority > r.AuthorityRank || authority == 100 {
			reason = "protected_head"
		} else if reason == "" && (!slices.Contains(ids, id) || egress != r.EgressRank || authority != r.AuthorityRank) {
			reason = "source_conflict"
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, "", err
	}
	if reason != "" {
		return 0, reason, tx.Commit()
	}
	if err := putCAS(casDir, sum, data); err != nil {
		return 0, "", err
	}
	if count == n {
		return 0, "already_committed", tx.Commit()
	}
	if count != 0 {
		return 0, "", errors.New("incomplete source lineage")
	}
	// The sharded lake is a separate object store. Do not claim a verified
	// replica or a durable original in the hot store's flat CAS.
	_, err = tx.ExecContext(ctx, `INSERT INTO objects(id,receipt) VALUES(?,'bytes_verified') ON CONFLICT(id) DO UPDATE SET receipt='bytes_verified' WHERE receipt='reference_received'`, blobID)
	if err != nil {
		return 0, "", err
	}
	blob, err := objectStatus(ctx, tx, blobID, s.root)
	if err != nil {
		return 0, "", err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	occurred := r.CreatedAt
	if occurred == "" {
		occurred = now
	}
	for i, key := range keys {
		chunk := string(runes[i*MaxChunkRunes : min((i+1)*MaxChunkRunes, len(runes))])
		e := EnvelopeV2{SchemaVersion: "2.0", SpaceID: r.SpaceID, EventID: ids[i], EventType: "env.user.memory", Source: Source{Instance: r.SourceKind, Key: key, Version: version}, OccurredAt: occurred, ReceivedAt: now, CommittedAt: now, EgressRank: r.EgressRank, AuthorityRank: r.AuthorityRank, MemoryLayer: "raw_event", Modality: "text", Blobs: []Blob{blob}}
		common, body, err := s.encodeV2(&e, chunk)
		if err != nil {
			return 0, "", err
		}
		if err := s.putTx(ctx, tx, common, body, chunk, &e); err != nil {
			return 0, "", err
		}
	}
	return n, "", tx.Commit()
}

type lakeManifest struct {
	SchemaVersion string `json:"schema_version"`
	RecordCount   int    `json:"record_count"`
	SHA256        string `json:"sha256"`
	ExportedAt    string `json:"exported_at"`
	Snapshot      string `json:"snapshot"`
	DuckDBSQLHint string `json:"duckdb_sql_hint"`
}

func ExportLakeManifest(ctx context.Context, store *Store, dir string) (string, error) {
	if store == nil || store.domain != "user" {
		return "", errors.New("user archive required")
	}
	return store.Reader.ExportLakeManifest(ctx, dir)
}
func (r *Reader) ExportLakeManifest(ctx context.Context, dir string) (string, error) {
	if dir == "" {
		return "", errors.New("lake directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	// Hold through publication so a correction or revocation that committed
	// before the manifest switch cannot be missed by the new generation.
	if r.fencePath != "" {
		lock, err := r.deliveryLock(ctx, true)
		if err != nil {
			return "", err
		}
		defer lock.Close()
	}
	rows, err := r.db.QueryContext(ctx, `SELECT e.body,e.text FROM events e WHERE 1=1`+activeEvent+` ORDER BY e.space,e.id`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	f, err := os.CreateTemp(dir, ".snapshot-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	enc := json.NewEncoder(io.MultiWriter(f, h))
	count := 0
	for rows.Next() {
		var row struct {
			Envelope json.RawMessage `json:"envelope"`
			Text     string          `json:"text"`
		}
		var body []byte
		if err := rows.Scan(&body, &row.Text); err != nil {
			return "", err
		}
		row.Envelope = body
		if err := enc.Encode(row); err != nil {
			return "", err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	name := "snapshot-" + sum + ".jsonl"
	if err := os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return "", err
	}
	if err := syncDir(dir); err != nil {
		return "", err
	}
	manifest := lakeManifest{"1.0", count, sum, time.Now().UTC().Format(time.RFC3339Nano), name, "SELECT * FROM read_ndjson_auto('" + name + "');"}
	file, err := os.CreateTemp(dir, ".manifest-")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(manifest)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "manifest.json")
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return path, syncDir(dir)
}

type GoldenEvalCase struct {
	ID            string   `json:"id"`
	SpaceID       string   `json:"space_id"`
	MaxEgressRank int      `json:"max_egress_rank"`
	Query         string   `json:"query"`
	ExpectedKeys  []string `json:"expected_keys"`
	ForbiddenKeys []string `json:"forbidden_keys"`
	MustMatchText string   `json:"must_match_text"`
}
type CaseDiagnostic struct {
	ID             string   `json:"id"`
	Returned       []string `json:"returned"`
	ForbiddenHits  []string `json:"forbidden_hits"`
	RecallAt5      float64  `json:"recall_at_5"`
	ReciprocalRank float64  `json:"reciprocal_rank"`
	MatchedText    bool     `json:"matched_text"`
}
type EvalReport struct {
	TotalCases                 int              `json:"total_cases"`
	RecallAt5                  float64          `json:"recall_at_5"`
	MRR                        float64          `json:"mrr"`
	ZeroGhostPassRate          float64          `json:"zero_ghost_pass_rate"`
	CorrectionOverridePassRate float64          `json:"correction_override_pass_rate"`
	RetrievalCases             int              `json:"retrieval_cases"`
	GhostCases                 int              `json:"ghost_cases"`
	CorrectionCases            int              `json:"correction_cases"`
	Cases                      []CaseDiagnostic `json:"cases"`
}

// Keys can select a source key, a source key@version, or an event UUID. Only
// cases with the respective assertion contribute to its metric's denominator.
func EvalGoldenSet(ctx context.Context, r *Reader, cases []GoldenEvalCase) (EvalReport, error) {
	report := EvalReport{TotalCases: len(cases)}
	if r == nil || len(cases) == 0 {
		return report, errors.New("reader and golden cases required")
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if c.ID == "" || seen[c.ID] || !userSpace.MatchString(c.SpaceID) || strings.TrimSpace(c.Query) == "" || len(c.ExpectedKeys)+len(c.ForbiddenKeys) == 0 {
			return report, errors.New("incomplete or duplicate golden case")
		}
		seen[c.ID] = true
		filter := QueryFilter{SpaceIDs: []string{c.SpaceID}, MaxEgressRank: c.MaxEgressRank, Query: c.Query, Limit: math.MaxInt}
		d := CaseDiagnostic{ID: c.ID, Returned: []string{}}
		hit := map[string]bool{}
		pos := 0
		err := r.visitActive(ctx, filter, func(rec RecordV2) error {
			pos++
			e := rec.Envelope
			qualified := e.Source.Key + "@" + e.Source.Version
			if pos <= 5 {
				d.Returned = append(d.Returned, qualified)
			}
			matches := func(k string) bool { return k == e.EventID || k == e.Source.Key || k == qualified }
			for _, k := range c.ForbiddenKeys {
				if matches(k) {
					d.ForbiddenHits = append(d.ForbiddenHits, k)
				}
			}
			for _, k := range c.ExpectedKeys {
				if matches(k) {
					if pos <= 5 {
						hit[k] = true
					}
					if d.ReciprocalRank == 0 {
						d.ReciprocalRank = 1 / float64(pos)
					}
					if c.MustMatchText != "" && strings.Contains(rec.Text, c.MustMatchText) {
						d.MatchedText = true
					}
				}
			}
			return nil
		})
		if err != nil {
			return report, err
		}
		if len(c.ExpectedKeys) > 0 {
			d.RecallAt5 = float64(len(hit)) / float64(len(c.ExpectedKeys))
			report.RetrievalCases++
			report.RecallAt5 += d.RecallAt5
			report.MRR += d.ReciprocalRank
		}
		if len(c.ForbiddenKeys) > 0 {
			report.GhostCases++
			if len(d.ForbiddenHits) == 0 {
				report.ZeroGhostPassRate++
			}
		}
		if c.MustMatchText != "" {
			report.CorrectionCases++
			if d.MatchedText && len(d.ForbiddenHits) == 0 {
				report.CorrectionOverridePassRate++
			}
		}
		report.Cases = append(report.Cases, d)
	}
	report.RecallAt5 /= float64(max(1, report.RetrievalCases))
	report.MRR /= float64(max(1, report.RetrievalCases))
	report.ZeroGhostPassRate /= float64(max(1, report.GhostCases))
	report.CorrectionOverridePassRate /= float64(max(1, report.CorrectionCases))
	return report, nil
}
