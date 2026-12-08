package web_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ayinos/feishu"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

func TestProjectAndCloudDisclosure(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	archive, err := strata.Open(filepath.Join(dir, "archive"), filepath.Join(dir, "objects"), "user")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	const privateMarker = "test-only note"
	const personalID = "018f0000-0000-7000-8000-000000000011"
	const projectID = "018f0000-0000-7000-8000-000000000012"
	const mislabeledID = "018f0000-0000-7000-8000-000000000013"
	const publicID = "018f0000-0000-7000-8000-000000000014"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := now.Format(time.RFC3339)
	put := func(space, id, tier, instance, revision, corrects, text string) {
		t.Helper()
		e := strata.Envelope{SchemaVersion: "1.0", SpaceID: space, EventID: id, EventType: "env.user.note",
			Source: strata.Source{Instance: instance, Key: "Atlas", Version: revision}, CorrectsVersion: corrects,
			OccurredAt: at, ReceivedAt: at, CommittedAt: at, PrivacyTier: tier, Modality: "text", Blobs: []strata.Blob{}}
		if err := archive.Put(ctx, e, text); err != nil {
			t.Fatal(err)
		}
	}
	put("personal", personalID, "private", "personal-source", "1", "", "Alex Atlas "+privateMarker)
	put("project-atlas", projectID, "project", "project-source", "1", "", "Alex Atlas project schedule")
	put("personal", mislabeledID, "public", "personal-source", "2", "1", "Alex Atlas "+privateMarker)
	put("personal", publicID, "public", "public-source", "1", "", "public schedule")
	group := feishu.GroupBinding{App: "project-app", Tenant: "tenant", Chat: "atlas-chat", Space: "project-atlas"}
	path := filepath.Join(dir, "inbox")
	inbox, err := feishu.OpenProject(path, 3, group)
	if err != nil {
		t.Fatal(err)
	}
	defer inbox.Close()
	if _, err := feishu.Open(path, 3); !errors.Is(err, feishu.ErrScope) {
		t.Fatalf("project store accepted personal route: %v", err)
	}
	raw := `{"schema":"2.0","header":{"tenant_key":"tenant","app_id":"project-app","event_id":"d1","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"owner"}},"message":{"chat_id":"atlas-chat","message_id":"m1","message_type":"text","content":"{\"text\":\"Alex Atlas\",\"space\":\"personal\"}"}}}`
	for _, replacement := range []struct{ from, to string }{{"atlas-chat", "unbound"}, {"project-app", "personal-app"}, {"tenant", "other"}} {
		if _, err := inbox.Receive(ctx, []byte(strings.Replace(raw, replacement.from, replacement.to, 1)), now); !errors.Is(err, feishu.ErrScope) {
			t.Fatalf("wrong route accepted: %v", err)
		}
	}
	ack, err := inbox.Receive(ctx, []byte(raw), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := inbox.Book(ctx, ack, nil); !errors.Is(err, feishu.ErrScope) {
		t.Fatalf("project reached personal task ledger: %v", err)
	}
	ids, err := web.ProjectSearch(ctx, inbox, ack, archive)
	if err != nil || len(ids) != 1 || ids[0] != projectID {
		t.Fatalf("search escaped project: %v %v", ids, err)
	}
	body, err := web.ProjectReply(ctx, inbox, ack, archive, ids)
	if err != nil || !bytes.Contains(body, []byte("project schedule")) || bytes.Contains(body, []byte(privateMarker)) {
		t.Fatalf("invalid project card: %s %v", body, err)
	}
	if body, err := web.ProjectReply(ctx, inbox, ack, archive, []string{projectID, personalID}); body != nil || !errors.Is(err, strata.ErrProjection) {
		t.Fatalf("mixed card was partially emitted: %s %v", body, err)
	}
	for _, id := range []string{personalID, mislabeledID} {
		if body, err := vessel.CloudRequest(ctx, archive, "personal", []string{publicID, id}); body != nil || !errors.Is(err, strata.ErrProjection) {
			t.Fatalf("private reference reached cloud request: %s %v", body, err)
		}
	}
	if body, err := vessel.CloudRequest(ctx, archive, "personal", []string{publicID}); err != nil || !bytes.Contains(body, []byte("public schedule")) {
		t.Fatalf("public request rejected: %s %v", body, err)
	}
	if _, err := archive.ProjectProjection(group.Space).Search(ctx, privateMarker+` "`); !errors.Is(err, strata.ErrProjection) || strings.Contains(err.Error(), privateMarker) {
		t.Fatalf("search error was not reduced to a fixed diagnostic: %v", err)
	}
}
