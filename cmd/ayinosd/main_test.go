package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/strata"
	"ayinos/vessel"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testConfig(t *testing.T, profile string) config {
	t.Helper()
	dir := t.TempDir()
	requireOK(t, os.Chmod(dir, 0700))
	c, err := parseArgs([]string{"--profile", profile, "--data-dir", dir, "--egress-policy", "../../registry/providers/egress-policy.yaml", "--listen", "127.0.0.1:0", "--preview-listen", "127.0.0.1:0"})
	requireOK(t, err)
	return c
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
	put := func(i int, spaceID, text, source, version, corrects string, rank int) string {
		t.Helper()
		id := fmt.Sprintf("018f0000-0000-7000-8000-%012x", i)
		const stamp = "2026-01-01T00:00:00Z"
		e := strata.EnvelopeV2{SchemaVersion: "2.0", SpaceID: spaceID, EventID: id, EventType: "env.user.note", Source: strata.Source{Instance: "test", Key: source, Version: version}, OccurredAt: stamp, ReceivedAt: stamp, CommittedAt: stamp, EgressRank: rank, AuthorityRank: 50, Modality: "text", Blobs: []strata.Blob{}, CorrectsVersion: corrects}
		requireOK(t, a.user.PutV2(ctx, e, "needle "+text))
		return id
	}
	put(1, space, "shareable", "shareable", "1", "", strata.EgressShareable)
	put(2, space, "owner", "owner", "1", "", strata.EgressOwnerCloud)
	dead := put(3, space, "revoked", "withdrawn", "1", "", strata.EgressShareable)
	_, err = a.user.Revoke(ctx, space, dead, "withdrawn")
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
		{a.previewHTTP.Addr().String(), "run.preview.localhost", "/", "run preview", 200},
		{a.previewHTTP.Addr().String(), "other.preview.localhost", "/", "", 404},
		{a.previewHTTP.Addr().String(), "run.preview.localhost", "/api/v1/health", "", 404},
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
		if tc.host == "run.preview.localhost" && (resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Referrer-Policy") != "no-referrer") {
			t.Fatal("preview response boundary")
		}
	}
}
