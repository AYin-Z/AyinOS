package axis

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestGateOrderAndIndependentReviewPersist(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.PassGate(ctx, "task", "executor", "review", "executor"); !errors.Is(err, ErrSelfReview) {
		t.Fatalf("self review: %v", err)
	}
	if err := l.PassGate(ctx, "task", "executor", "test", "checker"); !errors.Is(err, ErrTransition) {
		t.Fatalf("out of order: %v", err)
	}
	if err := l.PassGate(ctx, "task", "executor", "review", "reviewer"); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, stage := range []string{"test", "build", "publish", "verify"} {
		if err := l.PassGate(ctx, "task", "executor", stage, "checker"); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM gates WHERE task=?`, "task").Scan(&count); err != nil || count != 5 {
		t.Fatalf("gates = %d, %v", count, err)
	}
}
