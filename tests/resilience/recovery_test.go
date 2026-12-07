package resilience

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	"golang.org/x/sys/unix"
)

const (
	liveID      = "018f0000-0000-7000-8000-000000000001"
	deletedID   = "018f0000-0000-7000-8000-000000000002"
	owner       = `["tenant","owner"]`
	message     = `{"schema":"2.0","header":{"tenant_key":"tenant","event_id":"delivery","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"owner"}},"message":{"message_id":"message","message_type":"text","content":"{\"text\":\"timetable\"}"}}}`
	liveText    = "timetable Monday"
	deletedText = "timetable withdrawn"
	secondID    = "018f0000-0000-7000-8000-000000000003"
	secondText  = "optional reminder"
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
	for _, event := range []struct{ id, key, text string }{{liveID, "live", liveText}, {deletedID, "withdrawn", deletedText}, {secondID, "optional", secondText}} {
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

	first := revocation{Event: deletedID, Object: digest([]byte(deletedText))}
	second := revocation{Event: secondID, Object: digest([]byte(secondText))}
	objects := []string{digest([]byte(liveText)), first.Object, second.Object}
	backup := makeSnapshot(t, source, snapshot{Task: task, Trace: action.ID, Generation: 1, RevocationFloor: 2}, objects)
	next := makeSnapshot(t, source, snapshot{Task: task, Trace: action.ID, Generation: 2, RevocationFloor: 3}, objects)
	// The newer revocation arrives through a separate fixture channel.
	revocations := filepath.Join(t.TempDir(), "revocations.json")
	check(t, os.WriteFile(revocations, []byte(`{"watermark":1}`), 0600))
	target := t.TempDir()
	if err := restoreFiles(ctx, backup, target, revocations, nil); !errors.Is(err, errStaleRevocation) {
		t.Fatalf("stale revocations allowed: %v", err)
	}
	if len(bind[[]os.DirEntry](t)(os.ReadDir(target))) != 0 {
		t.Fatal("restore opened target before revocation verification")
	}
	validRevocation := revocationFeed{Watermark: 2, Entries: []revocation{first}}
	check(t, os.WriteFile(revocations, bind[[]byte](t)(json.Marshal(validRevocation)), 0600))
	liveObject := "objects/" + digest([]byte(liveText))[7:]
	writeFixture(t, backup, liveObject, []byte("corrupt"))
	if err := restoreFiles(ctx, backup, target, revocations, nil); !errors.Is(err, errSnapshotDigest) {
		t.Fatalf("damaged snapshot object allowed: %v", err)
	}
	if len(bind[[]os.DirEntry](t)(os.ReadDir(target))) != 0 {
		t.Fatal("restore wrote target before digest verification")
	}
	writeFixture(t, backup, liveObject, []byte(liveText))
	// A fresh process only receives backup, revocation and empty destination paths.
	check(t, os.RemoveAll(source))
	check(t, restoreFiles(ctx, backup, target, revocations, nil))
	old := directoryDigests(t, target)
	if err := restoreFiles(ctx, next, target, revocations, nil); !errors.Is(err, errStaleRevocation) {
		t.Fatalf("second manifest accepted an obsolete feed: %v", err)
	}
	if got := directoryDigests(t, target); !maps.Equal(got, old) {
		t.Fatal("obsolete feed changed the published generation")
	}
	newFeed := filepath.Join(t.TempDir(), "revocations.json")
	writeFixture(t, filepath.Dir(newFeed), filepath.Base(newFeed), bind[[]byte](t)(json.Marshal(
		revocationFeed{Watermark: 3, Entries: []revocation{first, second}},
	)))

	for _, point := range []string{"after-copy", "before-revocation", "before-publish"} {
		t.Run(point, func(t *testing.T) {
			parent := t.TempDir()
			target := filepath.Join(parent, "visible")
			check(t, restoreFiles(t.Context(), backup, target, revocations, nil))
			old := directoryDigests(t, target)
			if old["objects/"+second.Object[7:]] != second.Object {
				t.Fatal("old generation should contain the second object")
			}
			output, err := child(t, "restore-crash", next, target, newFeed, point).CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL ||
				!strings.Contains(string(output), "interrupt "+point+"\n") {
				t.Fatalf("missing interruption at %s: %v\n%s", point, err, output)
			}
			if got := directoryDigests(t, target); !maps.Equal(got, old) {
				t.Fatalf("interruption changed visible generation: %v", got)
			}
			output, err = child(t, "restore", next, target, newFeed).CombinedOutput()
			if err != nil {
				t.Fatalf("independent recovery failed: %v\n%s", err, output)
			}
			// Replaying an older generation backup with its own matching older revocation feed must never roll back a newer published watermark.
			publishedAfter := directoryDigests(t, target)
			if err := restoreFiles(t.Context(), backup, target, revocations, nil); !errors.Is(err, errStaleRevocation) {
				t.Fatalf("rollback to older published generation/watermark allowed: %v", err)
			}
			if got := directoryDigests(t, target); !maps.Equal(got, publishedAfter) {
				t.Fatal("rejected rollback mutated published target")
			}
			t.Logf("fresh recovery worker:\n%s", output)
		})
	}

	t.Run("concurrent-race-preserves-monotonic-watermark", func(t *testing.T) {
		raceTarget := filepath.Join(t.TempDir(), "active")
		gen1Ready := make(chan struct{})
		releaseGen1 := make(chan struct{})
		gen1ErrCh := make(chan error, 1)
		go func() {
			gen1ErrCh <- restoreFiles(t.Context(), backup, raceTarget, revocations, func(point string) {
				if point == "before-publish" {
					close(gen1Ready)
					<-releaseGen1
				}
			})
		}()
		<-gen1Ready
		if err := restoreFiles(t.Context(), next, raceTarget, newFeed, nil); err != nil {
			close(releaseGen1)
			t.Fatalf("concurrent gen2 publish failed: %v", err)
		}
		publishedGen2 := directoryDigests(t, raceTarget)
		close(releaseGen1)
		if err := <-gen1ErrCh; !errors.Is(err, errStaleRevocation) {
			t.Fatalf("stale concurrent gen1 publish was not rejected under lock: %v", err)
		}
		if got := directoryDigests(t, raceTarget); !maps.Equal(got, publishedGen2) {
			t.Fatal("stale concurrent gen1 publish mutated published gen2 target")
		}
	})

}

type snapshot struct {
	Task, Trace                 string
	Generation, RevocationFloor int
	Files                       map[string]string
}

type revocationFeed struct {
	Watermark int          `json:"watermark"`
	Entries   []revocation `json:"entries"`
}

type revocation struct {
	Event  string `json:"event"`
	Object string `json:"object"`
}

var snapshotDBs = []string{"axis", "inbox", "strata", "lens", "provider"}

func makeSnapshot(t *testing.T, source string, m snapshot, objects []string) string {
	t.Helper()
	backup := t.TempDir()
	m.Files = make(map[string]string)
	names := slices.Clone(snapshotDBs)
	for _, id := range objects {
		names = append(names, "objects/"+strings.TrimPrefix(id, "sha256:"))
	}
	for _, name := range names {
		data := bind[[]byte](t)(os.ReadFile(filepath.Join(source, name)))
		m.Files[name] = digest(data)
		writeFixture(t, backup, name, data)
	}
	writeFixture(t, backup, "manifest.json", bind[[]byte](t)(json.Marshal(m)))
	return backup
}

func directoryDigests(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	check(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name := bind[string](t)(filepath.Rel(root, path))
		files[name] = digest(bind[[]byte](t)(os.ReadFile(path)))
		return nil
	}))
	return files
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

type publishedState struct {
	Generation          int `json:"generation"`
	RevocationWatermark int `json:"revocation_watermark"`
}

var (
	errStaleRevocation = errors.New("revocation feed missing required watermark")
	errSnapshotDigest  = errors.New("snapshot checksum mismatch")
)

func checkPublishedWatermark(target string, m snapshot, feed revocationFeed) error {
	var cur publishedState
	err := readJSON(filepath.Join(target, "published.json"), &cur)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.Generation < cur.Generation || feed.Watermark < cur.RevocationWatermark {
		return errStaleRevocation
	}
	return nil
}

// restoreFiles publishes a complete fixture directory on the same filesystem.
func restoreFiles(ctx context.Context, backup, target, revocations string, interrupt func(string)) error {
	var m snapshot
	if err := readJSON(filepath.Join(backup, "manifest.json"), &m); err != nil {
		return err
	}
	if m.Generation <= 0 || m.RevocationFloor <= 0 || m.Task == "" || m.Trace == "" {
		return errors.New("invalid drill manifest")
	}
	for _, name := range snapshotDBs {
		if m.Files[name] == "" {
			return fmt.Errorf("missing snapshot database %s", name)
		}
	}
	var feed revocationFeed
	if err := readJSON(revocations, &feed); err != nil {
		return err
	}
	if feed.Watermark < m.RevocationFloor {
		return errStaleRevocation
	}
	if err := checkPublishedWatermark(target, m, feed); err != nil {
		return err
	}
	parent := filepath.Dir(target)
	private, err := os.MkdirTemp(parent, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(private)
	stage := filepath.Join(private, "snapshot")
	if err := os.MkdirAll(filepath.Join(stage, "objects"), 0700); err != nil {
		return err
	}
	for name := range m.Files {
		if !slices.Contains(snapshotDBs, name) {
			hash, ok := strings.CutPrefix(name, "objects/")
			if !ok || !validFixtureHash(hash) || m.Files[name] != "sha256:"+hash {
				return fmt.Errorf("invalid fixture object path %q", name)
			}
		}
		data, err := os.ReadFile(filepath.Join(backup, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, name), data, 0600); err != nil {
			return err
		}
	}
	if interrupt != nil {
		interrupt("after-copy")
	}
	for name, want := range m.Files {
		if err := verifyDigest(stage, name, want); err != nil {
			return err
		}
	}
	if interrupt != nil {
		interrupt("before-revocation")
	}
	if err := applyRevocations(ctx, stage, feed); err != nil {
		return err
	}
	if err := verifyAndSync(ctx, stage, m, feed); err != nil {
		return err
	}
	pubMeta, err := json.Marshal(publishedState{Generation: m.Generation, RevocationWatermark: feed.Watermark})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "published.json"), pubMeta, 0600); err != nil {
		return err
	}
	if err := errors.Join(syncPath(filepath.Join(stage, "published.json")), syncPath(stage), syncPath(private), syncPath(parent)); err != nil {
		return err
	}
	if interrupt != nil {
		interrupt("before-publish")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lockPath := filepath.Join(parent, "."+filepath.Base(target)+".publish.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lockFile.Close()
	if err := unix.Flock(int(lockFile.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(int(lockFile.Fd()), unix.LOCK_UN)
	if err := checkPublishedWatermark(target, m, feed); err != nil {
		return err
	}
	// Both rename endpoints are on the same filesystem. Exchange keeps the
	// old complete generation visible right up to the publication syscall.
	err = unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, target, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EEXIST) {
		err = unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, target, unix.RENAME_EXCHANGE)
	}
	if err != nil {
		return err
	}
	return errors.Join(syncPath(private), syncPath(parent))
}

func validFixtureHash(value string) bool {
	_, err := hex.DecodeString(value)
	return len(value) == 64 && err == nil
}

func verifyDigest(root, name, want string) error {
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		return err
	}
	if digest(data) != want {
		return fmt.Errorf("%w: %s", errSnapshotDigest, name)
	}
	return nil
}

func applyRevocations(ctx context.Context, target string, feed revocationFeed) (err error) {
	db, err := sql.Open("sqlite", filepath.Join(target, "strata"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, entry := range feed.Entries {
		hash, ok := strings.CutPrefix(entry.Object, "sha256:")
		if !ok || !validFixtureHash(hash) || entry.Event == "" {
			return errors.New("invalid fixture revocation")
		}
		for _, stmt := range []struct{ query, arg string }{
			{"DELETE FROM events WHERE space='local' AND id=?", entry.Event},
			{"DELETE FROM search WHERE space='local' AND id=?", entry.Event},
			{"DELETE FROM objects WHERE id=?", entry.Object},
		} {
			result, err := tx.ExecContext(ctx, stmt.query, stmt.arg)
			if err != nil {
				return err
			}
			if count, err := result.RowsAffected(); err != nil || count != 1 {
				return fmt.Errorf("revocation did not remove exactly one fixture row: %d (%v)", count, err)
			}
		}
		if err := os.Remove(filepath.Join(target, "objects", hash)); err != nil {
			return err
		}
	}
	for _, command := range []string{"rebuild", "integrity-check"} {
		if _, err := tx.ExecContext(ctx, "INSERT INTO search(search) VALUES(?)", command); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Remove free pages from this reconstructed fixture database.
	if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
		return err
	}
	// Consolidate the staged database so publication has no WAL dependency.
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		return err
	}
	if mode != "delete" {
		return fmt.Errorf("unexpected staged journal mode %q", mode)
	}
	return nil
}

func verifyAndSync(ctx context.Context, stage string, m snapshot, feed revocationFeed) error {
	expected := maps.Clone(m.Files)
	expected["strata"] = "" // Revocation intentionally changed this database.
	for _, entry := range feed.Entries {
		delete(expected, "objects/"+entry.Object[7:])
	}
	for _, name := range snapshotDBs {
		location := url.URL{Scheme: "file", Path: filepath.Join(stage, name), RawQuery: "mode=ro&immutable=1"}
		db, err := sql.Open("sqlite", location.String())
		if err != nil {
			return err
		}
		var integrity string
		err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity)
		if name == "strata" && err == nil && integrity == "ok" {
			err = verifyRevocations(ctx, db, feed)
		}
		if err := errors.Join(err, db.Close()); err != nil {
			return fmt.Errorf("verify %s: %w", name, err)
		}
		if integrity != "ok" {
			return fmt.Errorf("verify %s: %s", name, integrity)
		}
	}
	if err := filepath.WalkDir(stage, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(stage, path)
		if err != nil {
			return err
		}
		if name == "." || name == "objects" {
			return nil // Sync directories after their files.
		}
		want, ok := expected[name]
		if !ok || !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected staged entry %s", name)
		}
		delete(expected, name)
		if want != "" {
			if err := verifyDigest(stage, name, want); err != nil {
				return err
			}
		}
		return syncPath(path)
	}); err != nil {
		return err
	}
	if len(expected) != 0 {
		return fmt.Errorf("missing staged files: %v", expected)
	}
	return errors.Join(syncPath(filepath.Join(stage, "objects")), syncPath(stage))
}

func verifyRevocations(ctx context.Context, db *sql.DB, feed revocationFeed) error {
	for _, entry := range feed.Entries {
		var remaining int
		err := db.QueryRowContext(ctx, `
			SELECT (SELECT count(*) FROM events WHERE id=?)
			     + (SELECT count(*) FROM search WHERE id=?)
			     + (SELECT count(*) FROM objects WHERE id=?)`, entry.Event, entry.Event, entry.Object).Scan(&remaining)
		if err != nil {
			return err
		}
		if remaining != 0 {
			return fmt.Errorf("staged revocation incomplete for %s", entry.Event)
		}
	}
	var different int
	err := db.QueryRowContext(ctx, `
		SELECT (SELECT count(*) FROM (SELECT space,id,text FROM events EXCEPT SELECT space,id,text FROM search))
		     + (SELECT count(*) FROM (SELECT space,id,text FROM search EXCEPT SELECT space,id,text FROM events))
		     + abs((SELECT count(*) FROM events) - (SELECT count(*) FROM search))`).Scan(&different)
	if err != nil {
		return err
	}
	if different != 0 {
		return errors.New("staged search differs from events")
	}
	return nil
}

func syncPath(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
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
	check(t, restoreFiles(ctx, backup, target, revocations, nil))
	path := func(name string) string { return filepath.Join(target, name) }
	var m snapshot
	check(t, readJSON(filepath.Join(backup, "manifest.json"), &m))
	ledger := bind[*axis.Ledger](t)(axis.Open(path("axis")))
	defer ledger.Close()
	provider := bind[*vessel.Local](t)(vessel.Open(path("provider"), "publish"))
	defer provider.Close()
	archive := bind[*strata.Store](t)(strata.Open(path("strata"), path("objects"), "user"))
	defer archive.Close()
	inbox := bind[*feishu.Inbox](t)(feishu.Open(path("inbox"), 1))
	defer inbox.Close()
	traces := bind[*lens.Store](t)(lens.Open(path("lens")))
	defer traces.Close()

	var feed revocationFeed
	check(t, readJSON(revocations, &feed))
	for _, entry := range feed.Entries {
		if _, err := archive.Get(ctx, "local", entry.Event); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("withdrawn event readable: %v", err)
		}
		if _, err := archive.Status(ctx, entry.Object); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("withdrawn object receipt readable: %v", err)
		}
		if _, err := os.Stat(path("objects/" + entry.Object[7:])); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("withdrawn object restored: %v", err)
		}
	}
	data := bind[[]byte](t)(os.ReadFile(path("strata")))
	for _, text := range []string{deletedText, secondText} {
		for _, entry := range feed.Entries {
			if entry.Object == digest([]byte(text)) && strings.Contains(string(data), text) {
				t.Fatal("withdrawn fixture text remains in restored database bytes")
			}
		}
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
