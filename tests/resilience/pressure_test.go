package resilience

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/lens"
	"ayinos/strata"
	"modernc.org/sqlite"
)

func TestPublicationInterruptedAndCorruptOriginal(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "strata")
	root := filepath.Join(dir, "objects")
	archive := bind[*strata.Store](t)(strata.Open(dbPath, root, "user"))
	data := []byte(liveText)
	id := digest(data)
	db := openDB(t, "sqlite", dbPath)
	// Interrupt publication after rename + fsync, at the durable receipt commit.
	_, err := db.ExecContext(ctx, `CREATE TRIGGER interrupt_receipt BEFORE UPDATE OF receipt ON objects
		WHEN NEW.receipt='local_durable' BEGIN SELECT RAISE(ABORT,'drill interrupted receipt'); END`)
	check(t, err)
	if err := archive.PutOriginal(ctx, id, data); err == nil || !strings.Contains(err.Error(), "drill interrupted receipt") {
		t.Fatalf("expected interrupted receipt commit, got %v", err)
	}
	filename := filepath.Join(root, id[7:])
	if digest(bind[[]byte](t)(os.ReadFile(filename))) != id {
		t.Fatal("interruption missed the post-rename window")
	}
	check(t, archive.Close())
	archive = bind[*strata.Store](t)(strata.Open(dbPath, root, "user"))
	defer archive.Close()
	if blob := bind[strata.Blob](t)(archive.Status(ctx, id)); blob.Receipt != "reference_received" {
		t.Fatalf("partial publication claimed durability: %+v", blob)
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER interrupt_receipt")
	check(t, err)
	check(t, archive.PutOriginal(ctx, id, data))
	if blob := bind[strata.Blob](t)(archive.Status(ctx, id)); blob.Receipt != "local_durable" {
		t.Fatalf("retry did not establish durability: %+v", blob)
	}
	check(t, os.WriteFile(filename, []byte("bad original"), 0600))
	if _, err := archive.Status(ctx, id); err == nil || err.Error() != "original corrupt" {
		t.Fatalf("corrupt original accepted: %v", err)
	}
	check(t, archive.PutOriginal(ctx, id, data))
	bind[strata.Blob](t)(archive.Status(ctx, id))
}

func beginLongRead(t *testing.T, ctx context.Context, path string) *sql.Tx {
	t.Helper()
	db := openDB(t, "sqlite", path)
	tx := bind[*sql.Tx](t)(db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}))
	t.Cleanup(func() { _ = tx.Rollback() })
	if count := countEvents(t, ctx, tx); count != 1 {
		t.Fatalf("long read starts with %d events", count)
	}
	return tx
}

func countEvents(t *testing.T, ctx context.Context, tx *sql.Tx) int {
	t.Helper()
	var count int
	check(t, tx.QueryRowContext(ctx, "SELECT count(*) FROM events").Scan(&count))
	return count
}

func isSQLiteFull(err error) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code() == 13 // SQLITE_FULL
}

type pressureResult struct {
	committed int
	err       error
}

func applyPressure(write func(int) error) pressureResult {
	for i := 0; i < 128; i++ {
		if err := write(i); err != nil {
			return pressureResult{committed: i, err: err}
		}
	}
	return pressureResult{committed: 128}
}

func TestLongReadBackfillAndTracePressure(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	control := filepath.Join(dir, "control")
	check(t, os.Mkdir(control, 0700))
	reserve := filepath.Join(control, "reserve")
	file := bind[*os.File](t)(os.OpenFile(reserve, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600))
	const reserveBytes = 1 << 20
	err := syscall.Fallocate(int(file.Fd()), 0, 0, reserveBytes)
	closeErr := file.Close()
	check(t, err)
	check(t, closeErr)
	allocated := func() int64 {
		info := bind[os.FileInfo](t)(os.Stat(reserve))
		return info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	before := allocated()
	if before < reserveBytes {
		t.Fatalf("control reserve preallocation = %d bytes", before)
	}
	ledger := bind[*axis.Ledger](t)(axis.Open(filepath.Join(control, "axis")))
	defer ledger.Close()
	check(t, ledger.InitBudget(ctx, 20))
	action := axis.Action{Key: "approval", Hash: "fixture-approval", Principal: owner, ActorType: "human",
		Source: "fixture", Authorization: "fixture-approval", Policy: "v1", Level: "L2", Amount: 1}
	bind[axis.Action](t)(ledger.Prepare(ctx, action))

	const pageCap = 96
	strataPath := filepath.Join(dir, "strata")
	limited := func(path string) string {
		return fmt.Sprintf("file:%s?_pragma=page_size(4096)&_pragma=max_page_count(%d)", path, pageCap)
	}
	archive := bind[*strata.Store](t)(strata.Open(limited(strataPath), filepath.Join(dir, "objects"), "user"))
	lensPath := filepath.Join(dir, "lens")
	traces := bind[*lens.Store](t)(lens.Open(limited(lensPath)))
	defer traces.Close()
	defer archive.Close()
	check(t, archive.Put(ctx, sensory(liveID, "baseline"), liveText))
	read := beginLongRead(t, ctx, strataPath)

	backfill := make(chan pressureResult, 1)
	flood := make(chan pressureResult, 1)
	payload := strings.Repeat("pressure ", 8192)
	go func() {
		backfill <- applyPressure(func(i int) error {
			id := fmt.Sprintf("018f0000-0000-7000-8000-%012x", i+100)
			return archive.Put(ctx, sensory(id, fmt.Sprintf("backfill-%d", i)), payload)
		})
	}()
	go func() {
		flood <- applyPressure(func(i int) error {
			return traces.Put(ctx, lens.Trace{ID: fmt.Sprintf("trace-%d", i), Domain: "fixture",
				Reference: "pressure", RecordedAt: fixtureTime, Detail: payload})
		})
	}()
	for name, result := range map[string]pressureResult{"backfill": <-backfill, "trace": <-flood} {
		if result.committed == 0 || !isSQLiteFull(result.err) {
			t.Fatalf("%s did not reach SQLite capacity after committing data: %+v", name, result)
		}
		t.Logf("%s writes before SQLITE_FULL: %d", name, result.committed)
	}
	if countEvents(t, ctx, read) != 1 {
		t.Fatal("long read did not preserve its WAL snapshot")
	}
	start := time.Now()
	check(t, ledger.ApplyPolicy(ctx, action.Key, axis.ApprovalPolicy{Version: action.Policy, Owner: owner},
		axis.AuthenticatedIdentity(owner, "human")))
	if persisted := bind[axis.Action](t)(ledger.Get(ctx, action.Key)); persisted.Decision != "approved" {
		t.Fatalf("approval lost under pressure: %+v", persisted)
	}
	approvalTime := time.Since(start)
	after := allocated()
	if before != after {
		t.Fatalf("reserve changed from %d to %d bytes", before, after)
	}
	walSize := func(path string) int64 { return bind[os.FileInfo](t)(os.Stat(path + "-wal")).Size() }
	t.Logf("each data DB page cap: %d bytes; WAL strata: %d bytes; WAL lens: %d bytes; control reserve: %d -> %d bytes; approval + readback: %s",
		pageCap*4096, walSize(strataPath), walSize(lensPath), before, after, approvalTime)
}
