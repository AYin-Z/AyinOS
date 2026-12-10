//go:build linux

package vessel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ayinos/axis"
)

// Pi runs in a private PID, mount and network namespace. Only its explicit
// package, system runtime and step directory are mounted. The namespace's
// loopback relay reaches the host's scoped HTTP listener through step.sock.
type PiHarnessAdapter struct {
	Binary string
	Step   PiStep
	Result func(string, int)
}

var _ axis.HarnessAdapter = PiHarnessAdapter{}

func (PiHarnessAdapter) Kind() string                           { return "pi" }
func (PiHarnessAdapter) Capabilities() axis.AdapterCapabilities { return axis.AdapterCapabilities{} }

type piHandle struct{ *RunnerHandle }

func (h piHandle) Cancel(ctx context.Context) error { h.RunnerHandle.Cancel(); return h.Wait(ctx) }
func (a PiHarnessAdapter) Start(ctx context.Context, env axis.DispatchEnvelope) (axis.RunnerHandle, error) {
	if !filepath.IsAbs(a.Binary) || env.RunID == "" || env.StepID == "" || env.LeaseID == "" || env.WriterEpoch < 1 || env.Goal == "" {
		return nil, errors.New("invalid Pi dispatch")
	}
	return piHandle{startRunner(ctx, func(ctx context.Context) error {
		reply, tokens, err := a.run(ctx, env.Goal)
		if a.Result != nil {
			a.Result(reply, tokens)
		}
		return err
	})}, nil
}

type PiStep struct {
	Directory, Endpoint, Token, Model string
	OnDelta, OnTool                   func(string)
}

const piRelay = `set -eu
/usr/bin/socat "TCP4-LISTEN:$1,bind=127.0.0.1,reuseaddr,fork" UNIX-CONNECT:/step/step.sock &
shift
exec /usr/bin/env -i PATH=/usr/bin:/bin HOME=/step PI_CODING_AGENT_DIR=/step AYINOS_STEP_MCP_URL="$AYINOS_STEP_MCP_URL" AYINOS_STEP_TOKEN="$AYINOS_STEP_TOKEN" NO_COLOR=1 "$@"`

func (a PiHarnessAdapter) run(ctx context.Context, prompt string) (string, int, error) {
	step := a.Step
	u, err := url.Parse(step.Endpoint)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return "", 0, errors.New("invalid Pi step endpoint")
	}
	bin, err := filepath.EvalSymlinks(a.Binary)
	if err != nil {
		return "", 0, err
	}
	mount := bin
	// npm's executable imports sibling packages from its installation tree.
	for dir := filepath.Dir(bin); dir != "/"; dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "node_modules" {
			mount = dir
			break
		}
	}
	args := []string{
		"--unshare-all", "--die-with-parent", "--info-fd", "3", "--ro-bind", "/usr", "/usr",
		"--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
		"--ro-bind", mount, mount, "--bind", step.Directory, "/step", "--chdir", "/step",
		"/bin/sh", "-c", piRelay, "pi-relay", u.Port(), bin, "--mode", "json", "-p",
		"--no-builtin-tools", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-themes",
		"--no-context-files", "--no-session", "--offline", "-e", "/step/ayinos-mcp-bridge.mjs",
		"--skill", "/step/skills", "--system-prompt", "/step/system.md", "--provider", "ayin-sentinel", "--model", step.Model,
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/bwrap", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/step", "PI_CODING_AGENT_DIR=/step", "AYINOS_STEP_MCP_URL=" + step.Endpoint + "/mcp", "AYINOS_STEP_TOKEN=" + step.Token, "NO_COLOR=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	info, childInfo, err := os.Pipe()
	if err != nil {
		return "", 0, err
	}
	defer info.Close()
	defer childInfo.Close()
	cmd.ExtraFiles = []*os.File{childInfo}
	ready := make(chan struct{})
	var init *os.Process
	cmd.Cancel = func() error {
		<-ready
		// Killing PID 1 makes the kernel reap the entire namespace, including
		// detached descendants. The outer bwrap monitor waits for this teardown.
		if init != nil {
			return init.Kill()
		}
		return cmd.Process.Kill()
	}
	cmd.Stdin = strings.NewReader(prompt)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", 0, err
	}
	if err = cmd.Start(); err != nil {
		return "", 0, err
	}
	// Capture the stable process handle before cancellation can signal it.
	// Bound startup separately in case bwrap fails before creating a namespace.
	var status struct {
		PID int `json:"child-pid"`
	}
	err = childInfo.Close()
	if err == nil {
		err = info.SetReadDeadline(time.Now().Add(5 * time.Second))
	}
	if err == nil {
		err = json.NewDecoder(info).Decode(&status)
	}
	if err == nil && status.PID > 0 {
		proc, e := os.FindProcess(status.PID)
		if e == nil {
			data, e := os.ReadFile("/proc/" + strconv.Itoa(status.PID) + "/status")
			if e == nil && strings.Contains(string(data), "\nPPid:\t"+strconv.Itoa(cmd.Process.Pid)+"\n") {
				init = proc
				defer init.Release()
			} else {
				_ = proc.Release()
			}
		}
	}
	close(ready)
	if init == nil {
		return "", 0, errors.Join(errors.New("Pi namespace did not start"), err, cmd.Cancel(), cmd.Wait())
	}
	reply, tokens, readErr := readPiEvents(out, step)
	if readErr != nil {
		return "", tokens, errors.Join(readErr, cmd.Cancel(), cmd.Wait(), ctx.Err())
	}
	// agent_end completes the protocol. Give Pi time to exit normally, then
	// reap the private namespace even if an extension keeps its loop alive.
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		return reply, tokens, errors.Join(err, ctx.Err())
	case <-time.After(250 * time.Millisecond):
		killErr := init.Kill()
		waitErr := <-exited
		var exitErr *exec.ExitError
		if killErr == nil && errors.As(waitErr, &exitErr) && (exitErr.ExitCode() == 128+int(syscall.SIGKILL) || exitErr.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL) {
			waitErr = nil
		}
		if errors.Is(killErr, os.ErrProcessDone) {
			killErr = nil
		}
		return reply, tokens, errors.Join(killErr, waitErr, ctx.Err())
	}
}

func readPiEvents(r io.Reader, step PiStep) (string, int, error) {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 8192), 8<<20)
	var reply strings.Builder
	var stopped bool
	tokens := 0
	for scan.Scan() {
		var event struct {
			Type, ToolName        string
			AssistantMessageEvent struct{ Type, Delta string }
			Message               struct {
				Role, StopReason string
				Usage            struct{ TotalTokens int }
			}
		}
		if err := json.Unmarshal(scan.Bytes(), &event); err != nil {
			return "", tokens, errors.New("invalid Pi event")
		}
		switch event.Type {
		case "message_update":
			update := event.AssistantMessageEvent
			if update.Type == "text_delta" {
				if reply.Len()+len(update.Delta) > 1<<20 {
					return "", tokens, errors.New("Pi response exceeds limit")
				}
				reply.WriteString(update.Delta)
				if step.OnDelta != nil {
					step.OnDelta(update.Delta)
				}
			}
		case "tool_execution_start":
			if step.OnTool != nil {
				step.OnTool(event.ToolName)
			}
		case "message_end":
			if event.Message.Role == "assistant" {
				tokens += event.Message.Usage.TotalTokens
				stopped = event.Message.StopReason == "stop"
				if event.Message.StopReason == "error" || event.Message.StopReason == "aborted" {
					return "", tokens, errors.New("Pi provider turn failed")
				}
			}
		case "agent_end":
			if !stopped {
				return "", tokens, errors.New("incomplete Pi conversation")
			}
			return reply.String(), tokens, nil
		}
	}
	if err := scan.Err(); err != nil {
		return "", tokens, err
	}
	return "", tokens, errors.New("incomplete Pi conversation")
}
