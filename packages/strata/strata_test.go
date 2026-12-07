package strata

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordsAndReceipts(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "user.db"), filepath.Join(dir, "objects"), "user")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := []byte("synthetic original")
	id := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	if err = s.Reference(ctx, id); err != nil {
		t.Fatal(err)
	}
	b, err := s.Status(ctx, id)
	if err != nil || b.Receipt != "reference_received" {
		t.Fatalf("reference: %+v %v", b, err)
	}
	if err = s.VerifyBytes(ctx, id, data); err != nil {
		t.Fatal(err)
	}
	b, err = s.Status(ctx, id)
	if err != nil || b.Receipt != "bytes_verified" {
		t.Fatalf("verified: %+v %v", b, err)
	}
	if err = s.PutOriginal(ctx, id, data); err != nil {
		t.Fatal(err)
	}
	b, err = s.Status(ctx, id)
	if err != nil || b.Receipt != "local_durable" {
		t.Fatalf("durable: %+v %v", b, err)
	}
	local := filepath.Join(dir, "objects", id[7:])
	if err = s.VerifyReplica(ctx, id, local, "local", "remote"); err == nil {
		t.Fatal("local original accepted as independent replica")
	}
	replica := filepath.Join(dir, "replica")
	if err = os.WriteFile(replica, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.VerifyReplica(ctx, id, replica, "local", "remote"); err != nil {
		t.Fatal(err)
	}
	b, err = s.Status(ctx, id)
	if err != nil || b.Receipt != "local_durable" || len(b.Replicas) != 1 || b.Replicas[0].FailureDomain != unknownFailureDomain {
		t.Fatalf("replica: %+v %v", b, err)
	}
	e := Envelope{SchemaVersion: "1.0", SpaceID: "test", EventID: "018f0000-0000-7000-8000-000000000001", EventType: "env.user.message", Source: Source{Instance: "test", Key: "key", Version: "1"}, OccurredAt: "2026-01-01T00:00:00Z", ReceivedAt: "2026-01-01T00:00:00Z", CommittedAt: "2026-01-01T00:00:00Z", PrivacyTier: "private", Modality: "text", Blobs: []Blob{b}}
	if err = s.Put(ctx, e, "original text"); err != nil {
		t.Fatal(err)
	}
	e.EventID = "018f0000-0000-7000-8000-000000000002"
	e.Source.Version = "2"
	e.CorrectsVersion = "1"
	if err = s.Put(ctx, e, "corrected text"); err != nil {
		t.Fatal(err)
	}
	versions, err := s.Versions(ctx, "test", "test", 0, "key")
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions: %v %v", versions, err)
	}
	found, err := s.Search(ctx, "test", "corrected", 10)
	if err != nil || len(found) != 1 || found[0].Envelope.CorrectsVersion != "1" {
		t.Fatalf("search: %v %v", found, err)
	}
	if err = os.Remove(filepath.Join(dir, "objects", id[7:])); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Status(ctx, id); err == nil {
		t.Fatal("missing original reported as durable")
	}
}
