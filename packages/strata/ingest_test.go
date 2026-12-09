package strata

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func input(key, body string) RawMemoryRecord {
	return RawMemoryRecord{SourceKind: "memos", SourceKey: key, Text: body, AuthorityRank: 40}
}
func staged(t *testing.T, records ...RawMemoryRecord) string {
	t.Helper()
	b, r := SanitizeBatch(records)
	path, _, err := WriteQuarantineBatch(t.TempDir(), "review", b, r)
	requireV2(t, err)
	return path
}
func TestSanitizationDecisions(t *testing.T) {
	base := input("first", "Orbit transfer ledger")
	b := base
	b.AuthorityRank = 80
	b.SourceKey = "second"
	b.CreatedAt = "2026-01-02T00:00:00Z"
	c := b
	c.SourceKey = "early"
	c.SourceKind = "public_doc"
	c.Text = " ORBIT   transfer ledger "
	c.CreatedAt = "2026-01-02T01:00:00+02:00"
	base.SourceKind = "wechat"
	other := base
	other.SpaceID = "project:orbit"
	batch, r := SanitizeBatch([]RawMemoryRecord{base, b, c, other})
	if r.Total != 4 || r.ExactDuplicates != 1 || r.NormalizedDuplicates != 1 || r.Kept != 2 || r.ByEgressRank[3] != 2 {
		t.Fatalf("%+v", r)
	}
	for _, record := range batch.Records {
		if record.SpaceID == "owner:personal" && (record.SourceKey != "early" || !reflect.DeepEqual(record.DuplicateKeys, []string{"first", "second"})) {
			t.Fatalf("%+v", record)
		}
	}
	for _, kind := range []string{"wechat", "magic_audio", "financial", "identity", "private_memo"} {
		row := input("kind", "planetary observations")
		row.SourceKind = kind
		row.Metadata = map[string]string{"tags": "shareable"}
		_, r := SanitizeBatch([]RawMemoryRecord{row})
		if r.ByEgressRank[3] != 1 {
			t.Fatal(kind)
		}
	}
	for _, marker := range []string{"medical diagnosis", "private chat", "身份证", "1234 0000 0000 9876", "#local-only", "social security", "诊断记录"} {
		row := input("marker", "lesson on "+marker)
		row.SourceKind = "public_doc"
		_, r := SanitizeBatch([]RawMemoryRecord{row})
		if r.ByEgressRank[3] != 1 {
			t.Fatal(marker)
		}
	}
	public := input("notice", "Public orbital catalog")
	public.Metadata = map[string]string{"shareable": "true"}
	private := input("work", "Unpublished observations")
	private.Metadata = map[string]string{"tags": "nonshareable"}
	batch, r = SanitizeBatch([]RawMemoryRecord{private, public})
	if r.ByEgressRank[0] != 1 || r.ByEgressRank[2] != 1 {
		t.Fatal(r)
	}
	for _, s := range []string{"", "    ", "星 轨 道", "{broken: dump", strings.Repeat("status: ok ", 10), "heartbeat", strings.Repeat("keepalive ", 3), "data\x00binary", strings.Repeat("A", 40000)} {
		b, r := SanitizeBatch([]RawMemoryRecord{input("rot", s)})
		if len(b.Records) != 0 || r.RotQuarantined != 1 || b.Quarantined[0].Reason == "" {
			t.Fatalf("missed rot of length %d", len(s))
		}
	}
	for _, space := range []string{"../owner", "system:ops", "external:news", "owner:personal\n"} {
		r := private
		r.SpaceID = space
		b, _ := SanitizeBatch([]RawMemoryRecord{r})
		if len(b.Quarantined) != 1 {
			t.Fatal(space)
		}
	}
}
func TestPrivateQuarantineAndTamper(t *testing.T) {
	token := "never" + "store" + "literal"
	row := input("safe", "Logbook sk-"+token+" ghp_"+token+" api_key="+token+" Bearer "+token+" api_key=Bearer "+token+" -----BEGIN PRIVATE KEY-----\n"+token+"\n-----END PRIVATE KEY-----")
	row.Text += ` {"api_key":"pre\"escaped` + token + `"}`
	row.Metadata = map[string]string{"password": token, "tag": "shareable"}
	b, r := SanitizeBatch([]RawMemoryRecord{row, input("rot", "x")})
	if r.Redacted != 1 || r.ByEgressRank[3] != 1 {
		t.Fatal(r)
	}
	dir := t.TempDir()
	if _, _, err := WriteQuarantineBatch(dir, "../escape", b, r); err == nil {
		t.Fatal("accepted traversal")
	}
	p, _, err := WriteQuarantineBatch(dir, "sample", b, r)
	requireV2(t, err)
	if _, _, err := WriteQuarantineBatch(dir, "sample", b, r); err == nil {
		t.Fatal("replaced reviewed batch")
	}
	entries, err := os.ReadDir(filepath.Dir(p))
	requireV2(t, err)
	if len(entries) != 5 {
		t.Fatal(entries)
	}
	for _, entry := range entries {
		file := filepath.Join(filepath.Dir(p), entry.Name())
		data, err := os.ReadFile(file)
		requireV2(t, err)
		info, err := entry.Info()
		requireV2(t, err)
		if info.Mode().Perm() != 0600 || strings.Contains(string(data), token) {
			t.Fatal(entry.Name())
		}
	}
	_, err = ReadQuarantineBatch(p)
	requireV2(t, err)
	requireV2(t, os.WriteFile(p, []byte("{}\n"), 0600))
	s := openV2TestStore(t, filepath.Join(t.TempDir(), "user.db"))
	cas := filepath.Join(t.TempDir(), "cas")
	if _, err := CommitQuarantineBatch(t.Context(), s, cas, p); err == nil {
		t.Fatal("accepted bad hash")
	}
	if _, err := os.Stat(cas); !os.IsNotExist(err) {
		t.Fatal("CAS touched before hash validation")
	}
}
func TestConcurrentChunkCommitCAS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.db")
	s := openV2TestStore(t, path)
	other := openV2TestStore(t, path)
	ctx := t.Context()
	row := input("multibyte", strings.Repeat("星", 8000)+"finish")
	p := staged(t, row)
	cas := t.TempDir()
	var wg sync.WaitGroup
	results := make(chan CommitStats, 2)
	for _, store := range []*Store{s, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stats, err := CommitQuarantineBatch(ctx, store, cas, p)
			if err != nil {
				t.Error(err)
			}
			results <- stats
		}()
	}
	wg.Wait()
	close(results)
	var added, skipped int
	for stats := range results {
		added += stats.Chunks
		skipped += stats.Skipped
	}
	if added != 2 || skipped != 1 {
		t.Fatal(added, skipped)
	}
	sum := digest([]byte(row.Text))
	obj := filepath.Join(cas, sum[:2], sum)
	blob, err := os.ReadFile(obj)
	requireV2(t, err)
	info, err := os.Stat(obj)
	requireV2(t, err)
	if string(blob) != row.Text || info.Mode().Perm() != 0600 {
		t.Fatal("CAS integrity")
	}
	records, err := s.QueryActive(ctx, QueryFilter{SpaceIDs: []string{"owner:personal"}, MaxEgressRank: 3, Limit: 10})
	requireV2(t, err)
	chunks := map[string]string{}
	for _, r := range records {
		if r.Envelope.SchemaVersion != "2.0" || r.Envelope.Blobs[0].ID != "sha256:"+sum {
			t.Fatal("invalid envelope")
		}
		chunks[r.Envelope.Source.Key] = r.Text
	}
	if chunks["multibyte#part1"]+chunks["multibyte#part2"] != row.Text {
		t.Fatal("invalid chunk provenance")
	}
	requireV2(t, os.WriteFile(obj, []byte("corrupt"), 0600))
	if _, err := CommitQuarantineBatch(ctx, s, cas, p); err == nil {
		t.Fatal("accepted corrupt existing CAS")
	}
	_, err = s.Revoke(ctx, records[0].Envelope.SpaceID, records[0].Envelope.EventID, "retracted")
	requireV2(t, err)
	stats, err := CommitQuarantineBatch(ctx, s, cas, staged(t, input("multibyte", "A new short edition")))
	requireV2(t, err)
	if stats.ByReason["revoked"] != 1 {
		t.Fatal(stats)
	}
}
func TestProtectedLineagesLakeAndEval(t *testing.T) {
	ctx := t.Context()
	s := openV2TestStore(t, filepath.Join(t.TempDir(), "user.db"))
	cas := t.TempDir()
	a := input("a", "Orion first itinerary")
	b := a
	b.SourceKey = "b"
	a.AuthorityRank = 50
	p := staged(t, a, b, input("deleted", "Orion cancelled itinerary"))
	stats, err := CommitQuarantineBatch(ctx, s, cas, p)
	requireV2(t, err)
	if stats.Committed != 2 {
		t.Fatal(stats)
	}
	records, err := s.QueryActive(ctx, QueryFilter{SpaceIDs: []string{"owner:personal"}, Query: "Orion", MaxEgressRank: 3, Limit: 10})
	requireV2(t, err)
	var old EnvelopeV2
	for _, r := range records {
		if r.Envelope.Source.Key == "deleted" {
			_, err = s.Revoke(ctx, r.Envelope.SpaceID, r.Envelope.EventID, "withdraw")
			requireV2(t, err)
		} else {
			old = r.Envelope
		}
	}
	corrected := old
	corrected.EventID = v2Envelope(999, "unused").EventID
	corrected.CorrectsVersion = old.Source.Version
	corrected.Source.Version = "second"
	corrected.AuthorityRank = 100
	requireV2(t, s.PutV2(ctx, corrected, "Orion corrected itinerary"))
	stats, err = CommitQuarantineBatch(ctx, s, cas, staged(t, b, input("deleted", "Orion replacement itinerary")))
	requireV2(t, err)
	if stats.ByReason["protected_head"] != 1 || stats.ByReason["revoked"] != 1 {
		t.Fatal(stats)
	}
	high := v2Envelope(100, "other")
	high.AuthorityRank = 80
	requireV2(t, s.PutV2(ctx, high, "Unrelated observation"))
	stats, err = CommitQuarantineBatch(ctx, s, cas, staged(t, input("other", "Changed observation")))
	requireV2(t, err)
	if stats.ByReason["protected_head"] != 1 {
		t.Fatal(stats)
	}
	dir := t.TempDir()
	var prev string
	for i := 0; i < 2; i++ {
		path, err := ExportLakeManifest(ctx, s, dir)
		requireV2(t, err)
		raw, err := os.ReadFile(path)
		requireV2(t, err)
		var m lakeManifest
		requireV2(t, json.Unmarshal(raw, &m))
		data, err := os.ReadFile(filepath.Join(dir, m.Snapshot))
		requireV2(t, err)
		if m.RecordCount != 2 || m.SHA256 != digest(data) || i > 0 && m.SHA256 != prev || !strings.Contains(m.DuckDBSQLHint, m.Snapshot) || !validTime(m.ExportedAt) || strings.Contains(string(data), "cancelled") || strings.Contains(string(data), "first itinerary") {
			t.Fatal(m)
		}
		prev = m.SHA256
	}
	cases := []GoldenEvalCase{{ID: "override", SpaceID: old.SpaceID, Query: "Orion", MaxEgressRank: 3, ExpectedKeys: []string{"a"}, ForbiddenKeys: []string{"a@" + old.Source.Version, "deleted"}, MustMatchText: "corrected itinerary"}}
	report, err := EvalGoldenSet(ctx, s.Reader, cases)
	requireV2(t, err)
	if report.RecallAt5 != 1 || report.MRR != 1 || report.ZeroGhostPassRate != 1 || report.CorrectionOverridePassRate != 1 {
		t.Fatal(report)
	}
	_, err = s.Revoke(ctx, old.SpaceID, corrected.EventID, "withdraw after correction")
	requireV2(t, err)
	stats, err = CommitQuarantineBatch(ctx, s, cas, staged(t, b))
	requireV2(t, err)
	if stats.ByReason["revoked"] != 1 {
		t.Fatal(stats)
	}
}
func TestEvalTailAndTextOnWrongKey(t *testing.T) {
	s := openV2TestStore(t, filepath.Join(t.TempDir(), "user.db"))
	for i := 1; i <= 6; i++ {
		e := v2Envelope(i, fmt.Sprint(i))
		requireV2(t, s.PutV2(t.Context(), e, "orbital marker "+fmt.Sprint(i)))
	}
	c := GoldenEvalCase{ID: "tail", SpaceID: "owner:personal", Query: "orbital", MaxEgressRank: 3, ExpectedKeys: []string{"6"}, ForbiddenKeys: []string{"6"}, MustMatchText: "marker 1"}
	report, err := EvalGoldenSet(t.Context(), s.Reader, []GoldenEvalCase{c})
	requireV2(t, err)
	if report.MRR != 1.0/6 || report.RecallAt5 != 0 || report.Cases[0].MatchedText || report.ZeroGhostPassRate != 0 || report.CorrectionOverridePassRate != 0 {
		t.Fatal(report)
	}
}

func TestPartialChunkFailureCanRetry(t *testing.T) {
	ctx := t.Context()
	s := openV2TestStore(t, filepath.Join(t.TempDir(), "user.db"))
	cas := t.TempDir()
	p := staged(t, input("large", strings.Repeat("木", MaxChunkRunes+1)))
	_, err := s.db.Exec(`CREATE TRIGGER fail_second BEFORE INSERT ON events WHEN new.source_key='large#part2' BEGIN SELECT RAISE(ABORT,'fixture interruption'); END`)
	requireV2(t, err)
	if _, err := CommitQuarantineBatch(ctx, s, cas, p); err == nil {
		t.Fatal("expected interrupted commit")
	}
	var count int
	requireV2(t, s.db.QueryRow("SELECT count(*) FROM events").Scan(&count))
	if count != 0 {
		t.Fatal("partial chunks published")
	}
	_, err = s.db.Exec("DROP TRIGGER fail_second")
	requireV2(t, err)
	stats, err := CommitQuarantineBatch(ctx, s, cas, p)
	requireV2(t, err)
	if stats.Chunks != 2 {
		t.Fatal(stats)
	}
}
