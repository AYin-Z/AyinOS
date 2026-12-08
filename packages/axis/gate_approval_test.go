package axis

import (
	"errors"
	"testing"
	"time"
)

func TestGateApprovalAtomicRejectAndReplay(t *testing.T) {
	ctx := t.Context()
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	grant(t, k, "owner", "project", "write", 3)
	in := startInput("gate-run", "single_agent")
	in.Plan.Single.RequireGate = true
	must(t, k.StartOrchestratedRun(ctx, in))
	stepEvent(t, k, in.ID, true)
	a := GateApproval{ID: "approval", Run: in.ID, Digest: ArtifactDigest("action"), Level: "L2", Title: "action", Host: "example.test", Path: "/action", Rollback: "restore", Expires: k.clock.Now().Add(time.Hour)}
	must(t, k.RegisterGateApproval(ctx, a))
	var step string
	var epoch, revision int64
	must(t, k.db.QueryRow("SELECT step,revision,writer_epoch FROM l2_approvals WHERE id=?", a.ID).Scan(&step, &revision, &epoch))
	if step != "gate-run-turn-1" || revision != 2 || epoch != 1 {
		t.Fatal(step, revision, epoch)
	}
	d := GateApprovalDecision{ID: a.ID, Digest: a.Digest, Decision: "reject", DeliveryID: "unique-message-event", Actor: AuthenticatedIdentity("owner", "human")}
	apply := func(d GateApprovalDecision) error {
		return k.DecideGateApproval(ctx, d, func(run string, _ int64, commit func() error) error {
			if run != in.ID {
				t.Fatalf("wrong target %s", run)
			}
			return commit()
		})
	}
	_, err := k.db.Exec(`CREATE TRIGGER simulate_receipt_failure BEFORE INSERT ON blackboard_entries
    WHEN new.kind='gate_receipt' BEGIN SELECT RAISE(ABORT,'receipt disk failure'); END`)
	must(t, err)
	if err := apply(d); err == nil {
		t.Fatal("reported success without a receipt")
	}
	if run := snapshot(t, k, in.ID); run.State != "waiting_gate" || run.CheckpointSeq != 2 {
		t.Fatal("lost gate after failed receipt", run)
	}
	pending, err := k.PendingGateApprovals(ctx, in.ID)
	must(t, err)
	if len(pending) != 1 {
		t.Fatal("decision was applied without receipt")
	}
	_, err = k.db.Exec("DROP TRIGGER simulate_receipt_failure")
	must(t, err)
	must(t, apply(d))
	must(t, apply(d))
	other := d
	other.DeliveryID = "different-event"
	if err := apply(other); !errors.Is(err, ErrTransition) {
		t.Fatal("another delivery reconciled", err)
	}
	if run := snapshot(t, k, in.ID); run.State != "failed" || run.CheckpointSeq != 3 {
		t.Fatal(run)
	}
	var n int
	must(t, k.db.QueryRow(`SELECT count(*) FROM l2_approvals a JOIN blackboard_entries b ON b.ref_id=a.receipt WHERE a.id=? AND a.decision='reject' AND a.applied_at_ms IS NOT NULL AND b.kind='gate_receipt'`, a.ID).Scan(&n))
	if n != 1 {
		t.Fatal("expected exactly one applied receipt", n)
	}
}
