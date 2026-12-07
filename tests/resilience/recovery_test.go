package resilience

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

const (
	liveID      = "018f0000-0000-7000-8000-000000000001"
	deletedID   = "018f0000-0000-7000-8000-000000000002"
	owner       = `["tenant","owner"]`
	message     = `{"schema":"2.0","header":{"tenant_key":"tenant","event_id":"delivery","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"owner"}},"message":{"message_id":"message","message_type":"text","content":"{\"text\":\"timetable\"}"}}}`
	liveText    = "timetable Monday"
	deletedText = "timetable withdrawn"
)

var fixtureTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func sensory(id, key string) strata.Envelope {
	stamp := fixtureTime.Format(time.RFC3339)
	return strata.Envelope{SchemaVersion: "1.0", SpaceID: "local", EventID: id,
		EventType: "env.user.note", Source: strata.Source{Instance: "fixture", Key: key, Version: "1"},
		OccurredAt: stamp, ReceivedAt: stamp, CommittedAt: stamp, PrivacyTier: "public",
		Modality: "text", Blobs: []strata.Blob{}}
}

func TestEmptyDirectoryRecovery(t *testing.T) {
	ctx := t.Context()
	source := t.TempDir()
	path := func(name string) string { return filepath.Join(source, name) }
	inbox := bind[*feishu.Inbox](t)(feishu.Open(path("inbox"), 1))
	ack := bind[feishu.ACK](t)(inbox.Receive(ctx, []byte(message), fixtureTime))
	ledger := bind[*axis.Ledger](t)(axis.Open(path("axis")))
	check(t, ledger.InitBudget(ctx, 20))
	task, query, err := inbox.Book(ctx, ack, ledger)
	check(t, err)
	check(t, inbox.Close())
	check(t, ledger.StartRun(ctx, task, "run", 2))
	check(t, ledger.MarkRunStarted(ctx, "run"))

	archive := bind[*strata.Store](t)(strata.Open(path("strata"), path("objects"), "user"))
	for _, event := range []struct{ id, key, text string }{{liveID, "live", liveText}, {deletedID, "withdrawn", deletedText}} {
		id := digest([]byte(event.text))
		check(t, archive.PutOriginal(ctx, id, []byte(event.text)))
		envelope := sensory(event.id, event.key)
		envelope.Blobs = []strata.Blob{bind[strata.Blob](t)(archive.Status(ctx, id))}
		check(t, archive.Put(ctx, envelope, event.text))
	}
	traces := bind[*lens.Store](t)(lens.Open(path("lens")))
	lookup := vessel.NewLookup(archive, "run", "local", query, liveID)
	routine := axis.Action{Key: lookup.Key(), Hash: lookup.Intent(), Run: "run", Principal: "worker",
		ActorType: "agent", Source: "fixture", Authorization: "local-search", Policy: "v1", Level: "L1"}
	bind[axis.Action](t)(ledger.Prepare(ctx, routine))
	check(t, ledger.ApplyPolicy(ctx, routine.Key, axis.ApprovalPolicy{Version: routine.Policy,
		Routine: map[string]map[string]bool{"worker": {routine.Hash: true}}}, axis.Identity{}))
	check(t, ledger.Dispatch(ctx, routine.Key, 0, routine.Authorization, lookup))
	for _, stage := range []string{"review", "test", "build", "publish", "verify"} {
		check(t, ledger.PassGate(ctx, task, "worker", stage, "reviewer"))
	}
	action := bind[axis.Action](t)(web.PrepareReference(ctx, ledger, archive, traces, routine.Key,
		axis.Action{Key: "publish", Run: "run", Principal: owner, ActorType: "human", Source: "fixture",
			Authorization: "fixture-grant", Policy: "v1", Level: "L2", Amount: 1}))
	check(t, ledger.ApplyPolicy(ctx, action.Key, axis.ApprovalPolicy{Version: "v1", Owner: owner}, axis.AuthenticatedIdentity(owner, "human")))
	check(t, archive.Close())
	check(t, traces.Close())
	check(t, ledger.Close())

	cmd := child(t, "dispatch", source)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("dispatch did not crash after provider commit: %v\n%s", err, output)
	}
	start := time.Now()
	ledger = bind[*axis.Ledger](t)(axis.Open(path("axis")))
	requireActionState(t, ledger, "dispatched")
	check(t, ledger.RecoverUncertain(ctx))
	requireActionState(t, ledger, "unknown")
	// Close the recovered ledger and receipt DB before making file snapshots.
	check(t, ledger.Close())
	provider := bind[*vessel.Local](t)(vessel.Open(path("provider"), "publish"))
	if bind[string](t)(provider.Query(ctx, "publish")) == "" {
		t.Fatal("provider commit did not survive process crash")
	}
	check(t, provider.Close())
	t.Logf("crash reopen and unknown classification: %s", time.Since(start))

	backup := t.TempDir()
	m := snapshot{Task: task, Trace: action.ID, Generation: 1, RevocationFloor: 2, Files: map[string]string{}}
	for _, name := range snapshotFiles() {
		data := bind[[]byte](t)(os.ReadFile(path(name)))
		m.Files[name] = digest(data)
		writeFixture(t, backup, name, data)
	}
	writeFixture(t, backup, "manifest.json", bind[[]byte](t)(json.Marshal(m)))
	// The newer revocation arrives through a separate fixture channel.
	revocations := filepath.Join(t.TempDir(), "revocations.json")
	check(t, os.WriteFile(revocations, []byte(`{"watermark":1}`), 0600))
	target := t.TempDir()
	if err := restoreFiles(ctx, backup, target, revocations); !errors.Is(err, errStaleRevocation) {
		t.Fatalf("stale revocations allowed: %v", err)
	}
	if len(bind[[]os.DirEntry](t)(os.ReadDir(target))) != 0 {
		t.Fatal("restore opened target before revocation verification")
	}
	validRevocation := revocationFeed{Watermark: 2, Event: deletedID, Object: digest([]byte(deletedText))}
	check(t, os.WriteFile(revocations, bind[[]byte](t)(json.Marshal(validRevocation)), 0600))
	liveObject := "objects/" + digest([]byte(liveText))[7:]
	writeFixture(t, backup, liveObject, []byte("corrupt"))
	if err := restoreFiles(ctx, backup, target, revocations); !errors.Is(err, errSnapshotDigest) {
		t.Fatalf("damaged snapshot object allowed: %v", err)
	}
	if len(bind[[]os.DirEntry](t)(os.ReadDir(target))) != 0 {
		t.Fatal("restore wrote target before digest verification")
	}
	writeFixture(t, backup, liveObject, []byte(liveText))
	// A fresh process only receives backup, revocation and empty destination paths.
	check(t, os.RemoveAll(source))
	output, err = child(t, "restore", backup, target, revocations).CombinedOutput()
	if err != nil {
		t.Fatalf("independent recovery failed: %v\n%s", err, output)
	}
	t.Logf("fresh recovery worker:\n%s", output)
}

type snapshot struct {
	Task, Trace                 string
	Generation, RevocationFloor int
	Files                       map[string]string
}

type revocationFeed struct {
	Watermark int    `json:"watermark"`
	Event     string `json:"event"`
	Object    string `json:"object"`
}

func snapshotFiles() []string {
	return []string{"axis", "inbox", "strata", "lens", "provider",
		"objects/" + digest([]byte(liveText))[7:], "objects/" + digest([]byte(deletedText))[7:]}
}

func writeFixture(t *testing.T, root, name string, data []byte) {
	t.Helper()
	path := filepath.Join(root, name)
	check(t, os.MkdirAll(filepath.Dir(path), 0700))
	check(t, os.WriteFile(path, data, 0600))
}

func readJSON(path string, dest any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dest)
}

var (
	errStaleRevocation = errors.New("revocation feed missing required watermark")
	errSnapshotDigest  = errors.New("snapshot checksum mismatch")
)

// restoreFiles is drill orchestration for the fixture schema and exclusive
// staging directory. No product store is opened for serving until it returns.
func restoreFiles(ctx context.Context, backup, target, revocations string) error {
	var m snapshot
	if err := readJSON(filepath.Join(backup, "manifest.json"), &m); err != nil {
		return err
	}
	if m.Generation != 1 || m.RevocationFloor != 2 || len(m.Files) != len(snapshotFiles()) {
		return errors.New("unexpected drill manifest")
	}
	var feed revocationFeed
	if err := readJSON(revocations, &feed); err != nil {
		return err
	}
	if feed.Watermark < m.RevocationFloor {
		return errStaleRevocation
	}
	if feed.Event != deletedID || feed.Object != digest([]byte(deletedText)) {
		return errors.New("unexpected fixture revocation")
	}
	files := make(map[string][]byte)
	for _, name := range snapshotFiles() {
		data, err := os.ReadFile(filepath.Join(backup, name))
		if err != nil {
			return err
		}
		if digest(data) != m.Files[name] {
			return fmt.Errorf("%w: %s", errSnapshotDigest, name)
		}
		files[name] = data
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("restore destination is not empty")
	}
	if err := os.Mkdir(filepath.Join(target, "objects"), 0700); err != nil {
		return err
	}
	for name, data := range files {
		if name == "objects/"+feed.Object[7:] {
			continue
		}
		if err := os.WriteFile(filepath.Join(target, name), data, 0600); err != nil {
			return err
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(target, "strata"))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []struct{ query, arg string }{
		{"DELETE FROM events WHERE space='local' AND id=?", feed.Event},
		{"DELETE FROM search WHERE space='local' AND id=?", feed.Event},
		{"DELETE FROM objects WHERE id=?", feed.Object},
	} {
		result, err := tx.ExecContext(ctx, stmt.query, stmt.arg)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return fmt.Errorf("revocation did not remove exactly one fixture row: %d (%v)", count, err)
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO search(search) VALUES('rebuild')"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Remove free pages from this reconstructed fixture database.
	_, err = db.ExecContext(ctx, "VACUUM")
	return err
}

func requireActionState(t *testing.T, ledger *axis.Ledger, want string) {
	t.Helper()
	got := bind[axis.Action](t)(ledger.Get(t.Context(), "publish"))
	if got.State != want {
		t.Fatalf("publish state = %q, want %q", got.State, want)
	}
}

func restoreDrill(t *testing.T, backup, target, revocations string) {
	start := time.Now()
	ctx := t.Context()
	check(t, restoreFiles(ctx, backup, target, revocations))
	path := func(name string) string { return filepath.Join(target, name) }
	var m snapshot
	check(t, readJSON(filepath.Join(backup, "manifest.json"), &m))
	ledger := bind[*axis.Ledger](t)(axis.Open(path("axis")))
	defer ledger.Close()
	provider := bind[*vessel.Local](t)(vessel.Open(path("provider"), "publish"))
	defer provider.Close()
	if data := bind[[]byte](t)(os.ReadFile(path("strata"))); strings.Contains(string(data), deletedText) {
		t.Fatal("withdrawn fixture text remains in restored database bytes")
	}
	archive := bind[*strata.Store](t)(strata.Open(path("strata"), path("objects"), "user"))
	defer archive.Close()
	inbox := bind[*feishu.Inbox](t)(feishu.Open(path("inbox"), 1))
	defer inbox.Close()
	traces := bind[*lens.Store](t)(lens.Open(path("lens")))
	defer traces.Close()

	if _, err := archive.Get(ctx, "local", deletedID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("withdrawn event readable: %v", err)
	}
	if _, err := archive.Status(ctx, digest([]byte(deletedText))); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("withdrawn object receipt readable: %v", err)
	}
	if _, err := os.Stat(path("objects/" + digest([]byte(deletedText))[7:])); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("withdrawn object restored: %v", err)
	}
	results := bind[[]strata.Record](t)(archive.Search(ctx, "local", "timetable", 10))
	if len(results) != 1 || results[0].Envelope.EventID != liveID {
		t.Fatalf("wrong restored search results: %v", results)
	}
	bind[strata.Blob](t)(archive.Status(ctx, digest([]byte(liveText))))
	ack := bind[feishu.ACK](t)(inbox.Receive(ctx, []byte(message), fixtureTime))
	task, _, err := inbox.Book(ctx, ack, ledger)
	check(t, err)
	if task != m.Task || !ack.ReplyReserved {
		t.Fatal("inbox replay lost task or reservation")
	}

	p := &receiptProvider{local: provider, hide: true}
	requireActionState(t, ledger, "unknown")
	check(t, ledger.Dispatch(ctx, "publish", 0, "fixture-grant", p))
	requireActionState(t, ledger, "unknown")
	actual := int64(1)
	if err := ledger.CompleteRun(ctx, "run", "succeeded", "premature", &actual); err == nil {
		t.Fatal("unresolved obligation allowed completion")
	}
	p.hide = false
	check(t, ledger.Dispatch(ctx, "publish", 0, "fixture-grant", p))
	requireActionState(t, ledger, "confirmed")
	check(t, ledger.Dispatch(ctx, "publish", 0, "fixture-grant", p))
	if p.executions != 0 || p.queries != 2 {
		t.Fatalf("replay sent writes or skipped queries: %+v", p)
	}
	action := bind[axis.Action](t)(ledger.Get(ctx, "publish"))
	receipt := bind[string](t)(provider.Query(ctx, action.Key))
	if receipt == "" || receipt != action.Receipt {
		t.Fatal("provider and ledger receipts differ")
	}
	check(t, ledger.CompleteRun(ctx, "run", "succeeded", receipt, &actual))
	check(t, ledger.RecoverDelivery(ctx, "run"))
	check(t, ledger.Accept(ctx, task, receipt, axis.AuthenticatedIdentity(owner, "human")))
	status := bind[*web.Status](t)(web.OpenStatus(path("axis"), traces, archive))
	defer status.Close()
	response := httptest.NewRecorder()
	status.ServeHTTP(response, httptest.NewRequest("GET", "/status?action=publish", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "accepted") ||
		!strings.Contains(response.Body.String(), liveID) || strings.Contains(response.Body.String(), deletedID) {
		t.Fatalf("restored status: %d %s", response.Code, response.Body.String())
	}
	bind[lens.Trace](t)(traces.Get(ctx, m.Trace))
	var usage syscall.Rusage
	check(t, syscall.Getrusage(syscall.RUSAGE_SELF, &usage))
	t.Logf("empty directory to accepted status: %s; worker peak RSS: %d KiB; provider executions: %d; receipt queries: %d",
		time.Since(start), usage.Maxrss, p.executions, p.queries)
}
