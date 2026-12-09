//go:build linux

package vessel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"
)

// UnknownActionChecker covers all unresolved external writes for the run,
// including dispatched writes still awaiting a receipt from earlier epochs.
type UnknownActionChecker interface {
	HasUnknownAction(context.Context, string) (bool, error)
}

// AdvanceWriterEpoch is a durable compare-and-swap against expected. Axis
// must check the same epoch in its callback transaction and reject pending
// external writes atomically with the increment.
type EpochAdvancer interface {
	AdvanceWriterEpoch(ctx context.Context, runID string, expected int64) (int64, error)
}

var ErrUnknownAction = errors.New("external action requires reconciliation")

type DirtyFile struct {
	Path   string `json:"path"`
	Status string `json:"git_status"`
	// Absent for deletions. Symlinks hash the exact Git link text.
	SHA256 string `json:"sha256,omitempty"`
}

type HandoffDelta struct {
	PreviousSummary string      `json:"previous_summary"`
	SpaceID         string      `json:"space_id"`
	DirtyFiles      []DirtyFile `json:"dirty_files"`
}

type handoffPhase int

const (
	running handoffPhase = iota
	revoking
	stopped
	inventoried
	fenced
	takeoverIssued
)

// One coordinator owns one checkpoint. The caller retains the exclusive
// worktree lease from Begin through TakeOver, including reconciliation waits.
type HandoffCoordinator struct {
	mu      sync.Mutex
	writer  sync.RWMutex
	old     DispatchEnvelope
	tokens  *TokenRegistry
	unknown UnknownActionChecker
	epochs  EpochAdvancer
	stop    func(context.Context) error
	phase   handoffPhase
	digest  string
	files   []DirtyFile
	epoch   int64
}

func NewHandoffCoordinator(old DispatchEnvelope, tokens *TokenRegistry, unknown UnknownActionChecker, epochs EpochAdvancer, stop func(context.Context) error) (*HandoffCoordinator, error) {
	if old.ScopedToken == "" {
		return nil, errors.New("missing executor capability")
	}
	return newHandoffCoordinator(old, tokens, unknown, epochs, stop)
}

// NewRunHandoffCoordinator is the trusted host variant. Its Begin revokes
// all worker tokens for the run, without exporting any token to the operator.
func NewRunHandoffCoordinator(old DispatchEnvelope, tokens *TokenRegistry, unknown UnknownActionChecker, epochs EpochAdvancer, stop func(context.Context) error) (*HandoffCoordinator, error) {
	old.ScopedToken = ""
	return newHandoffCoordinator(old, tokens, unknown, epochs, stop)
}

func newHandoffCoordinator(old DispatchEnvelope, tokens *TokenRegistry, unknown UnknownActionChecker, epochs EpochAdvancer, stop func(context.Context) error) (*HandoffCoordinator, error) {
	old, err := old.normalized()
	if err != nil {
		return nil, err
	}
	if tokens == nil || unknown == nil || epochs == nil || stop == nil || !filepath.IsAbs(old.WorktreePath) {
		return nil, errors.New("incomplete checkpoint dependencies")
	}
	return &HandoffCoordinator{old: old, epoch: old.WriterEpoch, tokens: tokens, unknown: unknown, epochs: epochs, stop: stop}, nil
}

func (h *HandoffCoordinator) Begin(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.phase >= stopped {
		return nil
	}
	if h.phase == running {
		// A naturally finished runner may already have retired its token.
		// The entry's immutable scope lets us verify identity without waiting
		// on the live grant fence before disabling new token lookups.
		if entry := h.tokens.entry(h.old.ScopedToken); entry != nil {
			if err := h.old.checkScope(entry.scope); err != nil {
				return err
			}
		}
		if h.old.ScopedToken == "" {
			// Host checkpoint owns the entire run, including independently issued worker tokens.
			h.tokens.RevokeWorkers(h.old.RunID)
		} else {
			h.tokens.Revoke(h.old.ScopedToken)
		}
		h.phase = revoking
	}
	// Stop must wait for physical exit and sandbox teardown.
	if err := h.stop(ctx); err != nil {
		return err
	}
	h.phase = stopped
	return nil
}

func (h *HandoffCoordinator) reconciled(ctx context.Context) error {
	pending, err := h.unknown.HasUnknownAction(ctx, h.old.RunID)
	if err != nil {
		return err
	}
	if pending {
		return ErrUnknownAction
	}
	return ctx.Err()
}

func (h *HandoffCoordinator) Inventory(ctx context.Context) ([]DirtyFile, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.phase != stopped && h.phase != inventoried && h.phase != fenced {
		return nil, errors.New("inventory requires a stopped writer")
	}
	if h.phase != fenced {
		h.phase = stopped
	}
	if err := h.reconciled(ctx); err != nil {
		return nil, err
	}
	files, digest, err := checkpointInventory(ctx, h.old.WorktreePath, h.old.GitDir)
	if err != nil {
		return nil, err
	}
	if h.phase == fenced && digest != h.digest {
		return nil, errors.New("worktree changed after checkpoint")
	}
	h.files, h.digest = files, digest
	if h.phase != fenced {
		h.phase = inventoried
	}
	return slices.Clone(files), nil
}

func (h *HandoffCoordinator) RevokeEpoch(ctx context.Context) (int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revokeEpoch(ctx)
}
func (h *HandoffCoordinator) revokeEpoch(ctx context.Context) (int64, error) {
	if h.phase >= fenced {
		return h.epoch, nil
	}
	if h.phase != inventoried {
		return 0, errors.New("epoch advance requires an inventory")
	}
	if err := h.reconciled(ctx); err != nil {
		return 0, err
	}
	h.writer.Lock()
	defer h.writer.Unlock()
	next, err := h.epochs.AdvanceWriterEpoch(ctx, h.old.RunID, h.old.WriterEpoch)
	if err != nil {
		return 0, err
	}
	if next <= h.old.WriterEpoch {
		return 0, errors.New("writer epoch did not advance")
	}
	h.phase, h.epoch = fenced, next
	return next, nil
}

// WithWriter fences local EventStream delivery against RevokeEpoch. Bind it
// to both adapters when coordinating in-process. Durable sinks also compare
// the epoch in the transaction that persists the callback.
func (h *HandoffCoordinator) WithWriter(ctx context.Context, run string, epoch int64, deliver func() error) error {
	h.writer.RLock()
	defer h.writer.RUnlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if run != h.old.RunID || epoch != h.epoch {
		return errUnauthorized
	}
	return deliver()
}

// TakeOver returns the assembled envelope to a human terminal or cold-starts
// a machine adapter via start. A launch with an uncertain result is never
// issued twice. The target needs a fresh step/lease and its own scoped token.
func (h *HandoffCoordinator) TakeOver(ctx context.Context, target DispatchEnvelope, previousSummary string, sentinel *Sentinel, start func(context.Context, DispatchEnvelope) error) (DispatchEnvelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var empty DispatchEnvelope
	if h.phase != fenced {
		return empty, errors.New("takeover requires a fenced checkpoint")
	}
	if target.RunID != h.old.RunID || target.MatterID != h.old.MatterID || target.SpaceID != h.old.SpaceID || target.WorktreePath != h.old.WorktreePath || target.StepID == h.old.StepID || target.LeaseID == h.old.LeaseID {
		return empty, errors.New("target outside checkpoint")
	}
	target.WriterEpoch = h.epoch
	target, err := target.normalized()
	if err != nil {
		return empty, err
	}
	if err := h.reconciled(ctx); err != nil {
		return empty, err
	}
	files, digest, err := checkpointInventory(ctx, h.old.WorktreePath, h.old.GitDir)
	if err != nil {
		return empty, err
	}
	if digest != h.digest || !slices.Equal(files, h.files) {
		return empty, errors.New("worktree changed after checkpoint")
	}
	switch target.AdapterKind {
	case "human":
		target.ScopedToken = ""
	case "codex", "dsh", "in_process":
		if sentinel == nil || start == nil || target.ScopedToken == "" || target.ScopedToken == h.old.ScopedToken {
			return empty, errors.New("incomplete machine takeover")
		}
		if err := sentinel.ValidateHotSwap(ctx, target.RunID, target.ProviderID); err != nil {
			return empty, err
		}
		rank := T2Shareable
		if target.AdapterKind != "in_process" {
			rank = T0LocalOnly
		}
		if target.MountMaxEgressRank != nil {
			rank = *target.MountMaxEgressRank
		}
		if err := sentinel.AuthorizeDestination(target.ProviderID, target.TargetURL, rank); err != nil {
			return empty, err
		}
		if err := h.tokens.WithScope(ctx, target.ScopedToken, target.checkScope); err != nil {
			return empty, err
		}
	default:
		return empty, errors.New("unknown takeover target")
	}
	delta, err := json.Marshal(HandoffDelta{previousSummary, h.old.SpaceID, files})
	if err != nil {
		return empty, err
	}
	target.ContextPackText += "\n" + string(delta)
	h.phase = takeoverIssued
	if start != nil {
		return target, start(ctx, target)
	}
	return target, nil
}

// Open every component without following links, then use that same directory
// inode for both Git and all subsequent root-relative filesystem operations.
func openCheckpointDir(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || path != filepath.Clean(path) || path == "/" {
		return nil, errors.New("expected absolute worktree root")
	}
	dir, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		fd, err := syscall.Openat(int(dir.Fd()), part, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		closeErr := dir.Close()
		if err != nil {
			return nil, errors.Join(err, closeErr)
		}
		dir = os.NewFile(uintptr(fd), part)
		if closeErr != nil {
			return nil, errors.Join(closeErr, dir.Close())
		}
	}
	return dir, nil
}

// openGitDir opens the .git entry relative to the pinned worktree. Git gets
// the resulting directory FD and never follows the gitfile a second time.
func openGitDir(tree *os.File, path string) (*os.File, error) {
	fd, err := syscall.Openat(int(tree.Fd()), ".git", syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	entry := os.NewFile(uintptr(fd), filepath.Join(path, ".git"))
	info, err := entry.Stat()
	if err == nil && info.IsDir() {
		return entry, nil
	}
	defer entry.Close()
	if err != nil {
		return nil, err
	}
	const maxGitfile = 1 << 20 // Git's gitfile size limit
	if !info.Mode().IsRegular() || info.Size() > maxGitfile {
		return nil, errors.New("invalid Git metadata entry")
	}
	data, err := io.ReadAll(io.LimitReader(entry, maxGitfile+1))
	if err != nil {
		return nil, err
	}
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
	if !ok || target == "" || len(data) > maxGitfile {
		return nil, errors.New("invalid Git metadata pointer")
	}
	if !filepath.IsAbs(target) {
		target = fmt.Sprintf("/proc/self/fd/%d/%s", tree.Fd(), target)
	}
	canonical, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, err
	}
	return openCheckpointDir(canonical)
}

// ResolveGitDir records the canonical metadata directory at registration.
func ResolveGitDir(path string) (string, error) {
	tree, err := openCheckpointDir(path)
	if err != nil {
		return "", err
	}
	defer tree.Close()
	gitDir, err := openGitDir(tree, path)
	if err != nil {
		return "", err
	}
	defer gitDir.Close()
	return os.Readlink(fmt.Sprintf("/proc/self/fd/%d", gitDir.Fd()))
}

func DirtyWorktreeInventory(ctx context.Context, path string) ([]DirtyFile, error) {
	return inventoryWorktree(ctx, path, "", nil, nil)
}

// WorktreeCheckpoint reads HEAD and the manifest against the same pinned root.
func WorktreeCheckpoint(ctx context.Context, path string) (string, []DirtyFile, error) {
	return worktreeCheckpoint(ctx, path, "")
}

// RegisteredWorktreeCheckpoint requires the metadata pin from trusted registration.
func RegisteredWorktreeCheckpoint(ctx context.Context, path, gitDir string) (string, []DirtyFile, error) {
	if gitDir == "" {
		return "", nil, errors.New("missing Git metadata binding")
	}
	return worktreeCheckpoint(ctx, path, gitDir)
}

func worktreeCheckpoint(ctx context.Context, path, gitDir string) (string, []DirtyFile, error) {
	var head string
	files, err := inventoryWorktree(ctx, path, gitDir, &head, nil)
	return head, files, err
}
func checkpointInventory(ctx context.Context, path, gitDir string) ([]DirtyFile, string, error) {
	var head, index string
	files, err := inventoryWorktree(ctx, path, gitDir, &head, &index)
	if err != nil {
		return nil, "", err
	}
	body, err := json.Marshal(struct {
		Head, Index string
		Files       []DirtyFile
	}{head, index, files})
	return files, fmt.Sprintf("%x", sha256.Sum256(body)), err
}

func inventoryWorktree(ctx context.Context, path, expectedGitDir string, head, index *string) ([]DirtyFile, error) {
	dir, err := openCheckpointDir(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	anchored := fmt.Sprintf("/proc/self/fd/%d", dir.Fd())
	root, err := os.OpenRoot(anchored)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	gitDir, err := openGitDir(dir, path)
	if err != nil {
		return nil, err
	}
	defer gitDir.Close()
	if expectedGitDir != "" {
		canonical, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", gitDir.Fd()))
		if err != nil {
			return nil, err
		}
		if canonical != expectedGitDir {
			return nil, errors.New("Git metadata directory differs from registration")
		}
	}
	if head != nil {
		raw, err := checkpointGit(ctx, anchored, gitDir, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return nil, err
		}
		*head = strings.TrimSpace(string(raw))
	}
	if index != nil {
		raw, err := checkpointGit(ctx, anchored, gitDir, "-c", "core.fsmonitor=false", "ls-files", "--stage", "-z")
		if err != nil {
			return nil, err
		}
		*index = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	data, err := checkpointStatus(ctx, root, anchored, gitDir)
	if err != nil {
		return nil, err
	}
	files := []DirtyFile{}
	for len(data) > 0 {
		entry, rest, ok := bytes.Cut(data, []byte{0})
		if !ok || len(entry) < 4 || entry[2] != ' ' {
			return nil, errors.New("invalid porcelain status record")
		}
		data = rest
		status, name := string(entry[:2]), string(entry[3:])
		if !utf8.ValidString(name) || !filepath.IsLocal(name) || filepath.Clean(name) != name {
			return nil, errors.New("unrepresentable inventory path")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file := DirtyFile{Path: name, Status: status}
		if status != "D " {
			file.SHA256, err = hashCheckpointFile(ctx, root, name)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) || !strings.Contains(status, "D") {
					return nil, err
				}
			}
		}
		files = append(files, file)
	}
	if head != nil {
		current, err := checkpointGit(ctx, anchored, gitDir, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return nil, err
		}
		if *head != strings.TrimSpace(string(current)) {
			return nil, errors.New("HEAD changed during inventory")
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func checkpointGit(ctx context.Context, dir string, gitDir *os.File, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_WORK_TREE=."}
	if gitDir != nil {
		cmd.ExtraFiles = []*os.File{gitDir}
		cmd.Env = append(cmd.Env, "GIT_DIR=/proc/self/fd/3")
	} else {
		cmd.Env = append(cmd.Env, "GIT_DIR=.git")
	}
	return cmd.Output()
}

// Git status skips clean and ignored links. Check the whole exposed tree
// through the pinned root before consulting Git. Never execute worktree-local
// clean/process filters or hooks in the host inspector.
func checkpointStatus(ctx context.Context, root *os.Root, anchored string, gitDir *os.File) ([]byte, error) {
	args := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.untrackedCache=false"}
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if _, err := root.Stat(path); err != nil {
				return fmt.Errorf("unsafe checkpoint link %q: %w", path, err)
			}
		}
		if entry.Name() != ".git" {
			return nil
		}
		// Status can recurse into submodules, which may declare their own
		// filters. Command-line overrides are inherited by nested Git processes.
		metadata := gitDir
		if path != ".git" {
			metadata = nil
		}
		keys, err := checkpointGit(ctx, filepath.Join(anchored, filepath.Dir(path)), metadata, "config", "--null", "--name-only", "--get-regexp", `^filter\..*\.(clean|process|required)$`)
		var exit *exec.ExitError
		if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
			return err
		}
		for _, key := range strings.Split(strings.TrimSuffix(string(keys), "\x00"), "\x00") {
			if key != "" {
				value := ""
				if strings.HasSuffix(key, ".required") {
					value = "false"
				}
				args = append(args, "-c", key+"="+value)
			}
		}
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	args = append(args, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	data, err := checkpointGit(ctx, anchored, gitDir, args...)
	if err != nil {
		return nil, fmt.Errorf("git worktree inventory: %w", err)
	}
	return data, nil
}

func hashCheckpointFile(ctx context.Context, root *os.Root, name string) (string, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		link, err := root.Readlink(name)
		if err != nil {
			return "", err
		}
		// Root.Stat follows the entire chain, refusing escape at any component.
		if _, err := root.Stat(name); err != nil {
			return "", fmt.Errorf("unsafe checkpoint link %q: %w", name, err)
		}
		return fmt.Sprintf("%x", sha256.Sum256([]byte(link))), nil
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("unsupported dirty entry %q", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, before) || !before.Mode().IsRegular() {
		return "", errors.New("dirty file changed during inventory")
	}
	digest := sha256.New()
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		digest.Write(buf[:n])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	after, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", errors.New("unstable dirty file")
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// CommitHuman fences the stopped executor after rechecking the inventoried
// tree. The host's epoch CAS installs the human lease and override in one
// transaction. There is no external adapter launch to retry for this target.
func (h *HandoffCoordinator) CommitHuman(ctx context.Context) (int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.phase != inventoried {
		return 0, errors.New("human handoff requires an inventory")
	}
	files, digest, err := checkpointInventory(ctx, h.old.WorktreePath, h.old.GitDir)
	if err != nil {
		return 0, err
	}
	if digest != h.digest || !slices.Equal(files, h.files) {
		return 0, errors.New("worktree changed after checkpoint")
	}
	epoch, err := h.revokeEpoch(ctx)
	if err != nil {
		return 0, err
	}
	h.phase = takeoverIssued
	return epoch, nil
}

// CloneRegisteredWorktree creates an independent Git worktree at committed HEAD.
// Pin the registered metadata directory, copy objects, and check out using only
// the new repository's configuration. Source hooks, filters and uncommitted
// files never participate in the checkout.
func CloneRegisteredWorktree(ctx context.Context, repo, expected, dest string) error {
	tree, err := openCheckpointDir(repo)
	if err != nil {
		return err
	}
	defer tree.Close()
	meta, err := openGitDir(tree, repo)
	if err != nil {
		return err
	}
	defer meta.Close()
	pin, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", meta.Fd()))
	if err != nil || pin != expected {
		return errors.New("repository metadata binding changed")
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	env := []string{"PATH=/usr/bin", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file", "GIT_NO_LAZY_FETCH=1"}
	git := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
		cmd.Env = env
		cmd.ExtraFiles = []*os.File{meta}
		return cmd.Run()
	}
	if err := git("clone", "--local", "--no-hardlinks", "--dissociate", "--no-checkout", "--template=", "--", "/proc/self/fd/3", dest); err != nil {
		return err
	}
	if err := git("-C", dest, "remote", "remove", "origin"); err != nil {
		return err
	}
	return git("-C", dest, "-c", "core.hooksPath=/dev/null", "checkout", "--detach", "HEAD")
}
