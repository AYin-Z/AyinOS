package web_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

func TestOfflineBusinessLoop(t *testing.T) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	raw := `{"schema":"2.0","header":{"tenant_key":"tenant","event_id":"delivery1","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"owner"}},"message":{"message_id":"message1","message_type":"text","content":"{\"text\":\"timetable\"}"}}}`
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	inbox, err := feishu.Open(path("inbox"), 1)
	check(err)
	ack, err := inbox.Receive(ctx, []byte(raw), now)
	check(err)
	check(inbox.Close())
	inbox, err = feishu.Open(path("inbox"), 1)
	check(err)
	defer inbox.Close()
	alias := strings.Replace(raw, "delivery1", "delivery2", 1)
	for _, delivery := range []string{raw, alias} {
		replay, err := inbox.Receive(ctx, []byte(delivery), now)
		check(err)
		if replay != ack {
			t.Fatal("unstable ACK")
		}
	}
	conflict := strings.Replace(alias, "message1", "message2", 1)
	if _, err = inbox.Receive(ctx, []byte(conflict), now); !errors.Is(err, feishu.ErrConflict) {
		t.Fatalf("delivery reuse: %v", err)
	}
	next := strings.Replace(conflict, "delivery2", "delivery3", 1)
	overflow, err := inbox.Receive(ctx, []byte(next), now)
	check(err)
	if !ack.ReplyReserved || overflow.ReplyReserved {
		t.Fatal("monthly reply limit not enforced")
	}
	fresh := strings.NewReplacer("delivery3", "delivery4", "message2", "message3").Replace(next)
	renewed, err := inbox.Receive(ctx, []byte(fresh), now.AddDate(0, 1, 0))
	check(err)
	if !renewed.ReplyReserved {
		t.Fatal("new month has no reply budget")
	}

	ledger, err := axis.Open(path("axis"))
	check(err)
	defer ledger.Close()
	check(ledger.InitBudget(ctx, 8))
	task, query, err := inbox.Book(ctx, ack, ledger)
	check(err)
	replay, _, err := inbox.Book(ctx, ack, ledger)
	check(err)
	if task != replay {
		t.Fatal("duplicate task")
	}
	run := task + "-run"
	actionKey := task + "-publish"
	delivery := task + "-delivery:" + actionKey
	worker := axis.AuthenticatedIdentity("local-worker", "agent")
	reviewer := axis.AuthenticatedIdentity("independent-reviewer", "human")
	gateTarget, err := ledger.StartGatedRun(ctx, task, run, 1, axis.ArtifactDigest(delivery), worker)
	check(err)
	check(ledger.MarkRunStarted(ctx, run))
	archive, err := strata.Open(path("strata"), path("objects"), "user")
	check(err)
	defer archive.Close()
	original := []byte("timetable Monday")
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(original))
	check(archive.PutOriginal(ctx, digest, original))
	blob, err := archive.Status(ctx, digest)
	check(err)
	stamp := now.Format(time.RFC3339)
	source := strata.Envelope{SchemaVersion: "1.0", SpaceID: "local", EventID: "018f0000-0000-7000-8000-000000000001", EventType: "env.user.note", Source: strata.Source{Instance: "fixture", Key: "timetable", Version: "revision-one"}, OccurredAt: stamp, ReceivedAt: stamp, CommittedAt: stamp, PrivacyTier: "public", Modality: "text", Blobs: []strata.Blob{blob}}
	check(archive.Put(ctx, source, string(original)))
	source.EventID = "018f0000-0000-7000-8000-000000000002"
	source.CorrectsVersion = source.Source.Version
	source.Source.Version = "revision-two"
	check(archive.Put(ctx, source, "timetable Tuesday"))
	traces, err := lens.Open(path("lens"))
	check(err)
	check(traces.Close())
	owner := `["tenant","owner"]` // simulated trusted fixture identity, separate from message text
	lookup := vessel.NewLookup(archive, run, "local", query, source.EventID)
	routine, err := ledger.Prepare(ctx, axis.Action{Key: lookup.Key(), Hash: lookup.Intent(), Run: run, Principal: "local-worker", ActorType: "agent", Source: "offline", Authorization: "local-search", Policy: "v1", Level: "L1"})
	check(err)
	policy := axis.ApprovalPolicy{Version: "v1", Owner: owner, Routine: map[string]map[string]bool{"local-worker": {lookup.Intent(): true}}}
	check(ledger.ApplyPolicy(ctx, routine.Key, policy, axis.Identity{}))
	lookupRes, err := ledger.DispatchWithResult(ctx, routine.Key, 0, routine.Authorization, lookup)
	check(err)
	if lookupRes.Status != axis.Confirmed || lookupRes.Receipt == "" {
		t.Fatalf("unexpected lookup dispatch result: %+v", lookupRes)
	}
	action, err := web.PrepareReference(ctx, ledger, archive, traces, routine.Key, axis.Action{Key: actionKey, Run: run, Principal: owner, ActorType: "human", Source: "offline", Authorization: "local-receipt", Policy: "v1", Level: "L2", Amount: 1})
	check(err)
	stored, err := ledger.Get(ctx, action.Key)
	check(err)
	binding, err := ledger.GetReferenceBinding(ctx, action.ID)
	check(err)
	if stored.ID != action.ID || binding.QueryActionID != routine.ID || binding.Digest != action.Hash {
		t.Fatalf("unbound action after Lens write failure: action=%+v binding=%+v", stored, binding)
	}
	retry, err := web.PrepareReference(ctx, ledger, archive, traces, routine.Key, action)
	check(err)
	if retry.ID != action.ID {
		t.Fatalf("retry created a second action: %q, want %q", retry.ID, action.ID)
	}
	provider, err := vessel.Open(path("receipts"), action.Key)
	check(err)
	defer provider.Close()
	if _, err = provider.Execute(ctx, "other"); err == nil {
		t.Fatal("unscoped execution")
	}
	unapprovedRes, err := ledger.DispatchWithResult(ctx, action.Key, 0, action.Authorization, provider)
	check(err)
	if unapprovedRes.Status != axis.NotClaimed || unapprovedRes.Receipt != "" {
		t.Fatalf("premature dispatch result: %+v", unapprovedRes)
	}
	for _, stage := range []string{"review", "test", "build", "publish"} {
		check(ledger.PassRunGate(ctx, gateTarget, stage, reviewer))
	}

	if err = ledger.ApplyPolicy(ctx, action.Key, policy, axis.AuthenticatedIdentity("other", "human")); err == nil {
		t.Fatal("unauthorized decision")
	}
	check(ledger.ApplyPolicy(ctx, action.Key, policy, axis.AuthenticatedIdentity(owner, "human")))
	pubRes, err := ledger.DispatchWithResult(ctx, action.Key, 0, action.Authorization, provider)
	check(err)
	if pubRes.Status != axis.Confirmed || pubRes.Receipt == "" {
		t.Fatalf("publish dispatch failed to confirm receipt: %+v", pubRes)
	}
	receipt := pubRes.Receipt
	actual := int64(1)
	// Missing the final verify gate must block delivery and prevent acceptance on the real business entry.
	if err = ledger.CompleteRun(ctx, run, "succeeded", delivery, &actual); !errors.Is(err, axis.ErrGateEvidence) {
		t.Fatalf("completed gated run with missing verify gate: %v", err)
	}
	if err = ledger.Accept(ctx, task, delivery, axis.AuthenticatedIdentity(owner, "human")); err == nil {
		t.Fatal("accepted task before gated delivery existed")
	}
	check(ledger.PassRunGate(ctx, gateTarget, "verify", reviewer))
	check(ledger.CompleteRun(ctx, run, "succeeded", delivery, &actual))
	if err = ledger.Accept(ctx, task, delivery, axis.AuthenticatedIdentity(owner, "service")); err == nil {
		t.Fatal("unsigned acceptance")
	}
	check(ledger.Accept(ctx, task, delivery, axis.AuthenticatedIdentity(owner, "human")))
	traces, err = lens.Open(path("lens"))
	check(err)
	check(web.ReplayReferenceTrace(ctx, ledger, traces, action.ID))
	check(web.ReplayReferenceTrace(ctx, ledger, traces, action.ID))
	trace, err := traces.Get(ctx, action.ID)
	check(err)
	if trace.Reference != routine.ID || trace.Detail != "" {
		t.Fatalf("trace carried archive metadata: %+v", trace)
	}
	check(traces.Close())
	check(os.Remove(path("lens")))
	status, err := web.OpenStatus(path("axis"), nil, archive)
	check(err)
	defer status.Close()
	response := httptest.NewRecorder()
	status.ServeHTTP(response, httptest.NewRequest("GET", "/status?action="+action.Key, nil))
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	for _, value := range []string{"accepted", source.EventID, "revision-two", "owner", receipt} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("missing %q in status", value)
		}
	}
	// A private correction must also close the exit for a previously rendered reference.
	const marker = "SYNTHETIC_PRIVATE_CORRECTION"
	source.EventID = "018f0000-0000-7000-8000-000000000003"
	source.CorrectsVersion = source.Source.Version
	source.Source.Version = marker
	source.PrivacyTier = "private"
	check(archive.Put(ctx, source, marker))
	response = httptest.NewRecorder()
	status.ServeHTTP(response, httptest.NewRequest("GET", "/status?action="+action.Key, nil))
	if response.Code != 503 || strings.Contains(response.Body.String(), marker) || strings.Contains(response.Body.String(), "revision-two") {
		t.Fatalf("status exposed restricted lineage: %d %s", response.Code, response.Body.String())
	}
	if _, err = web.PrepareReference(ctx, ledger, archive, nil, routine.Key, action); !errors.Is(err, strata.ErrProjection) {
		t.Fatalf("restricted lineage reached reference preparation: %v", err)
	}

}
