//go:build linux

package vessel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type modelFunc func(context.Context, ModelRequest, func(string) error) (ModelTurn, error)

func (f modelFunc) Stream(c context.Context, r ModelRequest, send func(string) error) (ModelTurn, error) {
	return f(c, r, send)
}

func dispatchFixture() DispatchEnvelope {
	return DispatchEnvelope{StepID: "step", RunID: "run", MatterID: "matter", SpaceID: "project:test", AdapterKind: "in_process", ProviderID: "deepseek-official", ModelRoute: "first", TargetURL: "https://api.deepseek.com/v1",
		WorktreePath: "work", ContextPackText: "task", AllowedTools: []string{"read"}, LeaseID: "lease", WriterEpoch: 4, GrantEpoch: 1}
}

func issueFor(t *testing.T, tokens *TokenRegistry, e DispatchEnvelope) string {
	t.Helper()
	token, err := tokens.Issue(TokenScope{Subject: "unit", RunID: e.RunID, StepID: e.StepID, MatterID: e.MatterID, LeaseID: e.LeaseID, WriterEpoch: e.WriterEpoch, GrantEpoch: e.GrantEpoch,
		AllowedSpaces: map[string]EgressRank{e.SpaceID: T0TrustedAPI}, AllowedTools: map[string]struct{}{"read": {}}, DestClearance: T0TrustedAPI, ExpiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	return token.JTI
}

func thinFixture(t *testing.T, rank RunRankFence, tool MCPTool) (InProcessThinRunner, DispatchEnvelope) {
	t.Helper()
	policy, err := LoadEgressPolicy(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	if rank == nil {
		rank = func(_ context.Context, _ string, visit func(EgressRank) error) error { return visit(T2Shareable) }
	}
	s, err := NewSentinel(policy, "prod", nil, rank)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]MCPTool{}
	if tool.Call != nil {
		tools["read"] = tool
	}
	g, err := NewMCPGateway(NewTokenRegistry(&testEpoch{epoch: 1}), tools)
	if err != nil {
		t.Fatal(err)
	}
	env := dispatchFixture()
	env.ScopedToken = issueFor(t, g.tokens, env)
	return InProcessThinRunner{Gateway: g, Sentinel: s, ReadOnlyTools: []string{"read"}}, env
}

func recordEvents(dst *[]ExecutionEvent) EventStream {
	return EventStream{Write: func(_ context.Context, e ExecutionEvent) error { *dst = append(*dst, e); return nil }}
}

func TestDispatchProtocol(t *testing.T) {
	env := dispatchFixture()
	env.ScopedToken = "dispatch-only-private-value"
	b, err := json.Marshal(env)
	if err != nil || bytes.Contains(b, []byte(env.ScopedToken)) {
		t.Fatal("serialized bearer", err)
	}
	e, err := env.normalized()
	if err != nil || e.ActivityIdleTimeout != 120*time.Second || e.ToolCallTimeout != 60*time.Second || e.SoftTurnLimit != 15 {
		t.Fatal("defaults", err)
	}
	var out bytes.Buffer
	stream := EventStream{Write: NDJSONSink(&out)}
	for _, kind := range []EventKind{Started, Progress, ToolCall, ActionReceipt, GateRequested, Completed, Failed} {
		event := ExecutionEvent{Kind: kind}
		if kind == Progress {
			event.DeltaText = "private\nsecond line"
		}
		out.Reset()
		if err := stream.emit(t.Context(), env, event); err != nil {
			t.Fatal(err)
		}
		got, err := ParseEvent(out.Bytes())
		if err != nil || got.Kind != kind || got.DeltaText != "" || got.WriterEpoch != env.WriterEpoch || got.LeaseID != env.LeaseID || bytes.Count(out.Bytes(), []byte{'\n'}) != 1 {
			t.Fatalf("event %+v: %v", got, err)
		}
	}
	if _, err := ParseEvent([]byte(`{"event_type":"unknown"}`)); err == nil {
		t.Fatal("accepted unknown event")
	}
	if _, err := ParseEvent([]byte(`{"event_type":"progress","reason":"private"}`)); err == nil {
		t.Fatal("alternate progress text channel")
	}
	stream.Redact = func(context.Context, string, string, string) (string, error) { return "private", errDestination }
	out.Reset()
	if err := stream.emit(t.Context(), env, ExecutionEvent{Kind: Progress, DeltaText: "secret"}); !errors.Is(err, errDestination) || out.Len() != 0 {
		t.Fatal("failed gate leaked text", err)
	}
}

func TestThinRunnerActivity(t *testing.T) {
	for _, silent := range []bool{false, true} {
		t.Run(fmt.Sprint("silent=", silent), func(t *testing.T) {
			r, env := thinFixture(t, nil, MCPTool{})
			env.ActivityIdleTimeout = 160 * time.Millisecond
			r.Client = modelFunc(func(ctx context.Context, req ModelRequest, send func(string) error) (ModelTurn, error) {
				if silent {
					<-ctx.Done()
					return ModelTurn{}, ctx.Err()
				}
				for i := 0; i < 7; i++ {
					select {
					case <-time.After(40 * time.Millisecond):
					case <-ctx.Done():
						return ModelTurn{}, ctx.Err()
					}
					if err := send("private"); err != nil {
						return ModelTurn{}, err
					}
				}
				return ModelTurn{}, nil
			})
			var got []ExecutionEvent
			stream := recordEvents(&got)
			stream.Redact = func(_ context.Context, run, space, text string) (string, error) {
				if run != env.RunID || space != env.SpaceID || text != "private" {
					return "", errDestination
				}
				return "cleared", nil
			}
			start := time.Now()
			err := r.Start(t.Context(), env, stream).Wait(t.Context())
			elapsed := time.Since(start)
			if silent {
				if !errors.Is(err, ErrActivityIdle) || elapsed < env.ActivityIdleTimeout || elapsed > time.Second || got[len(got)-1].Kind != Failed {
					t.Fatalf("idle %v: %v", elapsed, err)
				}
			} else if err != nil || len(got) != 9 || got[0].Kind != Started || got[1].DeltaText != "cleared" || got[8].Kind != Completed || elapsed <= env.ActivityIdleTimeout {
				t.Fatalf("stream %v: %+v, %v", elapsed, got, err)
			}
		})
	}
}

func TestThinRunnerTurnBoundary(t *testing.T) {
	for _, swap := range []bool{false, true} {
		t.Run(fmt.Sprint("swap=", swap), func(t *testing.T) {
			rank := T2Shareable
			calls := 0
			r, env := thinFixture(t, func(_ context.Context, run string, visit func(EgressRank) error) error { return visit(rank) }, MCPTool{Call: func(_ context.Context, scope TokenScope, args json.RawMessage) (ToolResult, error) {
				rank = T0TrustedAPI
				return ToolResult{Text: "result", SpaceID: "project:test", EgressRank: rank}, nil
			}})
			env.SoftTurnLimit = 1
			r.SelectRoute = func(_ context.Context, turn int, route ModelDestination) (ModelDestination, error) {
				if turn == 2 {
					route.ModelRoute = "second"
					if swap {
						route.ProviderID, route.TargetURL = "anthropic-official", "https://api.anthropic.com/v1"
					}
				}
				return route, nil
			}
			r.Client = modelFunc(func(ctx context.Context, req ModelRequest, send func(string) error) (ModelTurn, error) {
				calls++
				if calls == 1 {
					return ModelTurn{Tool: &ToolRequest{Name: "read", Arguments: json.RawMessage("{}")}}, send("first reply")
				}
				if req.Destination.ModelRoute != "second" || len(req.Messages) != 3 || req.Messages[2].Text != "result" {
					return ModelTurn{}, errors.New("tool/route not carried to next turn")
				}
				return ModelTurn{}, nil
			})
			var got []ExecutionEvent
			err := r.Run(t.Context(), env, recordEvents(&got))
			if swap {
				if calls != 1 || !errors.Is(err, errDestination) {
					t.Fatalf("downgrade reached client: %d %v", calls, err)
				}
			} else if err != nil || calls != 2 || len(got) != 5 || got[2].Kind != ToolCall || got[3].Kind != GateRequested || got[4].Kind != Completed {
				t.Fatalf("events %+v, %v", got, err)
			}
		})
	}
}

func TestThinRunnerToolTimeoutAndReadScope(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(fmt.Sprint("allowed=", allowed), func(t *testing.T) {
			called := false
			r, env := thinFixture(t, nil, MCPTool{Call: func(ctx context.Context, _ TokenScope, _ json.RawMessage) (ToolResult, error) {
				called = true
				<-ctx.Done()
				return ToolResult{}, ctx.Err()
			}})
			if !allowed {
				r.ReadOnlyTools = nil
			}
			env.ToolCallTimeout = 35 * time.Millisecond
			r.Client = modelFunc(func(context.Context, ModelRequest, func(string) error) (ModelTurn, error) {
				return ModelTurn{Tool: &ToolRequest{Name: "read", Arguments: json.RawMessage("{}")}}, nil
			})
			var got []ExecutionEvent
			err := r.Run(t.Context(), env, recordEvents(&got))
			if err == nil || called != allowed || allowed && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("tool timeout/scope", err, called)
			}
		})
	}
}

func sandboxFixture(t *testing.T) (SubprocessHarnessRunner, DispatchEnvelope) {
	t.Helper()
	requireUserNS(t)
	root := t.TempDir()
	for _, name := range []string{"work", "reference"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewS1SandboxWithOptions(root, epochTaint{}, S1SandboxOptions{CgroupController: &unavailableCgroup{}, AllowPGIDFallbackForTest: true})
	if err != nil {
		t.Fatal(err)
	}
	env := dispatchFixture()
	env.AdapterKind = "codex"
	env.WorktreePath = filepath.Join(root, "work")
	env.ReadOnlyMounts = []string{filepath.Join(root, "reference")}
	return SubprocessHarnessRunner{Sandbox: s, Skills: map[string]string{"inspect.md": "instructions"}, TerminationGrace: 150 * time.Millisecond}, env
}

func TestHarnessMixedStreamAndSkillLifetime(t *testing.T) {
	r, env := sandboxFixture(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	env.ActivityIdleTimeout = 300 * time.Millisecond
	r.CommandOverride = []string{"/usr/bin/python3", "-c", `
import json, os, sys, time
from pathlib import Path
skill=Path("/run/ayinos/skills/inspect.md")
assert Path.cwd()==Path("/work") and skill.read_text()=="instructions"
assert os.statvfs(skill).f_flag & os.ST_RDONLY and os.statvfs("/refs/reference").f_flag & os.ST_RDONLY
assert "task" in sys.stdin.read()
print('{"event_type":"started"}', flush=True)
print('{"event_type":"tool_call","tool_name":"read","step_id":"spoof"}', flush=True)
print("diagnostic", flush=True)
for s in ['{"event_type":"progress",', '"delta_text":', '"parts"', '}', '\n']:
    print(s,end="",flush=True)
    time.sleep(.09)
print('{"event_type":"action_receipt","action_key":"task","receipt":"ok"}')
print('{"event_type":"gate_requested","reason":"review"}')
print('{"event_type":"completed"}')
`}
	var got []ExecutionEvent
	stream := recordEvents(&got)
	stream.Redact = func(_ context.Context, _, _, text string) (string, error) {
		dirs, err := filepath.Glob(filepath.Join(tmp, "ayin-skills-*"))
		if err != nil || len(dirs) != 1 {
			return "", errors.New("skill directory missing during step")
		}
		return "safe " + text, nil
	}
	if err := r.Run(t.Context(), env, stream); err != nil {
		t.Fatal(err, got)
	}
	want := []EventKind{Started, ToolCall, Progress, Progress, ActionReceipt, GateRequested, Completed}
	for i, e := range got {
		if i >= len(want) || e.Kind != want[i] || e.StepID != env.StepID {
			t.Fatal(got)
		}
	}
	if len(got) != len(want) || got[2].DeltaText != "safe diagnostic" || got[3].DeltaText != "safe parts" {
		t.Fatal(got)
	}
	dirs, err := os.ReadDir(tmp)
	if err != nil || len(dirs) != 0 {
		t.Fatal("step leaked temporary files", dirs, err)
	}
}

func TestHarnessCancelAndIdle(t *testing.T) {
	for _, idle := range []bool{false, true} {
		t.Run(fmt.Sprint("idle=", idle), func(t *testing.T) {
			r, env := sandboxFixture(t)
			// Wait until the child is running and emitting before canceling it.
			env.ActivityIdleTimeout = 350 * time.Millisecond
			ready := make(chan struct{})
			r.CommandOverride = []string{"/usr/bin/python3", "-c", `import signal,time,os
signal.signal(signal.SIGTERM,signal.SIG_IGN)
print("ready",flush=True)
time.sleep(2)
open("orphan","w").close()`}
			stream := EventStream{Write: func(_ context.Context, e ExecutionEvent) error {
				if e.Kind == Progress {
					close(ready)
				}
				return nil
			}}
			h := r.Start(t.Context(), env, stream)
			select {
			case <-ready:
			case <-time.After(time.Second * 3):
				t.Fatal("worker never started")
			}
			start := time.Now()
			cause := error(ErrActivityIdle)
			if !idle {
				cause = context.Canceled
				h.Cancel()
			}
			limit, cancel := context.WithTimeout(t.Context(), time.Second*2)
			defer cancel()
			if err := h.Wait(limit); !errors.Is(err, cause) {
				t.Fatalf("termination %v after %v", err, time.Since(start))
			}
			if time.Since(start) < r.TerminationGrace {
				t.Fatal("TERM-ignoring child lost its grace period")
			}
			r.Sandbox.mu.Lock()
			active := len(r.Sandbox.active)
			r.Sandbox.mu.Unlock()
			if active != 0 {
				t.Fatal("sandbox still active")
			}
		})
	}
}

func TestSkillAndHarnessSpecs(t *testing.T) {
	for _, invalid := range []map[string]string{nil, {"../evil.md": ""}, {"x.sh": ""}, {"1.md": "", "2.md": "", "3.md": "", "4.md": "", "5.md": "", "6.md": ""}} {
		if dir, err := MaterializeSkills(invalid); err == nil {
			t.Fatalf("invalid selection %q", dir)
		}
	}
	env := dispatchFixture()
	for _, spec := range []HarnessSpec{CodexHarnessSpec(env), DSHHarnessSpec(env)} {
		if !slices.Contains(spec.Argv, "--json") || spec.Stdin != env.ContextPackText || slices.Contains(spec.Argv, env.ContextPackText) {
			t.Fatal(spec)
		}
	}
	for record, kind := range map[string]EventKind{
		`{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`: Progress,
		`{"type":"turn.completed"}`: Completed, `{"type":"tool_call","tool":"read"}`: ToolCall,
		`{"type":"tool_result","callId":"1","status":"completed"}`: ActionReceipt,
		`{"type":"final","reason":{"kind":"failed"}}`:              Failed, `{"type":"final","reason":{"kind":"completed"}}`: Completed,
	} {
		e, err := harnessEvent([]byte(record))
		if err != nil || e.Kind != kind {
			t.Fatalf("%s: %+v %v", record, e, err)
		}
	}
}

type checkpointLedger struct {
	pending bool
	epoch   int64
}

func (l *checkpointLedger) HasUnknownAction(context.Context, string) (bool, error) {
	return l.pending, nil
}
func (l *checkpointLedger) AdvanceWriterEpoch(_ context.Context, run string, expected int64) (int64, error) {
	if l.pending || run != "run" || expected != l.epoch {
		return 0, errUnauthorized
	}
	l.epoch++
	return l.epoch, nil
}
func repoFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %s %v", args[0], out, err)
		}
	}
	git("init", "-q")
	for _, name := range []string{"tracked", "unchanged", "removed"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("base"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "base")
	if err := os.WriteFile(filepath.Join(dir, "tracked"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "removed")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "line\nbreak"), []byte{0xff, 0x01}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tracked", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCheckpointHandoff(t *testing.T) {
	r, old := thinFixture(t, nil, MCPTool{})
	old.WorktreePath = repoFixture(t)
	ctx := t.Context()
	ledger := &checkpointLedger{epoch: old.WriterEpoch, pending: true}
	stopCount := 0
	coord, err := NewHandoffCoordinator(old, r.Gateway.tokens, ledger, ledger, func(context.Context) error {
		stopCount++
		if got := request(r.Gateway, old.ScopedToken, rpc("tools/call", callRead)).Code; got != http.StatusUnauthorized {
			return fmt.Errorf("token live during stop: %d", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coord.RevokeEpoch(ctx); err == nil {
		t.Fatal("advanced before stop")
	}
	if err := coord.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	if err := coord.Begin(ctx); err != nil || stopCount != 1 {
		t.Fatal("stop replay", err)
	}
	if _, err := coord.Inventory(ctx); !errors.Is(err, ErrUnknownAction) {
		t.Fatal(err)
	}
	ledger.pending = false
	escape := filepath.Join(old.WorktreePath, "escape")
	if err := os.Symlink(t.TempDir(), escape); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.Inventory(ctx); err == nil {
		t.Fatal("escaping link accepted")
	}
	if err := os.Remove(escape); err != nil {
		t.Fatal(err)
	}
	files, err := coord.Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []DirtyFile{{"line\nbreak", "??", fmt.Sprintf("%x", sha256.Sum256([]byte{0xff, 1}))}, {"link", "??", fmt.Sprintf("%x", sha256.Sum256([]byte("tracked")))}, {"removed", " D", ""}, {"tracked", " M", fmt.Sprintf("%x", sha256.Sum256([]byte("changed")))}}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("inventory %+v", files)
	}
	files[0].SHA256 = "mutated return value"
	ledger.pending = true
	if _, err := coord.RevokeEpoch(ctx); !errors.Is(err, ErrUnknownAction) {
		t.Fatal("advanced pending write", err)
	}
	ledger.pending = false
	epoch, err := coord.RevokeEpoch(ctx)
	if err != nil || epoch != 5 {
		t.Fatal(epoch, err)
	}
	var got []ExecutionEvent
	stream := recordEvents(&got)
	stream.WithWriter = coord.WithWriter
	if err := stream.emit(ctx, old, ExecutionEvent{Kind: Completed}); err == nil || len(got) != 0 {
		t.Fatal("accepted old writer event")
	}
	target := old
	target.StepID, target.LeaseID, target.WriterEpoch, target.AdapterKind = "next", "newlease", epoch, "in_process"
	target.ScopedToken = issueFor(t, r.Gateway.tokens, target)
	starts := 0
	start := func(_ context.Context, env DispatchEnvelope) error {
		starts++
		if env.WorktreePath != old.WorktreePath || env.WriterEpoch != epoch {
			return errors.New("wrong target binding")
		}
		var delta HandoffDelta
		_, body, ok := strings.Cut(env.ContextPackText, "\n")
		if !ok {
			return errors.New("missing delta")
		}
		if err := json.Unmarshal([]byte(body), &delta); err != nil {
			return err
		}
		if delta.PreviousSummary != "summary" || !reflect.DeepEqual(delta.DirtyFiles, want) {
			return errors.New("lost checkpoint data")
		}
		return stream.emit(ctx, env, ExecutionEvent{Kind: Started})
	}
	ledger.pending = true
	if _, err := coord.TakeOver(ctx, target, "summary", r.Sentinel, start); !errors.Is(err, ErrUnknownAction) || starts != 0 {
		t.Fatal("launched with pending action", err)
	}
	ledger.pending = false
	if _, err := coord.TakeOver(ctx, target, "summary", r.Sentinel, start); err != nil || starts != 1 || len(got) != 1 {
		t.Fatal("cold start", err)
	}
	if _, err := coord.TakeOver(ctx, target, "summary", r.Sentinel, start); err == nil || starts != 1 {
		t.Fatal("checkpoint reused")
	}
}

const codexReply = `data: {"type":"response.created","response":{"id":"resp_1","object":"response","status":"in_progress","output":[]}}

data: {"type":"response.output_item.done","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}}

data: {"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}

`
const dshReply = `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"deepseek-flash","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`

// Opt-in compatibility probe for hosts with the two packaged CLIs. All model
// traffic terminates at the synthetic step UDS; no provider credentials.
func TestInstalledHarnessesReachStepProxy(t *testing.T) {
	if os.Getenv("AYINOS_TEST_NATIVE_HARNESSES") != "1" {
		t.Skip("requires installed Codex, DSH, and socat")
	}
	for _, kind := range []string{"codex", "dsh"} {
		t.Run(kind, func(t *testing.T) {
			r, env := sandboxFixture(t)
			r.Skills = nil
			env.AdapterKind = kind
			env.ModelRoute = "deepseek-flash"
			env.ContextPackText = "Reply with a short greeting."
			thin, _ := thinFixture(t, nil, MCPTool{})
			r.MCP = thin.Gateway
			env.ScopedToken = issueFor(t, r.MCP.tokens, env)
			reached := make(chan string, 1)
			r.ModelProxy = func(e DispatchEnvelope) (http.Handler, error) {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Header.Get("Authorization") != "Bearer "+e.ScopedToken {
						t.Error("missing scoped model authorization")
					}
					select {
					case reached <- req.URL.Path:
					default:
					}
					w.Header().Set("Content-Type", "text/event-stream")
					if kind == "codex" {
						fmt.Fprint(w, codexReply)
					} else {
						fmt.Fprint(w, dshReply)
					}
				}), nil
			}
			var events []ExecutionEvent
			stream := recordEvents(&events)
			stream.Redact = func(_ context.Context, _, _, text string) (string, error) {
				if text == "hello" {
					return text, nil
				}
				return "", nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			err := r.Run(ctx, env, stream)
			if err != nil || len(events) < 2 || events[len(events)-1].Kind != Completed || !slices.ContainsFunc(events, func(e ExecutionEvent) bool { return e.Kind == Progress && e.DeltaText == "hello" }) {
				t.Fatalf("offline completion: %v, events %+v", err, events)
			}
			select {
			case path := <-reached:
				t.Log("offline model endpoint", path)
			default:
				t.Fatalf("CLI never contacted isolated model endpoint: %v, events %+v", err, events)
			}
		})
	}
}

func TestHarnessGracefulTerm(t *testing.T) {
	r, env := sandboxFixture(t)
	r.TerminationGrace = time.Second
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r.CommandOverride = []string{"/usr/bin/python3", "-c", `import signal,sys,time
def on_term(sig,frame):
    with open("stopped","w") as out: out.write("checkpoint")
    sys.exit(0)
signal.signal(signal.SIGTERM,on_term)
print("ready",flush=True)
while True: signal.pause()`}
	ready := make(chan struct{})
	stream := EventStream{Write: func(_ context.Context, e ExecutionEvent) error {
		if e.Kind == Progress {
			close(ready)
		}
		return nil
	}}
	handle := r.Start(t.Context(), env, stream)
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("worker not ready")
	}
	handle.Cancel()
	limit, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := handle.Wait(limit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(env.WorktreePath, "stopped")); err != nil || string(data) != "checkpoint" {
		t.Fatal("CLI missed SIGTERM", err)
	}
	dirs, err := os.ReadDir(tmp)
	if err != nil || len(dirs) != 0 {
		t.Fatal("cancel leaked temporary files", dirs, err)
	}
}

func TestCheckpointRejectsCleanEscapingLink(t *testing.T) {
	dir := repoFixture(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "clean-link")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/bin/git", "-C", dir, "add", "clean-link")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("/usr/bin/git", "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "tracked link")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := DirtyWorktreeInventory(t.Context(), dir); err == nil {
		t.Fatal("accepted clean escaping symlink")
	}
}

func TestHumanTakeover(t *testing.T) {
	r, old := thinFixture(t, nil, MCPTool{})
	old.WorktreePath = repoFixture(t)
	ledger := &checkpointLedger{epoch: old.WriterEpoch}
	h, err := NewHandoffCoordinator(old, r.Gateway.tokens, ledger, ledger, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Begin(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Inventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	epoch, err := h.RevokeEpoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	target := old
	target.AdapterKind, target.StepID, target.LeaseID = "human", "human-step", "human-lease"
	env, err := h.TakeOver(t.Context(), target, "summary", nil, nil)
	if err != nil || env.ScopedToken != "" || env.WriterEpoch != epoch || env.WorktreePath != old.WorktreePath || !strings.Contains(env.ContextPackText, "dirty_files") {
		t.Fatal("human takeover", err)
	}
}

func TestCheckpointIndexOnlyDrift(t *testing.T) {
	dir := repoFixture(t)
	stage := func(text string) {
		file := filepath.Join(dir, "tracked")
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("git", "-C", dir, "add", "tracked").Run(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("same working bytes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stage("staged one")
	r, env := thinFixture(t, nil, MCPTool{})
	env.WorktreePath = dir
	ledger := &checkpointLedger{epoch: env.WriterEpoch}
	h, err := NewHandoffCoordinator(env, r.Gateway.tokens, ledger, ledger, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Begin(t.Context()); err != nil {
		t.Fatal(err)
	}
	files, err := h.Inventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stage("staged two")
	current, digest, err := checkpointInventory(t.Context(), dir, "")
	if err != nil || !slices.Equal(current, files) || digest == h.digest {
		t.Fatal("index-only drift", err, current, files)
	}
	if _, err = h.CommitHuman(t.Context()); err == nil || ledger.epoch != env.WriterEpoch {
		t.Fatal("committed changed index", err)
	}
}

func TestBlockedEventDeliveryJoinsCleanup(t *testing.T) {
	for _, kind := range []string{"s0", "s1"} {
		t.Run(kind, func(t *testing.T) {
			// net.Pipe has no buffering. The peer intentionally never reads.
			sink, peer := net.Pipe()
			defer sink.Close()
			defer peer.Close()
			r, env := thinFixture(t, nil, MCPTool{})
			r.Client = modelFunc(func(context.Context, ModelRequest, func(string) error) (ModelTurn, error) { return ModelTurn{}, nil })
			write := NDJSONSink(sink)
			var writing atomic.Int32
			entered := make(chan struct{})
			var once sync.Once
			stream := EventStream{Write: func(ctx context.Context, e ExecutionEvent) error {
				writing.Add(1)
				defer writing.Add(-1)
				once.Do(func() { close(entered) })
				return write(ctx, e)
			}}
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			var mounts []string
			var handle *RunnerHandle
			if kind == "s1" {
				harness, worker := sandboxFixture(t)
				mounts = append(slices.Clone(worker.ReadOnlyMounts), worker.WorktreePath)
				worker.ScopedToken = env.ScopedToken
				worker.ActivityIdleTimeout = 5 * time.Second
				harness.MCP = r.Gateway
				harness.CommandOverride = []string{"/usr/bin/sleep", "30"}
				handle = harness.Start(t.Context(), worker, stream)
			} else {
				env.ActivityIdleTimeout = 50 * time.Millisecond
				handle = r.Start(t.Context(), env, stream)
			}
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("writer never entered")
			}
			if kind == "s1" {
				handle.Cancel()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			err := handle.Wait(ctx)
			if ctx.Err() != nil || err == nil || writing.Load() != 0 {
				t.Fatal("blocked delivery not joined", err)
			}
			if kind == "s0" && !errors.Is(err, ErrActivityIdle) {
				t.Fatal(err)
			}
			if err := r.Gateway.tokens.WithScope(t.Context(), env.ScopedToken, func(TokenScope) error { return nil }); err == nil {
				t.Fatal("token still live")
			}
			// Deleted directories can still be pinned by leaked mount descriptors.
			fds, err := os.ReadDir("/proc/self/fd")
			if err != nil {
				t.Fatal(err)
			}
			for _, fd := range fds {
				target, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if strings.HasPrefix(target, tmp+"/") || slices.Contains(mounts, target) {
					t.Fatalf("leaked descriptor %s -> %s", fd.Name(), target)
				}
			}
			for _, pattern := range []string{"ayin-step-*", "ayin-skills-*"} {
				matches, err := filepath.Glob(filepath.Join(tmp, pattern))
				if err != nil || len(matches) > 0 {
					t.Fatal(matches, err)
				}
			}
		})
	}
}
