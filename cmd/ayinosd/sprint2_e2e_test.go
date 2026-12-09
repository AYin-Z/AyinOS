package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/cmd/internal/registry"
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
	c, err := parseArgs([]string{"--profile", "eval", "--data-dir", t.TempDir(), "--registry-dir", "../../registry", "--listen", "127.0.0.1:0", "--preview-listen", "127.0.0.1:0"})
	requireOK(t, err)
	requireOK(t, os.Chmod(c.dir, 0700))
	c.sandboxOptions.AllowPGIDFallbackForTest = true
	repo := t.TempDir()
	privateRepo := t.TempDir()
	// Register a genuine linked worktree, whose metadata lives outside its root.
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", b, err)
		}
	}
	git(privateRepo, "init", "-q")
	git(privateRepo, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "baseline")
	mainRepo := t.TempDir()
	git(mainRepo, "init", "-q")
	git(mainRepo, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "linked baseline")
	git(mainRepo, "worktree", "add", "--detach", repo, "HEAD")
	c.repositoryFile = filepath.Join(t.TempDir(), "repos.json")
	linkedGitDir, err := vessel.ResolveGitDir(repo)
	requireOK(t, err)
	requireOK(t, os.WriteFile(c.repositoryFile, []byte(fmt.Sprintf(`{%q:{"git_dir":%q,"source_space_id":"owner:personal","min_egress_rank":2},%q:{"git_dir":%q,"source_space_id":"restricted","min_egress_rank":3}}`, repo, linkedGitDir, privateRepo, filepath.Join(privateRepo, ".git"))), 0600))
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
	var catalog registry.Catalog
	request("GET", "envoys", "", 200, &catalog)
	var names []string
	for _, e := range catalog.Envoys {
		names = append(names, e.Persona.ID)
		if e.IAM.SurfaceCap != "T0_TRUSTED_API" || e.IAM.Rank == nil || *e.IAM.Rank != 2 {
			t.Fatal(e)
		}
	}
	secretary := catalog.Envoys[2]
	if slices.Contains(secretary.Persona.PreferredSkills, "lazy-memory-harvest") || !slices.Contains(secretary.Skipped, registry.SkillSkip{ID: "lazy-memory-harvest", Reason: "egress_floor_exceeds_max_egress_rank"}) {
		t.Fatal(secretary)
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
		lease, err := a.kernel.CheckpointLease(ctx, id, "")
		requireOK(t, err)
		token, err := a.issueToken(ctx, "local-gpu", vessel.TokenScope{Subject: "run:" + id, RunID: id, StepID: lease.StepID, MatterID: started.Matter, WriterEpoch: 1, DestClearance: 3, ExpiresAt: time.Now().Add(time.Minute)})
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

	requireOK(t, os.WriteFile(filepath.Join(repo, "work.txt"), []byte("work in progress"), 0600))
	payload := fmt.Sprintf(`{"strategy":"single_agent","target_envoy":"architect","repo_path":%q,"run_id":"adopted","plan":{"goal":"review changes"}}`, repo)
	request("POST", "matters/adopt", strings.Replace(payload, repo, privateRepo, 1), 403, nil)
	request("POST", "matters/adopt", strings.Replace(payload, repo, t.TempDir(), 1), 403, nil)
	request("POST", "matters/adopt", strings.Replace(payload, `"strategy":`, `"egress_rank":1,"strategy":`, 1), 403, nil)
	gitfile := filepath.Join(repo, ".git")
	original, err := os.ReadFile(gitfile)
	requireOK(t, err)
	// Watch the external files themselves to prove rejection preceded any Git read.
	watch, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	requireOK(t, err)
	defer syscall.Close(watch)
	for _, name := range []string{"HEAD", "index"} {
		_, err := syscall.InotifyAddWatch(watch, filepath.Join(privateRepo, ".git", name), syscall.IN_OPEN)
		requireOK(t, err)
	}
	redirect := []byte("gitdir: " + filepath.Join(privateRepo, ".git") + "\n")
	requireOK(t, os.WriteFile(gitfile, redirect, 0600))
	request("POST", "matters/adopt", payload, 400, nil)
	var events [4096]byte
	if n, err := syscall.Read(watch, events[:]); !errors.Is(err, syscall.EAGAIN) {
		t.Fatalf("external Git metadata opened during rejected adopt: bytes=%d err=%v", n, err)
	}
	requireOK(t, os.WriteFile(gitfile, original, 0600))
	link := filepath.Join(repo, "escape")
	requireOK(t, os.Symlink(filepath.Dir(repo), link))
	request("POST", "matters/adopt", payload, 400, nil)
	requireOK(t, os.Remove(link))
	request("POST", "matters/adopt", payload, 200, nil)
	pack, err := a.packs.Assemble(ctx, axis.ContextPackRequest{RunID: "adopted", StepID: "adopted-turn-1", SpaceACL: map[string]axis.EgressRank{"owner:personal": 3}, MaxEgressRank: 3, RuneBudget: 512})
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

func TestRepositoryBindingRequiresCanonicalGitDir(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	requireOK(t, os.Mkdir(gitDir, 0700))
	alias := filepath.Join(repo, "alias")
	requireOK(t, os.Symlink(gitDir, alias))
	for name, field := range map[string]string{
		"missing": "", "empty": `"git_dir":"",`, "relative": `"git_dir":".git",`,
		"unclean": fmt.Sprintf(`"git_dir":%q,`, repo+"/./.git"),
		"symlink": fmt.Sprintf(`"git_dir":%q,`, alias),
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "repos.json")
			requireOK(t, os.WriteFile(file, []byte(fmt.Sprintf(`{%q:{%s"source_space_id":"owner:personal","min_egress_rank":2}}`, repo, field)), 0600))
			if _, err := loadRepositoryBindings(file); err == nil {
				t.Fatal("accepted invalid git_dir")
			}
		})
	}
}

func TestRestartRejectsRedirectedGitfile(t *testing.T) {
	c := testConfig(t, "prod")
	repo, gitDir, other := t.TempDir(), t.TempDir(), t.TempDir()
	requireOK(t, exec.Command("git", "init", "-q", "--separate-git-dir", gitDir, repo).Run())
	requireOK(t, exec.Command("git", "init", "-q", "--bare", other).Run())
	c.repositoryFile = filepath.Join(t.TempDir(), "repos.json")
	requireOK(t, os.WriteFile(c.repositoryFile, []byte(fmt.Sprintf(`{%q:{"git_dir":%q,"source_space_id":"owner:personal","min_egress_rank":2}}`, repo, gitDir)), 0600))
	a, err := start(c)
	requireOK(t, err)
	requireOK(t, a.close())
	requireOK(t, os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: "+other+"\n"), 0600))
	a, err = start(c)
	if err == nil {
		requireOK(t, a.close())
		t.Fatal("restarted with redirected Git metadata")
	}
	if !strings.Contains(err.Error(), "differs from registered git_dir") {
		t.Fatalf("unexpected restart error: %v", err)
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

// The fixture models the delegated controller on hosts without a writable
// cgroup subtree. The workload and its worktree file lock are real.
type lockedFileCgroup struct {
	stop     sync.Once
	file     string
	pid      int
	path     string
	confirm  chan struct{}
	observed chan struct{}
	once     sync.Once
}

func (g *lockedFileCgroup) Prepare(_ string, path string) (*os.File, error) {
	g.path = path
	return nil, nil
}
func (g *lockedFileCgroup) Attach(path string, pid int) error {
	if path != g.path {
		return errors.New("wrong group")
	}
	g.pid = pid
	return nil
}
func (g *lockedFileCgroup) FreezeKillAndConfirmEmpty(ctx context.Context, path string) error {
	if path != g.path {
		return errors.New("wrong group")
	}
	var killErr error
	g.stop.Do(func() { killErr = syscall.Kill(-g.pid, syscall.SIGKILL) })
	if killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
		return killErr
	}
	// Wait for the namespace worker to release its writable open file.
	f, err := os.OpenFile(g.file, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	g.once.Do(func() { close(g.observed) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-g.confirm:
		return nil
	}
}

func TestStrategyS1CompletionAndActiveAttach(t *testing.T) {
	if os.Getenv("AYINOS_REQUIRE_BWRAP") != "1" {
		t.Skip("requires Bubblewrap gate")
	}
	for _, attach := range []bool{false, true} {
		t.Run(fmt.Sprintf("attach=%t", attach), func(t *testing.T) {
			c := testConfig(t, "eval")
			if !attach {
				c.offlineHarness = "/usr/bin/cat"
			}
			tree := filepath.Join(c.dir, "worktrees", "work")
			group := &lockedFileCgroup{file: filepath.Join(tree, "held"), confirm: make(chan struct{}), observed: make(chan struct{})}
			if attach {
				c.sandboxOptions.CgroupController = group
			} else {
				c.sandboxOptions.AllowPGIDFallbackForTest = true
			}
			a, err := start(c)
			requireOK(t, err)
			t.Cleanup(func() { requireOK(t, a.close()) })
			ctx := t.Context()
			requireOK(t, os.Mkdir(tree, 0700))
			for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-qm", "base"}} {
				requireOK(t, exec.Command("git", append([]string{"-C", tree}, args...)...).Run())
			}
			client := socketClient(t, filepath.Join(a.runDir, "cockpit.sock"))
			post := func(path, body string) (int, error) {
				r, err := client.Post("http://local/api/v1/"+path, "application/json", strings.NewReader(body))
				if err != nil {
					return 0, err
				}
				defer r.Body.Close()
				_, err = io.Copy(io.Discard, r.Body)
				return r.StatusCode, err
			}
			requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "matter", Title: "offline", Domain: "user.task", SpaceID: "owner:personal", MaxEgressRank: 3}))
			requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:work", SpaceID: "owner:personal", Role: "read_full"}, MaxEgressRank: 3}))
			status, err := post("runs", `{"run_id":"work","matter_id":"matter","strategy":"single_agent","plan":{"goal":"offline work","single":{"adapter_kind":"codex","dest_clearance":3}}}`)
			requireOK(t, err)
			if status != 200 {
				t.Fatal(status)
			}

			cmds, err := a.kernel.StrategyCommands(ctx, "work", 0)
			requireOK(t, err)
			if len(cmds) != 1 {
				t.Fatal(cmds)
			}
			var step axis.DispatchStep
			requireOK(t, json.Unmarshal(cmds[0].Arguments, &step))
			rank := vessel.T2Shareable
			env := vessel.DispatchEnvelope{RunID: "work", MatterID: "matter", SpaceID: "owner:personal", WorktreePath: tree, MountMaxEgressRank: &rank, WriterEpoch: 1}
			var runner vessel.SubprocessHarnessRunner
			if !attach {

				state, err := a.kernel.GetRun(ctx, "work")
				requireOK(t, err)
				if state.State != "succeeded" || state.CheckpointSeq != 2 {
					t.Fatal(state)
				}
				requireOK(t, a.kernel.ApplyStrategyEvent(ctx, "work", axis.StrategyEvent{Kind: axis.StepCompleted, SourceID: step.ID}))

				return
			}
			token, err := a.issueToken(ctx, "local-gpu", vessel.TokenScope{Subject: "run:work", RunID: "work", StepID: step.ID, MatterID: "matter", LeaseID: cmds[0].LeaseID, WriterEpoch: 1, ExpiresAt: time.Now().Add(time.Minute)})
			requireOK(t, err)
			runner.CommandOverride = []string{"/usr/bin/python3", "-c", `import fcntl,signal
with open("held","w") as fd:
 fcntl.flock(fd,fcntl.LOCK_EX)
 fd.write("locked")
 fd.flush()
 signal.pause()`}
			finished := make(chan error, 1)
			go func() { finished <- a.runS1Dispatch(ctx, cmds[0], env, runner) }()
			for deadline := time.Now().Add(3 * time.Second); ; {
				b, _ := os.ReadFile(group.file)
				lease, err := a.kernel.CheckpointLease(ctx, "work", cmds[0].LeaseID)
				requireOK(t, err)
				if string(b) == "locked" && lease.State == "running" {
					break
				}
				select {
				case err := <-finished:
					t.Fatalf("early exit: %v", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("S1 never acquired writable FD")
				}
				time.Sleep(time.Millisecond)
			}
			epoch, err := a.kernel.AssignRunWriter(ctx, "work", "worker", cmds[0].LeaseID, 1)
			requireOK(t, err)
			result := make(chan error, 1)
			go func() {
				status, err := post("runs/work/attach", fmt.Sprintf(`{"expected_writer_epoch":%d,"summary":"human takeover"}`, epoch))
				if err == nil && status != 200 {
					err = fmt.Errorf("attach returned %d", status)
				}
				result <- err
			}()
			select {
			case <-group.observed:
			case err := <-result:
				t.Fatalf("premature response: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("stop never observed")
			}
			state, err := a.kernel.GetRun(ctx, "work")
			requireOK(t, err)
			if state.WriterEpoch != epoch {
				t.Fatal("CAS before cgroup confirmation", state)
			}
			if err := a.tokens.WithScope(ctx, token.JTI, func(vessel.TokenScope) error { return nil }); err == nil {
				t.Fatal("worker token still live")
			}
			close(group.confirm)
			requireOK(t, <-result)
			if err := syscall.Kill(group.pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatal("launcher not reaped", err)
			}
			if err := <-finished; err == nil {
				t.Fatal("worker survived takeover")
			}
			lease, err := a.kernel.CheckpointLease(ctx, "work", "")
			requireOK(t, err)
			if lease.ID == cmds[0].LeaseID {
				t.Fatal("old lease reused")
			}
			requireOK(t, a.kernel.CheckRunWriter(ctx, "work", lease.StepID, "owner", lease.ID, epoch+1))
		})
	}
}

func TestStrategyS1IdleTimeoutSettlesFailure(t *testing.T) {
	if os.Getenv("AYINOS_REQUIRE_BWRAP") != "1" {
		t.Skip("requires Bubblewrap gate")
	}
	c := testConfig(t, "eval")
	c.sandboxOptions.AllowPGIDFallbackForTest = true
	a, err := start(c)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, a.close()) })
	ctx := t.Context()
	m := axis.Matter{ID: "m", Title: "idle", Domain: "user.task", SpaceID: "owner:personal", MaxEgressRank: 3}
	var plan axis.RunPlan
	requireOK(t, json.Unmarshal([]byte(`{"goal":"idle","single":{"adapter_kind":"codex","dest_clearance":3}}`), &plan))
	requireOK(t, a.kernel.StartMatterRun(ctx, m, axis.StartRunInput{RunInput: axis.RunInput{ID: "idle", MatterID: m.ID, Strategy: "single_agent"}, Plan: plan}))
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: axis.GrantKey{PrincipalID: "run:idle", SpaceID: m.SpaceID, Role: "read_full"}, MaxEgressRank: 3}))
	cmds, err := a.kernel.StrategyCommands(ctx, "idle", 0)
	requireOK(t, err)
	if len(cmds) != 1 {
		t.Fatal(cmds)
	}
	tree, err := a.instanceWorktree("idle")
	requireOK(t, err)
	requireOK(t, os.Mkdir(tree, 0700))
	env := vessel.DispatchEnvelope{RunID: "idle", MatterID: m.ID, SpaceID: m.SpaceID, WorktreePath: tree, WriterEpoch: 1, ActivityIdleTimeout: 500 * time.Millisecond}
	runner := vessel.SubprocessHarnessRunner{CommandOverride: []string{"/usr/bin/sleep", "30"}, TerminationGrace: 50 * time.Millisecond}
	err = a.runS1Dispatch(ctx, cmds[0], env, runner)
	if !errors.Is(err, vessel.ErrActivityIdle) {
		t.Fatalf("expected runner idle timeout: %v", err)
	}
	// Read the committed event, step and lease from a separate connection.
	db, err := sql.Open("sqlite", filepath.Join(c.dir, "axis.db"))
	requireOK(t, err)
	defer db.Close()
	var run, step, lease string
	requireOK(t, db.QueryRowContext(ctx, `SELECT r.state,s.status,l.state FROM strategy_events e
 JOIN v2_runs r ON r.id=e.run JOIN steps s ON s.run_id=r.id AND s.id=e.source
 JOIN leases l ON l.step_id=s.id WHERE r.id=? AND e.kind=? AND l.id=? AND s.started_at IS NOT NULL`, env.RunID, axis.StepFailed, cmds[0].LeaseID).Scan(&run, &step, &lease))
	if run != "failed" || step != "failed" || lease != "released" {
		t.Fatalf("run=%s step=%s lease=%s", run, step, lease)
	}
}

func TestHandoffDeliveryRejectsRevokedReadAndSession(t *testing.T) {
	a, scope := fixtureRun(t)
	ctx := t.Context()
	key := axis.GrantKey{PrincipalID: "reviewer", SpaceID: "fixture", Role: "read_full"}
	requireOK(t, a.kernel.GrantSpace(ctx, axis.SpaceGrant{GrantKey: key, MaxEgressRank: 3}))
	scope.Subject, scope.HumanSession = "reviewer", true
	scope.AllowedTools = map[string]struct{}{"cockpit.handoff": {}}
	token, err := a.issueToken(ctx, "local-gpu", scope)
	requireOK(t, err)
	m, err := a.kernel.GetMatter(ctx, "m")
	requireOK(t, err)
	payload := handoffDelivery{ContextPack: "private", matter: m, grantEpoch: scope.GrantEpoch}
	r := httptest.NewRequest("POST", "/runs/r/handoff", nil)
	r.AddCookie(&http.Cookie{Name: "__Host-ayinos", Value: token.JTI})
	reject := func(c caller) {
		t.Helper()
		w := httptest.NewRecorder()
		if err := a.deliverOrchestration(w, r, c, "handoff", payload); !errors.Is(err, axis.ErrAccessDenied) || w.Body.Len() != 0 {
			t.Fatal("delivered stale handoff", err, w.Body.String())
		}
	}
	a.tokens.Revoke(token.JTI)
	reject(caller{key.PrincipalID, &scope})
	requireOK(t, a.kernel.RevokeGrant(ctx, key))
	reject(caller{subject: key.PrincipalID})
	// A matching epoch alone does not grant access.
	payload.grantEpoch++
	reject(caller{subject: key.PrincipalID})
}
