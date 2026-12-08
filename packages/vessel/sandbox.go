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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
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

type S1SandboxOptions struct {
	// CgroupRoot is the trusted cgroup v2 directory for lease subtrees.
	CgroupRoot string
	// CgroupPrepared records successful physical preparation before launch.
	CgroupPrepared   func(ctx context.Context, leaseID string) error
	CgroupController CgroupController
	// A ledger-backed host retires the empty directory after durable lease release.
	RetainCgroupUntilRelease bool
	AllowPGIDFallbackForTest bool
}

type S1Sandbox struct {
	cgroupRoot      string
	leaseCgroupPath *regexp.Regexp
	options         S1SandboxOptions
	admission       sync.RWMutex
	minEpoch        int64
	floors          map[string]EgressRank
	worktrees       string
	taint           MountTaintRecorder
	mu              sync.Mutex
	admitting       map[string]bool
	active          map[string]*sandboxProcess
	revoked         map[string]bool
}

// worktrees is a host-controlled directory containing only approved worktrees.
// It must be distinct from service state, secrets, home and socket directories.
func NewS1Sandbox(worktrees string, taint MountTaintRecorder) (*S1Sandbox, error) {
	return NewS1SandboxWithOptions(worktrees, taint, S1SandboxOptions{})
}

func NewS1SandboxWithOptions(worktrees string, taint MountTaintRecorder, opts S1SandboxOptions) (*S1Sandbox, error) {
	if opts.CgroupRoot == "" {
		opts.CgroupRoot = DefaultCgroupRoot
	}
	cgRoot := opts.CgroupRoot
	if err := ValidateCgroupRoot(cgRoot); err != nil {
		return nil, err
	}
	leasePath := regexp.MustCompile("^" + regexp.QuoteMeta(cgRoot) + `/[a-f0-9]{64}/[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	if opts.CgroupController == nil {
		opts.CgroupController = linuxCgroupController{root: cgRoot}
	}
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
	return &S1Sandbox{cgroupRoot: cgRoot, leaseCgroupPath: leasePath, options: opts, worktrees: root, floors: make(map[string]EgressRank), taint: taint, admitting: map[string]bool{}, active: map[string]*sandboxProcess{}, revoked: map[string]bool{}}, nil
}

// ProcessIdentity is captured before the launcher can be reaped or its PID reused.

func launcherIdentity(pid int) (ProcessIdentity, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ProcessIdentity{}, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return ProcessIdentity{}, errors.New("invalid launcher stat")
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) <= 19 {
		return ProcessIdentity{}, errors.New("missing launcher start time")
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || ticks <= 0 {
		return ProcessIdentity{}, errors.New("invalid launcher start time")
	}
	return ProcessIdentity{int64(pid), ticks}, nil
}

type S1Handle struct {
	Identity ProcessIdentity
	Taint    EgressRank
	process  *sandboxProcess
}

func (h *S1Handle) Wait() error {
	<-h.process.done
	return h.process.err
}

type sandboxProcess struct {
	cgroup       string
	controller   CgroupController
	groupMu      sync.Mutex
	groupEmpty   bool
	retireOnExit bool
	run          string
	egress       *genericEgress
	cmd          *exec.Cmd
	dir          string
	cancel       context.CancelFunc
	servers      []*http.Server
	listeners    []net.Listener
	serving      sync.WaitGroup
	done         chan struct{}
	err          error
	cleanupErr   error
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

// Prepare returns a directory FD for atomic CLONE_INTO_CGROUP placement on
// Linux. Controllers without a kernel FD must implement attachment in Attach.
type CgroupController interface {
	Prepare(leaseID, path string) (*os.File, error)
	Attach(path string, pid int) error
	FreezeKillAndConfirmEmpty(ctx context.Context, path string) error
}

type linuxCgroupController struct{ root string }

const (
	cgroupMount       = "/sys/fs/cgroup"
	cgroup2SuperMagic = 0x63677270
	// DefaultCgroupRoot is the legacy root for subprocess leases.
	DefaultCgroupRoot = cgroupMount + "/ayinos"
)

// ValidateCgroupRoot checks a resolved root without requiring it to exist yet.
func ValidateCgroupRoot(root string) error {
	if !strings.HasPrefix(root, cgroupMount+"/") || filepath.Clean(root) != root ||
		strings.Contains(root, "..") || strings.ContainsRune(root, 0) || !utf8.ValidString(root) || len(root) >= syscall.PathMax {
		return errors.New("cgroup root must be a clean absolute path below " + cgroupMount)
	}
	return nil
}

// DiscoverDelegatedCgroupRoot finds the leases sibling of systemd's daemon subgroup.
func DiscoverDelegatedCgroupRoot() (string, bool) {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", false
	}
	return delegatedCgroupRoot(string(data))
}

func delegatedCgroupRoot(membership string) (string, bool) {
	for line := range strings.Lines(membership) {
		rel, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "0::")
		if !ok {
			continue
		}
		if !filepath.IsAbs(rel) || filepath.Clean(rel) != rel || strings.Contains(rel, "..") || filepath.Base(rel) != "daemon" {
			return "", false
		}
		parent := filepath.Join(cgroupMount, filepath.Dir(rel))
		var stat syscall.Stat_t
		if syscall.Stat(parent, &stat) != nil || stat.Uid != uint32(os.Geteuid()) || requireCgroup2(parent) != nil {
			return "", false
		}
		return filepath.Join(parent, "leases"), true
	}
	return "", false
}

func requireCgroup2(path string) error {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return fmt.Errorf("delegated cgroup v2 required: %w", err)
	}
	if fs.Type != cgroup2SuperMagic {
		return errors.New("delegation is not a cgroup v2 filesystem")
	}
	return nil
}

// LeaseCgroupPath returns a lease path under DefaultCgroupRoot.
func LeaseCgroupPath(stepID, leaseID string) string {
	return leasePathUnder(DefaultCgroupRoot, stepID, leaseID)
}

// LeaseCgroupPath binds one step and attempt to this sandbox's delegated subtree.
func (s *S1Sandbox) LeaseCgroupPath(stepID, leaseID string) string {
	return leasePathUnder(s.cgroupRoot, stepID, leaseID)
}

func leasePathUnder(root, stepID, leaseID string) string {
	return filepath.Join(root, fmt.Sprintf("%x", sha256.Sum256([]byte(stepID))), leaseID)
}

func (s *S1Sandbox) ReconcileStaleCgroup(ctx context.Context, path string) error {
	if !s.leaseCgroupPath.MatchString(path) {
		return errors.New("invalid stale lease cgroup")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return s.options.CgroupController.FreezeKillAndConfirmEmpty(ctx, path)
}

// RetireEmptyCgroup removes the native directory after the ledger records the
// release. Until then cgroup.events remains available across a crash or retry.
func (s *S1Sandbox) RetireEmptyCgroup(path string) error {
	if !s.leaseCgroupPath.MatchString(path) {
		return errors.New("invalid lease cgroup")
	}
	if _, native := s.options.CgroupController.(linuxCgroupController); native {
		if err := requireCgroup2(path); err != nil {
			return err
		}
		return os.Remove(path)
	}
	return nil
}

func (c linuxCgroupController) Prepare(leaseID, path string) (_ *os.File, err error) {
	if !identifier.MatchString(leaseID) || filepath.Base(path) != leaseID {
		return nil, errors.New("invalid lease cgroup")
	}
	if filepath.Dir(filepath.Dir(path)) != c.root || filepath.Clean(path) != path {
		return nil, errors.New("lease outside configured cgroup root")
	}
	if err := requireCgroup2(c.root); err != nil {
		if !errors.Is(err, os.ErrNotExist) || filepath.Base(c.root) != "leases" {
			return nil, err
		}
		if err := requireCgroup2(filepath.Dir(c.root)); err != nil {
			return nil, err
		}
		if err := os.Mkdir(c.root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if err := requireCgroup2(c.root); err != nil {
			return nil, err
		}
	}
	parent := filepath.Dir(path)
	if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := os.Mkdir(path, 0700); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	for _, name := range []string{"cgroup.procs", "cgroup.freeze", "cgroup.kill"} {
		f, err := os.OpenFile(filepath.Join(path, name), os.O_WRONLY, 0)
		if err != nil {
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
	}
	empty, err := cgroupEvent(path, "populated 0")
	if err != nil {
		return nil, err
	}
	if !empty {
		return nil, errors.New("lease cgroup not empty at launch")
	}
	return os.Open(path)
}

func (linuxCgroupController) Attach(path string, pid int) error {
	return writeControl(path, "cgroup.procs", fmt.Sprint(pid))
}

func writeControl(path, name, value string) error {
	f, err := os.OpenFile(filepath.Join(path, name), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	return errors.Join(err, f.Close())
}

func cgroupEvent(path, event string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(path, "cgroup.events"))
	if err != nil {
		return false, err
	}
	for line := range strings.Lines(string(data)) {
		if strings.TrimSpace(line) == event {
			return true, nil
		}
	}
	return false, nil
}

func waitCgroup(ctx context.Context, path, event string) error {
	for {
		match, err := cgroupEvent(path, event)
		if err != nil || match {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for %s: %w", event, ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// Keep the frozen empty subtree available as evidence until ledger release.
func (linuxCgroupController) FreezeKillAndConfirmEmpty(ctx context.Context, path string) error {
	if err := requireCgroup2(path); err != nil {
		return err
	}
	if err := writeControl(path, "cgroup.freeze", "1"); err != nil {
		return err
	}
	freezeErr := waitCgroup(ctx, path, "frozen 1")
	if err := writeControl(path, "cgroup.kill", "1"); err != nil {
		return errors.Join(freezeErr, err)
	}
	return errors.Join(freezeErr, waitCgroup(ctx, path, "populated 0"))
}

func (p *sandboxProcess) releaseCgroup() error {
	p.groupMu.Lock()
	defer p.groupMu.Unlock()
	if p.controller == nil || p.groupEmpty {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.controller.FreezeKillAndConfirmEmpty(ctx, p.cgroup); err != nil {
		return err
	}
	if p.retireOnExit {
		if err := os.Remove(p.cgroup); err != nil {
			return err
		}
	}
	p.groupEmpty = true
	return nil
}

func sandboxArgs(step S1Step, socketDir string, mounts ...string) []string {
	// Start with bwrap's empty mount namespace. No host /home, /etc, /var,
	// /run, /srv, service databases, credential environment or parent FDs.
	args := []string{"--unshare-user", "--unshare-net", "--unshare-pid", "--unshare-ipc", "--unshare-uts",
		"--die-with-parent", "--new-session", "--disable-userns", "--cap-drop", "ALL", "--clearenv",
		"--setenv", "PATH", "/usr/bin", "--setenv", "HOME", "/tmp",
		"--ro-bind", "/usr/bin", "/usr/bin", "--ro-bind", "/usr/lib", "/usr/lib",
		"--ro-bind-try", "/usr/lib64", "/usr/lib64", "--symlink", "usr/bin", "/bin",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
		"--bind-fd", "3", "/work", "--sync-fd", "4", "--ro-bind", socketDir, "/run/ayinos/steps/" + step.ID}
	args = append(args, mounts...)
	args = append(args, "--chdir", "/work", "--")
	return append(args, step.Argv...)
}

// Serialize directory creation with the revocation tombstone. Release the lock
// before recording preparation in Axis, whose promotion fence can call back here.
func (s *S1Sandbox) prepareCgroup(step S1Step, p *sandboxProcess) (*os.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked[step.ID] {
		return nil, errors.New("step unavailable")
	}
	group, err := s.options.CgroupController.Prepare(step.LeaseID, p.cgroup)
	if err != nil {
		unavailable := errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EROFS)
		if s.options.AllowPGIDFallbackForTest && unavailable {
			return nil, nil
		}
		return nil, err
	}
	p.controller = s.options.CgroupController
	_, native := p.controller.(linuxCgroupController)
	p.retireOnExit = native && !s.options.RetainCgroupUntilRelease
	return group, nil
}

func (s *S1Sandbox) Start(ctx context.Context, step S1Step) (*S1Handle, error) {
	return s.start(ctx, step, nil)
}

func (s *S1Sandbox) start(ctx context.Context, step S1Step, launch *harnessLaunch) (*S1Handle, error) {
	if !identifier.MatchString(step.LeaseID) || !identifier.MatchString(step.ID) || !identifier.MatchString(step.Worktree) || len(step.Argv) == 0 {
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
	dir, err := os.MkdirTemp("", "ayin-step-")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.WithValue(ctx, socketStepKey{}, step.ID))
	p := &sandboxProcess{dir: dir, run: step.RunID, cancel: cancel, done: make(chan struct{})}
	p.cgroup = s.LeaseCgroupPath(step.ID, step.LeaseID)
	group, err := s.prepareCgroup(step, p)
	if err != nil {
		return nil, errors.Join(err, p.close())
	}
	if group != nil {
		defer group.Close()
	}
	if p.controller != nil && s.options.CgroupPrepared != nil {
		if err := s.options.CgroupPrepared(ctx, step.LeaseID); err != nil {
			return nil, errors.Join(err, p.close())
		}
	}
	// Never call into Axis while holding the process registry lock. A revoke
	// during taint recording leaves a tombstone observed here before launch.
	// Recheck the reservation after the Axis transaction and before launch.
	s.admission.RLock()
	defer s.admission.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if step.GrantEpoch < s.minEpoch || s.revoked[step.ID] || s.active[step.ID] != nil {
		return nil, errors.Join(errors.New("step unavailable"), p.close())
	}
	taint = max(taint, s.floors[step.RunID])
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, p.close())
	}
	tree, err := os.OpenFile(filepath.Join(s.worktrees, step.Worktree), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.Join(err, p.close())
	}
	defer tree.Close()
	err = p.openSockets(ctx, step, taint)
	if err != nil {
		return nil, errors.Join(err, p.close())
	}
	if launch != nil {
		step.Argv, err = launch.supervise(dir, step)
		if err != nil {
			return nil, errors.Join(err, p.close())
		}
	}
	p.cmd = exec.CommandContext(ctx, "/usr/bin/bwrap", sandboxArgs(step, dir, launch.mountArgs()...)...)
	p.cmd.Env = []string{}
	// bwrap keeps the sync FD open in the sandbox reaper. Waiting for EOF
	// covers the interval between launcher exit and PID namespace teardown.
	lifetime, hold, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, p.close())
	}
	defer hold.Close()
	p.cmd.ExtraFiles = []*os.File{tree, hold}
	if launch != nil {
		p.cmd.Stdin, p.cmd.Stdout = launch.stdin, launch.stdout
		p.cmd.ExtraFiles = append(p.cmd.ExtraFiles, launch.files...)
	}
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if group != nil {
		p.cmd.SysProcAttr.UseCgroupFD = true
		p.cmd.SysProcAttr.CgroupFD = int(group.Fd())
	}
	p.cmd.Cancel = func() error {
		if p.controller != nil {
			return p.releaseCgroup()
		}
		if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	if launch != nil {
		// os/exec escalates to SIGKILL after grace; Wait then fences the lease cgroup.
		p.cmd.Cancel = launch.terminate
		p.cmd.WaitDelay = launch.grace
	}
	if err = p.cmd.Start(); err != nil {
		return nil, errors.Join(err, lifetime.Close(), p.close())
	}
	s.active[step.ID] = p
	identity, attachErr := launcherIdentity(p.cmd.Process.Pid)
	if attachErr == nil && p.controller != nil && group == nil {
		attachErr = p.controller.Attach(p.cgroup, p.cmd.Process.Pid)
	}
	if attachErr != nil {
		// Host verification failed. Terminate the unregistered launcher as well.
		attachErr = errors.Join(attachErr, p.cmd.Process.Kill())
		cancel()
	}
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
		// The launcher may exit before descendants close the lifetime FD.
		// Reap the entire lease before waiting for their descriptors.
		groupErr := p.releaseCgroup()
		_, drainErr := io.Copy(io.Discard, lifetime)
		p.cleanupErr = errors.Join(groupErr, drainErr, lifetime.Close(), p.close())
		p.err = errors.Join(runErr, p.cleanupErr)
		s.mu.Lock()
		if p.cleanupErr == nil {
			delete(s.active, step.ID)
		}
		close(p.done)
		s.mu.Unlock()
	}()
	if attachErr != nil {
		if launch != nil {
			// The harness joins teardown before releasing its mounts and pipes.
			return &S1Handle{Identity: identity, Taint: taint, process: p}, attachErr
		}
		return nil, attachErr
	}
	return &S1Handle{Identity: identity, Taint: taint, process: p}, nil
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
		if err := p.releaseCgroup(); err != nil {
			return err
		}
		select {
		case <-p.done:
			if p.cleanupErr != nil {
				// Reconcile teardown which previously timed out waiting for a flow.
				if err := p.close(); err != nil {
					return errors.Join(p.cleanupErr, err)
				}
			}
			if p.controller == nil {
				if err := syscall.Kill(-p.cmd.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
					return errors.New("process group termination unconfirmed")
				}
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
	if rank == T2Shareable {
		return nil
	}
	var err error
	for _, p := range s.active {
		if p.run == run && p.egress != nil {
			err = errors.Join(err, p.egress.close())
		}
	}
	return err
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
