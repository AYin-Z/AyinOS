package axis

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sync"

	"testing"
)

type baselineCase struct {
	ID            string                     `json:"case_id"`
	Provenance    string                     `json:"provenance"`
	Preconditions map[string]json.RawMessage `json:"preconditions"`
	Commands      []operation                `json:"command_sequence"`
	State         map[string]json.RawMessage `json:"expected_state"`
	Errors        []string                   `json:"expected_errors"`
	Effects       map[string]json.RawMessage `json:"expected_side_effects"`
}

// Unimplemented operations fail explicitly: loading vectors alone is not replay.
func TestControlCoreBaselineReplay(t *testing.T) {
	data, err := os.ReadFile("../../tests/baselines/control-core-v0.1-baseline.json")
	if err != nil {
		t.Fatal(err)
	}
	var baseline struct {
		Cases []baselineCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &baseline); err != nil {
		t.Fatal(err)
	}
	if len(baseline.Cases) != 30 {
		t.Fatalf("expected 30 vectors, got %d", len(baseline.Cases))
	}
	seen := make(map[string]bool)
	for _, c := range baseline.Cases {
		if seen[c.ID] {
			t.Fatalf("duplicate case %s", c.ID)
		}
		seen[c.ID] = true
		t.Run(c.ID, func(t *testing.T) {
			if c.Provenance != "legacy" && c.Provenance != "target" {
				t.Fatalf("unknown provenance %q", c.Provenance)
			}
			// These legacy vectors predate the separation of rejection and revocation.
			switch c.ID {
			case "lock_stale_generation", "lock_revoked":
				c.State["action"] = json.RawMessage(`"pending"`)
				c.Errors = []string{ErrDispatchCredentials.Error()}
			}
			replay(t, c)
		})
	}
}

func compareBaseline(t *testing.T, label string, expected map[string]json.RawMessage, actual map[string]any) {
	t.Helper()
	for key, want := range expected {
		got, ok := actual[key]
		if !ok {
			t.Errorf("%s.%s has no observation", label, key)
			continue
		}
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if err = json.Unmarshal(encoded, &a); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(want, &b); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s.%s = %s, want %s", label, key, encoded, want)
		}
	}
}

type operation struct {
	Op, Kind, Stage, Actor, Status, Key, Execute, Query, Outcome, Usage, Artifact, Point string
	Count                                                                                int
	Reserve, Actual                                                                      int64
	ExpectedVersion                                                                      int64 `json:"expected_version"`
	Payload, Intent                                                                      json.RawMessage
}

type initial struct {
	Task, Run, Action, Grant, Artifact string
	Reserved, Spent, Limit, Version    int64
	TaskCount                          *int  `json:"task_count"`
	Generation                         int64 `json:"task_generation"`
	ActionGeneration                   int64 `json:"action_generation"`
	ApprovalRevision                   int64 `json:"approval_revision"`
	TaskRevision                       int64 `json:"task_revision"`
}

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

type fixtureProvider struct {
	db             *sql.DB
	execute, query string
}

func (p *fixtureProvider) Execute(ctx context.Context, key string) (string, error) {
	receipt := "receipt-" + key
	if p.execute == "lost_ack" {
		receipt = ""
	}
	_, e := p.db.ExecContext(ctx, `INSERT INTO calls VALUES('execute',?,?)`, key, receipt)
	if e != nil {
		return "", e
	}
	switch p.execute {

	case "commit_lost_ack", "lost_ack":
		return "", nil
	}
	return receipt, nil
}
func (p *fixtureProvider) Query(ctx context.Context, key string) (string, error) {
	if _, e := p.db.ExecContext(ctx, `INSERT INTO calls VALUES('query',?,'')`, key); e != nil {
		return "", e
	}
	var receipt string
	e := p.db.QueryRowContext(ctx, `SELECT coalesce(max(receipt),'') FROM calls WHERE key=? AND kind IN ('execute','prior')`, key).Scan(&receipt)
	if p.query == "missing" {
		receipt = ""
	}
	return receipt, e
}

// The transport receives a committed provider reply, then the worker dies
// before Dispatch can persist it in the local ledger.
type crashingTransport struct{ Provider }

func (p crashingTransport) Execute(ctx context.Context, key string) (string, error) {
	receipt, err := p.Provider.Execute(ctx, key)
	if err == nil && receipt != "" {
		os.Exit(86)
	}
	return receipt, err
}

func replay(t *testing.T, c baselineCase) {
	ctx := context.Background()
	dir := os.Getenv("AXIS_REPLAY_CHILD")
	child := dir != ""
	if !child {
		dir = t.TempDir()
	}
	restart := -1
	for i, op := range c.Commands {
		if op.Op == "restart" {
			restart = i
		}
	}
	resume := restart >= 0 && !child
	if resume {
		cmd := exec.Command(os.Args[0], "-test.run=^TestControlCoreBaselineReplay$/^"+c.ID+"$")
		cmd.Env = append(os.Environ(), "AXIS_REPLAY_CHILD="+dir)
		out, e := cmd.CombinedOutput()
		var status *exec.ExitError
		if !errors.As(e, &status) || status.ExitCode() != 86 {
			t.Fatalf("crash worker: %v %s", e, out)
		}
	}
	l, e := Open(filepath.Join(dir, "ledger.db"))
	must(t, e)
	defer l.Close()
	db, e := sql.Open("sqlite3", filepath.Join(dir, "provider.db"))
	must(t, e)
	defer db.Close()
	_, e = db.Exec(`CREATE TABLE IF NOT EXISTS calls(kind TEXT,key TEXT,receipt TEXT)`)
	must(t, e)
	p := fixtureProvider{db: db}
	s := initial{Limit: 100, Version: 1, Generation: 1, ActionGeneration: 1}
	raw, e := json.Marshal(c.Preconditions)
	must(t, e)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	must(t, dec.Decode(&s))
	a := Action{Key: "key", Hash: "intent", Principal: "owner", ActorType: "human", Source: "baseline", Authorization: "grant", Policy: "v1", Level: "L0", Epoch: s.ActionGeneration}
	grant := a.Authorization
	if s.Grant == "revoked" {
		grant = ""
	}
	if s.ApprovalRevision != 0 {
		s.Version = s.ApprovalRevision
	}
	var gateTarget GateTarget
	if !resume {
		must(t, l.InitBudget(ctx, s.Limit))
		_, e = l.db.Exec("UPDATE budget SET spent=?", s.Spent)
		must(t, e)
		if s.TaskCount == nil {
			must(t, l.CreateTask(ctx, "task", "owner"))
			if s.Run != "" || s.Task == "running" || s.Artifact != "" || s.Reserved > 0 || s.TaskRevision != 0 {
				switch c.ID {
				case "gate_order", "gate_self_review":
					gateTarget, e = l.StartGatedRun(ctx, "task", "run", s.Reserved, ArtifactDigest("current"),
						AuthenticatedIdentity("executor", "agent"))
					must(t, e)
				default:
					must(t, l.StartRun(ctx, "task", "run", s.Reserved))
				}
				must(t, l.MarkRunStarted(ctx, "run"))
				a.Run = "run"
			}
			if s.Artifact != "" {
				usage := int64(0)
				must(t, l.CompleteRun(ctx, "run", "succeeded", s.Artifact, &usage))
			} else if s.Task == "awaiting_acceptance" {
				_, e = l.db.Exec("UPDATE tasks SET state=?", s.Task)
				must(t, e)
			}

			if gateTarget.Run == "" {
				_, e = l.db.Exec("UPDATE task_versions SET revision=?", s.Version)
				must(t, e)
			}
		}
		if s.Action != "" || s.ApprovalRevision != 0 {
			_, e = l.Prepare(ctx, a)
			must(t, e)
			must(t, l.ApplyPolicy(ctx, a.Key, ApprovalPolicy{Version: a.Policy}, Identity{}))
			if s.Action == "unknown" {
				claimed, e := l.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization)
				must(t, e)
				if !claimed {
					t.Fatal("fixture claim failed")
				}
				must(t, l.Resolve(ctx, a.Key, "unknown", ""))
				_, e = db.Exec("INSERT INTO calls VALUES('prior',?,?)", a.Key, "receipt-"+a.Key)
				must(t, e)
			}
		}
		if s.TaskRevision != 0 {
			_, e = l.db.Exec("UPDATE task_versions SET revision=?", s.TaskRevision)
			must(t, e)
		}
		if s.Run == "stop_requested" {
			must(t, l.StopRun(ctx, "run"))
		}
	}
	var errs, receipts, ids []string
	for i, op := range c.Commands {
		if op.Op == "backend" {
			p.execute, p.query = op.Execute, op.Query
			continue
		}
		if resume && i < restart {
			continue
		}
		var err error
		switch op.Op {
		case "start":
			err = l.StartRun(ctx, "task", "run", op.Reserve)
		case "stop":
			err = l.StopRun(ctx, "run")
		case "command":
			switch op.Kind {
			case "run.start":
				err = l.StartRunAtVersion(ctx, "task", "run", op.Reserve, op.ExpectedVersion)
			case "task.create":
				actor := op.Actor
				if actor == "" {
					actor = "owner"
				}
				var receipt string
				receipt, err = l.CreateTaskOnce(ctx, op.Key, actor, string(op.Payload))
				receipts = append(receipts, receipt)
			default:
				t.Fatalf("unknown command %s", op.Kind)
			}
		case "dispatch":
			var provider Provider = &p
			if child && p.execute == "receipt_then_crash" {
				provider = crashingTransport{&p}
			}
			err = l.Dispatch(ctx, a.Key, s.Generation, grant, provider)
		case "execute_approved":
			err = l.Dispatch(ctx, a.Key, s.Generation, grant, &p)
		case "reconcile":
			err = l.Reconcile(ctx, a.Key, &p)
		case "prepare_parallel", "dispatch_parallel":
			if op.Count < 2 {
				t.Fatal("invalid parallelism")
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			ids = make([]string, op.Count)
			failures := make([]error, op.Count)
			a.Hash = string(op.Intent)
			for j := range op.Count {
				peer, e := Open(filepath.Join(dir, "ledger.db"))
				must(t, e)
				defer peer.Close()
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					if op.Op == "dispatch_parallel" {
						failures[j] = peer.Dispatch(ctx, a.Key, s.Generation, grant, &p)
					} else {
						var result Action
						result, failures[j] = peer.Prepare(ctx, a)
						ids[j] = result.ID
					}
				}()
			}
			close(start)
			wg.Wait()
			for _, failure := range failures {
				must(t, failure)
			}
		case "native_completion":
			if op.Usage != "missing" {
				t.Fatal("unexpected usage")
			}
			err = l.CompleteRun(ctx, "run", op.Outcome, "current", nil)
		case "terminal":
			err = l.CompleteRun(ctx, "run", op.Outcome, "current", &op.Actual)
		case "accept":
			actor := op.Actor
			if actor == "verified_owner" {
				actor = "owner"
			}
			kind := "service"
			if op.Actor == "verified_owner" || op.Actor == "other_human" {
				kind = "human"
			}
			err = l.Accept(ctx, "task", op.Artifact, AuthenticatedIdentity(actor, kind))
		case "gate":
			if op.Status != "passed" {
				t.Fatal("unknown gate status")
			}
			err = l.PassRunGate(ctx, gateTarget, op.Stage, AuthenticatedIdentity(op.Actor, "agent"))
		case "crash":
			if !child {
				t.Fatal("unexpected crash")
			}
			os.Exit(86)
		case "restart":
			if child {
				os.Exit(86)
			}
			if s.Action == "" {
				var local, delivery, spent int64
				must(t, l.db.QueryRow("SELECT (SELECT count(*) FROM terminal_receipts),(SELECT count(*) FROM deliveries),spent FROM budget").Scan(&local, &delivery, &spent))
				if local != 1 || delivery != 1 || spent != c.Commands[0].Actual {
					t.Fatalf("before recovery receipts=%d deliveries=%d spent=%d", local, delivery, spent)
				}
			}
			if s.Action != "" {
				saved, e := l.Get(ctx, a.Key)
				must(t, e)
				want := "pending"
				switch p.execute {
				case "receipt_then_crash":
					want = "dispatched"
				case "commit_lost_ack":
					want = "unknown"
				}
				if saved.State != want {
					t.Fatalf("before recovery got %s want %s", saved.State, want)
				}
			}
			err = l.RecoverUncertain(ctx)
		case "recover_delivery":
			err = l.RecoverDelivery(ctx, "run")
		default:
			t.Fatalf("unknown operation %q", op.Op)
		}
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	if fmt.Sprint(errs) != fmt.Sprint(c.Errors) {
		t.Errorf("errors %v want %v", errs, c.Errors)
	}
	state := map[string]any{}
	effects := map[string]any{}
	for k, q := range map[string]string{"task_count": "SELECT count(*) FROM tasks", "action_count": "SELECT count(*) FROM actions", "task": "SELECT state FROM tasks WHERE id='task'", "run": "SELECT state FROM runs WHERE id='run'", "action": "SELECT CASE state WHEN 'confirmed' THEN 'settled' ELSE state END FROM actions WHERE business_key='key'", "reserved": "SELECT reserved FROM budget", "spent": "SELECT spent FROM budget", "excess_units": "SELECT sum(excess) FROM terminal_receipts", "gates_passed": "SELECT count(*) FROM run_gate_evidence", "task_revision": "SELECT revision FROM task_versions WHERE task='task'"} {
		if _, ok := c.State[k]; ok {
			var v any
			must(t, l.db.QueryRow(q).Scan(&v))
			state[k] = v
		}
	}
	var hold bool
	must(t, l.db.QueryRow("SELECT EXISTS(SELECT 1 FROM terminal_receipts WHERE excess>0)").Scan(&hold))
	state["hold"] = hold
	for k, q := range map[string]string{"reservations": "SELECT count(*) FROM runs", "reserved": "SELECT reserved FROM budget", "acceptances": "SELECT count(*) FROM acceptances", "deliveries": "SELECT count(*) FROM deliveries", "local_receipts": "SELECT count(*) FROM terminal_receipts", "created_tasks": "SELECT count(*) FROM tasks"} {
		var n int64
		must(t, l.db.QueryRow(q).Scan(&n))
		effects[k] = n
	}
	for _, kind := range []string{"execute", "query"} {
		var n int
		must(t, db.QueryRow("SELECT count(*) FROM calls WHERE kind=?", kind).Scan(&n))
		effects[kind+"_calls"] = n
	}
	effects["same_receipt"] = len(receipts) == 2 && receipts[0] != "" && receipts[0] == receipts[1]
	same := len(ids) > 1
	for _, id := range ids {
		same = same && id != "" && id == ids[0]
	}
	effects["same_action_id"] = same
	compareBaseline(t, "state", c.State, state)
	compareBaseline(t, "effects", c.Effects, effects)
}
