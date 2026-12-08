package axis

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testKernel(t *testing.T, opts KernelOptions) *Kernel {
	t.Helper()
	if opts.DataDir == "" {
		opts.DataDir = t.TempDir()
	}
	if opts.Profile == "" {
		opts.Profile = ProfileProd
	}
	k, err := OpenKernel(opts)
	must(t, err)
	t.Cleanup(func() { must(t, k.Close()) })
	return k
}

func setupRun(t *testing.T, k *Kernel) {
	t.Helper()
	ctx := t.Context()
	must(t, k.CreateSpace(ctx, Space{ID: "project:a", Kind: "project", MaxEgressRank: 3}))
	must(t, k.CreateMatter(ctx, Matter{ID: "m", Title: "task", Domain: "user.task", SpaceID: "project:a", MaxEgressRank: 3}))
	must(t, k.CreateRun(ctx, RunInput{ID: "r", MatterID: "m", Strategy: "single_agent"}))
}

func grant(t *testing.T, k *Kernel, principal, space, role string, rank EgressRank) GrantKey {
	t.Helper()
	key := GrantKey{principal, space, role}
	must(t, k.GrantSpace(t.Context(), SpaceGrant{key, rank}))
	return key
}

func TestKernelRankChecks(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	setupRun(t, k)
	ctx := t.Context()
	grant(t, k, "human", "project:a", "write", 3)
	must(t, k.WriteBlackboard(ctx, AuthenticatedIdentity("human", "human"), BlackboardEntry{
		RefID: "bb", MatterID: "m", Kind: "human_override", SpaceID: "project:a"}))
	must(t, k.CreateStep(ctx, Step{ID: "s", RunID: "r", Kind: "tool", AdapterKind: "in_process"}))
	for _, target := range []string{"spaces SET max_egress_rank", "space_grants SET max_egress_rank", "matters SET max_egress_rank",
		"v2_runs SET taint_egress_rank", "steps SET egress_rank", "blackboard_entries SET egress_rank"} {
		for _, rank := range []any{1.5, 4, -1, "private"} {
			_, err := k.db.Exec("UPDATE "+target+"=?", rank)
			if err == nil || (rank == 1.5 && !strings.Contains(err.Error(), "CHECK constraint failed")) {
				t.Fatalf("%s=%v: %v", target, rank, err)
			}
		}
	}
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := k.PromoteRunTaint(ctx, "r", EgressRank(i%4)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	must(t, k.PromoteRunTaint(ctx, "r", T2Shareable))
	run, err := k.GetRun(ctx, "r")
	must(t, err)
	if run.TaintEgressRank != T0LocalOnly || run.State != "running" || run.WriterEpoch != 1 || run.CheckpointSeq != 0 || string(run.StateBlob) != "{}" {
		t.Fatal(run)
	}

	if _, err := k.db.Exec("UPDATE v2_runs SET taint_egress_rank=0"); err == nil {
		t.Fatal("lowered taint")
	}
}

func TestAuthoritativeSpaceACL(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	ctx := t.Context()
	for _, id := range []string{"parent", "child", "leaf", "other", "strict", "included"} {
		must(t, k.CreateSpace(ctx, Space{ID: id, Kind: "project", MaxEgressRank: 3, InheritParent: id != "strict"}))
	}
	for _, edge := range []SpaceEdge{{"parent", "child", "subspace_of", 2}, {"child", "leaf", "subspace_of", 1},
		{"parent", "strict", "subspace_of", 3}, {"parent", "included", "includes_readonly", 2}} {
		must(t, k.LinkSpaces(ctx, edge))
	}
	if err := k.LinkSpaces(ctx, SpaceEdge{"leaf", "parent", "subspace_of", 3}); err == nil {
		t.Fatal("cycle")
	}
	grant(t, k, "one", "parent", "read_full", 3)
	grant(t, k, "one", "parent", "write", 3)
	grant(t, k, "two", "child", "read_full", 3)
	for _, c := range []struct {
		principal, space, role string
		rank                   EgressRank
		allowed                bool
	}{
		{"one", "child", "read_full", 2, true}, {"one", "child", "read_full", 3, false}, {"one", "leaf", "read_full", 1, true},
		{"one", "leaf", "read_full", 2, false}, {"two", "parent", "read_full", 0, false}, {"two", "other", "read_full", 0, false},
		{"unknown", "parent", "read_full", 0, false}, {"one", "strict", "read_full", 0, false}, {"one", "included", "read_full", 2, true},
		{"one", "included", "write", 0, false}, {"one", "parent", "curate", 0, false}, {"one", "parent", "read_full", -1, false},
	} {
		d, err := k.EvaluateSpaceACL(ctx, GrantKey{c.principal, c.space, c.role}, c.rank)
		must(t, err)
		if d.Allowed != c.allowed {
			t.Fatalf("%+v returned %+v", c, d)
		}
	}
}

type testFence func(context.Context, GrantKey, int64) error

func (f testFence) BeforeRevoke(ctx context.Context, key GrantKey, next int64) error {
	return f(ctx, key, next)
}

func TestRevocationBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	observer, err := sql.Open("sqlite", filepath.Join(dir, "axis.db"))
	must(t, err)
	defer observer.Close()
	failure := errors.New("cleanup pending")
	var calls int
	key := GrantKey{"member", "p", "read_full"}
	fence := testFence(func(ctx context.Context, g GrantKey, next int64) error {
		// A separate WAL reader sees the last committed grant while fencing.
		var epoch int64
		var active bool
		err := observer.QueryRowContext(ctx, `SELECT grant_epoch,(SELECT revoked_at IS NULL FROM space_grants) FROM iam_meta`).Scan(&epoch, &active)
		if err != nil {
			return err
		}
		if epoch != 0 || !active || next != 1 || g != key {
			return errors.New("unexpected pre-commit state")
		}
		calls++
		if calls == 1 {
			return failure
		}
		return nil
	})
	k := testKernel(t, KernelOptions{DataDir: dir, RevocationFence: fence})
	ctx := t.Context()
	must(t, k.CreateSpace(ctx, Space{ID: "p", Kind: "project", MaxEgressRank: 3}))
	must(t, k.GrantSpace(ctx, SpaceGrant{key, 3}))
	if err := k.RevokeGrant(ctx, key); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	d, err := k.EvaluateSpaceACL(ctx, key, 0)
	must(t, err)
	if !d.Allowed || d.GrantEpoch != 0 {
		t.Fatal(d)
	}
	must(t, k.RevokeGrant(ctx, key))
	d, err = k.EvaluateSpaceACL(ctx, key, 0)
	must(t, err)
	if d.Allowed || d.GrantEpoch != 1 || calls != 2 {
		t.Fatalf("decision %+v calls %d", d, calls)
	}
	if err := k.RevokeGrant(ctx, key); !errors.Is(err, ErrTransition) {
		t.Fatal(err)
	}
}

func TestBlackboardProvenanceAndHumanPublication(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	setupRun(t, k)
	ctx := t.Context()
	h := AuthenticatedIdentity("operator", "human")
	actor := AuthenticatedIdentity("run:r", "agent")
	must(t, k.CreateSpace(ctx, Space{ID: "b", Kind: "project", MaxEgressRank: 3}))
	must(t, k.CreateMatter(ctx, Matter{ID: "mb", Title: "other task", Domain: "user.task", SpaceID: "b", MaxEgressRank: 3}))
	grant(t, k, h.id, "b", "write", 3)
	grant(t, k, h.id, "project:a", "write", 3)
	grant(t, k, actor.id, "project:a", "write", 3)
	human := BlackboardEntry{RefID: "v1", MatterID: "mb", Kind: "human_override", SpaceID: "b", Summary: strings.Repeat("界", 800)}
	must(t, k.WriteBlackboard(ctx, h, human))
	var producer *string
	must(t, k.db.QueryRow("SELECT producer_run_id FROM blackboard_entries WHERE ref_id='v1'").Scan(&producer))
	if producer != nil {
		t.Fatalf("producer %q", *producer)
	}
	human.RefID = "long"
	human.Summary += "界"
	if err := k.WriteBlackboard(ctx, h, human); !errors.Is(err, ErrTransition) {
		t.Fatal(err)
	}
	b := BlackboardEntry{RefID: "report", MatterID: "m", ProducerRunID: "r", Kind: "summary", SpaceID: "project:a", SourceRefs: []string{"v1"}}
	grant(t, k, actor.id, "b", "read_full", 3)
	if err := k.WriteBlackboard(ctx, actor, b); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("same-rank mixed sources: %v", err)
	}
	b.SourceRefs = nil
	must(t, k.RecordRunInput(ctx, "r", "b", T0LocalOnly))
	if err := k.WriteBlackboard(ctx, actor, b); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("omitted source: %v", err)
	}
	child := RunInput{ID: "child", MatterID: "m", ParentRunID: "r", Strategy: "single_agent"}
	must(t, k.CreateRun(ctx, child))
	grant(t, k, "run:child", "project:a", "write", 3)
	b.ProducerRunID = "child"
	if err := k.WriteBlackboard(ctx, AuthenticatedIdentity("run:child", "agent"), b); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("inherited provenance: %v", err)
	}
	publication := BlackboardEntry{RefID: "approved", MatterID: "m", Kind: "declassification", SpaceID: "project:a", SourceRefs: []string{"v1"}, Summary: "approved excerpt"}
	if err := k.WriteBlackboard(ctx, h, publication); !errors.Is(err, ErrAccessDenied) {
		t.Fatal(err)
	}
	grant(t, k, h.id, "b", "read_full", 3)
	grant(t, k, h.id, "b", "curate", 3)
	must(t, k.PublishDeclassified(ctx, h, publication, "bound-l2-receipt"))
	if err := k.PublishDeclassified(ctx, h, publication, "bound-l2-receipt"); err == nil {
		t.Fatal("overwrote immutable event")
	}
}

type testRuntime struct{ elapsed time.Duration }

func (r *testRuntime) BootElapsed() (time.Duration, error) { return r.elapsed, nil }

func TestLeaseLifecycleAndRestart(t *testing.T) {
	dir := t.TempDir()
	runtime := &testRuntime{time.Second}
	clock := NewVirtualClock(time.Unix(0, 0))
	opts := KernelOptions{DataDir: dir, Profile: ProfileProd, RuntimeClock: runtime, DomainClock: clock}
	k := testKernel(t, opts)
	if extra, err := OpenKernel(opts); err == nil {
		extra.Close()
		t.Fatal("two kernel writers")
	}
	setupRun(t, k)
	ctx := t.Context()
	for _, kind := range []string{"subprocess", "in_process"} {
		must(t, k.CreateStep(ctx, Step{ID: kind, RunID: "r", Kind: "work", AdapterKind: kind}))
		l, err := k.ReserveLease(ctx, kind, kind, time.Second)
		must(t, err)
		clock.Advance(1000 * time.Hour)
		pid, ticks := int64(73), int64(456)
		if _, err = k.db.Exec("UPDATE leases SET state='running' WHERE id=? AND kind='subprocess'", l.ID); kind == "subprocess" && err == nil {
			t.Fatal("missing subprocess identity accepted")
		}
		switch kind {
		case "subprocess":
			if l.CgroupPath == nil || l.PID != nil {
				t.Fatal(l)
			}
			if err := k.ActivateLease(ctx, l.ID, &pid, nil); err == nil {
				t.Fatal("unpaired PID")
			}
			must(t, k.ActivateLease(ctx, l.ID, &pid, &ticks))
		case "in_process":
			if l.CgroupPath != nil {
				t.Fatal(l)
			}
			if err := k.ActivateLease(ctx, l.ID, &pid, &ticks); err == nil {
				t.Fatal("S0 recorded PID")
			}
			must(t, k.ActivateLease(ctx, l.ID, nil, nil))
		}
		stale, err := k.ScanStaleLeases(ctx)
		must(t, err)
		if len(stale) != 0 {
			t.Fatal("domain clock expired live lease")
		}
		must(t, k.ReleaseLease(ctx, l.ID, "succeeded"))
		if err := k.ActivateLease(ctx, l.ID, nil, nil); !errors.Is(err, ErrTransition) {
			t.Fatal(err)
		}
	}
	var reserved Lease
	for _, kind := range []string{"subprocess", "in_process"} {
		step := "restart-" + kind
		must(t, k.CreateStep(ctx, Step{ID: step, RunID: "r", Kind: "work", AdapterKind: kind}))
		l, err := k.ReserveLease(ctx, step, kind, time.Second)
		must(t, err)
		if kind == "subprocess" {
			reserved = l
		} else {
			must(t, k.ActivateLease(ctx, l.ID, nil, nil))
		}
	}
	must(t, k.Close())
	k = testKernel(t, opts)
	stale, err := k.ScanStaleLeases(ctx)
	must(t, err)
	if len(stale) != 2 {
		t.Fatalf("restart found %d leases", len(stale))
	}
	for _, l := range stale {
		if l.PreviousBoot || l.OwnerInstanceID == k.instanceID {
			t.Fatal("reused process identity")
		}
		if l.Kind == "subprocess" && (l.PID != nil || l.CgroupPath == nil || *l.CgroupPath != *reserved.CgroupPath) {
			t.Fatal(l)
		}
		if err := k.ActivateLease(ctx, l.ID, nil, nil); !errors.Is(err, ErrTransition) {
			t.Fatal(err)
		}
		must(t, k.ReleaseLease(ctx, l.ID, "canceled"))
	}
	must(t, k.FinishRun(ctx, "r", "succeeded"))
	must(t, k.FinishMatter(ctx, "m", "done"))
}

func TestInstanceProfilePreflight(t *testing.T) {
	for _, profile := range []InstanceProfile{ProfileEval, ProfileDemo, ProfilePrivateBench} {
		t.Run(string(profile), func(t *testing.T) {
			prod := t.TempDir()
			dir := filepath.Join(prod, "child")
			must(t, os.Mkdir(dir, 0700))
			checkRejected := func(dir string, roots ...string) {
				t.Helper()
				k, err := OpenKernel(KernelOptions{DataDir: dir, Profile: profile, ProductionRoots: roots})
				if err == nil {
					k.Close()
					t.Fatal("accepted unsafe directory", dir)
				}
				for _, name := range []string{"axis.db", "axis.db-wal", "axis.db-shm"} {
					if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("preflight modified %s: %v", name, err)
					}
				}
			}
			checkRejected(dir, prod)
			alias := filepath.Join(t.TempDir(), "alias")
			must(t, os.Symlink(dir, alias))
			checkRejected(alias)
			must(t, os.Symlink("absent", filepath.Join(dir, "secrets")))
			checkRejected(dir)
			clean := filepath.Join(t.TempDir(), "clean")
			must(t, os.Mkdir(clean, 0700))
			k := testKernel(t, KernelOptions{Profile: profile, DataDir: clean})
			if k.Profile() != profile {
				t.Fatal(k.Profile())
			}
			caps, err := k.Profile().Capabilities()
			must(t, err)
			if caps.ExternalActions || caps.ProductionAccess {
				t.Fatal(caps)
			}
			if profile == ProfileDemo && (!caps.CassetteReplay || caps.Chaos || caps.ApprovedDirectInference || caps.CassetteRecord) {
				t.Fatal(caps)
			}
			if profile == ProfilePrivateBench {
				entries, err := os.ReadDir(clean)
				must(t, err)
				if len(entries) != 0 || !caps.FrozenPrivateSnapshot || caps.CassetteReplay || caps.CassetteRecord || caps.Chaos {
					t.Fatal(entries, caps)
				}
				var backing string
				must(t, k.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&backing))
				if backing != "" {
					t.Fatalf("private bench persisted its main database at %q", backing)
				}
				var fk int
				must(t, k.db.QueryRow("PRAGMA foreign_keys").Scan(&fk))
				if fk != 1 {
					t.Fatal("private bench foreign keys disabled")
				}
			}
		})
	}
	if _, err := OpenKernel(KernelOptions{DataDir: t.TempDir(), Profile: "typo"}); err == nil {
		t.Fatal("unknown profile")
	}
}

func TestLegacyDatabaseMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "axis.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	_, err = db.Exec(ledgerSchema + controlSchema)
	must(t, err)
	l := &Ledger{db}
	ctx := t.Context()
	must(t, l.InitBudget(ctx, 200))
	must(t, l.CreateTask(ctx, "task", "owner"))
	must(t, l.StartRun(ctx, "task", "old-run", 50))
	must(t, l.MarkRunStarted(ctx, "old-run"))
	a := Action{Run: "old-run", Key: "key", Hash: "intent", Principal: "owner", ActorType: "human", Source: "fixture",
		Authorization: "auth", Policy: "v1", Level: "L1", Epoch: 1, Amount: 7}
	a, err = l.Prepare(ctx, a)
	must(t, err)
	must(t, l.Approve(ctx, a.Key, a.Policy))
	claimed, err := l.ClaimDispatch(ctx, a.Key, a.Epoch, a.Authorization)
	must(t, err)
	if !claimed {
		t.Fatal("legacy action unclaimed")
	}
	must(t, l.RecoverUncertain(ctx))
	before, err := l.Get(ctx, a.Key)
	must(t, err)
	must(t, l.Close())
	for range 2 {
		k := testKernel(t, KernelOptions{DataDir: dir})
		var version int
		must(t, k.db.QueryRow("PRAGMA user_version").Scan(&version))
		var state string
		var reserved, total, approvals int64
		must(t, k.db.QueryRow(`SELECT state,reserved,(SELECT reserved FROM budget),(SELECT count(*) FROM approval_bindings)
		 FROM runs WHERE id='old-run'`).Scan(&state, &reserved, &total, &approvals))
		var projected, quarantine string
		var taint EgressRank
		must(t, k.db.QueryRow(`SELECT r.state,m.space_id,r.taint_egress_rank FROM v2_runs r JOIN matters m ON m.id=r.matter_id WHERE r.id='old-run'`).Scan(&projected, &quarantine, &taint))
		if projected != "waiting_gate" || quarantine != "system:legacy" || taint != T0LocalOnly {
			t.Fatal(projected, quarantine, taint)
		}
		if version != 3 || state != "running" || reserved != 50 || total != 57 || approvals != 1 {
			t.Fatal(version, state, reserved, total, approvals)
		}
		must(t, k.Close())
	}
	l, err = Open(path)
	must(t, err)
	defer l.Close()
	after, err := l.Get(ctx, a.Key)
	must(t, err)
	if before != after || after.State != "unknown" {
		t.Fatal(before, after)
	}
	must(t, l.Resolve(ctx, a.Key, "confirmed", "reconciled-receipt"))
}

func TestKernelConcurrentClose(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%4 == 0 {
				if err := k.Close(); err != nil {
					t.Error(err)
				}
				return
			}
			_, err := k.EvaluateSpaceACL(t.Context(), GrantKey{"p", "space", "read_full"}, 0)
			if err != nil && !errors.Is(err, ErrKernelClosed) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if _, err := k.ScanStaleLeases(t.Context()); !errors.Is(err, ErrKernelClosed) {
		t.Fatal(err)
	}
}

func TestLeaseExpiryAndBootChange(t *testing.T) {
	runtime := &testRuntime{time.Second}
	k := testKernel(t, KernelOptions{RuntimeClock: runtime})
	setupRun(t, k)
	ctx := t.Context()
	must(t, k.CreateStep(ctx, Step{ID: "s", RunID: "r", Kind: "work", AdapterKind: "codex"}))
	l, err := k.ReserveLease(ctx, "s", "subprocess", time.Second)
	must(t, err)
	runtime.elapsed += time.Second
	pid, ticks := int64(1234), int64(5678)
	if err := k.ActivateLease(ctx, l.ID, &pid, &ticks); !errors.Is(err, ErrTransition) {
		t.Fatal(err)
	}
	stale, err := k.ScanStaleLeases(ctx)
	must(t, err)
	if len(stale) != 1 || stale[0].PreviousBoot || stale[0].State != "reserved" {
		t.Fatal(stale)
	}
	// Model a reboot: the old monotonic deadline is large in the new boot.
	runtime.elapsed = 0
	_, err = k.db.Exec("UPDATE leases SET boot_id='previous-boot' WHERE id=?", l.ID)
	must(t, err)
	stale, err = k.ScanStaleLeases(ctx)
	must(t, err)
	if len(stale) != 1 || !stale[0].PreviousBoot || stale[0].ID != l.ID {
		t.Fatal(stale)
	}
	if err := k.ActivateLease(ctx, l.ID, &pid, &ticks); !errors.Is(err, ErrTransition) {
		t.Fatal(err)
	}
}

func TestMigrationRollsBackOnSchemaConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "axis.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer db.Close()
	_, err = db.Exec(ledgerSchema + controlSchema + `INSERT INTO tasks VALUES('original','owner','ready'); CREATE TABLE steps(other TEXT);`)
	must(t, err)
	if ledger, err := Open(path); err == nil {
		ledger.Close()
		t.Fatal("accepted conflicting steps table")
	}
	var version, partial int
	var owner string
	must(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	must(t, db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('iam_meta','spaces','matters','v2_runs')").Scan(&partial))
	must(t, db.QueryRow("SELECT owner FROM tasks WHERE id='original'").Scan(&owner))
	if version != 0 || partial != 0 || owner != "owner" {
		t.Fatal(version, partial, owner)
	}
}

func TestMountAttemptAuthorization(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	setupRun(t, k)
	ctx := t.Context()
	must(t, k.CreateStep(ctx, Step{ID: "s", RunID: "r", Kind: "tool", AdapterKind: "subprocess"}))
	l, err := k.ReserveLease(ctx, "s", "subprocess", time.Minute)
	must(t, err)
	key := grant(t, k, "run:r", "project:a", "read_full", 2)
	for _, bad := range []struct {
		lease, space string
		epoch        int64
		rank         EgressRank
	}{
		{"other", "project:a", 0, 2}, {l.ID, "unknown", 0, 2}, {l.ID, "project:a", 1, 2}, {l.ID, "project:a", 0, 3},
	} {
		if _, err := k.AdmitMount(ctx, "s", "r", bad.lease, bad.space, bad.epoch, bad.rank); err == nil {
			t.Fatal("unauthorized mount", bad)
		}
	}
	rank, err := k.AdmitMount(ctx, "s", "r", l.ID, "project:a", 0, 2)
	must(t, err)
	if rank != 2 {
		t.Fatal(rank)
	}
	must(t, k.RevokeGrant(ctx, key))
	if _, err := k.AdmitMount(ctx, "s", "r", l.ID, "project:a", 0, 0); err == nil {
		t.Fatal("stale grant admitted")
	}
}
