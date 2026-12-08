package lens

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var auditDay = time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

func auditFixture(id string, verdict LessonVerdict) EvolutionAudit {
	return EvolutionAudit{EvolutionID: id, MatterID: "m-" + id, Ring: AuditRing2, SpaceID: "team-a", Verdict: verdict, CreatedAt: auditDay,
		Hypothesis: "Improve Go routing", HypothesisHash: "fixture-hash", TriggerEvidence: []string{"trace://lens/TR-01"},
		DiffSummary: "go bucket rev2", RollbackTargetRev: "rev1", GateSummary: "offline tests passed, independent review accepted",
		BaselineJSON: json.RawMessage(`{"first_pass_rate":0.5,"avg_latency_ms":3}`), ObservedJSON: json.RawMessage(`{"first_pass_rate":1}`),
		TargetJSON:    json.RawMessage(`{"metric":"first_pass_rate","op":">=","threshold":0.9,"min_sample_size":2}`),
		VerdictReason: "2 of 2 passed", RollbackCommand: "./restore-weights rev1"}
}
func newRSIStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenMemory()
	requireEvolution(t, err)
	t.Cleanup(func() { requireEvolution(t, s.Close()) })
	return s
}
func TestRouteHealthInclusiveWindowAndVeto(t *testing.T) {
	s := newRSIStore(t)
	ctx := t.Context()
	now := auditDay.Add(time.Hour)
	window := 5 * time.Minute
	add := func(id, route, proxy string, delta time.Duration, veto bool) {
		t.Helper()
		requireEvolution(t, s.RecordStepSignal(ctx, StepSignal{SignalID: id, RunID: "r", StepID: id, ContextBucket: "bucket", ModelRoute: route, ProxySignalsJSON: json.RawMessage(proxy), SecurityVeto: veto, RecordedAt: now.Add(delta)}))
	}
	add("old", "a", `{"error":true}`, -window-1, true)
	add("future", "a", `{"timeout":true}`, 1, true)
	add("left", "a", `{"crash":true}`, -window, false)
	add("right", "a", `{"status":"rate_limited"}`, 0, false)
	add("good", "a", `{"timeout":false,"error":null}`, -time.Second, false)
	add("other", "b", `{"error":{"code":429}}`, 0, true)
	requireEvolution(t, s.RecordReworkSignal(ctx, ReworkSignal{SignalID: "edit", StepSignalID: "left", ReworkKind: "edit", RecordedAt: now}))
	h, err := s.CheckRouteHealth(ctx, "a", now, window, 2.0/3.0, 3)
	requireEvolution(t, err)
	if !h.Tripped || h.FailureRate != 2.0/3.0 || h.SampleCount != 3 || h.SecurityVetoes != 0 || h.Reason != "failure_rate" || !h.CooldownUntil.Equal(now.Add(5*time.Minute)) {
		t.Fatal(h)
	}
	h, err = s.CheckRouteHealth(ctx, "a", now, window, 0.5, 4)
	requireEvolution(t, err)
	if !h.Tripped || !h.CooldownUntil.Equal(now.Add(5*time.Minute)) {
		t.Fatal(h)
	}
	h, err = s.CheckRouteHealth(ctx, "b", now, window, 1, 20)
	requireEvolution(t, err)
	if !h.Tripped || h.SecurityVetoes != 1 || h.Reason != "security_veto" {
		t.Fatal(h)
	}
	add("redaction", "c", `{"security_or_redaction_failure":true}`, 0, false)
	h, err = s.CheckRouteHealth(ctx, "c", now, window, 1, 20)
	requireEvolution(t, err)
	if !h.Tripped || h.SecurityVetoes != 1 || h.Reason != "security_veto" {
		t.Fatal(h)
	}
	h, err = s.CheckRouteHealth(ctx, "c", now.Add(time.Minute), time.Second, 1, 20)
	requireEvolution(t, err)
	if !h.Tripped || !h.CooldownUntil.Equal(now.Add(5*time.Minute)) {
		t.Fatal(h)
	}
	for _, flag := range []string{"crash", "timeout", "rate_limited", "error"} {
		failed, err := proxyFailed([]byte(`{"` + flag + `":true}`))
		if !failed || err != nil {
			t.Fatal(flag)
		}
	}
}

func TestEvidenceReworkAttributionAndSummary(t *testing.T) {
	s := newRSIStore(t)
	ctx := t.Context()
	at := auditDay.Add(456 * time.Nanosecond)
	add := func(id, bucket, route, run, proxy string, when time.Time, veto bool) {
		t.Helper()
		requireEvolution(t, s.RecordStepSignal(ctx, StepSignal{SignalID: id, RunID: run, StepID: id, ContextBucket: bucket, ModelRoute: route, ProxySignalsJSON: json.RawMessage(proxy), SecurityVeto: veto, RecordedAt: when}))
	}
	add("a", "go", "r1", "run1", `{"first_pass":false,"token_usage":{"input":3,"output":7},"latency_ms":2,"timeout":true}`, at, true)
	add("b", "go", "r1", "run1", `{"first_pass":true,"token_cost":2,"latency_ms":6}`, at, false)
	add("c", "go", "r2", "run2", `{"first_pass":true}`, at, false)
	add("d", "docs", "r1", "run3", `{"first_pass":true}`, at, false)
	add("stale", "go", "r1", "run1", `{}`, at.Add(-1), false)
	add("future", "later", "r3", "run9", `{}`, at.Add(25*time.Hour), false)
	for _, r := range []ReworkSignal{
		{SignalID: "edit1", StepSignalID: "a", ReworkKind: "override", RecordedAt: at},
		{SignalID: "edit2", StepSignalID: "a", ReworkKind: "override", ReworkDelaySec: 86400, RecordedAt: at.Add(24 * time.Hour)},
		{SignalID: "late", StepSignalID: "b", ReworkKind: "override", ReworkDelaySec: 86400, RecordedAt: at.Add(24*time.Hour + 1)},
		{SignalID: "over", StepSignalID: "b", ReworkKind: "override", ReworkDelaySec: 86401, RecordedAt: at},
	} {
		requireEvolution(t, s.RecordReworkSignal(ctx, r))
	}
	top, err := s.MineEvidence(ctx, at, 1)
	requireEvolution(t, err)
	if len(top) != 1 {
		t.Fatal(top)
	}
	c := top[0]
	if c.ContextBucket != "go" || c.ModelRoute != "r1" || c.SampleCount != 2 || c.SecurityVetoes != 1 || c.FirstPassRate != 0.5 || c.ReworkRate != 0.5 || c.AvgTokenCost != 6 || c.AvgLatencyMs != 4 || c.PainScore != 2.5 || !slices.Equal(c.RunIDs, []string{"run1"}) || !slices.Equal(c.EvidenceSignalIDs, []string{"a", "edit1", "edit2", "b"}) {
		t.Fatal(c)
	}
	requireEvolution(t, s.Put(ctx, Trace{ID: "trace", Domain: "public-reference-v1", Reference: "ref", RecordedAt: at}))
	for _, l := range []EvolutionLesson{{LessonID: "one", HypothesisHash: "x", Ring: 2, Verdict: LessonRolledBack, CreatedAt: at}, {LessonID: "two", HypothesisHash: "y", Ring: 2, Verdict: LessonPromoted, CreatedAt: at.Add(time.Minute)}} {
		requireEvolution(t, s.RecordLesson(ctx, l))
	}
	lessons, err := s.ListLessons(ctx, 1)
	requireEvolution(t, err)
	if len(lessons) != 1 || lessons[0].LessonID != "two" {
		t.Fatal(lessons)
	}
	sum, err := s.Summary(ctx, at.Add(24*time.Hour))
	requireEvolution(t, err)
	if sum.TotalTraces != 1 || sum.RecentSignals24h != 7 || sum.ActiveLessons != 1 || sum.CoolingDownLessons != 1 || len(sum.RouteBuckets) != 3 {
		t.Fatal(sum)
	}
}

func TestEvolutionAuditFilesPersistenceAndDigest(t *testing.T) {
	ctx := t.Context()
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	db := filepath.Join(base, "lens.db")
	s, err := Open(db)
	requireEvolution(t, err)
	a := auditFixture("EVO-p", LessonPromoted)
	a.AuditPath, err = WriteEvolutionAuditMarkdown(dir, a)
	requireEvolution(t, err)
	requireEvolution(t, s.RecordEvolutionAudit(ctx, a))
	if err := s.RecordEvolutionAudit(ctx, a); err == nil {
		t.Fatal("replaced audit")
	}
	content, err := os.ReadFile(a.AuditPath)
	requireEvolution(t, err)
	headings := []string{"## 1. 触发痛点与 Trace 证据", "## 2. 环级、变更摘要与版本锚点", "## 3. 确定性门禁回执与正交审计结论", "## 4. 考前基线 vs 灰度实测 vs 目标 SLO 量化对照表", "## 5. 系统自主裁决结论与判定依据", "## 6. 一键回滚或人工审批入口"}
	for _, token := range append(headings, a.TriggerEvidence[0], a.DiffSummary, a.GateSummary, "0.5", "0.9", "PROMOTED", a.VerdictReason, a.RollbackTargetRev, a.RollbackCommand) {
		if !strings.Contains(string(content), token) {
			t.Fatal("missing audit content", token)
		}
	}
	st, err := os.Stat(a.AuditPath)
	requireEvolution(t, err)
	if st.Mode().Perm() != 0600 || a.AuditPath != filepath.Join(dir, a.EvolutionID+".md") {
		t.Fatal(st.Mode(), a.AuditPath)
	}
	bad := a
	bad.EvolutionID = "../escape"
	if _, err := WriteEvolutionAuditMarkdown(dir, bad); err == nil {
		t.Fatal("traversal accepted")
	}
	if _, err = os.Stat(filepath.Join(base, "escape.md")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	rolled := auditFixture("EVO-r", LessonRolledBack)
	rolled.Ring = AuditRing1
	rolled.CreatedAt = auditDay.Add(24*time.Hour - 1)
	inconclusive := auditFixture("EVO-i", LessonInconclusive)
	pending := auditFixture("EVO-k", AuditPending)
	pending.Ring = AuditRing0
	pending.ClearedSummary = "Cleared review"
	pending.ForgeURL = "https://forge.example.invalid/review/EVO-k"
	private := "private-payload"
	pending.Hypothesis = private
	pending.DiffSummary = private
	pending.RollbackCommand = private
	pending.TriggerEvidence = []string{private}
	pendingPath, err := WriteEvolutionAuditMarkdown(dir, pending)
	requireEvolution(t, err)
	raw, err := os.ReadFile(pendingPath)
	requireEvolution(t, err)
	if strings.Contains(string(raw), private) || !strings.Contains(string(raw), pending.ClearedSummary) || !strings.Contains(string(raw), pending.ForgeURL) {
		t.Fatal(string(raw))
	}
	other := auditFixture("EVO-other", LessonPromoted)
	other.SpaceID = "team-b"
	next := auditFixture("EVO-next", LessonPromoted)
	next.CreatedAt = auditDay.Add(24 * time.Hour)
	before := auditFixture("EVO-before", LessonRolledBack)
	before.CreatedAt = auditDay.Add(-1)
	for _, item := range []EvolutionAudit{rolled, inconclusive, pending, other, next, before} {
		requireEvolution(t, s.RecordEvolutionAudit(ctx, item))
	}
	requireEvolution(t, s.Close())
	s, err = Open(db)
	requireEvolution(t, err)
	t.Cleanup(func() { requireEvolution(t, s.Close()) })
	all, err := s.ListEvolutionAudits(ctx, "team-a", 20)
	requireEvolution(t, err)
	if len(all) != 6 || all[0].EvolutionID != next.EvolutionID || !slices.ContainsFunc(all, func(row EvolutionAudit) bool { return reflect.DeepEqual(row, a) }) {
		t.Fatal(all)
	}
	digest, err := s.BuildDailyDigest(ctx, "team-a", auditDay.Add(time.Hour).In(time.FixedZone("west", -8*3600)))
	requireEvolution(t, err)
	if len(digest.Promoted) != 1 || digest.Promoted[0].EvolutionID != a.EvolutionID || len(digest.RolledBack) != 1 || digest.RolledBack[0].EvolutionID != rolled.EvolutionID || len(digest.Inconclusive) != 1 || len(digest.Ring0Pending) != 1 || digest.Date != "2026-12-08" {
		t.Fatal(digest)
	}
	wire, err := json.Marshal(digest)
	requireEvolution(t, err)
	for _, forbidden := range []string{private, other.EvolutionID, before.EvolutionID, next.EvolutionID} {
		if strings.Contains(string(wire), forbidden) {
			t.Fatal("digest leak", forbidden)
		}
	}
	if !strings.Contains(digest.Markdown, "回滚告警") || !strings.Contains(digest.Markdown, pending.ForgeURL) {
		t.Fatal(digest.Markdown)
	}
	sum, err := s.Summary(ctx, rolled.CreatedAt)
	requireEvolution(t, err)
	if sum.AuditsPromoted != 2 || sum.AuditsRolledBack != 2 {
		t.Fatal(sum)
	}
	completed := pending
	completed.CreatedAt = completed.CreatedAt.Add(time.Hour)
	completed.Verdict = LessonRolledBack
	foreign := completed
	foreign.SpaceID = other.SpaceID
	if err := s.RecordEvolutionAudit(ctx, foreign); err == nil {
		t.Fatal("cross-space Forge resolution")
	}
	requireEvolution(t, s.RecordEvolutionAudit(ctx, completed))
	if err := s.RecordEvolutionAudit(ctx, pending); err == nil {
		t.Fatal("terminal receipt reverted to pending")
	}
	withForge, err := s.BuildDailyDigest(ctx, "team-a", auditDay)
	requireEvolution(t, err)
	if len(withForge.Ring0Pending) != 0 || !slices.ContainsFunc(withForge.RolledBack, func(item AuditDigestItem) bool {
		return item == (AuditDigestItem{Summary: pending.ClearedSummary, ForgeURL: pending.ForgeURL})
	}) {
		t.Fatal(withForge.RolledBack)
	}
	bad = pending
	bad.EvolutionID = "EVO-bad-url"
	bad.ForgeURL = "javascript:example"
	if err := s.RecordEvolutionAudit(ctx, bad); err == nil {
		t.Fatal("unsafe Forge link")
	}
	entries, err := os.ReadDir(dir)
	requireEvolution(t, err)
	if len(entries) != 2 {
		t.Fatal(entries)
	}
}
