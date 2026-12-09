package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/lens"
	"ayinos/vessel"
)

type sprintBrowser struct {
	app    *application
	token  vessel.ScopedToken
	origin string
}

func browser3(t *testing.T, a *application, s vessel.TokenScope, ops ...string) sprintBrowser {
	t.Helper()
	s.HumanSession = true
	s.AllowedTools = map[string]struct{}{}
	for _, op := range ops {
		s.AllowedTools["cockpit."+op] = struct{}{}
	}
	tok, err := a.issueToken(t.Context(), "local-gpu", s)
	requireOK(t, err)
	return sprintBrowser{a, tok, "http://" + a.cockpit.Addr().String()}
}
func (b sprintBrowser) request(t *testing.T, method, path, payload string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, b.origin+"/api/v1/"+path, strings.NewReader(payload))
	requireOK(t, err)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if method == "POST" {
		r.Header.Set("Origin", b.origin)
		r.Header.Set("Content-Type", "application/json")
	}
	r.AddCookie(&http.Cookie{Name: "__Host-ayinos", Value: b.token.JTI})
	return r
}
func exchange3(t *testing.T, r *http.Request, want int) *http.Response {
	t.Helper()
	resp, err := http.DefaultClient.Do(r)
	requireOK(t, err)
	if resp.StatusCode != want {
		resp.Body.Close()
		t.Fatalf("%s %s: got HTTP %d, want %d", r.Method, r.URL.Path, resp.StatusCode, want)
	}
	return resp
}
func (b sprintBrowser) api(t *testing.T, method, path, payload string, want int) string {
	t.Helper()
	resp := exchange3(t, b.request(t, method, path, payload), want)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	requireOK(t, err)
	return string(raw)
}
func needsText(t *testing.T, body string, items ...string) {
	t.Helper()
	for _, item := range items {
		if !strings.Contains(body, item) {
			t.Fatalf("missing %q in %s", item, body)
		}
	}
}

// Advance actual lease-backed steps until the single-agent strategy requests
// its soft-turn gate. The existing running Feishu route has the default limit.
func waitAtContinueGate(t *testing.T, a *application, run string) string {
	t.Helper()
	for range 16 {
		list, err := a.kernel.StrategyCommands(t.Context(), run, 0)
		requireOK(t, err)
		cmd := list[len(list)-1]
		switch cmd.Kind {
		case "RequestGate":
			var gate axis.RequestGate
			requireOK(t, json.Unmarshal(cmd.Arguments, &gate))
			return gate.ID
		case "DispatchStep":
			var step axis.DispatchStep
			requireOK(t, json.Unmarshal(cmd.Arguments, &step))
			requireOK(t, a.kernel.ActivateLease(t.Context(), cmd.LeaseID, nil, nil))
			requireOK(t, a.kernel.ReleaseLease(t.Context(), cmd.LeaseID, "succeeded"))
			requireOK(t, a.kernel.ApplyStrategyEvent(t.Context(), run, axis.StrategyEvent{Kind: axis.StepCompleted, SourceID: step.ID, Payload: json.RawMessage(`{"continue":true}`)}))
		default:
			t.Fatal(cmd)
		}
	}
	t.Fatal("no continuation gate")
	return ""
}

func startGateFixture(t *testing.T, a *application, id string) {
	t.Helper()
	matter, err := a.kernel.GetMatter(t.Context(), "m")
	requireOK(t, err)
	ctx, err := a.writable(t.Context(), caller{subject: "owner"}, matter)
	requireOK(t, err)
	requireOK(t, a.kernel.StartOrchestratedRun(ctx, axis.StartRunInput{RunInput: axis.RunInput{ID: id, MatterID: "m", Strategy: "single_agent"}, Plan: axis.RunPlan{Single: axis.SingleAgentConfig{Model: "local-gpu", SoftPromptTurns: 1}}}))
}

func localIntent(t *testing.T, a *application, run, id string) string {
	t.Helper()
	digest := axis.ArtifactDigest("bounded-action-" + id)
	commands, err := a.kernel.StrategyCommands(t.Context(), run, 0)
	requireOK(t, err)
	var gate axis.RequestGate
	requireOK(t, json.Unmarshal(commands[len(commands)-1].Arguments, &gate))
	state, err := a.kernel.GetRun(t.Context(), run)
	requireOK(t, err)
	raw, err := json.Marshal(approvalItem{StepID: gate.StepID, ExpectedWriterEpoch: state.WriterEpoch, ID: id, Level: "L2", Title: "Publish fixture", Digest: digest, Host: "fixture.invalid", Path: "/fixture", Rollback: "restore fixture"})
	requireOK(t, err)
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://unix/api/v1/runs/"+run+"/approval-intents", bytes.NewReader(raw))
	requireOK(t, err)
	resp, err := socketClient(t, filepath.Join(a.runDir, "cockpit.sock")).Do(req)
	requireOK(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("register intent: %s", resp.Status)
	}
	return digest
}
func frame3(t *testing.T, r io.Reader) (byte, []byte) {
	t.Helper()
	var h [2]byte
	_, err := io.ReadFull(r, h[:])
	requireOK(t, err)
	size := uint64(h[1] & 127)
	switch size {
	case 126:
		var n uint16
		requireOK(t, binary.Read(r, binary.BigEndian, &n))
		size = uint64(n)
	case 127:
		requireOK(t, binary.Read(r, binary.BigEndian, &size))
	}
	if size > 1<<20 {
		t.Fatal("oversized test frame")
	}
	var mask [4]byte
	if h[1]&128 != 0 {
		_, err = io.ReadFull(r, mask[:])
		requireOK(t, err)
	}
	data := make([]byte, size)
	_, err = io.ReadFull(r, data)
	requireOK(t, err)
	for i := range data {
		data[i] ^= mask[i%4]
	}
	return h[0] & 15, data
}
func TestSprint3Cockpit(t *testing.T) {
	a, s := fixtureRun(t)
	ctx := t.Context()
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "write"}, MaxEgressRank: 3}))
	s.AllowedSpaces["owner:personal"] = 3
	b := browser3(t, a, s, "matters", "envoys", "blackboard", "tree", "approvals", "decide", "previews", "preview.decide", "summary", "nodes", "trace", "provenance", "events")
	for _, path := range []string{"matters", "envoys", "matters/m/blackboard", "matters/m/tree", "approvals", "previews", "lens/summary", "assets/nodes", "runs/r/trace"} {
		b.api(t, "GET", path, "", 200)
		for _, v := range []struct {
			site    string
			origins []string
		}{{"cross-site", nil}, {"same-origin", []string{"https://wrong.invalid"}}, {"same-origin", []string{b.origin, b.origin}}} {
			r := b.request(t, "GET", path, "")
			r.Header.Set("Sec-Fetch-Site", v.site)
			for _, o := range v.origins {
				r.Header.Add("Origin", o)
			}
			exchange3(t, r, 403).Body.Close()
		}
	}
	root, err := http.Get(b.origin + "/")
	requireOK(t, err)
	raw, err := io.ReadAll(root.Body)
	root.Body.Close()
	requireOK(t, err)
	if root.StatusCode != 200 || len(raw) == 0 {
		t.Fatal("missing Cockpit entry point")
	}
	needsText(t, b.api(t, "GET", "matters/m/tree", "", 200), `"kind":"run"`, `"kind":"step"`, `"id":"s"`)
	event := fixtureEvent(1, 2)
	writer := fixtureWriter(t, a)
	requireOK(t, writer.PutV2(ctx, event, "cleared provenance"))
	needsText(t, b.api(t, "GET", "strata/provenance/"+event.EventID, "", 200), "cleared provenance")
	low := s
	low.DestClearance = 0
	browser3(t, a, low, "provenance").api(t, "GET", "strata/provenance/"+event.EventID, "", 404)
	requireOK(t, a.traces.Put(ctx, lens.Trace{ID: "test-trace", Domain: "run.dispatch", Reference: "r", Detail: "run.dispatch", RecordedAt: time.Now()}))
	needsText(t, b.api(t, "GET", "runs/r/trace", "", 200), "test-trace")
	needsText(t, b.api(t, "GET", "assets/nodes", "", 200), `"local"`)
	for _, decision := range []string{"adopt", "discard"} {
		preview, err := a.issueToken(ctx, "local-gpu", s)
		requireOK(t, err)
		needsText(t, b.api(t, "GET", "previews", "", 200), preview.PreviewID)
		b.api(t, "POST", "runs/r/preview/decide", fmt.Sprintf(`{"decision":%q}`, decision), 204)
		if strings.Contains(b.api(t, "GET", "previews", "", 200), preview.PreviewID) {
			t.Fatal("decided preview remains live")
		}
	}
	needsText(t, b.api(t, "GET", "matters/m/tree", "", 200), "Adopted preview")
	startGateFixture(t, a, "gate-run")
	s.RunID = "gate-run"
	b = browser3(t, a, s, "events", "approvals", "decide")
	var ticket struct{ Ticket string }
	requireOK(t, json.Unmarshal([]byte(b.api(t, "POST", "ws-ticket", `{"endpoint":"stream","purpose":"events","matter_id":"m","run_id":"gate-run"}`, 200)), &ticket))
	stream := "stream?matter_id=m&run_id=gate-run"
	ws := b.request(t, "GET", stream+"&ticket="+ticket.Ticket, "")
	ws.Header.Set("Upgrade", "websocket")
	ws.Header.Set("Connection", "Upgrade")
	ws.Header.Set("Sec-WebSocket-Key", "MDEyMzQ1Njc4OWFiY2RlZg==")
	ws.Header.Set("Sec-WebSocket-Version", "13")
	exchange3(t, ws, 403).Body.Close()
	ws.Header.Set("Origin", b.origin)
	ctxStream, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	socket := exchange3(t, ws.WithContext(ctxStream), 101)
	defer socket.Body.Close()
	sse := b.request(t, "GET", stream, "")
	sse.Header.Set("Accept", "text/event-stream")
	feed := exchange3(t, sse.WithContext(ctxStream), 200)
	defer feed.Body.Close()
	if feed.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(feed.Header)
	}
	waitAtContinueGate(t, a, "gate-run")
	digest := localIntent(t, a, "gate-run", "A1")
	if chrome := os.Getenv("AYINOS_TEST_CHROMIUM"); chrome != "" && strings.Contains(string(raw), `id="root"`) {
		launcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "__Host-ayinos", Value: b.token.JTI, Secure: true, HttpOnly: true, Path: "/", SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, b.origin+"/#approvals", http.StatusFound)
		}))
		defer launcher.Close()
		browserCtx, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		cmd := exec.CommandContext(browserCtx, chrome, "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run", "--no-proxy-server", "--user-data-dir="+t.TempDir(), "--virtual-time-budget=5000", "--dump-dom", launcher.URL)
		dom, err := cmd.Output()
		if err != nil {
			t.Fatalf("Chromium smoke: %v", err)
		}
		if !bytes.Contains(dom, []byte(digest)) {
			t.Fatal("Chromium did not render the live L2 approval")
		}
	}
	op, data := frame3(t, socket.Body)
	if op != 1 {
		t.Fatalf("WS opcode %d", op)
	}
	needsText(t, string(data), "approval.pending", `"run_id":"gate-run"`)
	lines := bufio.NewReader(feed.Body)
	line, err := lines.ReadString('\n')
	requireOK(t, err)
	needsText(t, line, "data: ", "approval.pending")
	needsText(t, b.api(t, "GET", "approvals?state=pending", "", 200), digest)
	decide := func(d string) string {
		return fmt.Sprintf(`{"approval_id":"A1","decision":"approve","action_digest":%q}`, d)
	}
	b.api(t, "POST", "approvals/A1/decide", decide("wrong"), 403)
	b.api(t, "POST", "approvals/A1/decide", `{"approval_id":"A1","decision":"approve","level":"Ring-0"}`, 400)
	if err := a.requestApproval(ctx, approvalItem{ID: "forge", Digest: digest, Level: "Ring-0", Run: "r", Host: "fixture.invalid", Path: "/fixture", Rollback: "restore"}); err == nil {
		t.Fatal("Ring-0 admitted")
	}
	b.api(t, "POST", "approvals/A1/decide", decide(digest), 204)
	b.api(t, "POST", "approvals/A1/decide", decide(digest), 409)
	run, err := a.kernel.GetRun(ctx, "gate-run")
	requireOK(t, err)
	if run.State != "running" || run.CheckpointSeq != 3 {
		t.Fatal("gate did not advance", run)
	}
	entries, err := a.kernel.ListBlackboard(ctx, axis.AuthenticatedIdentity("owner", "human"), "m", 3)
	requireOK(t, err)
	count := 0
	for _, entry := range entries {
		if entry.Kind == "gate_receipt" && entry.ProducerRunID == run.ID && entry.Summary == "approve "+digest {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one durable gate receipt, found %d", count)
	}
	_, data = frame3(t, socket.Body)
	needsText(t, string(data), "approval.decided")
	requireOK(t, a.kernel.RevokeGrant(ctx, axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "read_full"}))
	stop := make(chan struct{})
	go func() {
		select {
		case <-time.After(time.Second):
			socket.Body.Close()
			feed.Body.Close()
		case <-stop:
		}
	}()
	defer close(stop)
	op, data = frame3(t, socket.Body)
	if op != 8 || len(data) < 2 || binary.BigEndian.Uint16(data) != 1008 {
		t.Fatalf("WS revocation %x %x", op, data)
	}
	_, err = io.ReadAll(lines)
	requireOK(t, err)
}

func TestSprint3ApprovalRechecksSources(t *testing.T) {
	a, s := fixtureRun(t)
	ctx := t.Context()
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "write"}, MaxEgressRank: 3}))
	requireOK(t, a.kernel.CreateSpace(ctx, axis.Space{ID: "private-source", Kind: "project", MaxEgressRank: 3}))
	startGateFixture(t, a, "gate-run")
	for _, principal := range []string{"run:gate-run", "owner"} {
		requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: principal, SpaceID: "private-source", Role: "read_full"}, MaxEgressRank: 3}))
	}
	requireOK(t, a.kernel.RecordRunInput(ctx, "gate-run", "private-source", 0))
	b := browser3(t, a, s, "approvals", "decide", "tree")
	s.AllowedSpaces["private-source"] = 3
	full := browser3(t, a, s, "approvals")
	waitAtContinueGate(t, a, "gate-run")
	d := localIntent(t, a, "gate-run", "bound")
	needsText(t, full.api(t, "GET", "approvals", "", 200), d)
	if strings.Contains(b.api(t, "GET", "approvals", "", 200), d) {
		t.Fatal("restricted intent visible")
	}
	b.api(t, "POST", "approvals/bound/decide", fmt.Sprintf(`{"approval_id":"bound","decision":"approve","action_digest":%q}`, d), 403)
	if strings.Contains(b.api(t, "GET", "matters/m/tree", "", 200), `"run_id":"gate-run"`) {
		t.Fatal("restricted node visible")
	}
}

func TestSprint3StaleGateDecision(t *testing.T) {
	a, s := fixtureRun(t)
	ctx := t.Context()
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "write"}, MaxEgressRank: 3}))
	startGateFixture(t, a, "stale-run")
	b := browser3(t, a, s, "approvals", "decide")
	gate := waitAtContinueGate(t, a, "stale-run")
	digest := localIntent(t, a, "stale-run", "stale")
	requireOK(t, a.kernel.ApplyStrategyEvent(ctx, "stale-run", axis.StrategyEvent{Kind: axis.GateDecided, SourceID: gate, Payload: json.RawMessage(`{"approved":true}`)}))
	// The run is waiting again, at another checkpoint, by the time the card arrives.
	waitAtContinueGate(t, a, "stale-run")
	b.api(t, "POST", "approvals/stale/decide", fmt.Sprintf(`{"approval_id":"stale","decision":"approve","action_digest":%q}`, digest), 409)
	entries, err := a.kernel.ListBlackboard(ctx, axis.AuthenticatedIdentity("owner", "human"), "m", 3)
	requireOK(t, err)
	for _, entry := range entries {
		if entry.Kind == "gate_receipt" {
			t.Fatal("stale decision produced a receipt", entry)
		}
	}
	run, err := a.kernel.GetRun(ctx, "stale-run")
	requireOK(t, err)
	if run.State != "waiting_gate" || run.CheckpointSeq != 4 {
		t.Fatal(run)
	}
}
func settleCohort(t *testing.T, a *application, row axis.CanaryCohort, outcome string) {
	t.Helper()
	cmds, err := a.kernel.StrategyCommands(t.Context(), row.RunID, 0)
	requireOK(t, err)
	for _, cmd := range cmds {
		if cmd.Kind != "DispatchStep" {
			continue
		}
		var step axis.DispatchStep
		requireOK(t, json.Unmarshal(cmd.Arguments, &step))
		if step.ID != row.StepID {
			continue
		}
		state, err := a.kernel.GetRun(t.Context(), row.RunID)
		requireOK(t, err)
		requireOK(t, a.kernel.ActivateLease(t.Context(), cmd.LeaseID, nil, nil))
		requireOK(t, a.kernel.SettleStrategyStep(t.Context(), row.RunID, row.StepID, cmd.LeaseID, state.WriterEpoch, outcome))
		return
	}
	t.Fatal("missing assigned step", row)
}

func TestSprint3Pilot(t *testing.T) {
	c := testConfig(t, "prod")
	clock := axis.NewVirtualClock(time.Now().Add(-4 * time.Hour).UTC())
	c.domainClock = clock
	a, err := start(c)
	requireOK(t, err)
	defer func() {
		if a != nil {
			requireOK(t, a.close())
		}
	}()
	ctx := t.Context()
	now := clock.Now()
	space := "owner:personal"
	contract := axis.EvolutionContract{EvolutionID: "EVO-breach", SpaceID: space, Ring: axis.Ring2Declarative, Hypothesis: "reduce rework", BaselineWindow: "last week", TriggerEvidence: []string{"signal-one"}, BaselineMetrics: axis.EvolutionBaselineMetrics{FirstPassRate: 0.5, AvgTokenCost: 2, MedianLatencyMs: 2}, TargetSLO: axis.SLOCondition{Metric: "first_pass_rate", Op: ">=", Threshold: 0.8, MinSampleSize: 1}, GuardrailSLOs: []axis.SLOCondition{{Metric: "security_or_redaction_failures", Op: "==", Threshold: 0}}, ObservationWindowHours: 1, CanaryRatio: 0.5, RollbackTargetRev: "baseline"}
	matter := func(id string) {
		requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: id, SpaceID: space, Title: id, Domain: "system.evolution", MaxEgressRank: 1}))
	}
	matter("failed")
	const good = `{"first_pass":true,"latency_ms":2,"token_cost":1,"crash_or_timeout":false}`
	requireOK(t, a.traces.RecordStepSignal(ctx, lens.StepSignal{SignalID: "training", RunID: "training", StepID: "training", ContextBucket: space, ModelRoute: "local-gpu", ProxySignalsJSON: json.RawMessage(good), RecordedAt: now.Add(-time.Minute)}))
	requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "traffic", Title: "real traffic", Domain: "user.task", SpaceID: space, MaxEgressRank: 1}))
	dispatch := func(id string) {
		t.Helper()
		requireOK(t, a.kernel.StartOrchestratedRun(ctx, axis.StartRunInput{RunInput: axis.RunInput{ID: id, MatterID: "traffic", Strategy: "single_agent"}, Plan: axis.RunPlan{Goal: "process work"}}))
	}
	record := func(row axis.CanaryCohort, id, proxy string) {
		t.Helper()
		requireOK(t, a.traces.RecordStepSignal(ctx, lens.StepSignal{SignalID: id, RunID: row.RunID, StepID: row.StepID, ContextBucket: row.SpaceID, ModelRoute: row.ModelRoute, ProxySignalsJSON: json.RawMessage(proxy), RecordedAt: clock.Now()}))
	}
	propose := func(m string, c axis.EvolutionContract) (axis.SLOVerdict, error) {
		return a.rsi.ProposeAndEvaluateRing2(ctx, m, c, "route weights", "verified gates")
	}
	open := func(m string, c axis.EvolutionContract) {
		t.Helper()
		if _, err := propose(m, c); !errors.Is(err, axis.ErrObservationWindowOpen) {
			t.Fatalf("open: %v", err)
		}
	}
	// Different assignments use different policies even on the first baseline trial.
	contract.GuardrailSLOs = append(contract.GuardrailSLOs, axis.SLOCondition{Metric: "human_rework_rate", Op: "==", Threshold: 0})
	open("failed", contract)
	var rows []axis.CanaryCohort
	var treatment, control axis.CanaryCohort
	for i := 0; i < 40 && (treatment.RunID == "" || control.RunID == ""); i++ {
		dispatch(fmt.Sprintf("trial-%d", i))
		rows, err = a.kernel.CanaryCohorts(ctx, contract.EvolutionID)
		requireOK(t, err)
		for _, row := range rows {
			if row.SpaceID != space || row.MatterID != "traffic" || row.AssignedAt != clock.Now() || row.ModelRoute == "" {
				t.Fatal(row)
			}
			if row.TreatmentArm == "canary" {
				treatment = row
			} else if row.TreatmentArm == "control" {
				control = row
			}
		}
	}
	if treatment.RunID == "" || control.RunID == "" {
		t.Fatal("missing arm", rows)
	}
	// A control failure and an unassigned failure cannot trip the experiment.
	record(control, "control", `{"first_pass":false,"latency_ms":2,"token_cost":1,"crash_or_timeout":true,"security_or_redaction_failure":true}`)
	bogus := treatment
	bogus.RunID = "unknown"
	record(bogus, "forged", "{}")
	settleCohort(t, a, treatment, axis.StepCompleted)
	rows, err = a.kernel.CanaryCohorts(ctx, contract.EvolutionID)
	requireOK(t, err)
	record(treatment, "origin", good)
	open("failed", contract)
	requireOK(t, a.close())
	a, err = start(c)
	requireOK(t, err)
	saved, err := a.kernel.CanaryCohorts(ctx, contract.EvolutionID)
	requireOK(t, err)
	if !reflect.DeepEqual(saved, rows) {
		t.Fatal(saved)
	}
	requireOK(t, a.traces.RecordReworkSignal(ctx, lens.ReworkSignal{SignalID: "late-feedback", StepSignalID: "origin", ReworkKind: "override", RecordedAt: clock.Now()}))
	record(treatment, "later-pass", good)
	v, err := propose("failed", contract)
	requireOK(t, err)
	if v != axis.SLORolledBack {
		t.Fatal(v)
	}
	var retained bool
	requireOK(t, a.cockpitDB.QueryRow("SELECT json_extract(sample,'$.human_rework') FROM canary_observations WHERE evolution_id=? AND step_id=?", contract.EvolutionID, treatment.StepID).Scan(&retained))
	if !retained {
		t.Fatal("rework lost")
	}
	md, err := os.ReadFile(filepath.Join(a.evolutionLogDir, "EVO-breach.md"))
	requireOK(t, err)
	if strings.Count(string(md), "\n## ") != 6 {
		t.Fatal("six audit sections required")
	}
	matter("retry")
	contract.EvolutionID = "EVO-repeat"
	_, err = propose("retry", contract)
	if !errors.Is(err, ErrCoolingDown) {
		t.Fatal(err)
	}
	clock.Advance(6 * time.Minute) // The control route's redaction veto also tripped its independent breaker.
	contract.Hypothesis = "choose better route"
	contract.EvolutionID = "EVO-promote"
	contract.FrozenAt = time.Time{}
	matter("promoted")
	before, err := a.rsi.head(ctx, space)
	requireOK(t, err)
	contract.CanaryRatio = 1
	contract.TargetSLO.MinSampleSize = 2
	open("promoted", contract)
	dispatch("passed-one")
	dispatch("passed-two")
	passed, err := a.kernel.CanaryCohorts(ctx, contract.EvolutionID)
	requireOK(t, err)
	if len(passed) != 2 {
		t.Fatal(passed)
	}
	for _, row := range passed {
		settleCohort(t, a, row, axis.StepCompleted)
	}
	record(passed[0], "passed-one", good)
	open("promoted", contract)
	record(passed[1], "passed-two", good)
	clock.Advance(time.Hour)
	requireOK(t, a.rsi.EvaluateCanaries(ctx))
	v, err = propose("promoted", contract)
	requireOK(t, err)
	if v != axis.SLOPromoted {
		t.Fatal(v)
	}
	after, err := a.rsi.head(ctx, space)
	requireOK(t, err)
	if reflect.DeepEqual(before.Weights, after.Weights) {
		t.Fatal("no policy change")
	}
	for id, w := range after.Weights {
		if w < 0.10 || math.Abs(before.Weights[id]-w) > 0.1500000001 {
			t.Fatal(id, w)
		}
	}
	requireOK(t, a.close())
	a, err = start(c)
	requireOK(t, err)
	persisted, err := a.rsi.head(ctx, space)
	requireOK(t, err)
	if !reflect.DeepEqual(persisted, after) {
		t.Fatal("promoted head lost on restart")
	}
	makeScope := func(space, subject string) vessel.TokenScope {
		id := "scope-" + subject
		requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: id, Title: id, SpaceID: space, Domain: "user.task"}))
		requireOK(t, a.kernel.CreateRun(ctx, axis.RunInput{ID: id, MatterID: id, Strategy: "single_agent"}))
		return vessel.TokenScope{Subject: subject, RunID: id, MatterID: id, StepID: "s", DestClearance: 3, AllowedSpaces: map[string]vessel.EgressRank{space: 3}, ExpiresAt: time.Now().Add(time.Minute)}
	}
	owner := browser3(t, a, makeScope(space, "owner"), "daily-digest", "rollback", "run")
	needsText(t, owner.api(t, "POST", "runs", `{"matter_id":"scope-owner","run_id":"routed","strategy":"single_agent","plan":{"goal":"verify promoted route"}}`, 200), "routed")
	dispatches, err := a.kernel.StrategyCommands(ctx, "routed", 0)
	requireOK(t, err)
	var choice axis.DispatchStep
	for _, command := range dispatches {
		if command.Kind == "DispatchStep" {
			requireOK(t, json.Unmarshal(command.Arguments, &choice))
		}
	}
	if _, ok := after.Weights[choice.Model]; !ok {
		t.Fatalf("dispatch did not use promoted routes: %+v", choice)
	}
	needsText(t, owner.api(t, "GET", "evolutions/daily-digest", "", 200), contract.EvolutionID, "promoted", "baseline")
	requireOK(t, a.kernel.CreateSpace(ctx, axis.Space{ID: "project:other", Kind: "project", MaxEgressRank: 3}))
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "reader", SpaceID: "project:other", Role: "read_full"}, MaxEgressRank: 3}))
	other := browser3(t, a, makeScope("project:other", "reader"), "daily-digest", "rollback")
	if raw := other.api(t, "GET", "evolutions/daily-digest", "", 200); strings.Contains(raw, "EVO-") || strings.Contains(raw, space) {
		t.Fatal(raw)
	}
	other.api(t, "POST", "evolutions/EVO-promote/rollback", "{}", 403)
	requireOK(t, a.traces.RecordEvolutionAudit(ctx, lens.EvolutionAudit{EvolutionID: "EVO-forge", MatterID: "forge", SpaceID: space, Ring: lens.AuditRing0, Verdict: lens.AuditPending, ClearedSummary: "cleared change", ForgeURL: "https://forge.example.invalid/candidate", Hypothesis: "restricted forge detail", CreatedAt: now}))
	rawDigest := owner.api(t, "GET", "evolutions/daily-digest", "", 200)
	needsText(t, rawDigest, "cleared change", "https://forge.example.invalid/candidate")
	if strings.Contains(rawDigest, "restricted forge detail") || strings.Contains(other.api(t, "GET", "evolutions/daily-digest", "", 200), "cleared change") {
		t.Fatal("Forge digest crossed its clearance")
	}

	// Two promoted revisions can share a hypothesis. Rolling back the first
	// after the second must extend cooldown and leave a replayable journal.
	next := contract
	next.EvolutionID = "EVO-next"
	next.RollbackTargetRev = contract.EvolutionID
	next.FrozenAt = time.Time{}
	collision := next
	collision.EvolutionID = "EVO-forge"
	matter("collision")
	if _, err := propose("collision", collision); err == nil {
		t.Fatal("claimed Forge ID entered pilot")
	}
	stable, err := a.rsi.head(ctx, space)
	requireOK(t, err)
	if !reflect.DeepEqual(stable, after) {
		t.Fatal("audit collision changed routing")
	}
	matter("second")
	_, err = a.kernel.FreezeEvolutionContract(ctx, "second", next)
	requireOK(t, err)
	if _, err := propose("collision", next); err == nil {
		t.Fatal("second matter acquired existing frozen Axis ID")
	}
	open("second", next)
	dispatch("next-one")
	dispatch("next-two")
	passed, err = a.kernel.CanaryCohorts(ctx, next.EvolutionID)
	requireOK(t, err)
	for _, row := range passed {
		settleCohort(t, a, row, axis.StepCompleted)
		record(row, row.RunID, good)
	}
	clock.Advance(time.Hour)
	v, err = propose("second", next)
	requireOK(t, err)
	if v != axis.SLOPromoted {
		t.Fatal(v)
	}
	clock.Advance(time.Second)
	err = a.rsi.RollbackEvolution(ctx, next.EvolutionID, strings.Repeat("x", 801))
	if !errors.Is(err, axis.ErrTransition) {
		t.Fatal(err)
	}
	owner.api(t, "POST", "evolutions/EVO-next/rollback", "{}", 204)
	owner.api(t, "POST", "evolutions/EVO-promote/rollback", "{}", 204)
	restored, err := a.rsi.head(ctx, space)
	requireOK(t, err)
	if !reflect.DeepEqual(before, restored) {
		t.Fatal("rollback did not restore original snapshot")
	}
	needsText(t, owner.api(t, "GET", "evolutions/daily-digest", "", 200), "rolled_back")
	entries, err := a.kernel.ListBlackboard(ctx, axis.AuthenticatedIdentity("owner", "human"), "promoted", 3)
	requireOK(t, err)
	if len(entries) != 2 {
		t.Fatalf("expected immutable promotion and rollback: %+v", entries)
	}
	lessons, err := a.traces.ListLessons(ctx, 5)
	requireOK(t, err)
	if len(lessons) != 2 || lessons[0].CooldownUntil.Sub(lessons[0].CreatedAt) != 14*24*time.Hour {
		t.Fatal(lessons)
	}
	// Both in-window signals would pass the frozen target. One lease is
	// reserved and the other running when the controller closes the window.
	t.Run("unsettled-steps-cannot-promote", func(t *testing.T) {
		contract.EvolutionID = "EVO-unsettled"
		contract.Hypothesis = "promote only executed work"
		matter("unsettled")
		open("unsettled", contract)
		dispatch("reserved-evidence")
		dispatch("running-evidence")
		cmds, err := a.kernel.StrategyCommands(ctx, "running-evidence", 0)
		requireOK(t, err)
		requireOK(t, a.kernel.ActivateLease(ctx, cmds[0].LeaseID, nil, nil))
		rows, err := a.kernel.CanaryCohorts(ctx, contract.EvolutionID)
		requireOK(t, err)
		if len(rows) != 2 {
			t.Fatal(rows)
		}
		for _, row := range rows {
			record(row, row.RunID, good)
		}
		clock.Advance(time.Hour)
		verdict, err := propose("unsettled", contract)
		requireOK(t, err)
		if verdict != axis.SLOInconclusive {
			t.Fatal(verdict)
		}
		var count int
		requireOK(t, a.cockpitDB.QueryRow("SELECT count(*) FROM canary_observations WHERE evolution_id=?", contract.EvolutionID).Scan(&count))
		if count != 0 {
			t.Fatal("unsettled observations counted", count)
		}
	})

	for _, telemetry := range []string{"passing", "missing"} {
		t.Run("axis-failure-with-"+telemetry+"-telemetry", func(t *testing.T) {
			id := "failed-" + telemetry
			c := contract
			c.EvolutionID, c.Hypothesis = "EVO-"+id, id
			c.TargetSLO.MinSampleSize, c.TargetSLO.Threshold = 1, 0
			c.GuardrailSLOs = []axis.SLOCondition{{Metric: "crash_or_timeout_rate", Op: "==", Threshold: 0}}
			matter(id)
			open(id, c)
			dispatch(id)
			rows, err := a.kernel.CanaryCohorts(ctx, c.EvolutionID)
			requireOK(t, err)
			if len(rows) != 1 {
				t.Fatal(rows)
			}
			if telemetry == "passing" {
				record(rows[0], id, good)
			}
			settleCohort(t, a, rows[0], axis.StepFailed)
			clock.Advance(time.Hour)
			verdict, err := propose(id, c)
			requireOK(t, err)
			if verdict != axis.SLORolledBack {
				t.Fatal(verdict)
			}
			var sample axis.SLOSample
			var raw []byte
			requireOK(t, a.cockpitDB.QueryRow("SELECT sample FROM canary_observations WHERE evolution_id=? AND step_id=?", c.EvolutionID, rows[0].StepID).Scan(&raw))
			requireOK(t, json.Unmarshal(raw, &sample))
			if sample.FirstPass || !sample.CrashOrTimeout {
				t.Fatal(sample)
			}
		})
	}

}

func TestSprint3Feishu(t *testing.T) {
	for _, scenario := range []string{"live", "codex-approve", "codex-reject", "codex-unknown", "codex-web", "codex-group", "codex-empty", "deepseek", "deepseek-revoked", "restart-after-attachment", "restart-after-lost-im-receipt", "upgrade-legacy-attachment", "upgrade-token-retry", "upgrade-token-exhausted", "upgrade-lost-create-receipt", "upgrade-stale-epoch"} {
		t.Run(scenario, func(t *testing.T) { sprint3Feishu(t, scenario) })
	}
}
func sprint3Feishu(t *testing.T, scenario string) {
	modelChat := strings.HasPrefix(scenario, "deepseek")
	codex := strings.HasPrefix(scenario, "codex-")
	restart, lostReceipt := !codex && !modelChat && scenario != "live", scenario == "restart-after-lost-im-receipt"
	staleEpoch := scenario == "upgrade-stale-epoch"
	legacy := strings.HasPrefix(scenario, "upgrade-")
	mid := "reply"
	if legacy {
		mid = "replacement-reply"
	}
	for _, profile := range []string{"demo", "private-bench"} {
		if _, err := parseArgs([]string{"--profile", profile, "--feishu-env", "fixture"}); err == nil {
			t.Fatal(profile)
		}
	}
	type peer struct {
		net.Conn
		r *bufio.Reader
	}
	peers := make(chan peer, 1)
	cards := make(chan string, 16)
	var attachments atomic.Int32
	var recoveryTokens, replacementCreates atomic.Int32
	var finalContent atomic.Value
	var readbacks atomic.Int32
	startedReply := make(chan struct{})
	replyBarrier, releaseReply := context.WithCancel(t.Context())
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/callback/ws/endpoint":
			fmt.Fprintf(w, `{"code":0,"data":{"URL":"ws://%s/socket?service_id=42","ClientConfig":{"ReconnectCount":1,"ReconnectInterval":1,"PingInterval":60}}}`, r.Host)
		case r.URL.Path == "/socket":
			conn, rw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			if _, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:])); err != nil {
				t.Error(err)
				return
			}
			if err = rw.Flush(); err != nil {
				t.Error(err)
				return
			}
			peers <- peer{conn, rw.Reader}
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			if legacy && attachments.Load() > 0 {
				attempt := recoveryTokens.Add(1)
				if scenario == "upgrade-token-exhausted" || (scenario == "upgrade-token-retry" && attempt == 1) {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			}
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture","expire":7200}`)
		case r.Method == "GET" && r.URL.Path == "/open-apis/im/v1/messages/reply":
			if r.URL.Query().Get("card_msg_content_type") != "user_card_content" {
				t.Error("missing original card query")
			}
			content, ok := finalContent.Load().(string)
			if !ok {
				w.WriteHeader(404)
				return
			}
			readbacks.Add(1)
			data, err := json.Marshal(map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{"message_id": "reply", "chat_id": "chat", "body": map[string]string{"content": content}}}}})
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := w.Write(data); err != nil {
				t.Error(err)
			}
		case r.Method == "GET" && r.URL.Path == "/open-apis/im/v1/messages/in":
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"in","chat_id":"chat","thread_id":"thread"}]}}`)
		case r.Method == "GET" && r.URL.Path == "/open-apis/im/v1/messages" && r.URL.Query().Get("container_id") == "thread":
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"reply","chat_id":"chat","msg_type":"card","sender":{"id":"app"}}]}}`)
		case r.Method == "POST" && r.URL.Path == "/open-apis/cardkit/v1/cards/id_convert":
			var q struct {
				ID string `json:"message_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.ID != "reply" {
				t.Error("unexpected receipt lookup", q, err)
			}
			fmt.Fprint(w, `{"code":0,"data":{"card_id":"entity"}}`)
		case strings.Contains(r.URL.Path, "/cards"):
			want := http.MethodPut
			switch r.URL.Path {
			case "/open-apis/cardkit/v1/cards":
				want = http.MethodPost
			case "/open-apis/cardkit/v1/cards/entity/settings":
				want = http.MethodPatch
			case "/open-apis/cardkit/v1/cards/entity", "/open-apis/cardkit/v1/cards/replacement":
			default:
				http.NotFound(w, r)
				return
			}
			if r.Method != want {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			if r.Method == http.MethodPost && legacy && attachments.Load() > 0 {
				replacementCreates.Add(1)
				if scenario == "upgrade-lost-create-receipt" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			}
			if lostReceipt && r.Method == "PUT" {
				var update struct{ Card struct{ Data string } }
				if err := json.Unmarshal(data, &update); err != nil {
					t.Error(err)
					return
				}
				if strings.Contains(update.Card.Data, "approval-card") {
					if finalContent.Load() != nil {
						t.Error("repeated an accepted final PUT")
					}
					finalContent.Store(update.Card.Data)
					cards <- r.Method + " " + string(data)
					w.WriteHeader(503)
					return
				}
			}
			cards <- r.Method + " " + string(data)
			if legacy && attachments.Load() > 0 {
				fmt.Fprint(w, `{"code":0,"data":{"card_id":"replacement"}}`)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"card_id":"entity"}}`)
		case strings.HasSuffix(r.URL.Path, "/reply"):
			if attachments.Add(1) == 1 {
				close(startedReply)
			}
			select {
			case <-replyBarrier.Done():
			case <-r.Context().Done():
				return
			}
			if lostReceipt {
				w.WriteHeader(503)
				return
			} // IM accepted the attachment, but its response was lost.
			if legacy && attachments.Load() == 2 {
				if r.URL.Path != "/open-apis/im/v1/messages/in/reply" {
					t.Error("replacement attached outside original thread", r.URL.Path)
				}
				fmt.Fprintf(w, `{"code":0,"data":{"message_id":%q}}`, mid)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"reply"}}`)
		default:
			fmt.Fprint(w, `{"code":0,"data":{"reaction_id":"reaction"}}`)
		}
	}))
	defer mock.Close()
	profile := "eval"
	if restart {
		profile = "prod"
	}
	cfg := testConfig(t, profile)
	if modelChat {
		cfg.providersEnv = filepath.Join(t.TempDir(), "providers.env")
		requireOK(t, os.WriteFile(cfg.providersEnv, []byte("DEEPSEEK_API_KEY=test-fixture"), 0600))
	}
	cfg.feishuConfig = &feishu.Config{AppID: "app", AppSecret: "fixture", TenantKey: "tenant", ChatID: "chat", OwnerOpenID: "human", BaseURL: mock.URL, AllowLoopbackInsecure: true}

	var repo string
	if codex {
		cfg.feishuConfig.SurfaceMode = "owner"
		cfg.cockpitOrigin = "https://cockpit.example.test"
		repo = filepath.Join(t.TempDir(), "repo")
		requireOK(t, os.Mkdir(repo, 0700))
		hostNet, err := os.Readlink("/proc/self/ns/net")
		requireOK(t, err)
		script := "#!/bin/sh\nset -eu\ntest \"$PWD\" = /work\ntest \"$(readlink /proc/self/ns/net)\" != '" + hostNet + "'\ncat >/dev/null\necho complete > sandbox-result\necho isolated\n"
		requireOK(t, os.WriteFile(filepath.Join(repo, "fixture-harness"), []byte(script), 0700))
		for _, args := range [][]string{{"init", "-q"}, {"add", "fixture-harness"}, {"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture"}} {
			requireOK(t, exec.Command("git", append([]string{"-C", repo}, args...)...).Run())
		}
		cfg.repositoryFile = filepath.Join(t.TempDir(), "repos.json")
		bindings, err := json.Marshal(map[string]any{repo: map[string]any{"git_dir": filepath.Join(repo, ".git"), "source_space_id": "owner:personal", "min_egress_rank": 1}})
		requireOK(t, err)
		requireOK(t, os.WriteFile(cfg.repositoryFile, bindings, 0600))
		if scenario == "codex-group" {
			cfg.feishuConfig.SurfaceMode = "project_group"
			cfg.feishuConfig.SpaceID = "external:fixture"
		}
		if scenario == "codex-empty" {
			cfg.repositoryFile = ""
		}
		cfg.offlineHarness = "/work/fixture-harness"
		if _, ok := vessel.DiscoverDelegatedCgroupRoot(); !ok {
			cfg.sandboxOptions.AllowPGIDFallbackForTest = true
		}
	}
	a, err := start(cfg)
	requireOK(t, err)
	defer func() {
		if a != nil {
			requireOK(t, a.close())
		}
	}()
	finishModel, releaseModel := context.WithCancel(t.Context())
	defer releaseModel()
	if modelChat {
		a.sentinel = newChatPeer(t, a, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"chat-progress"}}]}`)
			w.(http.Flusher).Flush()
			select {
			case <-finishModel.Done():
			case <-r.Context().Done():
				return
			}
			fmt.Fprintf(w, "data: %s\n", fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, "chat-finish"+strings.Repeat("文", 11000)))
			fmt.Fprintln(w, "data: [DONE]")
		})
	}
	var p peer
	select {
	case p = <-peers:
	case <-time.After(3 * time.Second):
		t.Fatal("Feishu connection timeout")
	}
	defer p.Close()
	seq := uint64(0)
	send := func(kind, event string) {
		t.Helper()
		seq++
		packet := feishu.Frame{Method: 1, Service: 42, SeqID: seq, Headers: []feishu.Header{{Key: "type", Value: kind}}, Payload: []byte(event)}
		raw, err := packet.MarshalBinary()
		requireOK(t, err)
		h := []byte{0x82}
		if len(raw) < 126 {
			h = append(h, byte(len(raw)))
		} else {
			h = binary.BigEndian.AppendUint16(append(h, 126), uint16(len(raw)))
		}
		start := time.Now()
		requireOK(t, p.SetDeadline(start.Add(2*time.Second)))
		_, err = p.Write(append(h, raw...))
		requireOK(t, err)
		_, raw = frame3(t, p.r)
		var ack feishu.Frame
		requireOK(t, ack.UnmarshalBinary(raw))
		var response feishu.CallbackResponse
		requireOK(t, json.Unmarshal(ack.Payload, &response))
		if response.Code != 200 || ack.SeqID != seq || time.Since(start) >= 500*time.Millisecond {
			t.Fatalf("ACK %d seq %d after %v", response.Code, ack.SeqID, time.Since(start))
		}
	}
	envelope := func(kind, id, event string) string {
		return fmt.Sprintf(`{"schema":"2.0","header":{"app_id":"app","tenant_key":"tenant","event_id":%q,"event_type":%q},"event":%s}`, id, kind, event)
	}
	incoming := envelope("im.message.receive_v1", "delivery", `{"sender":{"sender_type":"user","sender_id":{"open_id":"human"}},"message":{"message_id":"in","chat_id":"chat","thread_id":"thread","message_type":"text","content":"{\"text\":\"hello\"}"}}`)
	defer releaseReply()
	if codex {
		command := "/codex repo inspect fixture"
		if scenario == "codex-unknown" {
			command = "/codex /etc inspect fixture"
		}
		incoming = strings.Replace(incoming, "hello", command, 1)
	}
	send("event", incoming)
	take := func() string {
		t.Helper()
		select {
		case s := <-cards:
			return s
		case <-time.After(4 * time.Second):
			t.Fatal("missing card operation")
			return ""
		}
	}
	needsText(t, take(), `streaming_mode\":true`)
	inbox, err := sql.Open("sqlite", filepath.Join(cfg.dir, "feishu-inbox.db")+"?_pragma=busy_timeout(5000)")
	requireOK(t, err)
	defer inbox.Close()
	jobStatus := func() string {
		t.Helper()
		var status string
		requireOK(t, inbox.QueryRow("SELECT status FROM bridge_jobs WHERE kind='message' AND message='in'").Scan(&status))
		return status
	}
	select {
	case <-startedReply:
	case <-time.After(3 * time.Second):
		t.Fatal("missing initial IM attachment")
	}
	if status := jobStatus(); status != "pending" {
		t.Fatal("message completed before an IM receipt", status)
	}
	releaseReply()
	run := surfaceID("run", "tenant", "app", "chat", "in")
	if codex {
		needsText(t, take(), "PATCH ", `streaming_mode\":false`)
		put := take()
		needsText(t, put, "PUT ")
		if msg := map[string]string{"codex-unknown": "仓库未登记", "codex-group": "仅限主人会话", "codex-empty": "未登记代码仓库"}[scenario]; msg != "" {
			needsText(t, put, msg)
			_, err := a.kernel.GetRun(t.Context(), run)
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("unregistered repo created run", err)
			}
			return
		}
		state, err := a.kernel.GetRun(t.Context(), run)
		requireOK(t, err)
		cmds, err := a.kernel.StrategyCommands(t.Context(), run, 0)
		requireOK(t, err)
		if state.State != "waiting_gate" || len(cmds) != 1 || cmds[0].Kind != "RequestGate" {
			t.Fatal("premature dispatch", state.State, cmds)
		}
		pending, err := a.kernel.PendingGateApprovals(t.Context(), run)
		requireOK(t, err)
		if len(pending) != 1 {
			t.Fatal(pending)
		}
		item := pending[0]
		needsText(t, put, repo, "inspect fixture", "git worktree", "批准", "驳回", "/#approvals", item.Digest[:12])
		tree, err := a.instanceWorktree(run)
		requireOK(t, err)
		if _, err = os.Stat(tree); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("early worktree", err)
		}
		var update struct{ Card struct{ Data string } }
		requireOK(t, json.Unmarshal([]byte(strings.TrimPrefix(put, "PUT ")), &update))
		var final struct {
			Body struct {
				Elements []struct {
					Behaviors []struct{ Value json.RawMessage }
				}
			}
		}
		requireOK(t, json.Unmarshal([]byte(update.Card.Data), &final))
		kind := strings.TrimPrefix(scenario, "codex-")
		if scenario == "codex-web" {
			kind = "approve"
		}
		var value json.RawMessage
		for _, e := range final.Body.Elements {
			for _, b := range e.Behaviors {
				if strings.Contains(string(b.Value), `"`+kind+`"`) {
					value = b.Value
				}
			}
		}
		if !strings.Contains(string(value), item.Digest) {
			t.Fatal("missing bound action")
		}
		if scenario == "codex-web" {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://unix/api/v1/approvals/"+item.ID+"/decide", strings.NewReader(fmt.Sprintf(`{"approval_id":%q,"action_digest":%q,"decision":"approve"}`, item.ID, item.Digest)))
			requireOK(t, err)
			resp, err := socketClient(t, filepath.Join(a.runDir, "cockpit.sock")).Do(req)
			requireOK(t, err)
			resp.Body.Close()
			if resp.StatusCode != 204 {
				t.Fatal(resp.Status)
			}
		} else {
			send("card", envelope("card.action.trigger", "command-click", fmt.Sprintf(`{"operator":{"tenant_key":"tenant","open_id":"human"},"context":{"open_message_id":"reply","open_chat_id":"chat"},"action":{"tag":"button","value":%s}}`, value)))
		}
		want := "succeeded"
		if kind == "reject" {
			want = "canceled"
		}
		for until := time.Now().Add(6 * time.Second); ; {
			state, err = a.kernel.GetRun(t.Context(), run)
			requireOK(t, err)
			if state.State == want {
				break
			}
			if time.Now().After(until) {
				t.Fatal("terminal run", state.State)
			}
			time.Sleep(5 * time.Millisecond)
		}
		needsText(t, take(), "PUT ", want)
		for until := time.Now().Add(3 * time.Second); ; {
			var confirmed bool
			requireOK(t, a.cockpitDB.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM card_runs WHERE run=? AND state='finalized' AND command_stage=2 AND pending_op IS NULL)`, run).Scan(&confirmed))
			if confirmed {
				break
			}
			if time.Now().After(until) {
				t.Fatal("missing confirmed terminal card receipt")
			}
			time.Sleep(5 * time.Millisecond)
		}
		if kind == "reject" {
			if _, err = os.Stat(tree); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("rejection launched", err)
			}
		} else {
			b, err := os.ReadFile(filepath.Join(tree, "sandbox-result"))
			requireOK(t, err)
			if string(b) != "complete\n" {
				t.Fatal("missing sandbox output")
			}
			if _, err := os.Stat(filepath.Join(repo, "sandbox-result")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("modified source worktree")
			}
			info, err := os.Stat(filepath.Join(tree, ".git"))
			requireOK(t, err)
			if !info.IsDir() {
				t.Fatal("missing independent worktree")
			}
			entries, err := a.kernel.ListBlackboard(t.Context(), axis.AuthenticatedIdentity("owner", "human"), state.MatterID, 3)
			requireOK(t, err)
			found := false
			for _, entry := range entries {
				if entry.Kind == "step_result" && entry.Summary == "S1 succeeded" {
					found = true
				}
			}
			if !found {
				t.Fatal(entries)
			}
		}
		return
	}
	record, err := a.kernel.GetRun(t.Context(), run)
	requireOK(t, err)
	if record.MatterID != surfaceID("matter", "tenant", "app", "chat", "owner:personal", "thread") {
		t.Fatal(record)
	}
	if modelChat {
		needsText(t, take(), "chat-progress")
		if scenario == "deepseek-revoked" {
			requireOK(t, a.kernel.RevokeGrant(t.Context(), axis.GrantKey{PrincipalID: "owner", SpaceID: "owner:personal", Role: "read_full"}))
		}
		releaseModel()
		needsText(t, take(), "PATCH")
		final := take()
		if len(final)-len("PUT ") > feishu.MaxCardPayload {
			t.Fatal("oversized card")
		}
		if scenario == "deepseek-revoked" {
			if strings.Contains(final, "chat-progress") || strings.Contains(final, "chat-finish") {
				t.Fatal("revocation leaked final reply")
			}
			needsText(t, final, "状态已更新")
		} else {
			needsText(t, final, "PUT", "chat-progresschat-finish")
		}
		deadline := time.Now().Add(3 * time.Second)
		for jobStatus() != "done" {
			if time.Now().After(deadline) {
				t.Fatal("message did not finish")
			}
			time.Sleep(time.Millisecond)
		}
		result, err := a.kernel.GetRun(t.Context(), run)
		requireOK(t, err)
		if scenario == "deepseek" && result.State != "succeeded" || scenario == "deepseek-revoked" && result.State != "failed" {
			t.Fatal(result.State)
		}
		if scenario == "deepseek" {
			// A crash can leave the IM receipt durable before feedback routing is registered.
			_, err = inbox.Exec("DELETE FROM reaction_targets WHERE message='reply'; UPDATE bridge_jobs SET status='pending' WHERE message='in' AND kind='message'")
			requireOK(t, err)
			send("event", incoming)
			deadline = time.Now().Add(3 * time.Second)
			for jobStatus() != "done" && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			var thread string
			requireOK(t, inbox.QueryRow("SELECT thread FROM reaction_targets WHERE tenant='tenant' AND app='app' AND message='reply'").Scan(&thread))
			if thread != "thread" || attachments.Load() != 1 || jobStatus() != "done" {
				t.Fatal("live replay lost its feedback binding")
			}
		}
		return
	}
	if !lostReceipt {
		needsText(t, take(), "Run dispatched")
		waitDone := func() {
			t.Helper()
			deadline := time.Now().Add(3 * time.Second)
			for jobStatus() != "done" {
				if time.Now().After(deadline) {
					t.Fatal("missing durable card handoff")
				}
				time.Sleep(time.Millisecond)
			}
		}
		waitDone()
		// Simulate a lost local completion after Axis, Lens and IM have bound
		// their receipts. The same delivery should reconcile without issuing
		// another dispatch or attachment.
		_, err = inbox.Exec("UPDATE bridge_jobs SET status='pending' WHERE kind='message' AND message='in'")
		requireOK(t, err)
		send("event", incoming)
		waitDone()
		if attachments.Load() != 1 {
			t.Fatal("replayed confirmed IM attachment", attachments.Load())
		}
	}
	waitAtContinueGate(t, a, run)
	if restart {
		requireOK(t, a.close())
		requireOK(t, p.Close())
		select {
		case early := <-cards:
			t.Fatalf("old daemon sent final update %s", early)
		default:
		}
		offline := cfg
		offline.feishuConfig = nil
		a, err = start(offline)
		requireOK(t, err)
	}
	digest := localIntent(t, a, run, "approval-card")
	if restart {
		var state, card string
		requireOK(t, a.cockpitDB.QueryRow("SELECT state,card_id FROM card_runs WHERE run=?", run).Scan(&state, &card))
		if state != "streaming" || card != "entity" {
			t.Fatal(state, card)
		}
		if legacy {
			_, err := a.cockpitDB.Exec(`ALTER TABLE card_runs RENAME TO modern_cards;
CREATE TABLE card_runs(tenant TEXT,app TEXT,message TEXT,run TEXT NOT NULL,step TEXT NOT NULL,epoch INTEGER NOT NULL,PRIMARY KEY(tenant,app,message));
INSERT INTO card_runs SELECT tenant,app,message,run,step,epoch FROM modern_cards;
DROP TABLE modern_cards;`)
			requireOK(t, err)
			if staleEpoch {
				_, err := a.cockpitDB.Exec("UPDATE card_runs SET epoch=epoch-1")
				requireOK(t, err)
			}
		}
		requireOK(t, a.close())
		a, err = start(cfg)
		requireOK(t, err)
		select {
		case p = <-peers:
		case <-time.After(3 * time.Second):
			t.Fatal("missing restarted bridge")
		}
		defer p.Close()
	}

	if scenario == "upgrade-token-exhausted" || scenario == "upgrade-lost-create-receipt" {
		deadline := time.Now().Add(10 * time.Second)
		var attempts int
		var pending sql.NullString
		for {
			var state sql.NullString
			requireOK(t, a.cockpitDB.QueryRow("SELECT state,recovery_attempts,pending_op FROM card_runs WHERE message='reply'").Scan(&state, &attempts, &pending))
			if state.String == "abandoned" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected abandonment after %d token requests and %d creates", recoveryTokens.Load(), replacementCreates.Load())
			}
			time.Sleep(10 * time.Millisecond)
		}
		if scenario == "upgrade-token-exhausted" {
			if attempts != 3 || recoveryTokens.Load() != 3 || replacementCreates.Load() != 0 || pending.Valid {
				t.Fatalf("token exhaustion: attempts=%d tokens=%d creates=%d pending=%v", attempts, recoveryTokens.Load(), replacementCreates.Load(), pending)
			}
		} else if attempts != 1 || replacementCreates.Load() != 1 || pending.String != "legacy_create" {
			t.Fatalf("uncertain create: attempts=%d creates=%d pending=%v", attempts, replacementCreates.Load(), pending)
		}
		if attachments.Load() != 1 {
			t.Fatalf("unexpected replacement attachment after abandonment: %d attachments", attachments.Load())
		}
		return
	}
	if legacy {
		needsText(t, take(), "POST ", `streaming_mode\":false`)
	} else {
		needsText(t, take(), "PATCH ", `streaming_mode\":false`)
	}
	var update struct{ Card struct{ Data string } }
	finalPut := take()
	if !strings.HasPrefix(finalPut, "PUT ") {
		t.Fatal("expected final PUT")
	}
	requireOK(t, json.Unmarshal([]byte(strings.TrimPrefix(finalPut, "PUT ")), &update))
	if staleEpoch {
		needsText(t, update.Card.Data, "状态已更新")
		if strings.Contains(update.Card.Data, digest) || strings.Contains(update.Card.Data, "button") {
			t.Fatal("replacement exposed a decision after the delivery epoch changed")
		}
		return
	}
	var final struct {
		Body struct {
			Elements []struct {
				Behaviors []struct{ Value json.RawMessage }
			}
		}
	}
	requireOK(t, json.Unmarshal([]byte(update.Card.Data), &final))
	var action json.RawMessage
	for _, elem := range final.Body.Elements {
		for _, beh := range elem.Behaviors {
			if strings.Contains(string(beh.Value), `"approve"`) {
				action = beh.Value
			}
		}
	}
	if !strings.Contains(string(action), digest) {
		t.Fatal("missing bound L2 button", string(action))
	}
	if lostReceipt {
		deadline := time.Now().Add(4 * time.Second)
		for {
			var state string
			requireOK(t, a.cockpitDB.QueryRow("SELECT state FROM card_runs WHERE message='reply'").Scan(&state))
			if state == "finalized" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("accepted PUT was not reconciled")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if readbacks.Load() != 1 {
			t.Fatal("wrong number of IM readbacks", readbacks.Load())
		}
	}
	send("card", envelope("card.action.trigger", "click", fmt.Sprintf(`{"operator":{"tenant_key":"tenant","open_id":"human"},"context":{"open_message_id":%q,"open_chat_id":"chat"},"action":{"tag":"button","value":%s}}`, mid, action)))
	var step string
	requireOK(t, a.cockpitDB.QueryRow("SELECT step FROM card_runs WHERE message=?", mid).Scan(&step))
	requireOK(t, a.traces.RecordStepSignal(t.Context(), lens.StepSignal{SignalID: "proxy", RunID: run, StepID: step, ContextBucket: "fixture", ModelRoute: "local-gpu", ProxySignalsJSON: json.RawMessage("{}"), RecordedAt: time.Now().Add(-time.Second)}))
	send("event", envelope("im.message.reaction.created_v1", "reaction", fmt.Sprintf(`{"message_id":%q,"operator_type":"user","user_id":{"open_id":"human"},"reaction_type":{"emoji_type":"THUMBSDOWN"}}`, mid)))
	key := surfaceID("rework", "tenant", "app", "reaction")
	deadline := time.Now().Add(3 * time.Second)
	for {
		trace, err := a.traces.Get(t.Context(), key)
		if err == nil && trace.Reference == run {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) || time.Now().After(deadline) {
			t.Fatal("missing rework trace", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	signals, err := a.traces.QueryBucketSignals(t.Context(), "fixture", time.Time{})
	requireOK(t, err)
	if len(signals) != 2 || signals[1].StepSignalID != "proxy" {
		t.Fatal(signals)
	}
	entries, err := a.kernel.ListBlackboard(t.Context(), axis.AuthenticatedIdentity("owner", "human"), record.MatterID, 3)
	requireOK(t, err)
	for _, entry := range entries {
		if entry.Kind == "gate_receipt" && entry.ProducerRunID == run && entry.Summary == "approve "+digest {
			var state, digest, entity string
			var sequence int
			requireOK(t, a.cockpitDB.QueryRow("SELECT state,sequence,final_digest,card_id FROM card_runs WHERE message=?", mid).Scan(&state, &sequence, &digest, &entity))
			expectedAttachments, expectedEntity := int32(1), "entity"
			expectedSequence := 3
			if legacy {
				expectedSequence, expectedAttachments, expectedEntity = 1, 2, "replacement"
				if count := replacementCreates.Load(); count != 1 {
					t.Fatalf("sent %d replacement creates, want 1", count)
				}
				if scenario == "upgrade-token-retry" {
					var attempts int
					requireOK(t, a.cockpitDB.QueryRow("SELECT recovery_attempts FROM card_runs WHERE message='reply'").Scan(&attempts))
					if attempts != 2 || recoveryTokens.Load() != 2 {
						t.Fatalf("expected two attempts, got %d attempts and %d token requests", attempts, recoveryTokens.Load())
					}
				}
			}
			if lostReceipt {
				expectedSequence = 2
			}
			if state != "finalized" || sequence != expectedSequence || digest != axis.ArtifactDigest(strings.TrimPrefix(finalPut, "PUT ")) || attachments.Load() != expectedAttachments || entity != expectedEntity {
				t.Fatal(state, sequence, digest, attachments.Load())
			}
			return
		}
	}
	t.Fatal("Feishu decision lacks Axis gate receipt")
}

func TestSprint3MissingCardAttachmentHasBoundedQuota(t *testing.T) {
	cfg := testConfig(t, "prod")
	a, err := start(cfg)
	requireOK(t, err)
	// The entity receipt committed, but the process stopped before the reply POST.
	_, err = a.cockpitDB.Exec(`INSERT INTO card_runs(tenant,app,run,step,epoch,card_id,state,chat,actor,space,rank,inbound,thread)
 VALUES('tenant','app','run','step',1,'orphan','streaming','chat','human','owner:personal',1,'in','thread')`)
	requireOK(t, err)
	requireOK(t, a.close())

	file := filepath.Join(cfg.dir, "feishu-inbox.db")
	inbox, err := feishu.OpenDefault(file)
	requireOK(t, err)
	defer inbox.Close()
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(5000)")
	requireOK(t, err)
	defer db.Close()
	const baseline = feishu.DefaultMonthlyLimit - 4
	month := time.Now().UTC().Format("2006-01")
	_, err = db.Exec("INSERT INTO card_quota VALUES('tenant',?,?)", month, baseline)
	requireOK(t, err)

	var lookups atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture","expire":7200}`)
		case r.URL.Path == "/open-apis/im/v1/messages/in":
			if lookups.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"in","chat_id":"chat","thread_id":"thread"}]}}`)
		case r.URL.Path == "/open-apis/im/v1/messages" && r.URL.Query().Get("container_id") == "thread":
			lookups.Add(1)
			// A transient error on the last slot must also terminate recovery.
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.URL.Path == "/callback/ws/endpoint":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected recovery call %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	cfg.feishuConfig = &feishu.Config{AppID: "app", AppSecret: "fixture", TenantKey: "tenant", ChatID: "chat", BaseURL: mock.URL, AllowLoopbackInsecure: true}
	for _, want := range []string{"streaming", "abandoned", "abandoned"} {
		func() {
			a, err := start(cfg)
			requireOK(t, err)
			defer func() { requireOK(t, a.close()) }()
			deadline := time.Now().Add(5 * time.Second)
			for {
				var state string
				var attempts int
				requireOK(t, a.cockpitDB.QueryRow("SELECT state,recovery_attempts FROM card_runs WHERE card_id='orphan'").Scan(&state, &attempts))
				if state == want && attempts == int(lookups.Load()) && attempts > 0 && attempts <= 3 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("expected %s, got %s after %d attempts (%d lookups)", want, state, attempts, lookups.Load())
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}
	var used int
	requireOK(t, db.QueryRow("SELECT reserved FROM card_quota WHERE tenant='tenant' AND month=?", month).Scan(&used))
	if used-baseline != 3 || lookups.Load() != 3 {
		t.Fatalf("charged %d for %d lookups", used-baseline, lookups.Load())
	}
	ack, err := inbox.Receive(t.Context(), []byte(`{"schema":"2.0","header":{"tenant_key":"tenant","event_id":"another","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"human"}},"message":{"message_id":"unrelated","message_type":"text","content":"{\"text\":\"hello\"}"}}}`), time.Now())
	requireOK(t, err)
	if !ack.ReplyReserved {
		t.Fatal("recovery exhausted the unrelated reply reservation")
	}
}

func TestSprint3NewDemoMatterExecutesCassette(t *testing.T) {
	cfg := testConfig(t, "demo")
	cfg.cassette = filepath.Join(t.TempDir(), "fixture.json")
	requireOK(t, os.WriteFile(cfg.cassette, []byte(`{"prompt":"recorded response"}`), 0600))
	a, err := start(cfg)
	requireOK(t, err)
	defer func() { requireOK(t, a.close()) }()
	ctx := t.Context()
	client := socketClient(t, filepath.Join(a.runDir, "cockpit.sock"))
	defer client.CloseIdleConnections()
	post := func(body string, want int) {
		t.Helper()
		resp, err := client.Post("http://unix/api/v1/runs", "application/json", strings.NewReader(body))
		requireOK(t, err)
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: got %s", body, resp.Status)
		}
	}
	for _, id := range []string{"default-demo", "explicit-demo"} {
		rank := ""
		if id == "explicit-demo" {
			rank = `"egress_rank":0,`
		}
		post(fmt.Sprintf(`{%s"run_id":%q,"strategy":"single_agent","plan":{"goal":"prompt"}}`, rank, id), 200)
		state, err := a.kernel.GetRun(ctx, id)
		requireOK(t, err)
		m, err := a.kernel.GetMatter(ctx, state.MatterID)
		requireOK(t, err)
		if m.MaxEgressRank != axis.T2Shareable {
			t.Fatal(m)
		}
		cmds, err := a.kernel.StrategyCommands(ctx, id, 0)
		requireOK(t, err)
		var step axis.DispatchStep
		requireOK(t, json.Unmarshal(cmds[0].Arguments, &step))
		if step.Model != "cassette" {
			t.Fatal(step)
		}
		requireOK(t, a.kernel.ActivateLease(ctx, cmds[0].LeaseID, nil, nil))
		resp, err := a.sentinel.Client(id, step.Model, vessel.EgressRank(step.DestClearance)).Post("http://cassette/replay", "text/plain", strings.NewReader(step.Goal))
		requireOK(t, err)
		raw, err := io.ReadAll(resp.Body)
		requireOK(t, err)
		requireOK(t, resp.Body.Close())
		if string(raw) != "recorded response" {
			t.Fatal(string(raw))
		}
		requireOK(t, a.kernel.SettleStrategyStep(ctx, id, step.ID, cmds[0].LeaseID, state.WriterEpoch, axis.StepCompleted))
		state, err = a.kernel.GetRun(ctx, id)
		requireOK(t, err)
		if state.State != "succeeded" {
			t.Fatal(state)
		}
	}
	post(`{"run_id":"private-demo","egress_rank":3,"strategy":"single_agent","plan":{"goal":"local only","single":{"model":"cassette"}}}`, 409)
	if _, err := a.kernel.GetRun(ctx, "private-demo"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "sensitive", Title: "sensitive", Domain: "user.task", SpaceID: "owner:personal", MaxEgressRank: axis.T0LocalOnly}))
	requireOK(t, a.kernel.WriteBlackboard(ctx, axis.AuthenticatedIdentity("owner", "human"), axis.BlackboardEntry{MatterID: "sensitive", RefID: "private-input", SpaceID: "owner:personal", Kind: axis.HumanOverride, Summary: "fixture", EgressRank: axis.T0LocalOnly}))
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:private-ref", SpaceID: "owner:personal", Role: "read_summary"}, MaxEgressRank: axis.T0LocalOnly}))
	post(`{"run_id":"private-ref","matter_id":"sensitive","egress_rank":0,"strategy":"single_agent","plan":{"context_refs":["private-input"],"single":{"model":"cassette"}}}`, 409)
	if _, err := a.kernel.GetRun(ctx, "private-ref"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("uncleared dispatch committed", err)
	}

}

// Model a daemon exit immediately after Axis commits approval, before its
// asynchronous worker starts. Startup must settle the old lease exactly once.
func TestApprovedStepRestartBeforeSpawn(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t, "prod")
	a, err := start(cfg)
	requireOK(t, err)
	m := axis.Matter{ID: "interrupted-matter", SpaceID: "owner:personal", Title: "recovery fixture", Domain: "user.task", MaxEgressRank: 1}
	checked, err := a.writable(ctx, caller{subject: "owner"}, m)
	requireOK(t, err)
	in := axis.StartRunInput{RunInput: axis.RunInput{ID: "interrupted-worker", MatterID: m.ID, Strategy: "single_agent", TaintEgressRank: 1}, Plan: axis.RunPlan{Goal: "offline fixture", Single: axis.SingleAgentConfig{AdapterKind: "codex", Model: "local-gpu", RequireGate: true}}}
	requireOK(t, a.kernel.StartMatterRun(checked, m, in))
	cmds, err := a.kernel.StrategyCommands(ctx, in.ID, 0)
	requireOK(t, err)
	var gate axis.RequestGate
	requireOK(t, json.Unmarshal(cmds[0].Arguments, &gate))
	item := axis.GateApproval{ID: "interrupted", Run: in.ID, StepID: gate.StepID, ExpectedWriterEpoch: 1, Level: "L2", Title: "fixture", Digest: axis.ArtifactDigest("fixture"), Host: "S1", Path: "work", Rollback: "discard"}
	requireOK(t, a.requestApproval(ctx, item))
	requireOK(t, a.kernel.DecideGateApproval(ctx, axis.GateApprovalDecision{ID: item.ID, Digest: item.Digest, Actor: axis.AuthenticatedIdentity("owner", "human"), Decision: "approve"}, func(_ string, _ int64, apply func() error) error { return apply() }))
	requireOK(t, a.close())
	a, err = start(cfg)
	requireOK(t, err)
	defer func() { requireOK(t, a.close()) }()
	run, err := a.kernel.GetRun(ctx, in.ID)
	requireOK(t, err)
	if run.State != "failed" {
		t.Fatal(run.State)
	}
	path, err := a.instanceWorktree(in.ID)
	requireOK(t, err)
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("replayed approved execution", err)
	}
	requireOK(t, a.kernel.FailInterruptedApprovals(ctx))
}
