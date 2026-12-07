package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"ayinos/axis"
	"ayinos/strata"
)

func TestProductionConformance(t *testing.T) {
	data, err := os.ReadFile("cases.json")
	require(t, err)
	var cases []Case
	require(t, json.Unmarshal(data, &cases))
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			var got string
			switch c.Kind {
			case "submission":
				got = submit(t, c)
			case "correction":
				got = correct(t, c)
			case "receipt":
				got = verifyReceipt(t, c)
			case "watermark":
				t.Skip("restore watermark has reference vectors and a separate resilience drill; no production restore API")
			default:
				t.Fatalf("missing production adapter for %s", c.Kind)
			}
			if got != c.Expected || got != classify(c) {
				t.Fatalf("production = %q, fixture = %q, reference = %q", got, c.Expected, classify(c))
			}
		})
	}
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func submit(t *testing.T, c Case) string {
	ctx := t.Context()
	ledger, err := axis.Open(filepath.Join(t.TempDir(), "axis"))
	require(t, err)
	t.Cleanup(func() { require(t, ledger.Close()) })
	require(t, ledger.InitBudget(ctx, 4))
	action := axis.Action{Key: "business-key", Principal: "worker", ActorType: "agent",
		Source: "fixture", Authorization: "grant", Policy: "v1", Level: "L1", Amount: 1}
	var old axis.Action
	if c.Existing != "" {
		action.Hash = c.Existing
		old, err = ledger.Prepare(ctx, action)
		require(t, err)
	}
	action.Hash = c.Incoming
	got, err := ledger.Prepare(ctx, action)
	switch {
	case errors.Is(err, axis.ErrConflict):
		stored, err := ledger.Get(ctx, action.Key)
		require(t, err)
		if stored != old {
			t.Fatal("conflict mutated the original action")
		}
		return "conflict"
	case err != nil:
		t.Fatal(err)
	case old.ID != "" && got == old:
		return "reused"
	case old.ID == "" && got.ID != "" && got.Hash == c.Incoming:
		stored, err := ledger.Get(ctx, action.Key)
		require(t, err)
		if stored == got {
			return "created"
		}
	}
	t.Fatalf("unexpected action after submission: %+v (previously %+v)", got, old)
	return ""
}

func openStore(t *testing.T) (*strata.Store, string) {
	t.Helper()
	root := t.TempDir()
	store, err := strata.Open(filepath.Join(root, "strata"), filepath.Join(root, "objects"), "user")
	require(t, err)
	t.Cleanup(func() { require(t, store.Close()) })
	return store, root
}

func envelope(number int, version string) strata.Envelope {
	const stamp = "2026-01-01T00:00:00Z"
	return strata.Envelope{
		SchemaVersion: "1.0", SpaceID: "local", EventID: fmt.Sprintf("018f0000-0000-7000-8000-%012x", number),
		EventType: "env.user.note", Source: strata.Source{Instance: "fixture", Key: "note", Version: version},
		OccurredAt: stamp, ReceivedAt: stamp, CommittedAt: stamp, PrivacyTier: "private",
		Modality: "text", Blobs: []strata.Blob{},
	}
}

func correct(t *testing.T, c Case) string {
	ctx := t.Context()
	store, _ := openStore(t)
	for i, version := range c.Versions {
		require(t, store.Put(ctx, envelope(i+1, version), version))
	}
	incoming := envelope(len(c.Versions)+1, "correction")
	incoming.CorrectsVersion = c.Target
	err := store.Put(ctx, incoming, "corrected")
	versions, queryErr := store.Versions(ctx, "local", "fixture", 0, "note")
	require(t, queryErr)
	switch {
	case err == nil:
		got, err := store.Get(ctx, incoming.SpaceID, incoming.EventID)
		require(t, err)
		if got.Envelope.CorrectsVersion != c.Target || len(versions) != len(c.Versions)+1 {
			t.Fatalf("correction was not appended: %+v", got)
		}
		for i, version := range c.Versions {
			original := envelope(i+1, version)
			got, err := store.Get(ctx, original.SpaceID, original.EventID)
			require(t, err)
			if got.Envelope.Source.Version != version || got.Text != version {
				t.Fatalf("correction changed the original: %+v", got)
			}
		}
		return "appended"
	case err.Error() == "correction target missing" && len(versions) == len(c.Versions):
		return "unknown_target"
	default:
		t.Fatal(err)
		return ""
	}
}

func verifyReceipt(t *testing.T, c Case) string {
	ctx := t.Context()
	store, root := openStore(t)
	data := []byte("synthetic original")
	id := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	require(t, store.Reference(ctx, id))
	if c.Bytes {
		require(t, store.VerifyBytes(ctx, id, data))
	}
	if c.Local {
		require(t, store.PutOriginal(ctx, id, data))
	}
	if c.Level == "independent_replica_verified" && c.Local {
		replicaDir := t.TempDir()
		replica := filepath.Join(replicaDir, "copy")
		require(t, os.WriteFile(replica, data, 0600))
		require(t, store.RegisterStorageTarget(ctx, filepath.Join(root, "objects"), "local"))
		domain := "local"
		if c.Independent {
			domain = "independent"
		}
		require(t, store.RegisterStorageTarget(ctx, replicaDir, domain))
		require(t, store.VerifyReplica(ctx, id, replica, "local", "independent"))
	}
	current, err := store.Status(ctx, id)
	require(t, err)
	claimed := current
	claimed.Receipt = c.Level
	incoming := envelope(1, "v1")
	incoming.Blobs = []strata.Blob{claimed}
	err = store.Put(ctx, incoming, "note with object")
	if err == nil {
		return current.Receipt
	}
	if err.Error() == "receipt lacks evidence" && current.Receipt != c.Level {
		return "insufficient_evidence"
	}
	t.Fatal(err)
	return ""
}
