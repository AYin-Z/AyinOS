package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/vessel"
)

func socketClient(t *testing.T, path string) *http.Client {
	t.Helper()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}
func TestSprint2Assembly(t *testing.T) {
	c, err := parseArgs([]string{"--profile", "eval", "--data-dir", t.TempDir(), "--registry-dir", "../../registry", "--preview-listen", "127.0.0.1:0"})
	requireOK(t, err)
	requireOK(t, os.Chmod(c.dir, 0700))
	c.sandboxOptions.AllowPGIDFallbackForTest = true
	a, err := start(c)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, a.close()) })
	ctx := t.Context()
	socket := filepath.Join(a.runDir, "cockpit.sock")
	info, err := os.Lstat(socket)
	requireOK(t, err)
	if info.Mode().Perm() != 0600 || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("control socket: %v", info.Mode())
	}
	local := socketClient(t, socket)
	mcp := socketClient(t, filepath.Join(a.runDir, "mcp.sock"))
	request := func(method, path, body string, want int, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, "http://local/api/v1/"+path, strings.NewReader(body))
		requireOK(t, err)
		resp, err := local.Do(req)
		requireOK(t, err)
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		requireOK(t, err)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %s %s", method, path, resp.Status, b)
		}
		if out != nil {
			requireOK(t, json.Unmarshal(b, out))
		}
	}
	var catalog registry
	request("GET", "envoys", "", 200, &catalog)
	var names []string
	for _, e := range catalog.Envoys {
		names = append(names, e.Persona.ID)
		if e.IAM.SurfaceCap != "T0_TRUSTED_API" || e.IAM.Rank == nil || *e.IAM.Rank != 2 {
			t.Fatal(e)
		}
	}
	if !slices.Equal(names, []string{"architect", "project-manager", "secretary", "teacher"}) || len(catalog.Envoys[3].IAM.Tools) != 0 || len(catalog.Envoys[0].IAM.Tools) == 0 {
		t.Fatal(catalog)
	}
	var started struct {
		Matter   string   `json:"matter_id"`
		Children []string `json:"children"`
	}
	request("POST", "runs", `{"run_id":"root","strategy":"supervisor_dag","plan":{"dag":{"nodes":[{"id":"left"},{"id":"right"}]}}}`, 200, &started)
	if started.Matter == "" || !slices.Equal(started.Children, []string{"root/node/left/1", "root/node/right/1"}) {
		t.Fatal(started)
	}
	worker, sibling := started.Children[0], started.Children[1]
	issue := func(id string) vessel.ScopedToken {
		t.Helper()
		token, err := a.issueToken(ctx, "local-gpu", vessel.TokenScope{Subject: "run:" + id, RunID: id, StepID: id + "/turn/1", MatterID: started.Matter, WriterEpoch: 1, DestClearance: 3, ExpiresAt: time.Now().Add(time.Minute)})
		requireOK(t, err)
		return token
	}
	ping := func(token vessel.ScopedToken, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", "http://mcp/", strings.NewReader(`{"jsonrpc":"2.0","method":"ping","id":1}`))
		requireOK(t, err)
		req.Header.Set("Authorization", "Bearer "+token.JTI)
		r, err := mcp.Do(req)
		requireOK(t, err)
		defer r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("MCP %s: %s", token.RunID, r.Status)
		}
	}
	old, other := issue(worker), issue(sibling)
	ledger, err := axis.Open(filepath.Join(c.dir, "axis.db"))
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, ledger.Close()) })
	requireOK(t, ledger.InitBudget(ctx, 10))
	action, err := ledger.Prepare(ctx, axis.Action{Run: worker, Key: "external", Hash: "intent", Principal: "worker", ActorType: "agent", Source: "local", Authorization: "grant", Policy: "v1", Level: "L0", Epoch: 1})
	requireOK(t, err)
	requireOK(t, ledger.Approve(ctx, action.Key, action.Policy))
	claimed, err := ledger.ClaimDispatch(ctx, action.Key, action.Epoch, action.Authorization)
	requireOK(t, err)
	if !claimed {
		t.Fatal("action not dispatched")
	}
	requireOK(t, ledger.RecoverUncertain(ctx))
	act, err := ledger.Get(ctx, action.Key)
	requireOK(t, err)
	if act.State != "unknown" {
		t.Fatal(act.State)
	}
	attach := "runs/" + url.PathEscape(worker) + "/attach"
	const input = `{"expected_writer_epoch":1,"summary":"human resumed review"}`
	request("POST", attach, input, 409, nil)
	ping(old, 200)
	requireOK(t, ledger.Resolve(ctx, action.Key, "confirmed", "receipt"))
	var taken struct {
		Epoch int64  `json:"writer_epoch"`
		Ref   string `json:"ref_id"`
	}
	request("POST", attach, input, 200, &taken)
	if taken.Epoch != 2 || taken.Ref == "" {
		t.Fatal(taken)
	}
	state, err := a.kernel.GetRun(ctx, worker)
	requireOK(t, err)
	if state.WriterEpoch != 2 {
		t.Fatal(state)
	}
	ping(old, 401)
	ping(other, 200)
	var board struct{ Entries []axis.BlackboardRecord }
	request("GET", "matters/"+started.Matter+"/blackboard", "", 200, &board)
	if len(board.Entries) != 1 || board.Entries[0].Kind != "human_override" || board.Entries[0].RefID != taken.Ref {
		t.Fatal(board)
	}
	request("POST", "runs/root/attach", input, 200, nil)
	// Exercise physical cancellation with a real subprocess in the child run
	// on the mandatory Bubblewrap gate.
	var handle *vessel.S1Handle
	if os.Getenv("AYINOS_REQUIRE_BWRAP") == "1" {
		requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:" + sibling, SpaceID: "owner:personal", Role: "read_full"}, MaxEgressRank: 3}))
		requireOK(t, a.kernel.CreateStep(ctx, axis.Step{ID: "sleeper", RunID: sibling, Kind: "tool", AdapterKind: "subprocess"}))
		lease, err := a.kernel.ReserveLease(ctx, "sleeper", "subprocess", time.Minute)
		requireOK(t, err)
		requireOK(t, os.Mkdir(filepath.Join(c.dir, "worktrees", "test"), 0700))
		rank := vessel.T2Shareable
		handle, err = a.sandbox.Start(ctx, vessel.S1Step{ID: "sleeper", RunID: sibling, SpaceID: "owner:personal", Worktree: "test", LeaseID: lease.ID, MountMaxEgressRank: &rank, Argv: []string{"/usr/bin/sleep", "60"}})
		requireOK(t, err)
	}
	request("POST", "runs/root/cancel", `{"reason":"operator stopped tree"}`, 200, nil)
	if handle != nil && handle.Wait() == nil {
		t.Fatal("S1 child exited successfully after cancellation")
	}
	for _, id := range append([]string{"root"}, started.Children...) {
		s, err := a.kernel.GetRun(ctx, id)
		requireOK(t, err)
		if s.State != "canceled" {
			t.Fatal(s)
		}
	}
	ping(other, 401)
	request("POST", "runs/root/cancel", `{"reason":"retry cleanup"}`, 200, nil)

	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", b, err)
		}
	}
	git("init", "-q")
	git("-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "baseline")
	requireOK(t, os.WriteFile(filepath.Join(repo, "work.txt"), []byte("work in progress"), 0600))
	payload := fmt.Sprintf(`{"strategy":"single_agent","target_envoy":"architect","repo_path":%q,"run_id":"adopted","plan":{"goal":"review changes"}}`, repo)
	link := filepath.Join(repo, "escape")
	requireOK(t, os.Symlink(filepath.Dir(repo), link))
	request("POST", "matters/adopt", payload, 400, nil)
	requireOK(t, os.Remove(link))
	request("POST", "matters/adopt", payload, 200, nil)
	pack, err := a.packs.Assemble(ctx, axis.ContextPackRequest{RunID: "adopted", StepID: "adopted/turn/1", SpaceACL: map[string]axis.EgressRank{"owner:personal": 3}, MaxEgressRank: 3, RuneBudget: 512})
	requireOK(t, err)
	if !strings.HasPrefix(pack.Text, "Goal\nreview changes\nScopes\nnull\nhuman_worktree_delta | ") || !strings.Contains(pack.Text, repo) {
		t.Fatal(pack.Text)
	}
	cmds, err := a.kernel.StrategyCommands(ctx, "adopted", 0)
	requireOK(t, err)
	var checkpoint struct {
		Epoch int64              `json:"writer_epoch"`
		Files []vessel.DirtyFile `json:"dirty_files"`
	}
	request("POST", "runs/adopted/handoff", fmt.Sprintf(`{"lease_id":%q,"expected_writer_epoch":1,"summary":"verify locally"}`, cmds[0].LeaseID), 200, &checkpoint)
	if checkpoint.Epoch != 2 || len(checkpoint.Files) != 1 || checkpoint.Files[0].Path != "work.txt" {
		t.Fatal(checkpoint)
	}
	origin := "http://" + a.cockpit.Addr().String()
	for _, path := range []string{"runs", "matters/adopt", attach, "runs/root/handoff", "runs/root/cancel"} {
		for _, headers := range [][2]string{{"", ""}, {origin, ""}, {"http://preview.invalid", "same-origin"}, {origin, "cross-site"}} {
			req, err := http.NewRequest("POST", origin+"/api/v1/"+path, strings.NewReader("{}"))
			requireOK(t, err)
			req.Header.Set("Origin", headers[0])
			req.Header.Set("Sec-Fetch-Site", headers[1])
			resp, err := http.DefaultClient.Do(req)
			requireOK(t, err)
			resp.Body.Close()
			if resp.StatusCode != 403 {
				t.Fatalf("%s %s", path, resp.Status)
			}
		}
	}
}

func TestRegistryFailsClosed(t *testing.T) {
	for _, file := range []string{"iam/envoys.yaml", "envoys/architect.yaml", "skills/go-offline-debug/SKILL.md"} {
		t.Run(file, func(t *testing.T) {
			c := testConfig(t, "eval")
			dir := t.TempDir()
			requireOK(t, os.CopyFS(dir, os.DirFS(c.registryDir)))
			c.registryDir = dir
			target := filepath.Join(dir, file)
			requireOK(t, os.WriteFile(target, []byte("id: bad\nid: duplicate\n"), 0600))
			if _, err := start(c); err == nil {
				t.Fatal("malformed registry accepted")
			}
			if file == "iam/envoys.yaml" {
				requireOK(t, os.Remove(target))
				if _, err := start(c); err == nil {
					t.Fatal("missing IAM accepted")
				}
			}
			if _, err := os.Stat(filepath.Join(c.dir, "axis.db")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("startup touched instance storage", err)
			}
		})
	}
}

func TestCockpitBlackboardReadAuthority(t *testing.T) {
	a, scope := fixtureRun(t)
	ctx := t.Context()
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "owner", SpaceID: "fixture", Role: "write"}, MaxEgressRank: 3}))
	for _, rank := range []axis.EgressRank{0, 2, 3} {
		id := fmt.Sprintf("entry-%d", rank)
		requireOK(t, a.kernel.WriteBlackboard(ctx, axis.AuthenticatedIdentity("owner", "human"), axis.BlackboardEntry{RefID: id, MatterID: "m", SpaceID: "fixture", Kind: "human_override", Summary: id, EgressRank: rank, ContentURI: "test:" + id, ContentSHA256: axis.ArtifactDigest(id)}))
	}
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "reviewer", SpaceID: "fixture", Role: "read_summary"}, MaxEgressRank: 2}))
	scope.Subject = "reviewer"
	scope.DestClearance = 1
	scope.AllowedTools = map[string]struct{}{"cockpit.blackboard": {}}
	get := func(id string, scope vessel.TokenScope, want int) []axis.BlackboardRecord {
		t.Helper()
		tok, err := a.issueToken(ctx, "local-gpu", scope)
		requireOK(t, err)
		origin := "http://" + a.cockpit.Addr().String()
		r, err := http.NewRequestWithContext(ctx, "GET", origin+"/api/v1/matters/"+id+"/blackboard", nil)
		requireOK(t, err)
		r.AddCookie(&http.Cookie{Name: "__Host-ayinos", Value: tok.JTI})
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		resp, err := http.DefaultClient.Do(r)
		requireOK(t, err)
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatal(resp.Status)
		}
		var board struct{ Entries []axis.BlackboardRecord }
		if want == 200 {
			requireOK(t, json.NewDecoder(resp.Body).Decode(&board))
		}
		return board.Entries
	}
	get("m", scope, 403)
	scope.HumanSession = true
	entries := get("m", scope, 200)
	if len(entries) != 1 || entries[0].RefID != "entry-0" || entries[0].ContentURI != "" {
		t.Fatal(entries)
	}
	scope.DestClearance = 3
	entries = get("m", scope, 200)
	if len(entries) != 2 || entries[1].RefID != "entry-2" {
		t.Fatal(entries)
	}
	get("other", scope, 403)
}

func TestMissingEnvoyProjection(t *testing.T) {
	c := testConfig(t, "eval")
	dir := t.TempDir()
	requireOK(t, os.CopyFS(dir, os.DirFS(c.registryDir)))
	iam := filepath.Join(dir, "iam", "envoys.yaml")
	b, err := os.ReadFile(iam)
	requireOK(t, err)
	requireOK(t, os.WriteFile(iam, []byte(strings.Replace(string(b), "  architect:", "  unassigned:", 1)), 0600))
	c.registryDir = dir
	if _, err := start(c); err == nil {
		t.Fatal("accepted orphaned persona and IAM projection")
	}
}
