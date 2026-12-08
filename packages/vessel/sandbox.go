//go:build linux

package vessel

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	InheritMountTaint(ctx context.Context, step S1Step, rank EgressRank) (EgressRank, error)
}

type S1Step struct {
	ID, RunID, LeaseID, SpaceID string
	GrantEpoch                  int64
	// Worktree is one authorized directory name under the trusted worktrees root.
	Worktree string
	// Nil means unclassified. Only trusted dispatch supplies the mount manifest.
	MountMaxEgressRank    *EgressRank
	Argv                  []string
	Sentinel, MCP, Egress http.Handler
}

type S1Sandbox struct {
	admission sync.RWMutex
	minEpoch  int64
	floors    map[string]EgressRank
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
	return &S1Sandbox{worktrees: root, floors: make(map[string]EgressRank), taint: taint, admitting: map[string]bool{}, active: map[string]*sandboxProcess{}, revoked: map[string]bool{}}, nil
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
	cgroup     string
	run        string
	egress     *genericEgress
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
		if step.Egress != nil {
			ctx, cancel := context.WithCancel(ctx)
			g := &genericEgress{handler: step.Egress, cancel: cancel}
			if err := p.addSocket(ctx, "egress.sock", g); err != nil {
				cancel()
				return err
			}
			g.server = p.servers[len(p.servers)-1]
			g.listener = p.listeners[len(p.listeners)-1]
			p.egress = g
		}
	}
	return nil
}

func (p *sandboxProcess) close() error {
	p.cancel()
	var err error
	if p.egress != nil {
		err = p.egress.close()
	}
	for _, s := range p.servers {
		err = errors.Join(err, s.Close())
	}
	for _, l := range p.listeners {
		if closeErr := l.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
	}
	p.serving.Wait()
	return errors.Join(err, p.releaseCgroup(), os.RemoveAll(p.dir))
}

// Axis reserves /sys/fs/cgroup/ayinos/<step digest>/<lease>. Launch directly
// into the lease cgroup when that subtree is delegated to this daemon.
func (p *sandboxProcess) prepareCgroup(step S1Step) (*os.File, error) {
	if step.LeaseID == "" {
		return nil, nil
	}
	if !identifier.MatchString(step.LeaseID) {
		return nil, errors.New("invalid lease id")
	}
	root := "/sys/fs/cgroup/ayinos"
	if _, err := os.Stat(filepath.Join(root, "cgroup.controllers")); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	parent := filepath.Join(root, fmt.Sprintf("%x", sha256.Sum256([]byte(step.ID))))
	if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		if errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.EACCES) {
			return nil, nil
		}
		return nil, err
	}
	dir := filepath.Join(parent, step.LeaseID)
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	p.cgroup = dir
	return os.Open(dir)
}

func (p *sandboxProcess) releaseCgroup() error {
	if p.cgroup == "" {
		return nil
	}
	if err := p.waitCgroup("populated 0"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(p.cgroup); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
func (p *sandboxProcess) waitCgroup(event string) error {
	if p.cgroup == "" {
		return nil
	}
	deadline := time.Now().Add(time.Second)
	for {
		data, err := os.ReadFile(filepath.Join(p.cgroup, "cgroup.events"))
		if err != nil {
			return err
		}
		if strings.Contains(string(data), event+"\n") {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("cgroup failed to report %s", event)
		}
		time.Sleep(5 * time.Millisecond)
	}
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
	// Register before entering Axis. An epoch change can now fence an attempt
	// even while it waits for its mount promotion to commit.
	s.admission.RLock()
	s.mu.Lock()
	if step.GrantEpoch < s.minEpoch || s.revoked[step.ID] || s.admitting[step.ID] || s.active[step.ID] != nil {
		s.mu.Unlock()
		s.admission.RUnlock()
		return nil, errors.New("step unavailable")
	}
	s.admitting[step.ID] = true
	s.mu.Unlock()
	s.admission.RUnlock()
	defer func() {
		s.mu.Lock()
		delete(s.admitting, step.ID)
		s.mu.Unlock()
	}()
	taint, err := s.taint.InheritMountTaint(ctx, step, mountRank)
	if err != nil {
		return nil, err
	}
	if !taint.valid() || taint < mountRank {
		return nil, errors.New("mount taint was not committed")
	}
	// Never call into Axis while holding the process registry lock. A revoke
	// during taint recording leaves a tombstone observed here before launch.
	// Recheck the reservation after the Axis transaction and before launch.
	s.admission.RLock()
	defer s.admission.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if step.GrantEpoch < s.minEpoch || s.revoked[step.ID] || s.active[step.ID] != nil {
		return nil, errors.New("step unavailable")
	}
	taint = max(taint, s.floors[step.RunID])
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tree, err := os.OpenFile(filepath.Join(s.worktrees, step.Worktree), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer tree.Close()
	dir, err := os.MkdirTemp("", "ayin-step-")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.WithValue(ctx, socketStepKey{}, step.ID))
	p := &sandboxProcess{dir: dir, run: step.RunID, cancel: cancel, done: make(chan struct{})}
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
	group, err := p.prepareCgroup(step)
	if err != nil {
		return nil, errors.Join(err, lifetime.Close(), p.close())
	}
	if group != nil {
		defer group.Close()
		p.cmd.SysProcAttr.UseCgroupFD = true
		p.cmd.SysProcAttr.CgroupFD = int(group.Fd())
	}
	// Kill the launcher group. bwrap's PID namespace and die-with-parent
	// cover descendants that started their own process groups.
	p.cmd.Cancel = func() error {
		if p.cgroup != "" {
			freeze := os.WriteFile(filepath.Join(p.cgroup, "cgroup.freeze"), []byte("1"), 0600)
			if freeze == nil {
				freeze = p.waitCgroup("frozen 1")
			}
			kill := os.WriteFile(filepath.Join(p.cgroup, "cgroup.kill"), []byte("1"), 0600)
			if kill == nil {
				return freeze
			}
		}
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
		if p.cleanupErr == nil {
			delete(s.active, step.ID)
		}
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
		select {
		case <-p.done:
			if p.cleanupErr != nil {
				// Reconcile teardown which previously timed out waiting for a flow.
				if err := p.close(); err != nil {
					return errors.Join(p.cleanupErr, err)
				}
			}
			if err := syscall.Kill(-p.cmd.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
				return errors.New("process group termination unconfirmed")
			}
			s.mu.Lock()
			if s.active[stepID] == p {
				delete(s.active, stepID)
			}
			s.mu.Unlock()
			return nil
		case <-time.After(3 * time.Second):
			return errors.New("sandbox termination unconfirmed")
		}
	}
	return nil
}

// RevokeAdmitted terminates attempts under the old global grant epoch. A
// snapshot includes both running processes and launches inside mount admission.
func (s *S1Sandbox) RevokeAdmitted() error {
	return s.RevokeEpoch(1<<63 - 1)
}

func (s *S1Sandbox) RevokeEpoch(next int64) error {
	s.admission.Lock()
	defer s.admission.Unlock()
	s.minEpoch = max(s.minEpoch, next)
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

// Called before promoted data becomes visible. Remember the floor for launches
// between mount authorization and insertion into the live process registry.
func (s *S1Sandbox) Promote(run string, rank EgressRank) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.floors[run] = max(s.floors[run], rank)
	if rank < T0TrustedAPI {
		return nil
	}
	for _, p := range s.active {
		if p.run == run && p.egress != nil {
			if err := p.egress.close(); err != nil {
				return err
			}
		}
	}
	return nil
}

type genericEgress struct {
	handler  http.Handler
	cancel   context.CancelFunc
	server   *http.Server
	listener net.Listener
	mu       sync.Mutex
	closed   bool
	active   int
	drained  chan struct{}
}

// A generic proxy cannot hijack the underlying connection. The handler owns
// its upstream flow until ServeHTTP returns and must honor request cancellation.
type proxyWriter struct{ http.ResponseWriter }

func (g *genericEgress) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		w.WriteHeader(http.StatusGone)
		return
	}
	g.active++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.active--
		if g.closed && g.active == 0 {
			close(g.drained)
		}
	}()
	g.handler.ServeHTTP(proxyWriter{w}, r)
}

func (g *genericEgress) close() error {
	g.mu.Lock()
	if !g.closed {
		g.closed = true
		g.drained = make(chan struct{})
		if g.active == 0 {
			close(g.drained)
		}
	}
	drained := g.drained
	g.mu.Unlock()
	g.cancel()
	err := g.server.Close()
	if e := g.listener.Close(); e != nil && !errors.Is(e, net.ErrClosed) {
		err = errors.Join(err, e)
	}
	select {
	case <-drained:
		return err
	case <-time.After(250 * time.Millisecond):
		return errors.Join(err, errors.New("egress flows still active"))
	}
}
