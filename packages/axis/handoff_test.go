package axis

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestHandoffPersistsAndFencesWriters(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.CreateSession(ctx, "session", "old", 1); err != nil {
		t.Fatal(err)
	}
	h := Handoff{ID: "handoff", Session: "session", OldExecutor: "old", NewExecutor: "new", OldEpoch: 1, NewEpoch: 2}
	if err = l.BeginHandoff(ctx, h); err != nil {
		t.Fatal(err)
	}
	if err = l.CheckWriter(ctx, "session", "old", 1); !errors.Is(err, ErrTransition) {
		t.Fatalf("old writer: %v", err)
	}
	inv := Inventory{Actions: []InventoryItem{{Ref: "a", State: "unknown"}}, Processes: []InventoryItem{}, Files: []FileSnapshot{{Path: "file", Hash: "hash"}}}
	if err = l.InventoryHandoff(ctx, h.ID, inv); err != nil {
		t.Fatal(err)
	}
	if err = l.TakeOver(ctx, h.ID, inv, "takeover"); !errors.Is(err, ErrTransition) {
		t.Fatalf("premature takeover: %v", err)
	}
	if err = l.RevokeHandoff(ctx, h.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	changed := inv
	changed.Files = []FileSnapshot{{Path: "file", Hash: "changed"}}
	if err = l.TakeOver(ctx, h.ID, changed, "takeover"); !errors.Is(err, ErrTransition) {
		t.Fatalf("mismatched snapshot: %v", err)
	}
	if err = l.TakeOver(ctx, h.ID, inv, "takeover"); err != nil {
		t.Fatal(err)
	}
	if err = l.CheckWriter(ctx, "session", "new", 2); err != nil {
		t.Fatal(err)
	}
	if err = l.CheckWriter(ctx, "session", "old", 1); !errors.Is(err, ErrTransition) {
		t.Fatalf("old writer after takeover: %v", err)
	}
}
