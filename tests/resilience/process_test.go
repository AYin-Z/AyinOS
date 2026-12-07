package resilience

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/vessel"
)

func must[T any](t *testing.T, value T, err error) T {
	t.Helper()
	check(t, err)
	return value
}

// bind lets callers attach the test context to ordinary two-result APIs.
func bind[T any](t *testing.T) func(T, error) T {
	return func(value T, err error) T {
		t.Helper()
		return must(t, value, err)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func digest(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }

func openDB(t *testing.T, driver, path string) *sql.DB {
	t.Helper()
	db := bind[*sql.DB](t)(sql.Open(driver, path))
	t.Cleanup(func() { check(t, db.Close()) })
	return db
}

type receiptProvider struct {
	local               *vessel.Local
	executions, queries int
	hide                bool
	afterCommit         func()
}

func (p *receiptProvider) Execute(ctx context.Context, key string) (string, error) {
	p.executions++
	receipt, err := p.local.Execute(ctx, key)
	if err == nil && p.afterCommit != nil {
		p.afterCommit()
	}
	return receipt, err
}

func (p *receiptProvider) Query(ctx context.Context, key string) (string, error) {
	p.queries++
	if p.hide {
		return "", nil
	}
	return p.local.Query(ctx, key)
}

func approvedAction(t *testing.T, ctx context.Context, ledger *axis.Ledger, action axis.Action) axis.Action {
	t.Helper()
	action = bind[axis.Action](t)(ledger.Prepare(ctx, action))
	check(t, ledger.ApplyPolicy(ctx, action.Key, axis.ApprovalPolicy{Version: action.Policy, Owner: action.Principal}, axis.AuthenticatedIdentity(action.Principal, "human")))
	return action
}

func killAndWait(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	check(t, cmd.Process.Kill())
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected SIGKILL, got %v", err)
	}
}

func child(t *testing.T, mode string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDrillChild$", "-test.v", "--", mode)
	cmd.Args = append(cmd.Args, args...)
	return cmd
}

func TestDrillChild(t *testing.T) {
	if len(os.Args) < 6 || os.Args[3] != "--" {
		return
	}
	switch os.Args[4] {
	case "dispatch":
		dir := os.Args[5]
		ledger := bind[*axis.Ledger](t)(axis.Open(filepath.Join(dir, "axis")))
		provider := bind[*vessel.Local](t)(vessel.Open(filepath.Join(dir, "provider"), "publish"))
		p := &receiptProvider{local: provider, afterCommit: func() {
			check(t, syscall.Kill(os.Getpid(), syscall.SIGKILL))
			select {}
		}}
		check(t, ledger.Dispatch(t.Context(), "publish", 0, "fixture-grant", p))
		t.Fatal("dispatch returned after provider commit")
	case "writer":
		dir := os.Args[5]
		ledger := bind[*axis.Ledger](t)(axis.Open(filepath.Join(dir, "axis")))
		defer ledger.Close()
		file := filepath.Join(dir, "dirty.txt")
		check(t, ledger.CheckWriter(t.Context(), "session", "old", 1))
		check(t, os.WriteFile(file, []byte("unsaved handoff work"), 0600))
		fmt.Println("READY")
		// The parent requests one more write after quiescing the session.
		var command [1]byte
		_, err := os.Stdin.Read(command[:])
		check(t, err)
		if err := ledger.CheckWriter(t.Context(), "session", "old", 1); !errors.Is(err, axis.ErrTransition) {
			t.Fatalf("late writer was not fenced: %v", err)
		}
		fmt.Println("FENCED")
		_, err = os.Stdin.Read(command[:])
		check(t, err)
	case "restore-crash":
		if len(os.Args) != 9 {
			t.Fatal("restore-crash requires backup, target, revocations and interruption point")
		}
		check(t, restoreFiles(t.Context(), os.Args[5], os.Args[6], os.Args[7], func(point string) {
			if point == os.Args[8] {
				fmt.Println("interrupt", point)
				check(t, syscall.Kill(os.Getpid(), syscall.SIGKILL))
				select {}
			}
		}))
		t.Fatal("restore returned without interruption")
	case "restore":
		if len(os.Args) != 8 {
			t.Fatal("restore requires backup, target and revocation paths")
		}
		restoreDrill(t, os.Args[5], os.Args[6], os.Args[7])
	default:
		t.Fatalf("unknown drill child %q", os.Args[4])
	}
}

func TestHotHandoff(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	ledger := bind[*axis.Ledger](t)(axis.Open(filepath.Join(dir, "axis")))
	defer ledger.Close()
	check(t, ledger.CreateSession(ctx, "session", "old", 1))
	check(t, ledger.InitBudget(ctx, 20))
	action := approvedAction(t, ctx, ledger, axis.Action{Key: "handoff-action", Hash: "handoff-intent",
		Session: "session", Executor: "old", Epoch: 1, Principal: owner, ActorType: "human",
		Source: "fixture", Authorization: "fixture-handoff", Policy: "v1", Level: "L2", Amount: 1})
	if !bind[bool](t)(ledger.ClaimDispatch(ctx, action.Key, action.Epoch, action.Authorization)) {
		t.Fatal("old executor could not claim fixture action")
	}
	check(t, ledger.RecoverUncertain(ctx))
	action = bind[axis.Action](t)(ledger.Get(ctx, action.Key))
	if action.State != "unknown" {
		t.Fatalf("handoff fixture should carry an unresolved action: %+v", action)
	}
	cmd := child(t, "writer", dir)
	stdin := bind[io.WriteCloser](t)(cmd.StdinPipe())
	stdout := bind[io.ReadCloser](t)(cmd.StdoutPipe())
	cmd.Stderr = os.Stderr
	check(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	scanner := bufio.NewScanner(stdout)
	waitForLine(t, scanner, "READY")
	h := axis.Handoff{ID: "handoff", Session: "session", OldExecutor: "old", OldEpoch: 1, NewExecutor: "new", NewEpoch: 2}
	start := time.Now()
	check(t, ledger.BeginHandoff(ctx, h))
	_, err := stdin.Write([]byte("w"))
	check(t, err)
	waitForLine(t, scanner, "FENCED")
	file := filepath.Join(dir, "dirty.txt")
	data := bind[[]byte](t)(os.ReadFile(file))
	if string(data) != "unsaved handoff work" {
		t.Fatalf("dirty data changed: %q", data)
	}
	check(t, cmd.Process.Signal(syscall.Signal(0)))
	inventory := axis.Inventory{
		Actions:   []axis.InventoryItem{{Ref: action.Key, State: action.State}},
		Processes: []axis.InventoryItem{{Ref: strconv.Itoa(cmd.Process.Pid), State: "running-fenced"}},
		Files:     []axis.FileSnapshot{{Path: "dirty.txt", Hash: digest(data)}},
	}
	check(t, ledger.InventoryHandoff(ctx, h.ID, inventory))
	if err := ledger.TakeOver(ctx, h.ID, inventory, "fixture-takeover"); !errors.Is(err, axis.ErrTransition) {
		t.Fatalf("takeover before revocation: %v", err)
	}
	killAndWait(t, cmd)
	check(t, ledger.RevokeHandoff(ctx, h.ID, "fixture-writer-exited"))
	incoming := filepath.Join(t.TempDir(), "dirty.txt")
	check(t, os.WriteFile(incoming, append([]byte("changed"), data...), 0600))
	observed := inventory
	observed.Files = []axis.FileSnapshot{{Path: "dirty.txt", Hash: digest(bind[[]byte](t)(os.ReadFile(incoming)))}}
	if err := ledger.TakeOver(ctx, h.ID, observed, "fixture-takeover"); !errors.Is(err, axis.ErrTransition) {
		t.Fatalf("changed file accepted: %v", err)
	}
	check(t, os.WriteFile(incoming, data, 0600))
	observed.Files[0].Hash = digest(bind[[]byte](t)(os.ReadFile(incoming)))
	check(t, ledger.TakeOver(ctx, h.ID, observed, "fixture-takeover"))
	check(t, ledger.CheckWriter(ctx, "session", "new", 2))
	if err := ledger.CheckWriter(ctx, "session", "old", 1); !errors.Is(err, axis.ErrTransition) {
		t.Fatalf("old writer after takeover: %v", err)
	}
	if current := bind[axis.Action](t)(ledger.Get(ctx, action.Key)); current.State != "unknown" {
		t.Fatalf("handoff altered unresolved action: %+v", current)
	}
	t.Logf("quiesce to new writer: %s", time.Since(start))
}

func waitForLine(t *testing.T, scanner *bufio.Scanner, line string) {
	t.Helper()
	var seen []string
	for scanner.Scan() {
		if scanner.Text() == line {
			return
		}
		seen = append(seen, scanner.Text())
	}
	t.Fatalf("child missing %s: %s (%v)", line, strings.Join(seen, "\n"), scanner.Err())
}
