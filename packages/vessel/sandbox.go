//go:build linux

package vessel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// ReadOnlyStep is a trusted, context-aware query adapter (e.g. Lookup).
type ReadOnlyStep interface {
	Query(context.Context, string) (string, error)
}

type S0Runner struct{ Reader ReadOnlyStep }

func (s S0Runner) Run(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.Reader == nil {
		return "", errors.New("no read capability")
	}
	result, err := s.Reader.Query(ctx, key)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return result, err
}

// MountTaintRecorder commits max(run taint, mount rank) before any worker
// or socket starts, and returns the committed high-water mark.
type MountTaintRecorder interface {
	InheritMountTaint(ctx context.Context, stepID string, rank EgressRank) (EgressRank, error)
}

type S1Step struct {
	ID string
	// Worktree is one authorized directory name under the trusted worktrees root.
	Worktree string
	// Nil means unclassified. Only trusted dispatch supplies the mount manifest.
	MountMaxEgressRank    *EgressRank
	Argv                  []string
	Sentinel, MCP, Egress http.Handler
}

type S1Sandbox struct {
	worktrees string
	taint     MountTaintRecorder
	mu        sync.Mutex
	admitting map[string]bool
	active    map[string]*sandboxProcess
	revoked   map[string]bool
}

// worktrees is a host-controlled directory containing only approved worktrees.
// It must be distinct from service state, secrets, home and socket directories.
func NewS1Sandbox(worktrees string, taint MountTaintRecorder) (*S1Sandbox, error) {
	if taint == nil || !filepath.IsAbs(worktrees) {
		return nil, errors.New("trusted worktree root and taint recorder required")
	}
	root, err := filepath.EvalSymlinks(worktrees)
	if err != nil {
		return nil, err
	}
	if root == "/" {
		return nil, errors.New("invalid worktree root")
	}
	return &S1Sandbox{worktrees: root, taint: taint, admitting: map[string]bool{}, active: map[string]*sandboxProcess{}, revoked: map[string]bool{}}, nil
}

type S1Handle struct {
	Taint   EgressRank
	process *sandboxProcess
}

func (h *S1Handle) Wait() error {
	<-h.process.done
	return h.process.err
}

type sandboxProcess struct {
	cmd        *exec.Cmd
	dir        string
	cancel     context.CancelFunc
	servers    []*http.Server
	listeners  []net.Listener
	serving    sync.WaitGroup
	done       chan struct{}
	err        error
	cleanupErr error
}

func (p *sandboxProcess) addSocket(ctx context.Context, name string, handler http.Handler) error {
	if handler == nil {
		return nil
	}
	listener, err := net.Listen("unix", filepath.Join(p.dir, name))
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 5 * time.Second}
	p.servers = append(p.servers, server)
	p.listeners = append(p.listeners, listener)
	return nil
}

func (p *sandboxProcess) openSockets(ctx context.Context, step S1Step, taint EgressRank) error {
	if err := p.addSocket(ctx, "sentinel.sock", step.Sentinel); err != nil {
		return err
	}
	if err := p.addSocket(ctx, "mcp.sock", step.MCP); err != nil {
		return err
	}
	if taint == T2Shareable {
		return p.addSocket(ctx, "egress.sock", step.Egress)
	}
	return nil
}

func (p *sandboxProcess) close() error {
	p.cancel()
	var err error
	for _, s := range p.servers {
		err = errors.Join(err, s.Close())
	}
	for _, l := range p.listeners {
		if closeErr := l.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
	}
	p.serving.Wait()
	return errors.Join(err, os.RemoveAll(p.dir))
}

func sandboxArgs(step S1Step, socketDir string) []string {
	// Start with bwrap's empty mount namespace. No host /home, /etc, /var,
	// /run, /srv, service databases, credential environment or parent FDs.
	args := []string{"--unshare-user", "--unshare-net", "--unshare-pid", "--unshare-ipc", "--unshare-uts",
		"--die-with-parent", "--new-session", "--disable-userns", "--cap-drop", "ALL", "--clearenv",
		"--setenv", "PATH", "/usr/bin", "--setenv", "HOME", "/tmp",
		"--ro-bind", "/usr/bin", "/usr/bin", "--ro-bind", "/usr/lib", "/usr/lib",
		"--ro-bind-try", "/usr/lib64", "/usr/lib64", "--symlink", "usr/bin", "/bin",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
		"--bind-fd", "3", "/work", "--sync-fd", "4", "--ro-bind", socketDir, "/run/ayinos/steps/" + step.ID,
		"--chdir", "/work", "--"}
	return append(args, step.Argv...)
}

func (s *S1Sandbox) Start(ctx context.Context, step S1Step) (*S1Handle, error) {
	if !identifier.MatchString(step.ID) || !identifier.MatchString(step.Worktree) || len(step.Argv) == 0 {
		return nil, errors.New("invalid step manifest")
	}
	mountRank := T0LocalOnly
	if step.MountMaxEgressRank != nil {
		mountRank = *step.MountMaxEgressRank
	}
	if !mountRank.valid() {
		return nil, errors.New("invalid mount rank")
	}
	tree, err := os.OpenFile(filepath.Join(s.worktrees, step.Worktree), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer tree.Close()
	// Register before entering Axis. An epoch change can now fence an attempt
	// even while it waits for its mount promotion to commit.
	s.mu.Lock()
	if s.revoked[step.ID] || s.admitting[step.ID] || s.active[step.ID] != nil {
		s.mu.Unlock()
		return nil, errors.New("step unavailable")
	}
	s.admitting[step.ID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.admitting, step.ID)
		s.mu.Unlock()
	}()
	taint, err := s.taint.InheritMountTaint(ctx, step.ID, mountRank)
	if err != nil {
		return nil, err
	}
	if !taint.valid() || taint < mountRank {
		return nil, errors.New("mount taint was not committed")
	}
	// Never call into Axis while holding the process registry lock. A revoke
	// during taint recording leaves a tombstone observed here before launch.
	// Register and launch under the same fence used by RevokeAndTerminate.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked[step.ID] || s.active[step.ID] != nil {
		return nil, errors.New("step unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "ayin-step-")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.WithValue(ctx, socketStepKey{}, step.ID))
	p := &sandboxProcess{dir: dir, cancel: cancel, done: make(chan struct{})}
	err = p.openSockets(ctx, step, taint)
	if err != nil {
		return nil, errors.Join(err, p.close())
	}
	p.cmd = exec.CommandContext(ctx, "/usr/bin/bwrap", sandboxArgs(step, dir)...)
	p.cmd.Env = []string{}
	// bwrap keeps the sync FD open in the sandbox reaper. Waiting for EOF
	// covers the interval between launcher exit and PID namespace teardown.
	lifetime, hold, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, p.close())
	}
	defer hold.Close()
	p.cmd.ExtraFiles = []*os.File{tree, hold}
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Kill the launcher group. bwrap's PID namespace and die-with-parent
	// cover descendants that started their own process groups.
	p.cmd.Cancel = func() error {
		if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	if err = p.cmd.Start(); err != nil {
		return nil, errors.Join(err, lifetime.Close(), p.close())
	}
	s.active[step.ID] = p
	for i, server := range p.servers {
		listener := p.listeners[i]
		p.serving.Go(func() {
			if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				cancel()
			}
		})
	}
	go func() {
		runErr := p.cmd.Wait()
		_, drainErr := io.Copy(io.Discard, lifetime)
		p.cleanupErr = errors.Join(drainErr, lifetime.Close(), p.close())
		p.err = errors.Join(runErr, p.cleanupErr)
		s.mu.Lock()
		delete(s.active, step.ID)
		close(p.done)
		s.mu.Unlock()
	}()
	return &S1Handle{Taint: taint, process: p}, nil
}

// RevokeAndTerminate permanently fences this step ID for the sandbox lifetime.
// Wait returns the process exit status. This fence waits for socket teardown.
func (s *S1Sandbox) RevokeAndTerminate(stepID string) error {
	s.mu.Lock()
	s.revoked[stepID] = true
	p := s.active[stepID]
	if p != nil {
		p.cancel()
	}
	s.mu.Unlock()
	if p != nil {
		<-p.done
		return p.cleanupErr
	}
	return nil
}

// RevokeAdmitted terminates attempts under the old global grant epoch. A
// snapshot includes both running processes and launches inside mount admission.
func (s *S1Sandbox) RevokeAdmitted() error {
	s.mu.Lock()
	ids := make(map[string]bool, len(s.admitting)+len(s.active))
	for id := range s.admitting {
		ids[id] = true
	}
	for id := range s.active {
		ids[id] = true
	}
	s.mu.Unlock()
	var err error
	for id := range ids {
		err = errors.Join(err, s.RevokeAndTerminate(id))
	}
	return err
}
