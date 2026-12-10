package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testConfig(t *testing.T, profile string, extraArgs ...string) config {
	t.Helper()
	dir := t.TempDir()
	requireOK(t, os.Chmod(dir, 0700))
	c, err := parseArgs(append([]string{"--profile", profile, "--data-dir", dir, "--registry-dir", "../../registry", "--listen", "127.0.0.1:0", "--preview-listen", "127.0.0.1:0"}, extraArgs...))
	requireOK(t, err)
	return c
}

// Populate the eval fixture through an independent writable archive handle.
func fixtureWriter(t *testing.T, a *application) *strata.Store {
	t.Helper()
	dir := filepath.Dir(a.runDir)
	store, err := strata.Open(filepath.Join(dir, "strata-user.db"), filepath.Join(dir, "cas-user"), "user")
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, store.Close()) })
	return store
}

func TestAssembly(t *testing.T) {
	c := testConfig(t, "eval")
	a, err := start(c)
	requireOK(t, err)
	socket := filepath.Join(c.dir, "run", "mcp.sock")
	t.Cleanup(func() {
		requireOK(t, a.close())
		if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("UDS after shutdown: %v", err)
		}
		for _, l := range []net.Listener{a.cockpit, a.previewHTTP} {
			conn, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
			if err == nil {
				conn.Close()
				t.Errorf("listener still open: %v", l.Addr())
			}
		}
	})
	for _, file := range []string{"axis.db", "lens.db", "strata-user.db", "strata-system.db"} {
		_, err := os.Stat(filepath.Join(c.dir, file))
		requireOK(t, err)
	}
	origin := "http://" + a.cockpit.Addr().String()
	httpClient := &http.Client{Timeout: 3 * time.Second}
	for path, key := range map[string]string{"/api/v1/health": "status", "/api/v1/profile": "profile"} {
		resp, err := httpClient.Get(origin + path)
		requireOK(t, err)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
			t.Fatal(resp.Status, resp.Header)
		}
		var body map[string]string
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		requireOK(t, err)
		if body[key] != map[string]string{"profile": "eval", "status": "ok"}[key] {
			t.Fatal(body)
		}
	}
	ctx := t.Context()
	const space = "owner:test"
	key := axis.GrantKey{PrincipalID: "reader", SpaceID: space, Role: "read_full"}
	requireOK(t, a.kernel.CreateSpace(ctx, axis.Space{ID: space, Kind: "eval", MaxEgressRank: axis.T0LocalOnly}))
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: key, MaxEgressRank: axis.T0LocalOnly}))
	requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "matter", Title: "fixture", Domain: "user.task", SpaceID: space, MaxEgressRank: axis.T0LocalOnly}))
	requireOK(t, a.kernel.CreateRun(ctx, axis.RunInput{ID: "run", MatterID: "matter", Strategy: "single_agent"}))
	requireOK(t, a.kernel.CreateStep(ctx, axis.Step{ID: "step", RunID: "run", Kind: "tool", AdapterKind: "in_process"}))
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:run", SpaceID: space, Role: "read_full"}, MaxEgressRank: axis.T0LocalOnly}))
	d, err := a.kernel.EvaluateSpaceACL(ctx, key, axis.T0LocalOnly)
	requireOK(t, err)
	scope := vessel.TokenScope{Subject: key.PrincipalID, MatterID: "matter", RunID: "run", StepID: "step", DestClearance: vessel.T0LocalOnly,
		AllowedSpaces: map[string]vessel.EgressRank{space: vessel.T0LocalOnly, "other": vessel.T0LocalOnly},
		AllowedTools:  map[string]struct{}{"strata.search": {}}, GrantEpoch: d.GrantEpoch, ExpiresAt: time.Now().Add(time.Minute)}
	token, err := a.issueToken(ctx, "openai-official", scope)
	requireOK(t, err)
	archive := fixtureWriter(t, a)
	put := func(i int, spaceID, text, source, version, corrects string, rank int) string {
		t.Helper()
		id := fmt.Sprintf("018f0000-0000-7000-8000-%012x", i)
		const stamp = "2026-01-01T00:00:00Z"
		e := strata.EnvelopeV2{SchemaVersion: "2.0", SpaceID: spaceID, EventID: id, EventType: "env.user.note", Source: strata.Source{Instance: "test", Key: source, Version: version}, OccurredAt: stamp, ReceivedAt: stamp, CommittedAt: stamp, EgressRank: rank, AuthorityRank: 50, Modality: "text", Blobs: []strata.Blob{}, CorrectsVersion: corrects}
		requireOK(t, archive.PutV2(ctx, e, "needle "+text))
		return id
	}
	put(1, space, "shareable", "shareable", "1", "", strata.EgressShareable)
	put(2, space, "owner", "owner", "1", "", strata.EgressOwnerCloud)
	dead := put(3, space, "revoked", "withdrawn", "1", "", strata.EgressShareable)
	_, err = archive.Revoke(ctx, space, dead, "withdrawn")
	requireOK(t, err)
	put(4, space, "superseded", "history", "1", "", strata.EgressShareable)
	put(5, space, "replacement", "history", "2", "1", strata.EgressLocalOnly)
	put(6, space, "local", "local", "1", "", strata.EgressLocalOnly)
	put(7, "other", "other", "other", "1", "", strata.EgressShareable)

	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	search := func(ticket, spaceID string, wantStatus int) []byte {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"strata.search","arguments":{"space_id":%q,"query":"needle"}}}`, spaceID)
		req, err := http.NewRequestWithContext(ctx, "POST", "http://unix/mcp", strings.NewReader(body))
		requireOK(t, err)
		req.Header.Set("Authorization", "Bearer "+ticket)
		resp, err := client.Do(req)
		requireOK(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		requireOK(t, err)
		if resp.StatusCode != wantStatus {
			t.Fatalf("MCP HTTP %d: %s", resp.StatusCode, data)
		}
		return data
	}
	assertHits := func(token string, want []string) {
		t.Helper()
		var reply struct {
			Result struct{ Content []struct{ Text string } }
		}
		requireOK(t, json.Unmarshal(search(token, space, 200), &reply))
		if len(reply.Result.Content) != 1 {
			t.Fatal("missing structured MCP result")
		}
		var hits []struct{ Text string }
		requireOK(t, json.Unmarshal([]byte(reply.Result.Content[0].Text), &hits))
		var got []string
		for _, hit := range hits {
			got = append(got, hit.Text)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("search hits: %q, want %q", got, want)
		}
	}
	assertHits(token.JTI, []string{"needle shareable", "needle owner"})
	run, err := a.kernel.GetRun(ctx, "run")
	requireOK(t, err)
	if run.TaintEgressRank != axis.T1OwnerCloud {
		t.Fatalf("search delivery taint = %v", run.TaintEgressRank)
	}
	checkBrowserSurfaces(t, a, scope)
	data := search(token.JTI, "other", 200)
	var withheld struct{ Error struct{ Code int } }
	requireOK(t, json.Unmarshal(data, &withheld))
	if withheld.Error.Code != -32001 || strings.Contains(string(data), "needle") {
		t.Fatalf("space outside live ACL: %s", data)
	}
	// Give a second principal a broad token but a narrower real Axis grant.
	scope.Subject = "public-reader"
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: scope.Subject, SpaceID: space, Role: "read_full"}, MaxEgressRank: axis.T2Shareable}))
	limited, err := a.issueToken(ctx, "openai-official", scope)
	requireOK(t, err)
	assertHits(limited.JTI, []string{"needle shareable"})
	requireOK(t, a.kernel.RevokeGrant(ctx, key))
	if data := search(token.JTI, space, 401); len(data) != 0 {
		t.Fatalf("revoked token returned %d bytes", len(data))
	}
	after, err := a.kernel.EvaluateSpaceACL(ctx, key, axis.T2Shareable)
	requireOK(t, err)
	if after.Allowed || after.GrantEpoch != d.GrantEpoch+1 {
		t.Fatalf("grant after revocation: %+v", after)
	}
}

func TestDemoRefusesSecretsBeforeOpeningResources(t *testing.T) {
	c := testConfig(t, "demo")
	requireOK(t, os.Mkdir(filepath.Join(c.dir, "secrets"), 0700))
	c.policy = "missing-policy"
	_, err := start(c)
	if err == nil || !strings.Contains(err.Error(), "refuses secrets") {
		t.Fatalf("profile validation: %v", err)
	}
	files, err := os.ReadDir(c.dir)
	requireOK(t, err)
	if len(files) != 1 || files[0].Name() != "secrets" {
		t.Fatal("created runtime resources before profile validation")
	}
}

// Exercise the two browser listeners with a dispatcher-selected run and a
// real preview worker socket. The preceding search has already raised taint.
func checkBrowserSurfaces(t *testing.T, a *application, scope vessel.TokenScope) {
	t.Helper()
	scope.AllowedTools = map[string]struct{}{"preview": {}, "cockpit.matters": {}}
	tok, err := a.issueToken(t.Context(), "local-gpu", scope)
	requireOK(t, err)
	worker := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("browser credentials reached preview socket")
		}
		w.Header().Set("Set-Cookie", "worker=unsafe")
		w.Header().Set("Content-Type", "text/html")
		_, err := io.WriteString(w, "run preview")
		if err != nil {
			t.Error(err)
		}
	}))
	requireOK(t, worker.Listener.Close())
	worker.Listener, err = net.Listen("unix", filepath.Join(a.runDir, "previews", scope.RunID+".sock"))
	requireOK(t, err)
	worker.Start()
	defer worker.Close()
	client := http.Client{Timeout: 3 * time.Second}
	for _, tc := range []struct {
		addr, host, path, body string
		status                 int
	}{
		{a.cockpit.Addr().String(), a.cockpit.Addr().String(), "/api/v1/matters", `{"matters":["matter"]}`, 200},
		{a.previewHTTP.Addr().String(), tok.PreviewID + ".preview.localhost", "/", "run preview", 200},
		{a.previewHTTP.Addr().String(), "other.preview.localhost", "/", "", 404},
		{a.previewHTTP.Addr().String(), tok.PreviewID + ".preview.localhost", "/api/v1/health", "", 404},
	} {
		req, err := http.NewRequestWithContext(t.Context(), "GET", "http://"+tc.addr+tc.path, nil)
		requireOK(t, err)
		req.Host = tc.host
		req.AddCookie(&http.Cookie{Name: "__Host-ayinos-preview", Value: tok.JTI})
		req.AddCookie(&http.Cookie{Name: "__Host-ayinos", Value: tok.JTI})
		resp, err := client.Do(req)
		requireOK(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		requireOK(t, err)
		if resp.StatusCode != tc.status || (tc.body != "" && strings.TrimSpace(string(body)) != tc.body) {
			t.Fatalf("%s%s: HTTP %d %q", tc.host, tc.path, resp.StatusCode, body)
		}
		if tc.host == tok.PreviewID+".preview.localhost" && (resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Referrer-Policy") != "no-referrer") {
			t.Fatal("preview response boundary")
		}
	}
}

func fixtureRun(t *testing.T) (*application, vessel.TokenScope) {
	t.Helper()
	c := testConfig(t, "eval")
	c.sandboxOptions.AllowPGIDFallbackForTest = true
	return fixtureWithConfig(t, c)
}

func fixtureWithConfig(t *testing.T, c config) (*application, vessel.TokenScope) {
	t.Helper()
	a, err := start(c)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, a.close()) })
	ctx := t.Context()
	requireOK(t, a.kernel.CreateSpace(ctx, axis.Space{ID: "fixture", Kind: "eval", MaxEgressRank: 3}))
	requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "m", SpaceID: "fixture", Title: "fixture", Domain: "user.task", MaxEgressRank: 3}))
	requireOK(t, a.kernel.CreateRun(ctx, axis.RunInput{ID: "r", MatterID: "m", Strategy: "single_agent"}))
	requireOK(t, a.kernel.CreateStep(ctx, axis.Step{ID: "s", RunID: "r", Kind: "tool", AdapterKind: "subprocess"}))
	for _, sub := range []string{"owner", "run:r"} {
		requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: sub, SpaceID: "fixture", Role: "read_full"}, MaxEgressRank: 3}))
	}
	return a, vessel.TokenScope{Subject: "owner", MatterID: "m", RunID: "r", StepID: "s", DestClearance: 3, AllowedSpaces: map[string]vessel.EgressRank{"fixture": 3}, AllowedTools: map[string]struct{}{"strata.search": {}, "preview": {}, "cockpit.pty.write": {}}, ExpiresAt: time.Now().Add(time.Minute)}
}

func fixtureEvent(n int, rank int) strata.EnvelopeV2 {
	const stamp = "2026-01-01T00:00:00Z"
	return strata.EnvelopeV2{SchemaVersion: "2.0", SpaceID: "fixture", EventID: fmt.Sprintf("018f0000-0000-7000-8000-%012x", n), EventType: "env.user.note", Source: strata.Source{Instance: "fixture", Key: "source", Version: fmt.Sprint(n)}, OccurredAt: stamp, CommittedAt: stamp, ReceivedAt: stamp, EgressRank: rank, Modality: "text", Blobs: []strata.Blob{}}
}

const fixtureSearch = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"strata.search","arguments":{"space_id":"fixture"}}}`

func TestSearchResultBounds(t *testing.T) {
	a, s := fixtureRun(t)
	ctx := t.Context()
	epoch, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "read_full"}, 2)
	requireOK(t, err)
	s.GrantEpoch = epoch.GrantEpoch
	store := fixtureWriter(t, a)
	for i := 1; i <= 18; i++ {
		requireOK(t, store.PutV2(ctx, fixtureEvent(i, 2), "short"))
		requireOK(t, store.PutV2(ctx, fixtureEvent(20+i, 2), "long "+strings.Repeat("中<\"🐈", 150)))
	}
	for _, tc := range []struct {
		args string
		want int
	}{
		{`{"space_id":"fixture","query":"short"}`, 8},
		{`{"space_id":"fixture","query":"short","limit":2}`, 2},
		{`{"space_id":"fixture","query":"short","limit":500}`, 15},
		{`{"space_id":"fixture","query":"long","limit":15}`, 0},
	} {
		out, err := a.search(ctx, s, json.RawMessage(tc.args))
		requireOK(t, err)
		wire, err := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": out.Text}}})
		requireOK(t, err)
		var hits []struct{ Text string }
		requireOK(t, json.Unmarshal([]byte(out.Text), &hits))
		if len(wire) > 8192 || len(hits) == 0 || tc.want != 0 && len(hits) != tc.want {
			t.Fatal(tc, len(wire), len(hits))
		}
		for _, h := range hits {
			if tc.want == 0 && (len([]rune(h.Text)) != 400 || !strings.HasSuffix(h.Text, "…")) {
				t.Fatal("incorrect truncation")
			}
		}
	}
}

func TestDeliveryVersionRace(t *testing.T) {
	for _, op := range []string{"correct", "revoke"} {
		t.Run(op, func(t *testing.T) {
			a, s := fixtureRun(t)
			ctx := t.Context()
			token, err := a.issueToken(ctx, "local-gpu", s)
			requireOK(t, err)
			event := fixtureEvent(1, 2)
			requireOK(t, fixtureWriter(t, a).PutV2(ctx, event, "withheld"))
			queried, release := make(chan struct{}), make(chan struct{})
			gateway, err := vessel.NewMCPGateway(a.tokens, map[string]vessel.MCPTool{"strata.search": {Call: func(ctx context.Context, s vessel.TokenScope, raw json.RawMessage) (vessel.ToolResult, error) {
				result, err := a.search(ctx, s, raw)
				close(queried)
				<-release
				return result, err
			}}})
			requireOK(t, err)
			server := httptest.NewServer(gateway)
			defer server.Close()
			req, err := http.NewRequestWithContext(ctx, "POST", server.URL, strings.NewReader(fixtureSearch))
			requireOK(t, err)
			req.Header.Set("Authorization", "Bearer "+token.JTI)
			result := make(chan *http.Response, 1)
			go func() {
				resp, e := server.Client().Do(req)
				if e != nil {
					t.Error(e)
				}
				result <- resp
			}()
			<-queried
			// A second archive handle also participates in the delivery fence.
			dir := filepath.Dir(a.runDir)
			other, err := strata.Open(filepath.Join(dir, "strata-user.db"), filepath.Join(dir, "cas-user"), "user")
			requireOK(t, err)
			if op == "correct" {
				replacement := fixtureEvent(2, 3)
				replacement.CorrectsVersion = "1"
				err = other.PutV2(ctx, replacement, "replacement")
			} else {
				_, err = other.Revoke(ctx, event.SpaceID, event.EventID, "withdrawn")
			}
			close(release)
			requireOK(t, err)
			requireOK(t, other.Close())
			resp := <-result
			if resp == nil {
				t.Fatal("missing response")
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			requireOK(t, err)
			if (resp.StatusCode != 401 && resp.StatusCode != 409) || len(body) != 0 {
				t.Fatalf("stale delivery %d %q", resp.StatusCode, body)
			}
		})
	}
}

func TestPreviewTransition(t *testing.T) {
	a, scope := fixtureRun(t)
	ctx := t.Context()
	tok, err := a.issueToken(ctx, "local-gpu", scope)
	requireOK(t, err)
	began, ended := make(chan struct{}, 1), make(chan struct{}, 1)
	worker := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		began <- struct{}{}
		<-r.Context().Done()
		ended <- struct{}{}
	}))
	requireOK(t, worker.Listener.Close())
	worker.Listener, err = net.Listen("unix", filepath.Join(a.runDir, "previews", "r.sock"))
	requireOK(t, err)
	worker.Start()
	defer worker.Close()
	client := http.Client{Timeout: 3 * time.Second}
	fetch := func(token vessel.ScopedToken, id string) int {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+a.previewHTTP.Addr().String(), nil)
		if err != nil {
			t.Error(err)
			return 0
		}
		req.Host = id + ".preview.localhost"
		req.AddCookie(&http.Cookie{Name: "__Host-ayinos-preview", Value: token.JTI})
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return 0
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	checkCancel := func(token vessel.ScopedToken, change func() error) {
		t.Helper()
		done := make(chan int, 1)
		go func() { done <- fetch(token, token.PreviewID) }()
		select {
		case <-began:
		case <-time.After(time.Second):
			t.Fatal("worker never entered")
		}
		requireOK(t, change())
		select {
		case <-ended:
		case <-time.After(time.Second):
			t.Fatal("worker context not canceled")
		}
		if status := <-done; status < 400 {
			t.Fatalf("in-flight preview HTTP %d", status)
		}
	}
	checkCancel(tok, func() error { return a.kernel.PromoteRunTaint(ctx, "r", 2) })
	private, err := a.issueToken(ctx, "local-gpu", scope)
	requireOK(t, err)
	if private.PreviewID == tok.PreviewID || private.JTI == tok.JTI || fetch(tok, tok.PreviewID) != 404 || fetch(private, tok.PreviewID) != 404 || fetch(tok, private.PreviewID) != 404 {
		t.Fatal("public preview origin or credential reused")
	}
	checkCancel(private, func() error {
		return a.kernel.RevokeGrant(ctx, axis.GrantKey{PrincipalID: scope.Subject, SpaceID: "fixture", Role: "read_full"})
	})
}

func TestPTYHandoff(t *testing.T) {
	delivered := make(chan string, 4)
	c := testConfig(t, "eval")
	c.ptyInputSink = func(ctx context.Context, run string, payload []byte) error {
		if run != "r" {
			return errors.New("wrong PTY destination")
		}
		delivered <- string(payload)
		return nil
	}
	a, s := fixtureWithConfig(t, c)
	ctx := t.Context()
	lease, err := a.kernel.ReserveLease(ctx, "s", "in_process", time.Minute)
	requireOK(t, err)
	requireOK(t, a.kernel.ActivateLease(ctx, lease.ID, nil, nil))
	s.LeaseID = lease.ID
	s.WriterEpoch, err = a.kernel.AssignRunWriter(ctx, "r", s.Subject, lease.ID, 1)
	requireOK(t, err)
	old, err := a.issueToken(ctx, "local-gpu", s)
	requireOK(t, err)
	origin := "http://" + a.cockpit.Addr().String()
	request := func(method, path, body string, tok vessel.ScopedToken) *http.Request {
		r, err := http.NewRequestWithContext(ctx, method, origin+path, strings.NewReader(body))
		requireOK(t, err)
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.AddCookie(&http.Cookie{Name: "__Host-ayinos", Value: tok.JTI})
		return r
	}
	mint := func(tok vessel.ScopedToken, purpose string, want int) string {
		t.Helper()
		r := request("POST", "/api/v1/ws-ticket", fmt.Sprintf(`{"endpoint":"pty","matter_id":"m","run_id":"r","purpose":%q}`, purpose), tok)
		resp, err := http.DefaultClient.Do(r)
		requireOK(t, err)
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("mint %s as %s: HTTP %d, want %d", purpose, tok.Subject, resp.StatusCode, want)
		}
		if want != 200 {
			return ""
		}
		var result struct{ Ticket string }
		requireOK(t, json.NewDecoder(resp.Body).Decode(&result))
		return result.Ticket
	}
	redeem := func(tok vessel.ScopedToken, ticket string, want int) io.ReadWriteCloser {
		t.Helper()
		r := request("GET", "/api/v1/runs/r/pty?ticket="+ticket, "", tok)
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Key", "MDEyMzQ1Njc4OWFiY2RlZg==")
		resp, err := http.DefaultClient.Do(r)
		requireOK(t, err)
		t.Cleanup(func() { resp.Body.Close() })
		if resp.StatusCode != want {
			t.Fatalf("redeem as %s: HTTP %d, want %d", tok.Subject, resp.StatusCode, want)
		}
		if want != 101 {
			return nil
		}
		return resp.Body.(io.ReadWriteCloser)
	}
	// A successful first frame proves the writer was live on this same socket.
	writeInput := func(ws io.Writer, ch byte) {
		t.Helper()
		_, err := ws.Write([]byte{0x82, 0x81, 1, 2, 3, 4, ch ^ 1})
		requireOK(t, err)
	}
	assertDenied := func(ws io.ReadWriter) {
		t.Helper()
		writeInput(ws, 'x')
		var reply [4]byte
		done := make(chan error, 1)
		go func() { _, err := io.ReadFull(ws, reply[:]); done <- err }()
		select {
		case err := <-done:
			requireOK(t, err)
		case <-time.After(3 * time.Second):
			t.Fatal("no WS close after rejected input")
		}
		if reply != [4]byte{0x88, 2, 3, 240} {
			t.Fatalf("expected close 1008, got %x", reply)
		}
		select {
		case extra := <-delivered:
			t.Fatalf("delivered denied input %q", extra)
		default:
		}
	}
	active := redeem(old, mint(old, "pty.write", 200), 101)
	writeInput(active, 'a')
	select {
	case got := <-delivered:
		if got != "a" {
			t.Fatal(got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active writer input missing")
	}
	pending := mint(old, "pty.write", 200)
	s.WriterEpoch, err = a.kernel.AssignRunWriter(ctx, "r", "new-owner", lease.ID, s.WriterEpoch)
	requireOK(t, err)
	assertDenied(active)
	redeem(old, pending, 403)
	mint(old, "pty.write", 403)
	forged, err := a.issueToken(ctx, "local-gpu", s)
	requireOK(t, err)
	mint(forged, "pty.write", 403)
	s.Subject = "new-owner"
	next, err := a.issueToken(ctx, "local-gpu", s)
	requireOK(t, err)
	active = redeem(next, mint(next, "pty.write", 200), 101)
	s.Subject, s.LeaseID, s.WriterEpoch = "observer", "", 0
	s.AllowedTools = map[string]struct{}{"cockpit.pty.read": {}}
	reader, err := a.issueToken(ctx, "local-gpu", s)
	requireOK(t, err)
	assertDenied(redeem(reader, mint(reader, "pty.read", 200), 101))
	mint(reader, "pty.write", 403)
	requireOK(t, a.kernel.RevokeGrant(ctx, axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "read_full"}))
	assertDenied(active)
}

func TestCrashSocketRestart(t *testing.T) {
	if dir := os.Getenv("AYINOS_TEST_CRASH_DIR"); dir != "" {
		c, err := parseArgs([]string{"--profile", "prod", "--data-dir", dir, "--registry-dir", "../../registry", "--listen", "127.0.0.1:0", "--preview-listen", "127.0.0.1:0"})
		requireOK(t, err)
		_, err = start(c)
		requireOK(t, err)
		// Exit without running daemon shutdown or listener.Close.
		os.Exit(37)
	}
	c := testConfig(t, "prod")
	child := exec.Command(os.Args[0], "-test.run=^TestCrashSocketRestart$")
	child.Env = append(os.Environ(), "AYINOS_TEST_CRASH_DIR="+c.dir)
	out, err := child.CombinedOutput()
	var status *exec.ExitError
	if !errors.As(err, &status) || status.ExitCode() != 37 {
		t.Fatalf("crash fixture: %v: %s", err, out)
	}
	socket := filepath.Join(c.dir, "run", "mcp.sock")
	info, err := os.Lstat(socket)
	requireOK(t, err)
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatal("missing crashed socket")
	}
	a, err := start(c)
	requireOK(t, err)
	defer a.close()
	if err := removeStaleSocket(socket); err == nil {
		t.Fatal("removed active listener")
	}
	conn, err := net.Dial("unix", socket)
	requireOK(t, err)
	requireOK(t, conn.Close())
}

func TestBenchIsolation(t *testing.T) {
	ctx := t.Context()
	c := testConfig(t, "private-bench")
	if _, err := start(c); err == nil {
		t.Fatal("bench accepted missing snapshot")
	}
	c.snapshotDir = t.TempDir()
	user, system, err := strata.OpenDual(c.snapshotDir)
	requireOK(t, err)
	event := fixtureEvent(1, 3)
	requireOK(t, user.PutV2(ctx, event, "private fixture"))
	requireOK(t, user.Close())
	requireOK(t, system.Close())
	// Use a separate empty instance and temp directory, with a frozen input.
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	files := func(dir string) map[string][32]byte {
		t.Helper()
		out := make(map[string][32]byte)
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				out[path] = sha256.Sum256(data)
			}
			return nil
		})
		requireOK(t, err)
		return out
	}
	frozen := files(c.snapshotDir)
	a, err := start(c)
	requireOK(t, err)
	defer func() { requireOK(t, a.close()) }()
	rows, err := a.user.QueryActive(ctx, strata.QueryFilter{SpaceIDs: []string{"fixture"}, MaxEgressRank: 3, Query: "private", Limit: 1})
	requireOK(t, err)
	if len(rows) != 1 || rows[0].Text != "private fixture" {
		t.Fatal("missing snapshot record")
	}
	refs := []strata.VersionRef{{SpaceID: event.SpaceID, EventID: event.EventID, SourceKey: event.Source.Key, Version: event.Source.Version}}
	requireOK(t, a.user.WithActiveVersions(ctx, refs, 3, func() error { return nil }))
	requireOK(t, a.traces.Put(ctx, lens.Trace{ID: "bench", Domain: "strata", Reference: "test", Detail: "private", RecordedAt: time.Now()}))
	trace, err := a.traces.Get(ctx, "bench")
	requireOK(t, err)
	if trace.Detail != "private" || !reflect.DeepEqual(frozen, files(c.snapshotDir)) || len(files(c.dir)) != 0 || len(files(tmp)) != 0 {
		t.Fatal("private-bench storage isolation failed")
	}
}

func TestDemoOfflineCassette(t *testing.T) {
	for _, supplied := range []bool{false, true} {
		t.Run(fmt.Sprint(supplied), func(t *testing.T) {
			c := testConfig(t, "demo")
			if supplied {
				c.cassette = filepath.Join(t.TempDir(), "demo.json")
				requireOK(t, os.WriteFile(c.cassette, []byte(`{"prompt":"recorded response"}`), 0600))
			}
			a, err := start(c)
			requireOK(t, err)
			defer func() { requireOK(t, a.close()) }()
			ctx := t.Context()
			requireOK(t, a.kernel.CreateSpace(ctx, axis.Space{ID: "fixture", Kind: "project", MaxEgressRank: 0}))
			requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "m", SpaceID: "fixture", Title: "fixture", Domain: "user.task", MaxEgressRank: 0}))
			requireOK(t, a.kernel.CreateRun(ctx, axis.RunInput{ID: "r", MatterID: "m", Strategy: "single_agent"}))
			for _, p := range []string{"local-gpu", "deepseek-official", "bailian-official", "openai-official", "anthropic-official"} {
				if err := a.sentinel.ValidateHotSwap(ctx, "r", p); err == nil {
					t.Fatalf("demo accepted %s", p)
				}
				if _, err := a.sentinel.Client("r", p, 0).Post("http://cassette/replay", "text/plain", strings.NewReader("prompt")); err == nil || errors.Is(err, vessel.ErrMissingCassette) {
					t.Fatalf("network provider %s: %v", p, err)
				}
			}
			requireOK(t, a.sentinel.ValidateHotSwap(ctx, "r", "cassette"))
			client := a.sentinel.Client("r", "cassette", 0)
			for _, prompt := range []string{"prompt", "unrecorded"} {
				resp, err := client.Post("http://cassette/replay", "text/plain", strings.NewReader(prompt))
				if !supplied || prompt == "unrecorded" {
					if !errors.Is(err, vessel.ErrMissingCassette) {
						t.Fatalf("missing cassette: %v", err)
					}
					continue
				}
				requireOK(t, err)
				data, err := io.ReadAll(resp.Body)
				requireOK(t, err)
				requireOK(t, resp.Body.Close())
				if string(data) != "recorded response" {
					t.Fatalf("replayed %q", data)
				}
			}
		})
	}
}

func TestRunEgressPromotion(t *testing.T) {
	probe := exec.Command("/usr/bin/bwrap", "--unshare-user", "--ro-bind", "/", "/", "--", "/usr/bin/true")
	if out, err := probe.CombinedOutput(); err != nil {
		if os.Getenv("AYINOS_REQUIRE_BWRAP") != "1" && (strings.Contains(string(out), "No permissions") || strings.Contains(string(out), "Operation not permitted")) {
			t.Skip("user namespace unavailable")
		}
		t.Fatalf("Bubblewrap probe: %s: %v", out, err)
	}
	for _, rank := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(rank), func(t *testing.T) {
			a, s := fixtureRun(t)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			token, err := a.issueToken(ctx, "local-gpu", s)
			requireOK(t, err)
			requireOK(t, fixtureWriter(t, a).PutV2(ctx, fixtureEvent(1, rank), "classified-result"))
			drained := make(chan struct{})
			g, err := vessel.NewMCPGateway(a.tokens, map[string]vessel.MCPTool{"strata.search": {Call: func(ctx context.Context, scope vessel.TokenScope, args json.RawMessage) (vessel.ToolResult, error) {
				result, err := a.search(ctx, scope, args)
				if err != nil {
					return result, err
				}
				select {
				case <-drained:
				default:
					return vessel.ToolResult{}, errors.New("search data ready before egress handler drained")
				}
				return result, nil
			}}})
			requireOK(t, err)
			proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(200)
				// The first response is intentionally left outstanding at promotion.
				if _, err := w.Write([]byte("active")); err != nil {
					return
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(a.runDir), "worktrees", "work", "active"), nil, 0600); err != nil {
					t.Error(err)
				}
				<-r.Context().Done()
				close(drained)
			})
			requireOK(t, os.Mkdir(filepath.Join(filepath.Dir(a.runDir), "worktrees", "work"), 0700))
			lease, err := a.kernel.ReserveLease(ctx, "s", "subprocess", time.Minute)
			requireOK(t, err)
			zero := vessel.T2Shareable
			script := `
import socket, sys, time
from pathlib import Path
sys.stderr=open("/work/stderr","w")
d=Path("/run/ayinos/steps/s")
def connect(name):
    c=socket.socket(socket.AF_UNIX)
    c.settimeout(4)
    c.connect(str(d/name))
    return c
flow=connect("egress.sock")
flow.sendall(b"GET / HTTP/1.0\r\n\r\n")
while not Path("/work/active").exists(): time.sleep(.005)
mcp=connect("mcp.sock")
body=sys.argv[2].encode()
mcp.sendall(b"POST / HTTP/1.0\r\nAuthorization: Bearer "+sys.argv[1].encode()+b"\r\nContent-Length: "+str(len(body)).encode()+b"\r\n\r\n"+body)
data=mcp.recv(4096)
assert not (d/"egress.sock").exists()
while flow.recv(4096): pass
while True:
    more=mcp.recv(4096)
    if not more: break
    data+=more
assert b"classified-result" in data
`
			h, err := a.sandbox.Start(ctx, vessel.S1Step{ID: "s", RunID: "r", LeaseID: lease.ID, SpaceID: "fixture", GrantEpoch: s.GrantEpoch, Worktree: "work", MountMaxEgressRank: &zero, Argv: []string{"/usr/bin/python3", "-c", script, token.JTI, fixtureSearch}, Egress: proxy, MCP: g})
			requireOK(t, err)
			if h.Taint != zero {
				t.Fatal("worker did not start public")
			}
			if err := h.Wait(); err != nil {
				message, _ := os.ReadFile(filepath.Join(filepath.Dir(a.runDir), "worktrees", "work", "stderr"))
				t.Fatalf("worker: %v: %s", err, message)
			}
			select {
			case <-drained:
			default:
				t.Fatal("upstream flow still active")
			}
			run, err := a.kernel.GetRun(ctx, "r")
			requireOK(t, err)
			if int(run.TaintEgressRank) != rank {
				t.Fatal("missing committed high rank")
			}
		})
	}
}

type stalledResponse struct {
	*httptest.ResponseRecorder
	writing  chan struct{}
	release  chan struct{}
	deadline time.Time
}

func (w *stalledResponse) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }
func (w *stalledResponse) Write(b []byte) (int, error) {
	close(w.writing)
	select {
	case <-w.release:
		return w.ResponseRecorder.Write(b)
	case <-time.After(time.Until(w.deadline)):
		return 0, os.ErrDeadlineExceeded
	}
}
func TestSlowMCPWriter(t *testing.T) {
	a, s := fixtureRun(t)
	ctx := t.Context()
	token, err := a.issueToken(ctx, "local-gpu", s)
	requireOK(t, err)
	g, err := vessel.NewMCPGateway(a.tokens, nil)
	requireOK(t, err)
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+token.JTI)
	w := &stalledResponse{ResponseRecorder: httptest.NewRecorder(), writing: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() { g.ServeHTTP(w, req); close(done) }()
	<-w.writing
	// An ordinary Axis transaction completes while a delivery is still blocked.
	_, err = a.kernel.GetRun(ctx, s.RunID)
	requireOK(t, err)
	select {
	case <-done:
		t.Fatal("slow client occupied the Axis writer")
	default:
	}
	close(w.release)
	<-done
}

// The controller represents the surviving kernel subtree while daemon and DB
// handles are closed and reopened. Recovery must never create a fresh subtree.
type recoveryCgroup struct {
	vessel.CgroupController
	path      string
	populated bool
	fail      bool
	calls     int
}

func (g *recoveryCgroup) FreezeKillAndConfirmEmpty(ctx context.Context, path string) error {
	g.calls++
	if path != g.path || g.fail {
		return errors.New("cgroup populated 0 unconfirmed")
	}
	g.populated = false
	return nil
}

func TestInvalidCgroupRootLeavesInstanceEmpty(t *testing.T) {
	c := testConfig(t, "eval", "--cgroup-root", "/sys/fs/cgroup/../leases")
	if _, err := start(c); err == nil || !strings.Contains(err.Error(), "cgroup root") {
		t.Fatalf("invalid cgroup root: %v", err)
	}
	entries, err := os.ReadDir(c.dir)
	requireOK(t, err)
	if len(entries) != 0 {
		t.Fatalf("invalid configuration initialized instance: %v", entries)
	}
}

func TestRestartReconcilesBeforeRevoke(t *testing.T) {
	const root = "/sys/fs/cgroup/ayinos-test.service/leases"
	c := testConfig(t, "prod", "--cgroup-root", root)
	group := &recoveryCgroup{populated: true, fail: true}
	c.sandboxOptions.CgroupController = group
	a, err := start(c)
	requireOK(t, err)
	ctx := t.Context()
	k := a.kernel
	key := axis.GrantKey{PrincipalID: "owner", SpaceID: "space", Role: "read_full"}
	requireOK(t, k.CreateSpace(ctx, axis.Space{ID: "space", Kind: "project", MaxEgressRank: 3}))
	requireOK(t, k.GrantSpace(ctx, axis.SpaceGrant{GrantKey: key, MaxEgressRank: 3}))
	requireOK(t, k.CreateMatter(ctx, axis.Matter{ID: "m", SpaceID: "space", Title: "recovery", Domain: "user.task", MaxEgressRank: 3}))
	requireOK(t, k.CreateRun(ctx, axis.RunInput{ID: "r", MatterID: "m", Strategy: "single_agent"}))
	requireOK(t, k.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:r", SpaceID: "space", Role: "read_full"}, MaxEgressRank: 3}))
	reserve := func(step string, ttl time.Duration) {
		t.Helper()
		requireOK(t, k.CreateStep(ctx, axis.Step{ID: step, RunID: "r", Kind: "tool", AdapterKind: "subprocess"}))
		l, err := k.ReserveLease(ctx, step, "subprocess", ttl)
		requireOK(t, err)
		if step != "unstarted" {
			_, err = k.AdmitMount(ctx, step, "r", l.ID, "space", 0, 0)
			requireOK(t, err)
		}
		if step == "prior" || step == "expired" {
			requireOK(t, k.MarkCgroupPrepared(ctx, l.ID))
		}
		if l.CgroupPath == nil || filepath.Dir(filepath.Dir(*l.CgroupPath)) != root || *l.CgroupPath != a.sandbox.LeaseCgroupPath(step, l.ID) {
			t.Fatalf("ledger and sandbox disagree on lease under %s: %+v", root, l)
		}
		group.path = *l.CgroupPath
	}
	reserve("unstarted", time.Hour)
	reserve("admitted", time.Hour)
	if _, err := os.Lstat(group.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected absent cgroup after admission, got %v", err)
	}
	requireOK(t, a.close())
	a, err = start(c)
	requireOK(t, err)
	k = a.kernel
	staleBefore, err := k.ScanStaleLeases(ctx)
	requireOK(t, err)
	if len(staleBefore) != 0 || group.calls != 0 {
		t.Fatal("pre-cgroup lease did not settle", staleBefore, group.calls)
	}
	reserve("prior", time.Hour)
	requireOK(t, a.close())
	otherRoot := c
	otherRoot.sandboxOptions.CgroupRoot = vessel.DefaultCgroupRoot
	if _, err := start(otherRoot); err == nil || !strings.Contains(err.Error(), "invalid cgroup for stale lease") || group.calls != 0 {
		t.Fatalf("restart at a different root touched stale lease: %v, calls %d", err, group.calls)
	}
	// An unusable listener address distinguishes a cleanup failure before bind.
	bad := c
	bad.listen = "invalid"
	if _, err := start(bad); err == nil || !strings.Contains(err.Error(), "populated 0 unconfirmed") || group.calls != 1 {
		t.Fatalf("startup proceeded past unconfirmed lease: %v, calls %d", err, group.calls)
	}
	group.fail = false
	a, err = start(c)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, a.close()) })
	k = a.kernel
	stale, err := k.ScanStaleLeases(ctx)
	requireOK(t, err)
	if len(stale) != 0 || group.populated || group.calls != 2 {
		t.Fatal("restart did not clear and release the previous attempt")
	}

	// A separate reserved attempt expires after startup, outside the active map.
	reserve("expired", 80*time.Millisecond)
	// /proc/uptime advances in ticks. Wait for the actual stale inventory.
	for deadline := time.Now().Add(time.Second); ; {
		stale, err = k.ScanStaleLeases(ctx)
		requireOK(t, err)
		if len(stale) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("attempt never expired")
		}
		time.Sleep(time.Millisecond)
	}
	group.populated, group.fail = true, true
	if err := k.RevokeGrant(ctx, key); err == nil || !strings.Contains(err.Error(), "populated 0 unconfirmed") {
		t.Fatalf("revoke without empty proof: %v", err)
	}
	d, err := k.EvaluateSpaceACL(ctx, key, 0)
	requireOK(t, err)
	stale, err = k.ScanStaleLeases(ctx)
	requireOK(t, err)
	if !d.Allowed || d.GrantEpoch != 0 || len(stale) != 1 || *stale[0].CgroupPath != group.path {
		t.Fatal("failed revocation changed ledger state")
	}
	group.fail = false
	requireOK(t, k.RevokeGrant(ctx, key))
	d, err = k.EvaluateSpaceACL(ctx, key, 0)
	requireOK(t, err)
	stale, err = k.ScanStaleLeases(ctx)
	requireOK(t, err)
	if group.populated || group.calls != 4 || d.Allowed || d.GrantEpoch != 1 || len(stale) != 0 {
		t.Fatal("revocation did not wait for cleanup")
	}
}
