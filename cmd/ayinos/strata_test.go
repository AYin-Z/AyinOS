package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ayinos/strata"
)

func runStrata(t *testing.T, args ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := run(append([]string{"strata"}, args...), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func TestStrataSmokePipeline(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "archive")
	source := filepath.Join(dir, "raw.json")
	rows := []strata.RawMemoryRecord{
		{SourceKind: "memos", SourceKey: "catalog", SpaceID: "eval:orbit", Text: "Synthetic orbit catalog"},
		{SourceKind: "private_memo", SourceKey: "private", SpaceID: "eval:orbit", Text: "Synthetic hidden observatory"},
		{SourceKind: "memos", SourceKey: "remote", SpaceID: "eval:remote", Text: "Synthetic remote beacon"},
		{SourceKind: "memos", SourceKey: "withdrawn", SpaceID: "eval:orbit", Text: "Synthetic withdrawn capsule"},
	}
	body, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, body, 0600); err != nil {
		t.Fatal(err)
	}
	raw := runStrata(t, "sanitize", "--source", source, "--quarantine-dir", filepath.Join(dir, "quarantine"), "--batch-id", "fixture")
	var summary struct {
		Batch string
		Kept  int
	}
	if err := json.Unmarshal(raw, &summary); err != nil || summary.Kept != 4 {
		t.Fatalf("%s: %v", raw, err)
	}
	raw = runStrata(t, "commit", "--data-dir", data, "--cas-dir", filepath.Join(dir, "cas"), "--batch", summary.Batch)
	var stats strata.CommitStats
	if err := json.Unmarshal(raw, &stats); err != nil || stats.Committed != 4 {
		t.Fatalf("%s: %v", raw, err)
	}
	raw = runStrata(t, "search", "--data-dir", data, "--space", "eval:orbit", "--max-rank", "2", "--query", "catalog", "--limit", "1")
	var found []strata.RecordV2
	if err := json.Unmarshal(raw, &found); err != nil || len(found) != 1 || found[0].Envelope.Source.Key != "catalog" {
		t.Fatalf("%s: %v", raw, err)
	}
	s, err := strata.Open(filepath.Join(data, "strata-user.db"), filepath.Join(data, "cas-user"), "user")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	hits, err := s.QueryActive(ctx, strata.QueryFilter{SpaceIDs: []string{"eval:orbit"}, MaxEgressRank: 3, Query: "capsule", Limit: 1})
	if err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	if _, err = s.Revoke(ctx, "eval:orbit", hits[0].Envelope.EventID, "synthetic withdrawal"); err != nil {
		t.Fatal(err)
	}
	e := found[0].Envelope
	e.EventID = "00000000-0000-7000-8000-000000000001"
	e.Source.Key = "route"
	e.Source.Version = "first"
	e.Blobs = []strata.Blob{}
	if err := s.PutV2(ctx, e, "Original itinerary via orange quay"); err != nil {
		t.Fatal(err)
	}
	e.EventID = "00000000-0000-7000-8000-000000000002"
	e.Source.Version = "second"
	e.CorrectsVersion = "first"
	e.AuthorityRank = 100
	if err := s.PutV2(ctx, e, "Updated itinerary via violet harbor"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	runStrata(t, "export-lake", "--data-dir", data, "--lake-dir", filepath.Join(dir, "lake"))
	manifest, err := os.ReadFile(filepath.Join(dir, "lake", "manifest.json"))
	if err != nil || !strings.Contains(string(manifest), `"record_count":4`) {
		t.Fatal(string(manifest), err)
	}
	raw = runStrata(t, "eval", "--data-dir", data, "--dataset", "../../tests/baselines/strata-eval-smoke.jsonl")
	var report strata.EvalReport
	if err := json.Unmarshal(raw, &report); err != nil || report.TotalCases != 5 || report.MRR != 1 || report.RecallAt5 != 1 || report.CorrectionOverridePassRate != 1 || report.ZeroGhostPassRate != 1 {
		t.Fatalf("%s: %v", raw, err)
	}
	if b := runStrata(t, "--help"); !bytes.Contains(b, []byte("export-lake")) {
		t.Fatal(string(b))
	}
}

func TestStrataSQLiteReadOnlyAndInactiveLineages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy sqlite.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE memories(id TEXT,memory TEXT,status TEXT);
 INSERT INTO memories VALUES('good','Recorded synthetic star chart','activated'),('dead','Original synthetic chart','activated'),('dead','Archived synthetic chart','deleted');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw := runStrata(t, "sanitize", "--source", path, "--quarantine-dir", dir, "--batch-id", "sqlite")
	var r strata.SanitizeReport
	if err := json.Unmarshal(raw, &r); err != nil || r.Total != 3 || r.Kept != 1 || r.Quarantined != 2 {
		t.Fatalf("%s: %v", raw, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("source changed", err)
	}
	for _, suffix := range []string{"-wal", "-journal", "-shm"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Fatal("unexpected SQLite sidecar", suffix)
		}
	}
}
