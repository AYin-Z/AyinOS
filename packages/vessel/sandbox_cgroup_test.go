//go:build linux

package vessel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSandboxCgroupRoot(t *testing.T) {
	work := t.TempDir()
	for _, root := range []string{"leases", "/tmp/leases", cgroupMount, cgroupMount + "/", cgroupMount + "-other/leases",
		cgroupMount + "/a/../leases", cgroupMount + "/./leases", cgroupMount + "//leases", DefaultCgroupRoot + "/", cgroupMount + "/a\x00b"} {
		if _, err := NewS1SandboxWithOptions(work, epochTaint{}, S1SandboxOptions{CgroupRoot: root}); err == nil {
			t.Errorf("accepted invalid root %q", root)
		}
	}
	s, err := NewS1Sandbox(work, epochTaint{})
	if err != nil {
		t.Fatal(err)
	}
	legacy := LeaseCgroupPath("step", "lease")
	if s.LeaseCgroupPath("step", "lease") != legacy || filepath.Dir(filepath.Dir(legacy)) != "/sys/fs/cgroup/ayinos" {
		t.Fatalf("unexpected default lease path %q", legacy)
	}
	root := cgroupMount + "/app.slice/unit[1].service/leases"
	s, err = NewS1SandboxWithOptions(work, epochTaint{}, S1SandboxOptions{CgroupRoot: root, CgroupController: &testCgroup{}})
	if err != nil {
		t.Fatal(err)
	}
	want := root + strings.TrimPrefix(legacy, DefaultCgroupRoot)
	if got := s.LeaseCgroupPath("step", "lease"); got != want {
		t.Fatalf("lease path %q, want %q", got, want)
	}
	if err := s.RetireEmptyCgroup(want); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{legacy, strings.Replace(want, "unit[1]", "unit1", 1), want + "/extra", root + "/step/lease"} {
		if err := s.RetireEmptyCgroup(path); err == nil {
			t.Errorf("retired invalid path %q", path)
		}
		if err := s.ReconcileStaleCgroup(t.Context(), path); err == nil || err.Error() != "invalid stale lease cgroup" {
			t.Errorf("invalid path reached reconciliation: %q, %v", path, err)
		}
	}
}

func TestDelegatedCgroupRootRejectsInvalidMembership(t *testing.T) {
	for _, data := range []string{"", "2:cpu:/unit/daemon\n", "0::relative/daemon", "0::/unit", "0::/unit/daemon/",
		"0::/unit/../daemon", "0::/unit//daemon", "0::/ayinos-nonexistent-parent/daemon\n"} {
		if root, ok := delegatedCgroupRoot(data); ok || root != "" {
			t.Errorf("membership %q yielded %q", data, root)
		}
	}
	var mount syscall.Stat_t
	if syscall.Stat(cgroupMount, &mount) == nil && mount.Uid != uint32(os.Geteuid()) {
		if root, ok := delegatedCgroupRoot("0::/daemon"); ok || root != "" {
			t.Errorf("discovered unowned cgroup mount: %q", root)
		}
	}
}

func TestNativeReconciliationRequiresCgroup2(t *testing.T) {
	dir := t.TempDir()
	// Recovery receives a persisted path and never calls Prepare.
	if err := os.WriteFile(filepath.Join(dir, "cgroup.events"), []byte("frozen 1\npopulated 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, control := range []string{"cgroup.freeze", "cgroup.kill"} {
		if err := os.WriteFile(filepath.Join(dir, control), []byte("0"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (linuxCgroupController{}).FreezeKillAndConfirmEmpty(t.Context(), dir); err == nil {
		t.Fatal("accepted ordinary files as kernel evidence")
	}
	for _, control := range []string{"cgroup.freeze", "cgroup.kill"} {
		data, err := os.ReadFile(filepath.Join(dir, control))
		if err != nil || string(data) != "0" {
			t.Fatalf("control %s changed: %q, %v", control, data, err)
		}
	}
}

func TestRealKernelCgroup(t *testing.T) {
	root := os.Getenv("AYINOS_TEST_REAL_CGROUP_ROOT")
	if root == "" {
		t.Skip("set AYINOS_TEST_REAL_CGROUP_ROOT to a delegated cgroup v2 lease root")
	}
	membership, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	// In the systemd-run gate the expected root comes independently from procfs.
	if rel, ok := strings.CutPrefix(strings.TrimSpace(string(membership)), "0::"); ok && filepath.Base(rel) == "daemon" {
		want := filepath.Join(cgroupMount, filepath.Dir(rel), "leases")
		if got, found := DiscoverDelegatedCgroupRoot(); !found || got != want {
			t.Fatalf("discovery returned %q, want %q", got, want)
		}
	}

	work := t.TempDir()
	tree := filepath.Join(work, "work")
	if err := os.Mkdir(tree, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := NewS1SandboxWithOptions(work, epochTaint{}, S1SandboxOptions{CgroupRoot: root, RetainCgroupUntilRelease: true})
	if err != nil {
		t.Fatal(err)
	}
	_, rootErr := os.Stat(root)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	step := S1Step{ID: fmt.Sprintf("cgroup-test-%d", os.Getpid()), LeaseID: "attempt", Worktree: "work",
		Argv: []string{"/bin/sh", "-ec", "readlink /proc/self/ns/net > net.tmp && mv net.tmp ready && exec sleep 30"}}
	path := s.LeaseCgroupPath(step.ID, step.LeaseID)
	h, err := s.Start(ctx, step)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		<-h.process.done
		if err := s.RetireEmptyCgroup(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
		if err := os.Remove(filepath.Dir(path)); err != nil {
			t.Error(err)
		}
	}()
	if errors.Is(rootErr, os.ErrNotExist) {
		info, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0700 {
			t.Fatalf("created lease root permissions %o", info.Mode().Perm())
		}
	}
	// Wait for the command inside bwrap to publish its network namespace.
	var netNS []byte
	for {
		netNS, err = os.ReadFile(filepath.Join(tree, "ready"))
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-h.process.done:
			t.Fatalf("worker exited before readiness: %v", h.Wait())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	hostNS, err := os.Readlink("/proc/self/ns/net")
	if err != nil || strings.TrimSpace(string(netNS)) == hostNS {
		t.Fatalf("worker network namespace %q, host %q, err %v", netNS, hostNS, err)
	}
	procs, err := os.ReadFile(filepath.Join(path, "cgroup.procs"))
	if err != nil || !h.process.cmd.SysProcAttr.UseCgroupFD || !slices.Contains(strings.Fields(string(procs)), strconv.FormatInt(h.Identity.PID, 10)) {
		t.Fatalf("launcher missing from atomic cgroup placement: %q, %v", procs, err)
	}
	if err := s.ReconcileStaleCgroup(ctx, path); err != nil {
		t.Fatal(err)
	}
	if h.Wait() == nil || h.process.cleanupErr != nil {
		t.Fatalf("worker exit %v, cleanup %v", h.Wait(), h.process.cleanupErr)
	}
	if empty, err := cgroupEvent(path, "populated 0"); err != nil || !empty {
		t.Fatalf("kernel did not confirm empty: %v", err)
	}
	if err := s.RetireEmptyCgroup(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lease directory remains: %v", err)
	}
}
