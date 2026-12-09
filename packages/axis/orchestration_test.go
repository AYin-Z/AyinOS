package axis

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func orchestrationMatter(t *testing.T, k *Kernel) {
	t.Helper()
	must(t, k.CreateSpace(t.Context(), Space{ID: "project", Kind: "project", MaxEgressRank: 3}))
	must(t, k.CreateMatter(t.Context(), Matter{ID: "m", Title: "test", SpaceID: "project", Domain: "test", MaxEgressRank: 3, BudgetLimitMicrousd: 100, TokenLimit: 1000}))
}
func startInput(id, strategy string) StartRunInput {
	return StartRunInput{RunInput: RunInput{ID: id, Strategy: strategy, MatterID: "m"}}
}
func snapshot(t *testing.T, k *Kernel, id string) RunSnapshot {
	t.Helper()
	s, err := k.GetRun(t.Context(), id)
	must(t, err)
	return s
}
func commands(t *testing.T, k *Kernel, id string) []CommittedCommand {
	t.Helper()
	c, err := k.StrategyCommands(t.Context(), id, 0)
	must(t, err)
	return c
}
func lastDispatch(t *testing.T, k *Kernel, run string) (DispatchStep, string) {
	t.Helper()
	c := commands(t, k, run)
	for i := len(c) - 1; i >= 0; i-- {
		if c[i].Kind == "DispatchStep" {
			var d DispatchStep
			must(t, json.Unmarshal(c[i].Arguments, &d))
			return d, c[i].LeaseID
		}
	}
	t.Fatalf("no dispatch for %s", run)
	return DispatchStep{}, ""
}
func settleStep(t *testing.T, k *Kernel, run string, success bool, p StepResult) StrategyEvent {
	t.Helper()
	d, l := lastDispatch(t, k, run)
	ctx := t.Context()
	kind := StepFailed
	if success {
		must(t, k.ActivateLease(ctx, l, nil, nil))
		must(t, k.ReleaseLease(ctx, l, "succeeded"))
		kind = StepCompleted
	} else {
		must(t, k.ReleaseLease(ctx, l, "failed"))
	}
	b, err := json.Marshal(p)
	must(t, err)
	return StrategyEvent{kind, d.ID, b}
}
func stepEvent(t *testing.T, k *Kernel, run string, success bool) {
	t.Helper()
	e := settleStep(t, k, run, success, StepResult{})
	must(t, k.ApplyStrategyEvent(t.Context(), run, e))
}

func TestSettleStrategyStepBeforeActivation(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	in := startInput("pre-activation", "single_agent")
	must(t, k.StartOrchestratedRun(ctx, in))
	step, lease := lastDispatch(t, k, in.ID)
	epoch := snapshot(t, k, in.ID).WriterEpoch
	if err := k.SettleStrategyStep(ctx, in.ID, step.ID, lease, epoch, StepCompleted); !errors.Is(err, ErrTransition) {
		t.Fatalf("completion before activation: %v", err)
	}
	must(t, k.SettleStrategyStep(ctx, in.ID, step.ID, lease, epoch, StepFailed))
	var status, state string
	must(t, k.db.QueryRowContext(ctx, `SELECT s.status,l.state FROM steps s JOIN leases l ON l.step_id=s.id
 JOIN strategy_events e ON e.run=s.run_id AND e.source=s.id WHERE s.id=? AND l.id=? AND e.kind=? AND s.started_at IS NULL`,
		step.ID, lease, StepFailed).Scan(&status, &state))
	if run := snapshot(t, k, in.ID); status != "failed" || state != "released" || run.State != "failed" {
		t.Fatalf("pre-activation failure: step=%s lease=%s run=%s", status, state, run.State)
	}
}

func TestOrchestrationCycleRollsBack(t *testing.T) {
	s := SupervisorDAGStrategy{Config: DAGConfig{Nodes: []DAGNode{{ID: "b", DependsOn: []string{"a"}}, {ID: "a", DependsOn: []string{"b"}}}}}
	if _, _, err := s.Init(StrategyReadView{}, RunInput{}); !errors.Is(err, ErrTransition) {
		t.Fatal(err)
	}
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	in := startInput("dag", s.Name())
	in.Plan.DAG = s.Config
	if err := k.StartOrchestratedRun(t.Context(), in); err == nil {
		t.Fatal("accepted cyclic run")
	}
	if _, err := k.GetRun(t.Context(), "dag"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func diamondStart(t *testing.T, k *Kernel) StrategyEvent {
	t.Helper()
	orchestrationMatter(t, k)
	in := startInput("d", "supervisor_dag")
	in.Plan.DAG = DAGConfig{JoinMode: "all", Nodes: []DAGNode{{ID: "D", DependsOn: []string{"B", "C"}}, {ID: "C", DependsOn: []string{"A"}}, {ID: "B", DependsOn: []string{"A"}}, {ID: "A"}}}
	must(t, k.StartOrchestratedRun(t.Context(), in))
	stepEvent(t, k, "d/node/A/1", true)
	cmds := commands(t, k, "d")
	if len(cmds) != 5 || cmds[2].Kind != "SpawnRun" || cmds[3].Kind != "SpawnRun" || cmds[4].Kind != "JoinRuns" {
		t.Fatalf("parallel wave %#v", cmds)
	}
	var join JoinRuns
	must(t, json.Unmarshal(cmds[4].Arguments, &join))
	if !slices.Equal(join.RunIDs, []string{"d/node/B/1", "d/node/C/1"}) || join.Mode != "all" {
		t.Fatal(join)
	}
	stepEvent(t, k, "d/node/B/1", true)
	if r := snapshot(t, k, "d"); r.State != "waiting_children" {
		t.Fatal(r)
	}
	if _, err := k.GetRun(t.Context(), "d/node/D/1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("premature D", err)
	}
	return settleStep(t, k, "d/node/C/1", true, StepResult{})
}
func diamondFinish(t *testing.T, k *Kernel, e StrategyEvent) RunSnapshot {
	t.Helper()
	ctx := t.Context()
	must(t, k.ApplyStrategyEvent(ctx, "d/node/C/1", e))
	before := snapshot(t, k, "d")
	must(t, k.ApplyStrategyEvent(ctx, "d/node/C/1", e))
	if snapshot(t, k, "d").CheckpointSeq != before.CheckpointSeq {
		t.Fatal("duplicate advanced join")
	}
	stepEvent(t, k, "d/node/D/1", true)
	r := snapshot(t, k, "d")
	if r.State != "succeeded" {
		t.Fatal(r)
	}
	return r
}
func TestDiamondCrashReplay(t *testing.T) {
	const env = "AYINOS_AXIS_DIAMOND_TEST_DIR"
	if dir := os.Getenv(env); dir != "" {
		k := testKernel(t, KernelOptions{DataDir: dir})
		diamondStart(t, k)
		os.Exit(23)
	}
	live := testKernel(t, KernelOptions{})
	event := diamondStart(t, live)
	want := diamondFinish(t, live, event)
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDiamondCrashReplay$")
	cmd.Env = append(os.Environ(), env+"="+dir)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("crash fixture: %v %s", err, output)
	}
	reopened := testKernel(t, KernelOptions{DataDir: dir})
	got := diamondFinish(t, reopened, event)
	if !reflect.DeepEqual(want, got) || !reflect.DeepEqual(commands(t, live, "d"), commands(t, reopened, "d")) {
		t.Fatal("restart diverged from uninterrupted execution")
	}
}

func TestRetryEscalation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clear EgressRank
	}{{"denied", 1}, {"allowed", 3}} {
		t.Run(tc.name, func(t *testing.T) {
			k := testKernel(t, KernelOptions{})
			orchestrationMatter(t, k)
			in := startInput("d", "supervisor_dag")
			in.Plan.DAG.Nodes = []DAGNode{{ID: "a", Escalation: &RouteCandidate{ModelID: "advanced", Clearance: tc.clear}}}
			must(t, k.StartOrchestratedRun(t.Context(), in))
			must(t, k.PromoteRunTaint(t.Context(), "d/node/a/1", 2))
			stepEvent(t, k, "d/node/a/1", false)
			stepEvent(t, k, "d/node/a/2", false)
			if tc.clear < 2 {
				if r := snapshot(t, k, "d"); r.State != "waiting_gate" || r.TaintEgressRank != 2 {
					t.Fatal(r)
				}
				if _, err := k.GetRun(t.Context(), "d/node/a/3"); !errors.Is(err, sql.ErrNoRows) {
					t.Fatal("unsafe escalation", err)
				}
				must(t, k.ApplyStrategyEvent(t.Context(), "d", StrategyEvent{GateDecided, "d/escalation/a", json.RawMessage(`{"Approved":false}`)}))
			} else {
				d, _ := lastDispatch(t, k, "d/node/a/3")
				if d.Model != "advanced" || d.DestClearance != 3 {
					t.Fatal(d)
				}
				stepEvent(t, k, "d/node/a/3", false)
			}
			if snapshot(t, k, "d").State != "failed" {
				t.Fatal("no terminal failure")
			}
			if _, err := k.GetRun(t.Context(), "d/node/a/4"); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("unbounded retry", err)
			}
		})
	}
}

func TestCascadeAndDepth(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	parent := ""
	for _, id := range []string{"one", "two", "three", "four", "five"} {
		in := startInput(id, "single_agent")
		in.ParentRunID = parent
		err := k.StartOrchestratedRun(ctx, in)
		if id == "five" {
			if !errors.Is(err, ErrTransition) {
				t.Fatal(err)
			}
			break
		}
		must(t, err)
		parent = id
	}
	_, l := lastDispatch(t, k, "three")
	must(t, k.ActivateLease(ctx, l, nil, nil))
	_, err := k.db.Exec(`CREATE TRIGGER injected_failure BEFORE UPDATE OF state ON v2_runs WHEN new.id='four' AND new.state='canceled' BEGIN SELECT RAISE(ABORT,'injected'); END`)
	must(t, err)
	if res, err := k.CancelRunCascade(ctx, "two", "stop"); err == nil || len(res.ActiveLeases) > 0 {
		t.Fatal(res, err)
	}
	for _, id := range []string{"two", "three", "four"} {
		if snapshot(t, k, id).State != "running" {
			t.Fatal("partial cascade", id)
		}
	}
	_, err = k.db.Exec("DROP TRIGGER injected_failure")
	must(t, err)
	res, err := k.CancelRunCascade(ctx, "two", "stop")
	must(t, err)
	if !slices.Equal(res.RunIDs, []string{"two", "three", "four"}) || len(res.ActiveLeases) != 3 {
		t.Fatal(res)
	}
	for _, id := range res.RunIDs {
		r := snapshot(t, k, id)
		if r.State != "canceled" || r.WriterEpoch != 2 {
			t.Fatal(r)
		}
	}
	if snapshot(t, k, "one").State != "running" {
		t.Fatal("ancestor canceled")
	}
	again, err := k.CancelRunCascade(ctx, "two", "stop")
	must(t, err)
	if !reflect.DeepEqual(res, again) {
		t.Fatal(again)
	}
	for _, l := range res.ActiveLeases {
		if l.State == "reserved" && k.ActivateLease(ctx, l.ID, nil, nil) == nil {
			t.Fatal("activated canceled lease")
		}
		must(t, k.ReleaseLease(ctx, l.ID, "canceled"))
	}
}

func TestAttachReconciliationAndContext(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	in := startInput("s", "single_agent")
	must(t, k.StartOrchestratedRun(ctx, in))
	d, l := lastDispatch(t, k, "s")
	must(t, k.ActivateLease(ctx, l, nil, nil))
	grant(t, k, "owner", "project", "write", 3)
	grant(t, k, "run:s", "project", "read_summary", 3)
	epoch, err := k.AssignRunWriter(ctx, "s", "agent", l, 1)
	must(t, err)
	ledger := &Ledger{k.db}
	must(t, ledger.InitBudget(ctx, 10))
	a, err := ledger.Prepare(ctx, Action{Run: "s", Key: "unknown-action", Hash: "intent", Principal: "worker", ActorType: "agent", Source: "local", Authorization: "auth", Policy: "v1", Level: "L0", Epoch: epoch})
	must(t, err)
	stored, err := ledger.Get(ctx, a.Key)
	must(t, err)
	if stored.Run != "s" {
		t.Fatal(stored)
	}
	must(t, ledger.Approve(ctx, a.Key, a.Policy))
	claimed, err := ledger.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization)
	must(t, err)
	if !claimed {
		t.Fatal("not claimed")
	}
	must(t, ledger.RecoverUncertain(ctx))
	req := AttachRequest{Actor: AuthenticatedIdentity("owner", "human"), RunID: "s", LeaseID: l, RefID: "override", Summary: "保留手工修复", ExpectedWriterEpoch: epoch}
	if _, err = k.AttachHuman(ctx, req); !errors.Is(err, ErrTransition) {
		t.Fatal(err)
	}
	must(t, k.CheckRunWriter(ctx, "s", d.ID, "agent", l, epoch))
	must(t, ledger.Resolve(ctx, a.Key, "confirmed", "receipt"))
	if _, err = k.AttachHuman(ctx, req); err == nil {
		t.Fatal("reused active worker lease")
	}
	req.LeaseID, req.StoppedLeaseID = "", l
	newEpoch, err := k.AttachHuman(ctx, req)
	must(t, err)
	if newEpoch != epoch+1 {
		t.Fatal(newEpoch)
	}
	human, err := k.CheckpointLease(ctx, "s", "")
	must(t, err)
	if human.ID == l {
		t.Fatal("old lease reused")
	}
	must(t, k.CheckRunWriter(ctx, "s", human.StepID, "owner", human.ID, newEpoch))
	if k.CheckRunWriter(ctx, "s", d.ID, "agent", l, epoch) == nil {
		t.Fatal("old writer active")
	}
	var count int
	must(t, k.db.QueryRow("SELECT count(*) FROM blackboard_entries WHERE kind='human_override' AND producer_run_id IS NULL").Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
	q := ContextPackRequest{RunID: "s", StepID: d.ID, SpaceACL: map[string]EgressRank{"project": 1}, MaxEgressRank: 1, RuneBudget: 200}
	p, err := (DefaultContextPackAssembler{k}).Assemble(ctx, q)
	must(t, err)
	if !strings.Contains(p.Text, req.Summary) {
		t.Fatal(p)
	}
}
func TestAdoptWorktree(t *testing.T) {
	k := testKernel(t, KernelOptions{Repositories: map[string]RepositoryBinding{"/work/repo": {SourceSpaceID: "source", MinEgressRank: 2}}})
	ctx := t.Context()
	must(t, k.CreateSpace(ctx, Space{ID: "project", Kind: "project", MaxEgressRank: 3}))
	grant(t, k, "owner", "project", "write", 3)
	grant(t, k, "run:adopt", "project", "read_full", 2)
	q := AdoptRequest{Actor: AuthenticatedIdentity("owner", "human"), Matter: Matter{ID: "m", Title: "adopt", Domain: "test", SpaceID: "project", MaxEgressRank: 2},
		Run: startInput("adopt", "single_agent"), RefID: "delta", Baseline: WorktreeBaseline{RepoPath: "/work/repo", HeadSHA: strings.Repeat("a", 40), TargetEnvoy: "engineer", Strategy: "single_agent", DirtyFiles: []FileSnapshot{{"src/file.go", ArtifactDigest("file")}}}}
	q.Run.TaintEgressRank = 2
	q.Run.Plan.Goal = "接续修改"
	must(t, k.CreateSpace(ctx, Space{ID: "source", Kind: "project", MaxEgressRank: 3}))
	if err := k.AdoptWorktree(ctx, q); !errors.Is(err, ErrAccessDenied) {
		t.Fatal("missing source ACL", err)
	}
	grant(t, k, "owner", "source", "read_full", 2)
	q.Run.TaintEgressRank = 1
	if err := k.AdoptWorktree(ctx, q); !errors.Is(err, ErrAccessDenied) {
		t.Fatal("downgrade", err)
	}
	q.Run.TaintEgressRank = 2
	must(t, k.AdoptWorktree(ctx, q))
	a := DefaultContextPackAssembler{k}
	r := ContextPackRequest{RunID: "adopt", StepID: "adopt-turn-1", SpaceACL: map[string]EgressRank{"project": 2}, MaxEgressRank: 2, RuneBudget: 800}
	p, err := a.Assemble(ctx, r)
	must(t, err)
	if !strings.Contains(p.Text, "human_worktree_delta") || !strings.Contains(p.Text, q.Run.Plan.Goal) {
		t.Fatal(p)
	}
	page, err := a.ReadContextRef(ctx, r, q.RefID, 0, 1024)
	must(t, err)
	var baseline WorktreeBaseline
	must(t, json.Unmarshal([]byte(page.ManifestPage), &baseline))
	q.Baseline.SourceSpaceID, q.Baseline.MinEgressRank = "source", 2
	if !reflect.DeepEqual(baseline, q.Baseline) || page.Entry.ContentSHA256 != ArtifactDigest(page.ManifestPage) {
		t.Fatal(page)
	}
}
func TestContextPackTiers(t *testing.T) {
	k := testKernel(t, KernelOptions{DomainClock: NewVirtualClock(time.Unix(0, 0))})
	ctx := t.Context()
	orchestrationMatter(t, k)
	for _, id := range []string{"reader", "writer"} {
		must(t, k.CreateRun(ctx, RunInput{ID: id, MatterID: "m", Strategy: "fixture"}))
	}
	grant(t, k, "run:reader", "project", "read_summary", 2)
	grant(t, k, "run:writer", "project", "write", 3)
	grant(t, k, "owner", "project", "write", 3)
	write := func(id, kind, summary string, rank EgressRank) {
		t.Helper()
		actor := AuthenticatedIdentity("run:writer", "agent")
		b := BlackboardEntry{RefID: id, MatterID: "m", SpaceID: "project", ProducerRunID: "writer", Kind: kind, Summary: summary, EgressRank: rank}
		if kind == HumanOverride {
			b.ProducerRunID = ""
			actor = AuthenticatedIdentity("owner", "human")
		}
		must(t, k.WriteBlackboard(ctx, actor, b))
	}
	write("z-old", HumanOverride, "superseded", 0)
	write("a-new", HumanOverride, "一定保留", 1)
	write("summary", "summary", strings.Repeat("思", 800), 1)
	write("gate", "gate_failure", "failure tail", 1)
	write("index", "artifact", "title\nBODY-MUST-STAY-OUT", 1)
	write("classified", "artifact", "PRIVATE", 3)
	must(t, k.CreateSpace(ctx, Space{ID: "other", Kind: "project", MaxEgressRank: 3}))
	_, err := k.db.Exec(`INSERT INTO blackboard_entries(ref_id,matter_id,kind,space_id,egress_rank,summary,created_at) VALUES('other-ref','m','human_override','other',0,'cross-space','now')`)
	must(t, err)
	q := ContextPackRequest{RunID: "reader", Goal: "精确目标", Scopes: []string{"src/a.go"}, SpaceACL: map[string]EgressRank{"project": 1, "other": 3}, MaxEgressRank: 2, RuneBudget: 1800, UpstreamRunIDs: []string{"writer"}}
	a := DefaultContextPackAssembler{k}
	full, err := a.Assemble(ctx, q)
	must(t, err)
	for _, want := range []string{"精确目标", "src/a.go", "一定保留", "failure tail", strings.Repeat("思", 800), "index | artifact | title | "} {
		if !strings.Contains(full.Text, want) {
			t.Fatal("missing", want)
		}
	}
	for _, deny := range []string{"superseded", "BODY-MUST-STAY-OUT", "classified", "cross-space", "other-ref"} {
		if strings.Contains(full.Text, deny) {
			t.Fatal("leaked", deny)
		}
	}
	q.RuneBudget = 70
	tight, err := a.Assemble(ctx, q)
	must(t, err)
	if !strings.Contains(tight.Text, "一定保留") || strings.Contains(tight.Text, "index") || utf8.RuneCountInString(tight.Text) > q.RuneBudget {
		t.Fatal(tight)
	}
	q.RuneBudget = 8
	if _, err = a.Assemble(ctx, q); !errors.Is(err, ErrContextBudget) {
		t.Fatal(err)
	}
	delete(q.SpaceACL, "project")
	if _, err = a.Assemble(ctx, q); !errors.Is(err, ErrAccessDenied) {
		t.Fatal(err)
	}
}

func TestConcurrentStepReplayAndBudget(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	in := startInput("s", "single_agent")
	in.Plan.Budget = &BudgetReservation{90, 800}
	in.Plan.Single.SoftPromptTurns = 1
	must(t, k.StartOrchestratedRun(ctx, in))
	extra := startInput("other", "single_agent")
	extra.Plan.Budget = &BudgetReservation{10, 201}
	if err := k.StartOrchestratedRun(ctx, extra); !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
	e := settleStep(t, k, "s", true, StepResult{Continue: true})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := k.ApplyStrategyEvent(ctx, "s", e); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if r := snapshot(t, k, "s"); r.State != "waiting_gate" || r.CheckpointSeq != 2 {
		t.Fatal(r)
	}
	must(t, k.ApplyStrategyEvent(ctx, "s", StrategyEvent{GateDecided, "s-turn-1/continue", json.RawMessage(`{"approved":true}`)}))
	e = settleStep(t, k, "s", true, StepResult{NeedsWrite: true})
	must(t, k.ApplyStrategyEvent(ctx, "s", e))
	worker := "s/worker"
	pending, err := k.StrategyCommands(ctx, worker, 0)
	must(t, err)
	if len(pending) != 1 || pending[0].Kind != "RequestGate" || snapshot(t, k, worker).State != "waiting_gate" {
		t.Fatal("child dispatched before authorization", pending)
	}
	var gate RequestGate
	must(t, json.Unmarshal(pending[0].Arguments, &gate))
	if err := k.ApplyStrategyEvent(ctx, worker, StrategyEvent{GateDecided, gate.ID, json.RawMessage(`{"approved":true}`)}); !errors.Is(err, ErrAccessDenied) {
		t.Fatal("unbound decision", err)
	}
	grant(t, k, "owner", "project", "write", 3)
	grant(t, k, "owner", "project", "read_full", 3)
	item := GateApproval{ID: "review-worker", StepID: gate.StepID, ExpectedWriterEpoch: 1, Run: worker, Level: "L2", Digest: ArtifactDigest("worker"), Title: "worker", Host: "S1", Path: "work", Rollback: "discard", Expires: k.clock.Now().Add(time.Minute)}
	must(t, k.RegisterGateApproval(ctx, item))
	must(t, k.DecideGateApproval(ctx, GateApprovalDecision{ID: item.ID, Digest: item.Digest, Decision: "approve", Actor: AuthenticatedIdentity("owner", "human")}, func(_ string, _ int64, commit func() error) error { return commit() }))
	d, _ := lastDispatch(t, k, worker)
	if d.ReadOnly || d.AdapterKind != "codex" {
		t.Fatal(d)
	}
}

// A third-party strategy exercises the same command boundary as the built-ins.
type fixtureStrategy struct {
	name  string
	init  func(StrategyReadView, RunInput) (json.RawMessage, []Command, error)
	event func(StrategyReadView, json.RawMessage, StrategyEvent) (json.RawMessage, []Command, error)
}

func (s fixtureStrategy) Name() string { return s.name }
func (s fixtureStrategy) Init(v StrategyReadView, r RunInput) (json.RawMessage, []Command, error) {
	return s.init(v, r)
}
func (s fixtureStrategy) OnEvent(v StrategyReadView, b json.RawMessage, e StrategyEvent) (json.RawMessage, []Command, error) {
	return s.event(v, b, e)
}

func TestCommandTransactionAndRegisteredStrategy(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	grant(t, k, "run:plug", "project", "write", 2)
	grant(t, k, "owner", "project", "write", 2)
	grant(t, k, "run:plug", "project", "read_summary", 2)
	must(t, k.WriteBlackboard(ctx, AuthenticatedIdentity("owner", "human"), BlackboardEntry{RefID: "intent", MatterID: "m", SpaceID: "project", Kind: HumanOverride, EgressRank: 1, Summary: "human goal"}))
	must(t, k.RegisterStrategy(fixtureStrategy{name: "plugin", init: func(v StrategyReadView, r RunInput) (json.RawMessage, []Command, error) {
		if len(v.Inputs) != 1 || v.Inputs[0].RefID != "intent" || r.TaintEgressRank != 1 {
			return nil, nil, ErrTransition
		}
		// All three effects precede the deliberately invalid command.
		cmds := []Command{command("WriteBlackboard", WriteBlackboard{Entry: BlackboardEntry{RefID: "report", SpaceID: "project", Kind: "summary", Summary: "result"}}),
			command("RouteMessage", RouteMessage{"thread", "ready"}), command("DispatchStep", DispatchStep{ID: "work", AdapterKind: "in_process", DestClearance: 1})}
		if r.ID == "bad" {
			cmds = append(cmds, command("invalid", struct{}{}))
		}
		return checkpoint(struct{}{}, cmds...)
	}, event: func(_ StrategyReadView, _ json.RawMessage, _ StrategyEvent) (json.RawMessage, []Command, error) {
		return checkpoint(struct{}{}, command("RequestHandoff", RequestHandoff{Principal: "owner", Reason: "take over"}))
	}}))
	grant(t, k, "run:bad", "project", "write", 2)
	grant(t, k, "run:bad", "project", "read_summary", 2)
	if err := k.StartOrchestratedRun(ctx, startInput("bad", "plugin")); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatal(err)
	}
	var count int
	must(t, k.db.QueryRow("SELECT (SELECT count(*) FROM leases)+(SELECT count(*) FROM strategy_runs)+(SELECT count(*) FROM blackboard_entries WHERE ref_id='report')").Scan(&count))
	if count != 0 {
		t.Fatal("partial effects", count)
	}
	must(t, k.StartOrchestratedRun(ctx, startInput("plug", "plugin")))
	cmds := commands(t, k, "plug")
	if len(cmds) != 3 || cmds[2].LeaseID == "" {
		t.Fatal(cmds)
	}
	lease := cmds[2].LeaseID
	must(t, k.ActivateLease(ctx, lease, nil, nil))
	// A pending external effect blocks both CAS paths without consuming the event.
	ledger := &Ledger{k.db}
	must(t, ledger.InitBudget(ctx, 10))
	initial, err := k.AssignRunWriter(ctx, "plug", "agent", lease, 1)
	must(t, err)
	action, err := ledger.Prepare(ctx, Action{Run: "plug", Key: "external", Hash: "intent", Principal: "agent", ActorType: "agent", Source: "local", Authorization: "grant", Policy: "v1", Level: "L0", Epoch: initial})
	must(t, err)
	must(t, ledger.Approve(ctx, action.Key, action.Policy))
	claimed, err := ledger.ClaimDispatch(ctx, action.Key, initial, action.Authorization)
	must(t, err)
	if !claimed {
		t.Fatal("not claimed")
	}
	event := StrategyEvent{Kind: HumanOverride, SourceID: "intent"}
	before := snapshot(t, k, "plug")
	for _, state := range []string{"dispatched", "unknown"} {
		if state == "unknown" {
			must(t, ledger.RecoverUncertain(ctx))
		}
		a, err := ledger.Get(ctx, action.Key)
		must(t, err)
		if a.State != state {
			t.Fatal(a)
		}
		if err := k.ApplyStrategyEvent(ctx, "plug", event); !errors.Is(err, ErrTransition) {
			t.Fatal(state, err)
		}
		if _, err := k.AssignRunWriter(ctx, "plug", "owner", lease, initial); !errors.Is(err, ErrTransition) {
			t.Fatal(state, err)
		}
		if got := snapshot(t, k, "plug"); !reflect.DeepEqual(got, before) {
			t.Fatal(state, got)
		}
		must(t, k.CheckRunWriter(ctx, "plug", "work", "agent", lease, initial))
	}
	must(t, ledger.Resolve(ctx, action.Key, "confirmed", "receipt"))
	must(t, k.ApplyStrategyEvent(ctx, "plug", event))
	r := snapshot(t, k, "plug")
	if r.State != "handoff" || r.WriterEpoch != initial+1 {
		t.Fatal(r)
	}
	if _, err := k.AssignRunWriter(ctx, "plug", "other", lease, r.WriterEpoch); err == nil {
		t.Fatal("wrong handoff target")
	}
	epoch, err := k.AssignRunWriter(ctx, "plug", "owner", lease, r.WriterEpoch)
	must(t, err)
	must(t, k.CheckRunWriter(ctx, "plug", "work", "owner", lease, epoch))
}

func TestDAGQuorumAndNarrowContext(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	must(t, k.CreateRun(ctx, RunInput{ID: "up", MatterID: "m", Strategy: "source"}))
	grant(t, k, "run:up", "project", "write", 1)
	for _, ref := range []string{"explicit", "unrelated"} {
		must(t, k.WriteBlackboard(ctx, AuthenticatedIdentity("run:up", "agent"), BlackboardEntry{RefID: ref, ProducerRunID: "up", Kind: "summary", SpaceID: "project", MatterID: "m", Summary: ref + " summary"}))
	}
	grant(t, k, "run:q/node/a/1", "project", "read_full", 1)
	in := startInput("q", "supervisor_dag")
	in.Plan.DAG = DAGConfig{JoinMode: "quorum", Quorum: 2, Nodes: []DAGNode{{ID: "a", ContextRefs: []string{"explicit"}}, {ID: "b"}, {ID: "c"}, {ID: "d", DependsOn: []string{"a", "b"}}}}
	must(t, k.StartOrchestratedRun(ctx, in))
	req := ContextPackRequest{RunID: "q/node/a/1", StepID: strategyStepID("q/node/a/1", 1), SpaceACL: map[string]EgressRank{"project": 1}, RuneBudget: 512}
	a := DefaultContextPackAssembler{k}
	pack, err := a.Assemble(ctx, req)
	must(t, err)
	if !strings.Contains(pack.Text, "explicit summary") || strings.Contains(pack.Text, "unrelated") {
		t.Fatal(pack)
	}
	if _, err = a.ReadContextRef(ctx, req, "unrelated", 0, 32); !errors.Is(err, ErrAccessDenied) {
		t.Fatal(err)
	}
	stepEvent(t, k, "q/node/a/1", true)
	if _, err := k.GetRun(ctx, "q/node/d/1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	stepEvent(t, k, "q/node/b/1", true)
	if snapshot(t, k, "q/node/d/1").State != "running" || snapshot(t, k, "q/node/c/1").State != "running" {
		t.Fatal("quorum did not release next wave")
	}
	stepEvent(t, k, "q/node/d/1", true)
	stepEvent(t, k, "q/node/c/1", true)
	if snapshot(t, k, "q").State != "succeeded" {
		t.Fatal("incomplete quorum DAG")
	}
}

func TestChildLimitsRollback(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	parent := startInput("p", "single_agent")
	cap := T0TrustedAPI
	parent.Plan.MaxEgressRank = &cap
	parent.Plan.Budget = &BudgetReservation{10, 20}
	parent.TaintEgressRank = 1
	must(t, k.StartOrchestratedRun(ctx, parent))
	child := startInput("c", "single_agent")
	child.ParentRunID = "p"
	wide := T0LocalOnly
	child.Plan.MaxEgressRank = &wide
	if err := k.StartOrchestratedRun(ctx, child); !errors.Is(err, ErrAccessDenied) {
		t.Fatal(err)
	}
	low := T2Shareable
	child.Plan.MaxEgressRank = &low
	if err := k.StartOrchestratedRun(ctx, child); !errors.Is(err, ErrAccessDenied) {
		t.Fatal(err)
	}
	child.Plan.MaxEgressRank = nil
	child.Plan.Budget = &BudgetReservation{11, 20}
	if err := k.StartOrchestratedRun(ctx, child); !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
	child.Plan.Budget = &BudgetReservation{10, 20}
	must(t, k.StartOrchestratedRun(ctx, child))
	if r := snapshot(t, k, "c"); r.TaintEgressRank != 1 || r.CheckpointSeq != 1 {
		t.Fatal(r)
	}
	if k.PromoteRunTaint(ctx, "c", 3) == nil {
		t.Fatal("child exceeded inherited clearance")
	}
	child.ID = "extra"
	if !errors.Is(k.StartOrchestratedRun(ctx, child), ErrBudget) || k.CreateRun(ctx, child.RunInput) == nil {
		t.Fatal("overbooked child reservation")
	}
}

func TestDAGFirstDispatchAfterTaintPromotion(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	in := startInput("dag", "supervisor_dag")
	low := T2Shareable
	in.Plan.DAG.Nodes = []DAGNode{{ID: "first"}, {ID: "second", DependsOn: []string{"first"}, Worker: SingleAgentConfig{DestClearance: &low}}}
	must(t, k.StartOrchestratedRun(ctx, in))
	const child = "dag/node/first/1"
	must(t, k.PromoteRunTaint(ctx, child, 2))
	stepEvent(t, k, child, true)
	if r := snapshot(t, k, child); r.State != "succeeded" {
		t.Fatal(r)
	}
	r := snapshot(t, k, "dag")
	if r.State != "waiting_gate" || r.TaintEgressRank != 2 {
		t.Fatal(r)
	}
	var state dagState
	must(t, json.Unmarshal(r.StateBlob, &state))
	if state.Blocked != "second" || state.Nodes[0].Status != "done" || state.Nodes[1].Attempt != 0 {
		t.Fatal(state)
	}
	if _, err := k.GetRun(ctx, "dag/node/second/1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
