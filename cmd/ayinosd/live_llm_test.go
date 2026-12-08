package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/vessel"
	"ayinos/web"
)

func TestLiveConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "providers.env")
	requireOK(t, os.WriteFile(path, []byte("DEEPSEEK_API_KEY=test-fixture\n"), 0600))
	cfg, err := LoadProvidersEnv(path)
	requireOK(t, err)
	if cfg.deepseekModel != "deepseek-chat" || cfg.deepseekKey != "test-fixture" {
		t.Fatal("provider defaults")
	}
	requireOK(t, os.Symlink(path, path+".link"))
	if _, err := LoadProvidersEnv(path + ".link"); err == nil {
		t.Fatal("followed symlink")
	}
	requireOK(t, os.Chmod(path, 0400))
	if _, err := LoadProvidersEnv(path); err == nil {
		t.Fatal("accepted 0400")
	}
	if _, err := LoadProvidersEnv(filepath.Dir(path)); err == nil {
		t.Fatal("accepted directory")
	}
	for _, args := range [][]string{
		{"--providers-env", path, "--profile", "demo"}, {"--providers-env", path, "--profile", "private-bench"}, {"--trusted-access-email", "owner@example.test"},
		{"--trusted-access-email", "owner@example.test", "--cockpit-origin", "https://cockpit.example.test", "--profile", "eval"},
		{"--trusted-access-email", "owner@example.test", "--cockpit-origin", "https://cockpit.example.test", "--listen", "0.0.0.0:8780"},
		{"--trusted-access-email", "owner@example.test", "--cockpit-origin", "https://cockpit.example.test", "--listen", "127.0.0.1:8781"},
		{"--cockpit-origin", "https://example.test/"}, {"--cockpit-origin", "http://example.test"}, {"--cockpit-origin", "https://user@example.test"},
		{"--cockpit-origin", "https://example.test?a"}, {"--cockpit-origin", "https://example.test#"}, {"--preview-domain", "example.test/path"},
	} {
		if _, err := parseArgs(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	_, err = parseArgs([]string{"--trusted-access-email", "owner@example.test", "--cockpit-origin", "https://cockpit.example.test"})
	requireOK(t, err)
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// All production transports are concrete Sentinel clients. This in-memory peer
// observes the same request after asserting the expected dispatch binding.
type chatPeer struct {
	providerSentinel
	server *httptest.Server
}

func newChatPeer(t *testing.T, a *application, handler http.HandlerFunc) chatPeer {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return chatPeer{providerSentinel: a.sentinel, server: server}
}
func (p chatPeer) Client(run, provider string, rank vessel.EgressRank) *http.Client {
	return &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if provider != deepSeekRoute || run == "" || rank > vessel.T0TrustedAPI || r.URL.String() != "https://api.deepseek.com/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-fixture" || !ok || time.Until(deadline) > 90*time.Second {
			return nil, fmt.Errorf("invalid live request")
		}
		dest, err := url.Parse(p.server.URL)
		if err != nil {
			return nil, err
		}
		local := r.Clone(r.Context())
		local.URL.Host = dest.Host
		local.URL.Scheme = dest.Scheme
		local.Host = dest.Host
		return p.server.Client().Transport.RoundTrip(local)
	})}
}

func TestOwnerCockpitLiveChat(t *testing.T) {
	const host = "cockpit.example.test"
	const origin = "https://" + host
	const owner = "owner@example.test"
	cfg := testConfig(t, "eval", "--cockpit-origin", origin)
	cfg.providersEnv = filepath.Join(t.TempDir(), "providers.env")
	requireOK(t, os.WriteFile(cfg.providersEnv, []byte("DEEPSEEK_API_KEY=test-fixture\nDEEPSEEK_MODEL=test-model\n"), 0600))
	a, err := start(cfg)
	requireOK(t, err)
	defer func() { requireOK(t, a.close()) }()
	requests := make(chan []chatMessage, 4)
	resume := make(chan struct{})
	a.sentinel = newChatPeer(t, a, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model    string
			Stream   bool
			Messages []chatMessage
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "test-model" || !in.Stream {
			t.Error("invalid chat payload")
		}
		requests <- in.Messages
		select {
		case <-resume:
		case <-r.Context().Done():
			return
		}
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"清"}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"楚"}}],"usage":{"total_tokens":19}}`)
		fmt.Fprintln(w, "data: [DONE]")
	})
	// Assemble the production HTML handler on a random port while the real
	// port remains owned by the installed service.
	handler := web.NewCockpit(web.CockpitConfig{Origin: origin, Profile: "prod", TrustedAccessEmail: owner, MintOwnerSession: a.mintOwnerSession, Orchestration: http.HandlerFunc(a.orchestration), Authorize: a.authorize, Authority: a, DeliverEvent: a.deliverEvent, Stream: &a.stream})
	server := httptest.NewServer(handler)
	defer server.Close()
	var cookie *http.Cookie
	request := func(method, path, body, host, email, jwt string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		requireOK(t, err)
		req.Host = host
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if method != "GET" {
			req.Header.Set("Origin", origin)
		}
		if email != "" {
			req.Header.Set("Cf-Access-Authenticated-User-Email", email)
		}
		if jwt != "" {
			req.Header.Set("Cf-Access-Jwt-Assertion", jwt)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := server.Client().Do(req)
		requireOK(t, err)
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		requireOK(t, err)
		return resp, string(data)
	}
	for _, r := range [][5]string{{"GET", "/", host, "wrong@example.test", "fixture"}, {"GET", "/", host, owner, ""}, {"GET", "/", "wrong.example.test", owner, "fixture"}, {"POST", "/", host, owner, "fixture"}, {"GET", "/api/v1/matters", host, owner, "fixture"}, {"HEAD", "/", host, owner, "fixture"}} {
		resp, _ := request(r[0], r[1], "", r[2], r[3], r[4])
		if len(resp.Cookies()) != 0 {
			t.Fatalf("minted on %v", r)
		}
	}
	resp, _ := request("GET", "/", "", host, owner, "fixture")
	if resp.StatusCode != 200 || len(resp.Cookies()) != 1 {
		t.Fatal("missing owner cookie")
	}
	cookie = resp.Cookies()[0]
	if cookie.Name != "__Host-ayinos" || !cookie.HttpOnly || !cookie.Secure || cookie.Domain != "" || cookie.SameSite != http.SameSiteStrictMode || cookie.MaxAge != 28800 || cookie.Path != "/" {
		t.Fatal("incorrect session attributes")
	}
	resp, _ = request("GET", "/", "", host, owner, "fixture")
	if len(resp.Cookies()) != 1 || resp.Cookies()[0].Value != cookie.Value {
		t.Fatal("did not reuse active session")
	}
	for _, path := range strings.Fields("matters envoys approvals evolutions/daily-digest previews lens/summary assets/nodes") {
		resp, b := request("GET", "/api/v1/"+path, "", host, "", "")
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s: %v %s", path, resp.Status, b)
		}
	}
	var matter string
	for i, goal := range []string{"@老师 第一题", "@pm 继续"} {
		run := fmt.Sprintf("chat-%d", i)
		q := map[string]any{"run_id": run, "strategy": "single_agent", "plan": map[string]string{"goal": goal}, "matter_id": matter}
		raw, err := json.Marshal(q)
		requireOK(t, err)
		resp, b := request("POST", "/api/v1/runs", string(raw), host, "", "")
		if resp.StatusCode != 200 {
			t.Fatalf("launch %s: %s", resp.Status, b)
		}
		var rec struct {
			ID string `json:"matter_id"`
		}
		requireOK(t, json.Unmarshal([]byte(b), &rec))
		matter = rec.ID
		select {
		case msgs := <-requests:
			who := "teacher"
			if i == 1 {
				who = "project-manager"
			}
			persona, _, err := a.chatPersona(who, "")
			requireOK(t, err)
			if len(msgs) != 2+i*2 || !strings.Contains(msgs[0].Content, persona.Persona.RolePrompt) || i == 1 && (msgs[1].Role != "user" || msgs[2] != (chatMessage{"assistant", "清楚"})) {
				t.Fatalf("invalid messages: %#v", msgs)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("provider request missing")
		}
		target := fmt.Sprintf(`{"endpoint":"stream","purpose":"events","matter_id":%q,"run_id":%q}`, matter, run)
		resp, b = request("POST", "/api/v1/ws-ticket", target, host, "", "")
		if resp.StatusCode != 200 {
			t.Fatal(resp.Status)
		}
		var ticket struct{ Ticket string }
		requireOK(t, json.Unmarshal([]byte(b), &ticket))
		streamCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		ws, err := http.NewRequestWithContext(streamCtx, "GET", server.URL+"/api/v1/stream?ticket="+ticket.Ticket, nil)
		requireOK(t, err)
		ws.Host = host
		ws.AddCookie(cookie)
		ws.Header.Set("Origin", origin)
		ws.Header.Set("Sec-Fetch-Site", "same-origin")
		ws.Header.Set("Upgrade", "websocket")
		ws.Header.Set("Connection", "Upgrade")
		ws.Header.Set("Sec-WebSocket-Key", "MDEyMzQ1Njc4OWFiY2RlZg==")
		ws.Header.Set("Sec-WebSocket-Version", "13")
		socket := exchange3(t, ws, 101)
		resume <- struct{}{}
		for _, want := range []string{"清", "楚", "succeeded"} {
			op, body := frame3(t, socket.Body)
			if op != 1 || !strings.Contains(string(body), want) {
				t.Fatalf("unexpected frame %d: %s", op, body)
			}
		}
		socket.Body.Close()
		deadline := time.Now().Add(3 * time.Second)
		for {
			rows, err := a.traces.QueryBucketSignals(t.Context(), "owner:personal", time.Time{})
			requireOK(t, err)
			if len(rows) == i+1 {
				var sig struct {
					Pass   bool `json:"first_pass"`
					Tokens int  `json:"token_estimate"`
				}
				requireOK(t, json.Unmarshal(rows[i].ProxySignalsJSON, &sig))
				if !sig.Pass || sig.Tokens != 19 || rows[i].ModelRoute != deepSeekRoute {
					t.Fatal("incorrect meter", rows[i])
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("step did not settle")
			}
			time.Sleep(5 * time.Millisecond)
		}
		state, err := a.kernel.GetRun(t.Context(), run)
		requireOK(t, err)
		if state.State != "succeeded" {
			t.Fatal(state.State)
		}
		resp, b = request("GET", "/api/v1/matters/"+matter+"/tree", "", host, "", "")
		if resp.StatusCode != 200 || !strings.Contains(b, "清楚") {
			t.Fatalf("tree: %s", b)
		}

	}
	requireOK(t, a.kernel.RevokeGrant(t.Context(), axis.GrantKey{PrincipalID: "owner", SpaceID: "owner:personal", Role: "read_full"}))
	resp, _ = request("GET", "/api/v1/matters", "", host, "", "")
	if resp.StatusCode != 403 {
		t.Fatal("revoked cookie remained usable")
	}
}

func TestDeepSeekInterruptedStream(t *testing.T) {
	var got string
	for _, wire := range []string{`data: {"error":{"message":"fixture"}}`, `data: {"choices":[{"delta":{"content":"partial"}}]}`, "data: [DONE]"} {
		_, _, err := readDeepSeekStream(strings.NewReader(wire), func(s string) { got += s })
		if err == nil {
			t.Fatal("accepted incomplete response")
		}
	}
	if got != "partial" {
		t.Fatal(got)
	}
}

func TestInterruptedChatRecovery(t *testing.T) {
	cfg := testConfig(t, "prod")
	a, err := start(cfg)
	requireOK(t, err)
	ctx := t.Context()
	m := axis.Matter{ID: "thread", SpaceID: "owner:personal", Title: "fixture", Domain: "user.task", MaxEgressRank: axis.T0TrustedAPI}
	checked, err := a.writable(ctx, caller{subject: "owner"}, m)
	requireOK(t, err)
	in := axis.StartRunInput{LiveChat: true, RunInput: axis.RunInput{ID: "interrupted", MatterID: m.ID, Strategy: "single_agent", TaintEgressRank: axis.T0TrustedAPI}, Plan: axis.RunPlan{Goal: "fixture", Single: axis.SingleAgentConfig{Model: deepSeekRoute}}}
	requireOK(t, a.kernel.StartMatterRun(checked, m, in))
	cmds, err := a.kernel.StrategyCommands(ctx, in.ID, 0)
	requireOK(t, err)
	step, lease, err := chatDispatch(cmds)
	requireOK(t, err)
	requireOK(t, a.kernel.ActivateLease(ctx, lease, nil, nil))
	if err := a.kernel.FailUnstartedChat(ctx, in.ID, step.ID, lease, 1); err == nil {
		t.Fatal("stale delivery canceled active stream")
	}
	requireOK(t, a.close())
	recovered, err := start(cfg)
	requireOK(t, err)
	defer func() { requireOK(t, recovered.close()) }()
	run, err := recovered.kernel.GetRun(ctx, in.ID)
	requireOK(t, err)
	if run.State != "failed" {
		t.Fatal("interrupted chat was not settled", run.State)
	}
	requireOK(t, recovered.kernel.FailInterruptedChats(ctx))
}
