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
func localIntent(t *testing.T, a *application, run, id string) string {
	t.Helper()
	digest := axis.ArtifactDigest("bounded-action-" + id)
	raw, err := json.Marshal(approvalItem{ID: id, Level: "L2", Title: "Publish fixture", Digest: digest, Host: "fixture.invalid", Path: "/fixture", Rollback: "restore fixture"})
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
	var ticket struct{ Ticket string }
	requireOK(t, json.Unmarshal([]byte(b.api(t, "POST", "ws-ticket", `{"endpoint":"stream","purpose":"events","matter_id":"m","run_id":"r"}`, 200)), &ticket))
	stream := "stream?matter_id=m&run_id=r"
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
	digest := localIntent(t, a, "r", "A1")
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
	needsText(t, string(data), "approval.pending", `"run_id":"r"`)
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
	for range 2 {
		b.api(t, "POST", "approvals/A1/decide", decide(digest), 204)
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
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:r", SpaceID: "private-source", Role: "read_full"}, MaxEgressRank: 3}))
	b := browser3(t, a, s, "approvals", "decide", "tree")
	d := localIntent(t, a, "r", "bound")
	needsText(t, b.api(t, "GET", "approvals", "", 200), d)
	requireOK(t, a.kernel.RecordRunInput(ctx, "r", "private-source", 0))
	if strings.Contains(b.api(t, "GET", "approvals", "", 200), d) {
		t.Fatal("restricted intent visible")
	}
	b.api(t, "POST", "approvals/bound/decide", fmt.Sprintf(`{"approval_id":"bound","decision":"approve","action_digest":%q}`, d), 403)
	if strings.Contains(b.api(t, "GET", "matters/m/tree", "", 200), `"run_id":"r"`) {
		t.Fatal("restricted node visible")
	}
}

func TestSprint3Pilot(t *testing.T) {
	c := testConfig(t, "prod")
	a, err := start(c)
	requireOK(t, err)
	defer func() {
		if a != nil {
			requireOK(t, a.close())
		}
	}()
	ctx := t.Context()
	now := time.Now().UTC().Add(-time.Second)
	space := "owner:personal"
	contract := axis.EvolutionContract{EvolutionID: "EVO-breach", SpaceID: space, Ring: axis.Ring2Declarative, Hypothesis: "reduce rework", BaselineWindow: "last week", TriggerEvidence: []string{"signal-one"}, BaselineMetrics: axis.EvolutionBaselineMetrics{FirstPassRate: 0.5, AvgTokenCost: 2, MedianLatencyMs: 2}, TargetSLO: axis.SLOCondition{Metric: "first_pass_rate", Op: ">=", Threshold: 0.8, MinSampleSize: 1}, GuardrailSLOs: []axis.SLOCondition{{Metric: "security_or_redaction_failures", Op: "==", Threshold: 0}}, ObservationWindowHours: 1, CanaryRatio: 0.1, RollbackTargetRev: "baseline", FrozenAt: now.Add(-time.Minute)}
	matter := func(id string) {
		requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: id, SpaceID: space, Title: id, Domain: "system.evolution", MaxEgressRank: 1}))
	}
	matter("failed")
	sample := pilotSample{axis.SLOSample{RunID: "sample", FirstPass: true, SecurityOrRedactionFailure: true, ObservedAt: now}, "local-gpu"}
	v, err := a.rsi.ProposeAndEvaluateRing2(ctx, "failed", contract, []pilotSample{sample}, "route weights", "verified gates", now)
	requireOK(t, err)
	if v != axis.SLORolledBack {
		t.Fatal(v)
	}
	md, err := os.ReadFile(filepath.Join(a.evolutionLogDir, "EVO-breach.md"))
	requireOK(t, err)
	if strings.Count(string(md), "\n## ") != 6 {
		t.Fatal("six audit sections required")
	}
	matter("retry")
	contract.EvolutionID = "EVO-repeat"
	_, err = a.rsi.ProposeAndEvaluateRing2(ctx, "retry", contract, nil, "weights", "verified gates", now.Add(13*24*time.Hour))
	if !errors.Is(err, ErrCoolingDown) {
		t.Fatal(err)
	}
	contract.Hypothesis = "choose better route"
	contract.EvolutionID = "EVO-promote"
	contract.FrozenAt = time.Time{}
	matter("promoted")
	before, err := a.rsi.head(ctx, space)
	requireOK(t, err)
	_, err = a.rsi.ProposeAndEvaluateRing2(ctx, "promoted", contract, nil, "weights", "verified gates", now.Add(-2*time.Hour))
	if !errors.Is(err, axis.ErrObservationWindowOpen) {
		t.Fatal(err)
	}
	sample.SecurityOrRedactionFailure = false
	sample.ObservedAt = now.Add(-90 * time.Minute)
	v, err = a.rsi.ProposeAndEvaluateRing2(ctx, "promoted", contract, []pilotSample{sample}, "weights", "verified gates", now)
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
	next.FrozenAt = now.Add(-2 * time.Hour)
	collision := next
	collision.EvolutionID = "EVO-forge"
	matter("collision")
	if _, err := a.rsi.ProposeAndEvaluateRing2(ctx, "collision", collision, []pilotSample{sample}, "weights", "gates", now.Add(time.Millisecond)); err == nil {
		t.Fatal("claimed Forge ID entered pilot")
	}
	stable, err := a.rsi.head(ctx, space)
	requireOK(t, err)
	if !reflect.DeepEqual(stable, after) {
		t.Fatal("audit collision changed routing")
	}
	matter("second")
	next, err = a.kernel.FreezeEvolutionContract(ctx, "second", next)
	requireOK(t, err)
	if _, err := a.rsi.ProposeAndEvaluateRing2(ctx, "collision", next, []pilotSample{sample}, "weights", "gates", now.Add(time.Millisecond)); err == nil {
		t.Fatal("second matter acquired existing frozen Axis ID")
	}
	v, err = a.rsi.ProposeAndEvaluateRing2(ctx, "second", next, []pilotSample{sample}, "second revision", "verified gates", now.Add(time.Millisecond))
	requireOK(t, err)
	if v != axis.SLOPromoted {
		t.Fatal(v)
	}
	err = a.rsi.RollbackEvolution(ctx, next.EvolutionID, strings.Repeat("x", 801), time.Now())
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
}

func TestSprint3Feishu(t *testing.T) {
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
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture","expire":7200}`)
		case strings.Contains(r.URL.Path, "/cards"):
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			cards <- string(data)
			fmt.Fprint(w, `{"code":0,"data":{"card_id":"entity"}}`)
		case strings.HasSuffix(r.URL.Path, "/reply"):
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"reply"}}`)
		default:
			fmt.Fprint(w, `{"code":0,"data":{"reaction_id":"reaction"}}`)
		}
	}))
	defer mock.Close()
	cfg := testConfig(t, "eval")
	cfg.feishuConfig = &feishu.Config{AppID: "app", AppSecret: "fixture", TenantKey: "tenant", ChatID: "chat", OwnerOpenID: "human", BaseURL: mock.URL, AllowLoopbackInsecure: true}
	a, err := start(cfg)
	requireOK(t, err)
	defer func() { requireOK(t, a.close()) }()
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
	send("event", envelope("im.message.receive_v1", "delivery", `{"sender":{"sender_type":"user","sender_id":{"open_id":"human"}},"message":{"message_id":"in","chat_id":"chat","thread_id":"thread","message_type":"text","content":"{\"text\":\"hello\"}"}}`))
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
	run := surfaceID("run", "tenant", "app", "chat", "in")
	record, err := a.kernel.GetRun(t.Context(), run)
	requireOK(t, err)
	if record.MatterID != surfaceID("matter", "tenant", "app", "chat", "owner:personal", "thread") {
		t.Fatal(record)
	}
	needsText(t, take(), "Run dispatched")
	digest := localIntent(t, a, run, "approval-card")
	needsText(t, take(), `streaming_mode\":false`)
	var update struct{ Card struct{ Data string } }
	requireOK(t, json.Unmarshal([]byte(take()), &update))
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
	send("card", envelope("card.action.trigger", "click", fmt.Sprintf(`{"operator":{"tenant_key":"tenant","open_id":"human"},"context":{"open_message_id":"reply","open_chat_id":"chat"},"action":{"tag":"button","value":%s}}`, action)))
	var step string
	requireOK(t, a.cockpitDB.QueryRow("SELECT step FROM card_runs WHERE message='reply'").Scan(&step))
	requireOK(t, a.traces.RecordStepSignal(t.Context(), lens.StepSignal{SignalID: "proxy", RunID: run, StepID: step, ContextBucket: "fixture", ModelRoute: "local-gpu", ProxySignalsJSON: json.RawMessage("{}"), RecordedAt: time.Now().Add(-time.Second)}))
	send("event", envelope("im.message.reaction.created_v1", "reaction", `{"message_id":"reply","operator_type":"user","user_id":{"open_id":"human"},"reaction_type":{"emoji_type":"THUMBSDOWN"}}`))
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
	var decision string
	requireOK(t, a.cockpitDB.QueryRow("SELECT decision FROM approvals WHERE id='approval-card'").Scan(&decision))
	if decision != "approve" {
		t.Fatal(decision)
	}
}
