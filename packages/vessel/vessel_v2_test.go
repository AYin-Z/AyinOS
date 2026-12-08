//go:build linux

package vessel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const policyPath = "../../registry/providers/egress-policy.yaml"

type rejectingMiddleware struct{}

func (rejectingMiddleware) Authorize(string, EgressRank) error { return errors.New("eval denied") }

func TestRingZeroPolicy(t *testing.T) {
	p, err := LoadEgressPolicy(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	rankState := T0TrustedAPI
	ranks := func(_ context.Context, _ string, visit func(EgressRank) error) error { return visit(rankState) }
	s, err := NewSentinel(p, "prod", nil, ranks)
	if err != nil {
		t.Fatal(err)
	}
	for provider, url := range map[string]string{"deepseek-official": "https://api.deepseek.com/v1", "bailian-official": "https://dashscope.aliyuncs.com/v1"} {
		for rank := T2Shareable; rank <= T0LocalOnly; rank++ {
			if ok := s.authorizeDestination(provider, url, rank) == nil; ok != (rank <= T0TrustedAPI) {
				t.Fatalf("%s rank %d: allowed=%t", provider, rank, ok)
			}
		}
	}
	for id := range p.providers {
		for rank := T2Shareable; rank <= T0LocalOnly; rank++ {
			for _, host := range []string{"memos.memtensor.cn", "relay.example.org", "arbitrary.example.org"} {
				if s.authorizeDestination(id, "https://"+host, rank) == nil {
					t.Fatalf("allowed %s -> %s at %d", id, host, rank)
				}
			}
		}
	}
	for _, target := range []string{"http://api.deepseek.com", "https://api.deepseek.com:444", "https://user@api.deepseek.com", "https://api.deepseek.com.example.org", "https://api.deepſeek.com", "https://api.deepseek.com@other.example", "//api.deepseek.com"} {
		if s.authorizeDestination("deepseek-official", target, T2Shareable) == nil {
			t.Errorf("allowed %s", target)
		}
	}
	if s.ValidateHotSwap(t.Context(), "run", "anthropic-official") == nil || s.ValidateHotSwap(t.Context(), "run", "deepseek-official") != nil ||
		s.checkRank(-1, "local-gpu") == nil || s.checkRank(0, "unknown") == nil {
		t.Fatal("incorrect hot-swap decision")
	}
	if s.authorizeDestination("local-gpu", "http://127.0.0.1:8086", T0LocalOnly) != nil {
		t.Fatal("expected local GPU")
	}
	before := httptest.NewRequest("GET", "https://api.deepseek.com/v1", nil)
	client := s.Client("run", "deepseek-official", 2)
	transport := client.Transport.(*sentinelTransport).direct
	if client.Timeout != 0 || transport.ResponseHeaderTimeout != 30*time.Second || !transport.DisableKeepAlives {
		t.Fatal("stream deadline or isolation changed")
	}
	check := client.CheckRedirect
	for _, target := range []string{"http://api.deepseek.com/v2", "https://api.anthropic.com/v2"} {
		if check(httptest.NewRequest("GET", target, nil), []*http.Request{before}) == nil {
			t.Fatal("followed unsafe redirect")
		}
	}
	if check(httptest.NewRequest("GET", "https://api.deepseek.com/v2", nil), []*http.Request{before}) != nil {
		t.Fatal("blocked same-origin redirect")
	}
	if _, err := NewSentinel(p, "prod", rejectingMiddleware{}, ranks); err == nil {
		t.Fatal("prod accepted hook")
	}
	eval, err := NewSentinel(p, "eval", rejectingMiddleware{}, ranks)
	if err != nil || eval.authorizeDestination("deepseek-official", before.URL.String(), 2) == nil {
		t.Fatal("eval hook ignored")
	}
}

func TestMalformedPolicyFailsClosed(t *testing.T) {
	data, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{`schema_version: "1.0"`, `schema_version: "2.0"`}, {"fail_closed_deny", "allow"}, {"ring0_human_only", "ring1"},
		{"  2: T0_TRUSTED_API", ""}, {"T0_LOCAL_ONLY", "T0_TRUSTED_API"}, {"  - \"relay.*\"", ""},
		{"  - memos.memtensor.cn", "  - memos.memtensor.cn\n  - memos.memtensor.cn"},
		{"    kind: local_loopback", ""}, {"    endpoint: https://api.deepseek.com", ""},
		{"    tls_sni_pin: api.deepseek.com", "    tls_sni_pin: other.example"}, {"max_egress_rank: 2", "max_egress_rank: 3"},
		{"max_egress_rank: 2", "max_egress_rank: -1"}, {"max_egress_rank: 2", "bad_key: 2"},
		{"max_egress_rank: 2", "max_egress_rank: 1\n    max_egress_rank: 2"}, {"    kind: owner_cloud", "  kind: owner_cloud"},
		{"  local-gpu:", "  local-gpu:\n  local-gpu:"}, {"providers:", "providers:\nproviders:"},
		{"  local-gpu:", "\tlocal-gpu:"}, {"  - \"relay.*\"", "  - \"relay.*"}, {"  - \"relay.*\"", "  - \"relay.*\"\n  - api.deepseek.com"},
	} {
		changed := strings.Replace(string(data), change[0], change[1], 1)
		if changed == string(data) {
			t.Fatalf("missing fixture %q", change[0])
		}
		if _, err := ParseEgressPolicy(strings.NewReader(changed)); err == nil {
			t.Errorf("accepted %q -> %q", change[0], change[1])
		}
	}
}

type testEpoch struct {
	mu    sync.RWMutex
	epoch int64
}

func (e *testEpoch) WithGrantEpoch(ctx context.Context, visit func(int64) error) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return visit(e.epoch)
}
func (e *testEpoch) advance() { e.mu.Lock(); defer e.mu.Unlock(); e.epoch++ }

func issue(t *testing.T, r *TokenRegistry, run string) ScopedToken {
	t.Helper()
	scope := TokenScope{Subject: "owner", MatterID: "matter", RunID: run, StepID: "step", DestClearance: 1,
		AllowedSpaces: map[string]EgressRank{"project:test": 3}, AllowedTools: map[string]struct{}{"read": {}}, GrantEpoch: 1, ExpiresAt: time.Now().Add(time.Hour)}
	token, err := r.Issue(scope)
	if err != nil {
		t.Fatal(err)
	}
	// Neither issuer nor holder retains a reference to the stored scope.
	scope.AllowedTools["hidden"] = struct{}{}
	token.AllowedSpaces["other"] = 3
	return token
}

func rpc(method, params string) string {
	return `{"jsonrpc":"2.0","id":7,"method":"` + method + `","params":` + params + `}`
}

type deadlineRecorder struct{ *httptest.ResponseRecorder }

func (deadlineRecorder) SetWriteDeadline(time.Time) error { return nil }

func request(handler http.Handler, jti, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+jti)
	req.Header.Set("X-Dest-Clearance", "3")
	w := httptest.NewRecorder()
	handler.ServeHTTP(deadlineRecorder{w}, req)
	return w
}

const callRead = `{"name":"read","arguments":{}}`

func TestMCPPermissions(t *testing.T) {
	epoch := &testEpoch{epoch: 1}
	reg := NewTokenRegistry(epoch)
	token := issue(t, reg, "run")
	result := ToolResult{"private-value", "project:test", 1, nil}
	var calls int
	tool := MCPTool{Call: func(ctx context.Context, s TokenScope, args json.RawMessage) (ToolResult, error) {
		calls++
		s.AllowedSpaces["other"] = 3
		return result, nil
	}}
	g, err := NewMCPGateway(reg, map[string]MCPTool{"read": tool, "hidden": tool})
	if err != nil {
		t.Fatal(err)
	}
	w := request(g, token.JTI, rpc("tools/list", "{}"))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"read"`) || strings.Contains(w.Body.String(), "hidden") {
		t.Fatal(w.Body.String())
	}
	w = request(g, token.JTI, rpc("tools/call", `{"name":"hidden"}`))
	if calls != 0 || !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatal("ran hidden tool")
	}
	w = request(g, token.JTI, rpc("tools/call", callRead))
	if !strings.Contains(w.Body.String(), result.Text) {
		t.Fatal("in-scope result missing")
	}
	for _, out := range []ToolResult{{"blocked-payload", "project:test", 2, nil}, {"blocked-payload", "other", 0, nil}, {"blocked-payload", "", -1, nil}} {
		result = out
		w = request(g, token.JTI, rpc("tools/call", callRead))
		if w.Code != 200 || strings.Contains(w.Body.String(), out.Text) || strings.Contains(w.Body.String(), `"result":`) {
			t.Fatal(w.Body.String())
		}
	}
	peer := issue(t, reg, "run")
	other := issue(t, reg, "other-run")
	if peer.JTI == token.JTI {
		t.Fatal("reused jti")
	}
	reg.Revoke(token.JTI)
	if request(g, token.JTI, rpc("tools/list", "{}")).Code != 401 {
		t.Fatal("accepted revoked bearer")
	}
	reg.RevokeByRun("run")
	if request(g, peer.JTI, rpc("tools/list", "{}")).Code != 401 || request(g, other.JTI, rpc("tools/list", "{}")).Code != 200 {
		t.Fatal("run revoke scope")
	}
	epoch.advance()
	if request(g, other.JTI, rpc("tools/list", "{}")).Code != 401 {
		t.Fatal("accepted stale grant epoch")
	}
}

func TestMCPRechecksBufferedBytes(t *testing.T) {
	for _, mode := range []string{"revoke", "run", "epoch"} {
		t.Run(mode, func(t *testing.T) {
			epochs := &testEpoch{epoch: 1}
			r := NewTokenRegistry(epochs)
			token := issue(t, r, "run")
			start, release := make(chan struct{}), make(chan struct{})
			g, err := NewMCPGateway(r, map[string]MCPTool{"read": {Call: func(context.Context, TokenScope, json.RawMessage) (ToolResult, error) {
				close(start)
				<-release
				return ToolResult{"buffered-secret", "project:test", 1, nil}, nil
			}}})
			if err != nil {
				t.Fatal(err)
			}
			responses := make(chan *httptest.ResponseRecorder, 1)
			go func() { responses <- request(g, token.JTI, rpc("tools/call", callRead)) }()
			<-start
			switch mode {
			case "revoke":
				r.Revoke(token.JTI)
			case "run":
				r.RevokeByRun("run")
			case "epoch":
				epochs.advance()
			}
			close(release)
			w := <-responses
			if w.Code != 401 || w.Body.Len() != 0 {
				t.Fatalf("released data after %s: %d %q", mode, w.Code, w.Body.String())
			}
		})
	}
}

func TestMCPTransports(t *testing.T) {
	epochs := &testEpoch{epoch: 1}
	reg := NewTokenRegistry(epochs)
	token := issue(t, reg, "run")
	g, err := NewMCPGateway(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			addr := "127.0.0.1:0"
			if network == "unix" {
				addr = filepath.Join(t.TempDir(), "mcp.sock")
			}
			l, err := net.Listen(network, addr)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: g}
			done := make(chan error, 1)
			go func() { done <- srv.Serve(l) }()
			defer func() {
				if err := srv.Close(); err != nil {
					t.Error(err)
				}
				if err := <-done; !errors.Is(err, http.ErrServerClosed) {
					t.Error(err)
				}
			}()
			transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, l.Addr().String())
			}}
			defer transport.CloseIdleConnections()
			client := http.Client{Transport: transport, Timeout: 3 * time.Second}
			req, err := http.NewRequest("POST", "http://localhost/mcp", strings.NewReader(rpc("tools/list", "{}")))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token.JTI)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != 200 || !bytes.Contains(b, []byte(`"tools":[]`)) {
				t.Fatalf("transport: %d %s %v", resp.StatusCode, b, err)
			}
		})
	}
}

type epochTaint struct{ rank EgressRank }

func (e epochTaint) InheritMountTaint(_ context.Context, _ S1Step, r EgressRank) (EgressRank, error) {
	return max(r, e.rank), nil
}

type readFunc func(context.Context, string) (string, error)

func (r readFunc) Query(ctx context.Context, k string) (string, error) { return r(ctx, k) }

func TestS0Cancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var calls int
	r := S0Runner{readFunc(func(ctx context.Context, k string) (string, error) { calls++; cancel(); return "buffered", nil })}
	for range 2 {
		if text, err := r.Run(ctx, "subject"); !errors.Is(err, context.Canceled) || text != "" {
			t.Fatal("returned canceled query")
		}
	}
	if calls != 1 {
		t.Fatal("started canceled query")
	}
}

func TestPrivateSocketManifest(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for rank := T2Shareable; rank <= T0LocalOnly; rank++ {
		p := sandboxProcess{dir: t.TempDir(), cancel: func() {}}
		err := p.openSockets(t.Context(), S1Step{Sentinel: handler, MCP: handler, Egress: handler}, rank)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"mcp.sock", "sentinel.sock", "egress.sock"} {
			f, err := os.Lstat(filepath.Join(p.dir, name))
			if name == "egress.sock" && rank != T2Shareable {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("rank %d has generic egress", rank)
				}
			} else if err != nil || f.Mode()&os.ModeSocket == 0 {
				t.Fatalf("missing %s: %v", name, err)
			}
		}
		if err := p.close(); err != nil {
			t.Fatal(err)
		}
	}
}

func requireUserNS(t *testing.T) {
	t.Helper()
	probe := exec.Command("/usr/bin/bwrap", "--unshare-user", "--ro-bind", "/usr", "/usr", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64", "--", "/usr/bin/true")
	output, err := probe.CombinedOutput()
	if err == nil {
		return
	}
	if strings.Contains(string(output), "No permissions to create a new namespace") || strings.Contains(string(output), "Creating new namespace failed: Operation not permitted") {
		if os.Getenv("AYINOS_REQUIRE_BWRAP") == "1" {
			t.Fatalf("required Bubblewrap unavailable: %s", output)
		}
		t.Skipf("unprivileged Bubblewrap user namespace unavailable: %s", output)
	}
	t.Fatalf("unexpected bwrap probe failure: %v: %s", err, output)
}

// Model the kernel event independently from launcher exit. Revocation must
// observe the event even after the process group and all sockets have closed.
type testCgroup struct {
	eventsDir string
	pid       atomic.Int64
	path      string
}

func (c *testCgroup) Prepare(leaseID, path string) (*os.File, error) {
	if leaseID != "lease" || filepath.Base(path) != leaseID {
		return nil, errors.New("wrong lease")
	}
	c.path = path
	return nil, os.WriteFile(filepath.Join(c.eventsDir, "cgroup.events"), []byte("populated 1\n"), 0600)
}
func (c *testCgroup) Attach(path string, pid int) error {
	if path != c.path || pid <= 0 {
		return errors.New("wrong attachment")
	}
	c.pid.Store(int64(pid))
	return nil
}
func (c *testCgroup) FreezeKillAndConfirmEmpty(ctx context.Context, path string) error {
	if path != c.path {
		return errors.New("unattached")
	}
	if pid := c.pid.Swap(0); pid > 0 {
		if err := syscall.Kill(-int(pid), syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
	}
	return waitCgroup(ctx, c.eventsDir, "populated 0")
}

type unavailableCgroup struct{ testCgroup }

func (*unavailableCgroup) Prepare(string, string) (*os.File, error) { return nil, os.ErrPermission }

func TestS1RefusesUnavailableDelegation(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "work"), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := NewS1SandboxWithOptions(root, epochTaint{}, S1SandboxOptions{CgroupController: &unavailableCgroup{}})
	if err != nil {
		t.Fatal(err)
	}
	step := S1Step{ID: "step", LeaseID: "lease", Worktree: "work", Argv: []string{"/usr/bin/true"}}
	if h, err := s.Start(t.Context(), step); h != nil || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("start without delegation: %v", err)
	}
	step.LeaseID = ""
	if h, err := s.Start(t.Context(), step); h != nil || err == nil {
		t.Fatal("started without a lease")
	}
}

func TestBubblewrapLoopbackAndRevocation(t *testing.T) {
	requireUserNS(t)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// Positive host control proves the same address is serving.
	host, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	host.Close()
	peer.Close()
	var reached atomic.Bool
	go func() {
		c, err := ln.Accept()
		if err == nil {
			reached.Store(true)
			c.Close()
		}
	}()
	root := t.TempDir()
	work := filepath.Join(root, "approved")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	controller := &testCgroup{eventsDir: t.TempDir()}
	s, err := NewS1SandboxWithOptions(root, epochTaint{}, S1SandboxOptions{CgroupController: controller})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(ready); w.WriteHeader(204) })
	rank := T0TrustedAPI
	// The child reports readiness over the real UDS only after all checks
	// succeed. Its open writable FD also lets us observe process termination.
	script := `
import os, socket, sys, time
from pathlib import Path
d = Path("/run/ayinos/steps/step")
assert (d / "mcp.sock").is_socket() and (d / "sentinel.sock").is_socket()
assert not (d / "egress.sock").exists()
assert not Path("/srv/data/ayinos").exists() and not Path("/home/ayin").exists()
assert "VESSEL_FIXTURE_PRIVATE" not in os.environ
try:
    conn = socket.create_connection(("127.0.0.1", int(sys.argv[1])), timeout=1)
except (ConnectionRefusedError, TimeoutError):
    pass
else:
    conn.close()
    sys.exit(3)
if os.fork() == 0:
    with open("/work/alive", "wb", buffering=0) as f:
        f.write(b"x")
        c = socket.socket(socket.AF_UNIX)
        c.connect(str(d / "mcp.sock"))
        c.sendall(b"GET /ready HTTP/1.0\r\n\r\n")
        c.recv(1024)
        while True:
            f.write(b"x")
            time.sleep(.01)
else:
    os.wait()
`
	t.Setenv("VESSEL_FIXTURE_PRIVATE", "host-only")
	step := S1Step{ID: "step", LeaseID: "lease", Worktree: "approved", MountMaxEgressRank: &rank, MCP: handler, Sentinel: handler, Egress: handler,
		Argv: []string{"/usr/bin/python3", "-c", script, fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)}}
	h, err := s.Start(ctx, step)
	if err != nil {
		t.Fatal(err)
	}
	defer s.RevokeAndTerminate(step.ID)
	if h.Taint != rank {
		t.Fatal("missing mount taint")
	}
	select {
	case <-ready:
	case <-h.process.done:
		t.Fatalf("sandbox exited before network and mount checks completed: %v", h.Wait())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if reached.Load() {
		t.Fatal("sandbox reached host TCP listener")
	}
	fd, err := net.Dial("unix", filepath.Join(h.process.dir, "mcp.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	// Stop the revoker immediately before the snapshot; a different step
	// concurrently presents an otherwise valid old manifest.
	s.mu.Lock()
	revoked := make(chan error, 1)
	go func() { revoked <- s.RevokeEpoch(1) }()
	for s.admission.TryRLock() {
		s.admission.RUnlock()
		runtime.Gosched()
	}
	stale := step
	stale.ID = "concurrent"
	attempt := make(chan error, 1)
	go func() { _, err := s.Start(ctx, stale); attempt <- err }()
	s.mu.Unlock()
	if err := <-revoked; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("revocation without populated 0: %v", err)
	}
	if err := os.WriteFile(filepath.Join(controller.eventsDir, "cgroup.events"), []byte("populated 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeEpoch(1); err != nil {
		t.Fatal(err)
	}
	if err := <-attempt; err == nil {
		t.Fatal("admitted stale epoch")
	}
	if err := fd.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	if n, err := fd.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("open step FD after revoke: %d %v", n, err)
	}
	s.mu.Lock()
	survivors := len(s.active) + len(s.admitting)
	s.mu.Unlock()
	if survivors != 0 {
		t.Fatalf("%d surviving attempts", survivors)
	}
	if h.Wait() == nil {
		t.Fatal("expected terminated process")
	}
	if _, err := os.Stat(h.process.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket directory survived revoke: %v", err)
	}
	if _, err := s.Start(ctx, step); err == nil {
		t.Fatal("revoked step restarted")
	}
	marker := filepath.Join(work, "alive")
	before, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	after, err := os.Stat(marker)
	if err != nil || before.Size() != after.Size() {
		t.Fatal("descendant still writing after revoke")
	}
}

type approvalFake struct {
	receipt L2Receipt
	calls   int
}

func (a *approvalFake) ClaimL2(context.Context, string, string) (L2Receipt, error) {
	a.calls++
	return a.receipt, nil
}

type artifactFake []byte

func (a artifactFake) VerifiedArtifact(context.Context, string, ExternalVerb, string) ([]byte, error) {
	return a, nil
}

type execFake struct{ ops []BrokerOperation }

func (e *execFake) ExecuteExternal(_ context.Context, op BrokerOperation) (ToolResult, error) {
	e.ops = append(e.ops, op)
	return ToolResult{"ok", "project:test", 1, nil}, nil
}

func TestExternalProdBroker(t *testing.T) {
	target := ExternalTarget{ID: "site", Host: "prod.example", Port: 443, AssetDomain: "external_prod", Version: "v7",
		ReadCredentialRef: "ref/read", WriteCredentialRef: "ref/write", AllowedVerbs: map[ExternalVerb]bool{ReadHealth: true, ReadLogs: true, DeployStaticBundle: true, BatchUpsert: true}, LogStreams: map[string]bool{"api": true}, TargetDirs: map[string]bool{"/static": true}, DatasetSchemas: map[string]string{"events": "v1"}}
	reg, err := NewTargetRegistry([]ExternalTarget{target})
	if err != nil {
		t.Fatal(err)
	}
	target.AllowedVerbs["script"] = true
	target.LogStreams["foreign"] = true
	executor := &execFake{}
	approvals := &approvalFake{}
	data := artifactFake("static fixture")
	b := ExternalProdBroker{reg, approvals, data, executor}
	for _, req := range []ExternalRequest{
		{TargetID: "unknown", Verb: ReadHealth}, {TargetID: "site", Verb: "script"},
		{TargetID: "site", Verb: ReadHealth, Params: map[string]string{"script": "unregistered"}},
		{TargetID: "site", Verb: ReadLogs, Params: map[string]string{"stream": "foreign", "minutes": "1", "lines": "2"}},
		{TargetID: "site", Verb: ReadLogs, Params: map[string]string{"stream": "api", "minutes": "61", "lines": "2"}},
		{TargetID: "site", Verb: BatchUpsert, Params: map[string]string{"command": "unregistered"}},
	} {
		if _, err := b.Execute(t.Context(), req); err == nil {
			t.Fatalf("accepted %#v", req)
		}
	}
	if len(executor.ops) != 0 {
		t.Fatal("dispatched rejected action")
	}
	for _, req := range []ExternalRequest{{TargetID: "site", Verb: ReadHealth}, {TargetID: "site", Verb: ReadLogs, Params: map[string]string{"stream": "api", "minutes": "5", "lines": "100"}}} {
		if _, err := b.Execute(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		op := executor.ops[len(executor.ops)-1]
		if op.CredentialRef != target.ReadCredentialRef || op.Host != target.Host || op.Port != target.Port {
			t.Fatal("incorrect read identity")
		}
	}
	for _, verb := range []ExternalVerb{DeployStaticBundle, BatchUpsert} {
		req := ExternalRequest{TargetID: "site", Verb: verb, ArtifactSHA256: fmt.Sprintf("%x", sha256.Sum256(data)), RollbackRev: "rev-old", ApprovalID: "approval", AssetDomain: "personal"}
		if verb == DeployStaticBundle {
			req.Params = map[string]string{"release_id": "release", "target_dir": "/static"}
		} else {
			req.Params = map[string]string{"dataset_id": "events", "schema_version": "v1", "batch_id": "batch"}
		}
		digest, err := reg.ActionDigest(req)
		if err != nil {
			t.Fatal(err)
		}
		driftParam := req
		driftParam.Params = maps.Clone(req.Params)
		if verb == DeployStaticBundle {
			driftParam.Params["release_id"] = "next"
		} else {
			driftParam.Params["batch_id"] = "next"
		}
		other, err := reg.ActionDigest(driftParam)
		if err != nil || other == digest {
			t.Fatal("typed action parameters missing from digest")
		}
		valid := L2Receipt{ApprovalID: req.ApprovalID, Level: 2, HumanSubject: "owner", ActionDigest: digest, ExpiresAt: time.Now().Add(time.Minute)}
		before := len(executor.ops)
		for _, mutate := range []func(*L2Receipt){
			func(r *L2Receipt) { r.ActionDigest = "different" }, func(r *L2Receipt) { r.Level = 1 }, func(r *L2Receipt) { r.ApprovalID = "other" },
			func(r *L2Receipt) { r.HumanSubject = "" }, func(r *L2Receipt) { r.ExpiresAt = time.Now().Add(-time.Second) },
		} {
			approvals.receipt = valid
			mutate(&approvals.receipt)
			if _, err := b.Execute(t.Context(), req); err == nil {
				t.Fatal("unapproved write")
			}
		}
		approvals.receipt = valid
		drift := req
		drift.RollbackRev = "changed"
		if _, err := b.Execute(t.Context(), drift); err == nil {
			t.Fatal("rollback change not bound")
		}
		b.Artifacts = artifactFake("changed")
		if _, err := b.Execute(t.Context(), req); err == nil {
			t.Fatal("artifact drift not rejected")
		}
		b.Artifacts = data
		if len(executor.ops) != before {
			t.Fatal("executed denied write")
		}
		if _, err := b.Execute(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		op := executor.ops[len(executor.ops)-1]
		if op.CredentialRef != target.WriteCredentialRef || !bytes.Equal(op.Artifact, data) || op.ActionDigest != digest {
			t.Fatal("incorrect write dispatch")
		}
	}
}

type recordingMount func(context.Context, string, EgressRank) (EgressRank, error)

func (r recordingMount) InheritMountTaint(ctx context.Context, step S1Step, rank EgressRank) (EgressRank, error) {
	return r(ctx, step.ID, rank)
}

func TestRevokeDuringMountReservation(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "work"), 0700); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan EgressRank, 1), make(chan struct{})
	s, err := NewS1Sandbox(root, recordingMount(func(ctx context.Context, id string, rank EgressRank) (EgressRank, error) {
		entered <- rank
		<-release
		return rank, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := s.Start(t.Context(), S1Step{ID: "pending", LeaseID: "pending-lease", Worktree: "work", Argv: []string{"/usr/bin/true"}})
		result <- err
	}()
	if r := <-entered; r != T0LocalOnly {
		t.Fatal("unknown mount was not classified local-only")
	}
	err = s.RevokeAdmitted()
	close(release)
	if err != nil || <-result == nil {
		t.Fatal("revoked reservation launched")
	}
}

func TestMCPStepBindingAndExpiry(t *testing.T) {
	reg := NewTokenRegistry(&testEpoch{epoch: 1})
	tok := issue(t, reg, "run")
	g, err := NewMCPGateway(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	send := func(step, version string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(rpc("tools/list", "{}")))
		r.Header.Set("Authorization", "Bearer "+tok.JTI)
		r.Header.Set("MCP-Protocol-Version", version)
		r = r.WithContext(context.WithValue(r.Context(), socketStepKey{}, step))
		w := httptest.NewRecorder()
		g.ServeHTTP(deadlineRecorder{w}, r)
		return w
	}
	if send("step", mcpVersion).Code != 200 || send("elsewhere", mcpVersion).Code != 401 || send("step", "unknown").Code != 400 {
		t.Fatal("transport binding failed")
	}
	scope := tok.TokenScope
	scope.ExpiresAt = time.Now().Add(-time.Second)
	if _, err := reg.Issue(scope); err == nil {
		t.Fatal("issued an expired token")
	}
	// Simulate expiry between dispatch and final authorization deterministically.
	tool := MCPTool{Call: func(ctx context.Context, _ TokenScope, _ json.RawMessage) (ToolResult, error) {
		<-ctx.Done()
		return ToolResult{"expired payload", "project:test", 0, nil}, nil
	}}
	g, err = NewMCPGateway(reg, map[string]MCPTool{"read": tool})
	if err != nil {
		t.Fatal(err)
	}
	scope.ExpiresAt = time.Now().Add(50 * time.Millisecond)
	short, err := reg.Issue(scope)
	if err != nil {
		t.Fatal(err)
	}
	w := request(g, short.JTI, rpc("tools/call", callRead))
	if w.Code != 401 || w.Body.Len() != 0 {
		t.Fatalf("delivered expired result: %s", w.Body.String())
	}
}

func TestExternalRequestRejectsUnknownFields(t *testing.T) {
	var req ExternalRequest
	if err := json.Unmarshal([]byte(`{"target_id":"site","verb":"read_health","asset_domain":"personal","script":"unregistered"}`), &req); err == nil {
		t.Fatal("accepted script field")
	}
	if err := json.Unmarshal([]byte(`{"target_id":"site","verb":"read_health","asset_domain":"personal"}`), &req); err != nil || req.TargetID != "site" || req.Verb != ReadHealth {
		t.Fatal("valid broker input rejected")
	}
}

func TestMCPRequiresDeadline(t *testing.T) {
	reg := NewTokenRegistry(&testEpoch{epoch: 1})
	token := issue(t, reg, "run")
	g, err := NewMCPGateway(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(rpc("ping", "{}")))
	r.Header.Set("Authorization", "Bearer "+token.JTI)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 401 || w.Body.Len() != 0 {
		t.Fatal("writer without deadline received response")
	}
}

func TestSentinelProfileAndRank(t *testing.T) {
	p, err := LoadEgressPolicy(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	rank := T2Shareable
	read := func(_ context.Context, run string, visit func(EgressRank) error) error {
		if run != "r" {
			return errDestination
		}
		return visit(rank)
	}
	for _, profile := range []string{"demo", "private-bench", "prod"} {
		s, err := NewSentinel(p, profile, nil, read)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"local-gpu", "deepseek-official", "anthropic-official"} {
			allowed := profile != "demo" && (profile != "private-bench" || id != "anthropic-official")
			if ok := s.ValidateHotSwap(t.Context(), "r", id) == nil; ok != allowed {
				t.Fatalf("%s %s: %v", profile, id, ok)
			}
		}
		if s.authorizeDestination("local-gpu", "http://127.0.0.1:8087", 0) == nil || s.authorizeDestination("local-gpu", "https://127.0.0.1:8086", 0) == nil {
			t.Fatal("unregistered GPU origin")
		}
	}
	s, err := NewSentinel(p, "prod", nil, read)
	if err != nil {
		t.Fatal(err)
	}
	client := s.Client("r", "deepseek-official", 0)
	rank = T0LocalOnly
	if s.ValidateHotSwap(t.Context(), "r", "deepseek-official") == nil {
		t.Fatal("hot-swap ignored promotion")
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", "https://api.deepseek.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Do(req); !errors.Is(err, errDestination) {
		t.Fatalf("send ignored promotion: %v", err)
	}
}
