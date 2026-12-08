//go:build linux

package vessel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type HarnessSpec struct {
	Argv  []string
	Stdin string
}

func CodexHarnessSpec(e DispatchEnvelope) HarnessSpec {
	args := []string{"codex", "exec", "--ephemeral", "--ignore-user-config", "--skip-git-repo-check", "--json",
		"-c", `model_provider="vessel"`, "-c", `model_providers.vessel.name="Sentinel"`,
		"-c", `model_providers.vessel.base_url="http://127.0.0.1:18080/v1"`,
		"-c", `model_providers.vessel.wire_api="responses"`,
		"-c", `mcp_servers.vessel.url="http://127.0.0.1:18081/mcp"`, "--sandbox", "workspace-write"}
	if e.ModelRoute != "" {
		args = append(args, "--model", e.ModelRoute)
	}
	return HarnessSpec{append(args, "-"), e.ContextPackText}
}

func DSHHarnessSpec(e DispatchEnvelope) HarnessSpec {
	args := []string{"dsh", "--profile", "headless", "--patch", "/run/ayinos/route.yml"}
	return HarnessSpec{append(args, "--json", "--permission-mode", "workspace-write", "--approval-policy", "never", "-"), e.ContextPackText}
}

// Each selected key is a single markdown filename. Source content comes from
// the dispatcher's skill registry, never a worker-controlled filesystem path.
func MaterializeSkills(skills map[string]string) (dir string, err error) {
	if len(skills) < 1 || len(skills) > 5 {
		return "", errors.New("select one to five skills")
	}
	for name := range skills {
		if !identifier.MatchString(name) || filepath.Ext(name) != ".md" {
			return "", errors.New("invalid skill filename")
		}
	}
	dir, err = os.MkdirTemp("", "ayin-skills-")
	if err != nil {
		return "", err
	}
	for name, body := range skills {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(body), 0400); err != nil {
			return "", errors.Join(err, os.RemoveAll(dir))
		}
	}
	return dir, nil
}

// Trusted command overrides still run inside the same S1 namespace and lease.
type SubprocessHarnessRunner struct {
	Sandbox         *S1Sandbox
	CommandOverride []string
	Skills          map[string]string
	// Step-specific handlers are supplied by the host. The model handler
	// resolves the trusted dispatch route and owns upstream authorization.
	ModelProxy       func(DispatchEnvelope) (http.Handler, error)
	MCP              *MCPGateway
	TerminationGrace time.Duration
}

type harnessLaunch struct {
	control      *os.File
	files        []*os.File
	destinations []string
	stdin        io.Reader
	stdout       *os.File
	grace        time.Duration
}

// Signal the actual CLI inside the PID namespace. Signaling bwrap's outer
// monitor instead would tear the namespace down before the CLI can checkpoint.
const superviseHarness = `control=$1
shift
exec 3<&0
"$@" <&3 3<&- &
worker=$!
exec 3<&-
(IFS= read -r stop < "$control" && kill -TERM "$worker") &
watcher=$!
wait "$worker"
status=$?
kill "$watcher" 2>/dev/null || :
wait "$watcher" 2>/dev/null || :
exit "$status"`

func (l *harnessLaunch) supervise(dir string, step S1Step) ([]string, error) {
	path := filepath.Join(dir, "cancel")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	l.control = f
	args := []string{"/bin/sh", "-c", superviseHarness, "vessel-supervisor", "/run/ayinos/steps/" + step.ID + "/cancel"}
	return append(args, step.Argv...), nil
}
func (l *harnessLaunch) terminate() error {
	_, err := l.control.WriteString("stop\n")
	return err
}

func (l *harnessLaunch) mountArgs() []string {
	if l == nil {
		return nil
	}
	var args []string
	for i, dst := range l.destinations {
		args = append(args, "--ro-bind-fd", strconv.Itoa(5+i), dst)
	}
	return args
}
func (l *harnessLaunch) bind(src, dst string, flags int) error {
	f, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|flags, 0)
	if err != nil {
		return err
	}
	l.files = append(l.files, f)
	l.destinations = append(l.destinations, dst)
	return nil
}
func (l *harnessLaunch) close() error {
	var err error
	if l.control != nil {
		err = l.control.Close()
	}
	for _, f := range l.files {
		err = errors.Join(err, f.Close())
	}
	return err
}

func (s *S1Sandbox) treeName(path string) (string, error) {
	name := filepath.Base(path)
	if !identifier.MatchString(name) || (path != name && path != filepath.Join(s.worktrees, name)) {
		return "", errors.New("path outside authorized worktrees")
	}
	return name, nil
}

// Both listeners exist only inside bwrap's private network namespace. The
// fixed script passes all variable arguments positionally; stdin stays with
// the CLI. Its namespace reaper owns both relays for the step lifetime.
const harnessBridge = `set -eu
sockdir=$1
shift
/usr/bin/socat TCP4-LISTEN:18080,bind=127.0.0.1,reuseaddr,fork "UNIX-CONNECT:$sockdir/sentinel.sock" &
/usr/bin/socat TCP4-LISTEN:18081,bind=127.0.0.1,reuseaddr,fork "UNIX-CONNECT:$sockdir/mcp.sock" &
export DEEPSEEK_BASE_URL=http://127.0.0.1:18080/anthropic
export DEEPSEEK_API_KEY=vessel-local
exec "$@"`

type activeResponse struct {
	http.ResponseWriter
	watch *activityWatch
}

func (a activeResponse) Unwrap() http.ResponseWriter { return a.ResponseWriter }
func (a activeResponse) Write(b []byte) (int, error) {
	n, err := a.ResponseWriter.Write(b)
	if n > 0 {
		a.watch.touch()
	}
	return n, err
}
func (a activeResponse) FlushError() error {
	return http.NewResponseController(a.ResponseWriter).Flush()
}
func (a activeResponse) Flush() {
	if f, ok := a.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func stepAuth(next http.Handler, jti string, watch *activityWatch) http.Handler {
	if next == nil {
		return nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+jti)
		watch.touch()
		next.ServeHTTP(activeResponse{w, watch}, r)
	})
}

func (r SubprocessHarnessRunner) Run(parent context.Context, env DispatchEnvelope, events EventStream) (err error) {
	env, err = env.normalized()
	if err != nil {
		return err
	}
	if r.Sandbox == nil {
		return errors.New("missing S1 sandbox")
	}
	tree, err := r.Sandbox.treeName(env.WorktreePath)
	if err != nil {
		return err
	}
	var spec HarnessSpec
	switch env.AdapterKind {
	case "codex":
		spec = CodexHarnessSpec(env)
	case "dsh":
		spec = DSHHarnessSpec(env)
	default:
		return errors.New("unknown subprocess harness")
	}
	if r.MCP != nil {
		err := r.MCP.tokens.WithScope(parent, env.ScopedToken, func(scope TokenScope) error {
			if err := env.checkScope(scope); err != nil {
				return err
			}
			for name := range scope.AllowedTools {
				if !slices.Contains(env.AllowedTools, name) {
					return errors.New("S1 token exceeds dispatch tool allowlist")
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	ctx, w := watchActivity(parent, env.ActivityIdleTimeout)
	defer w.close()
	var exited bool
	if r.MCP != nil {
		revoked := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { defer close(revoked); r.MCP.tokens.Revoke(env.ScopedToken) })
		defer func() {
			if !stop() {
				<-revoked
			}
		}()
	}
	defer func() {
		if r.MCP != nil {
			r.MCP.tokens.Revoke(env.ScopedToken)
		}
		err = events.finish(ctx, env, errors.Join(context.Cause(ctx), err), exited)
	}()
	launch := harnessLaunch{grace: r.TerminationGrace}
	if launch.grace == 0 {
		launch.grace = 5 * time.Second
	}
	if launch.grace < 0 || launch.grace > 5*time.Second {
		return errors.New("invalid termination grace")
	}
	defer func() { err = errors.Join(err, launch.close()) }()
	for _, path := range env.ReadOnlyMounts {
		name, e := r.Sandbox.treeName(path)
		if e != nil {
			return e
		}
		if e := launch.bind(filepath.Join(r.Sandbox.worktrees, name), "/refs/"+name, syscall.O_DIRECTORY); e != nil {
			return e
		}
	}
	if len(r.Skills) > 0 {
		dir, e := MaterializeSkills(r.Skills)
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
		if e := launch.bind(dir, "/run/ayinos/skills", syscall.O_DIRECTORY); e != nil {
			return e
		}
		spec.Stdin += "\nRead the selected skill instructions in /run/ayinos/skills/."
	}
	step := S1Step{ID: env.StepID, RunID: env.RunID, SpaceID: env.SpaceID, LeaseID: env.LeaseID, GrantEpoch: env.GrantEpoch, Worktree: tree, MountMaxEgressRank: env.MountMaxEgressRank}
	if r.ModelProxy != nil {
		proxy, e := r.ModelProxy(env)
		if e != nil {
			return e
		}
		step.Sentinel = stepAuth(proxy, env.ScopedToken, w)
	}
	if r.MCP != nil {
		step.MCP = stepAuth(r.MCP, env.ScopedToken, w)
	}
	if len(r.CommandOverride) > 0 {
		step.Argv = slices.Clone(r.CommandOverride)
	} else {
		if step.Sentinel == nil || r.MCP == nil || env.ScopedToken == "" {
			return errors.New("native harness requires scoped Sentinel and MCP endpoints")
		}
		if env.AdapterKind == "dsh" {
			// JSON is a strict YAML subset. No model string can introduce another patch.
			mcp := map[string]any{
				"id": "mcp-vessel", "name": "@deepseek-ai/dsh-mcp-client",
				"config": map[string]string{"serverName": "vessel", "transport": "streamable-http", "url": "http://127.0.0.1:18081/mcp"},
			}
			patch := []map[string]any{{"insert": []map[string]any{mcp}}}
			if env.ModelRoute != "" {
				patch = append(patch, map[string]any{
					"id":     "agent-default-model",
					"config": map[string]string{"model": env.ModelRoute, "provider": "deepseek-official"},
				})
			}
			body, e := json.Marshal(patch)
			if e != nil {
				return e
			}
			file, e := os.CreateTemp("", "ayin-route-")
			if e != nil {
				return e
			}
			defer func() { err = errors.Join(err, os.Remove(file.Name())) }()
			_, e = file.Write(body)
			if e = errors.Join(e, file.Close()); e != nil {
				return e
			}
			if e = launch.bind(file.Name(), "/run/ayinos/route.yml", 0); e != nil {
				return e
			}
		}
		if env.AdapterKind == "codex" {
			// Codex standalone is often installed outside /usr/bin. Expose just the executable.
			path, e := exec.LookPath("codex")
			if e != nil {
				return e
			}
			path, e = filepath.EvalSymlinks(path)
			if e != nil {
				return e
			}
			spec.Argv[0] = "/run/ayinos/codex"
			if e = launch.bind(path, spec.Argv[0], 0); e != nil {
				return e
			}
		}
		step.Argv = append([]string{"/bin/sh", "-c", harnessBridge, "vessel-bridge", "/run/ayinos/steps/" + env.StepID}, spec.Argv...)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	launch.stdin, launch.stdout = strings.NewReader(spec.Stdin), writer
	handle, startErr := r.Sandbox.start(ctx, step, &launch)
	err = errors.Join(startErr, writer.Close())
	if handle == nil {
		return err
	}
	if err == nil {
		err = events.emit(ctx, env, ExecutionEvent{Kind: Started, Process: &handle.Identity})
	}
	if err == nil {
		err = consumeHarness(ctx, env, events, reader, w, len(r.CommandOverride) == 0)
	}
	if err != nil {
		w.cancel(err)
	}
	err = errors.Join(err, handle.Wait())
	exited = handle.process.cleanupErr == nil
	return err
}

type activityReader struct {
	io.Reader
	watch *activityWatch
}

func (r activityReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.watch.touch()
	}
	return n, err
}

func consumeHarness(ctx context.Context, env DispatchEnvelope, events EventStream, r io.Reader, w *activityWatch, requireTerminal bool) error {
	scan := bufio.NewScanner(activityReader{r, w})
	scan.Buffer(make([]byte, 8192), 4<<20)
	terminal := false
	for scan.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 {
			continue
		}
		event, err := harnessEvent(line)
		if err != nil {
			return err
		}
		switch event.Kind {
		case Failed:
			return errors.New("harness reported failure")
		case Completed:
			terminal = true
		case Started: // Physical launch already reported.
		default:
			if err := events.emit(ctx, env, event); err != nil {
				return err
			}
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if requireTerminal && !terminal {
		return errors.New("harness ended without a completion event")
	}
	return nil
}

func harnessEvent(line []byte) (ExecutionEvent, error) {
	var row struct {
		EventType                        EventKind `json:"event_type"`
		Type, Text, Tool, CallID, Status string
		Reason                           json.RawMessage
		Item                             struct{ Type, Text, Name string }
	}
	if !json.Valid(line) {
		return ExecutionEvent{Kind: Progress, DeltaText: string(line)}, nil
	}
	if err := json.Unmarshal(line, &row); err != nil {
		return ExecutionEvent{}, err
	}
	if row.EventType != "" {
		return ParseEvent(line)
	}
	switch row.Type {
	case "thread.started", "turn.started", "session":
		return ExecutionEvent{Kind: Started}, nil
	case "turn.completed":
		return ExecutionEvent{Kind: Completed}, nil
	case "error", "turn.failed":
		return ExecutionEvent{Kind: Failed}, nil
	case "final":
		var reason struct{ Kind string }
		if json.Unmarshal(row.Reason, &reason) != nil || reason.Kind != "completed" {
			return ExecutionEvent{Kind: Failed}, nil
		}
		return ExecutionEvent{Kind: Completed}, nil
	case "text":
		return ExecutionEvent{Kind: Progress, DeltaText: row.Text}, nil
	case "tool_call":
		return ExecutionEvent{Kind: ToolCall, ToolName: row.Tool}, nil
	case "tool_result":
		return ExecutionEvent{Kind: ActionReceipt, ActionKey: row.CallID, Receipt: row.Status}, nil
	case "item.started", "item.completed", "item.updated":
		switch row.Item.Type {
		case "agent_message":
			return ExecutionEvent{Kind: Progress, DeltaText: row.Item.Text}, nil
		case "command_execution", "mcp_tool_call":
			return ExecutionEvent{Kind: ToolCall, ToolName: row.Item.Type}, nil
		}
	}
	// Status, thinking and future native events count as activity. Only explicit
	// assistant text or plain diagnostics enter the progress disclosure gate.
	return ExecutionEvent{Kind: Progress}, nil
}

func (r SubprocessHarnessRunner) Start(ctx context.Context, env DispatchEnvelope, events EventStream) *RunnerHandle {
	return startRunner(ctx, func(ctx context.Context) error { return r.Run(ctx, env, events) })
}
