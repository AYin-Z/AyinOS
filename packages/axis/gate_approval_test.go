package axis

import (
	"encoding/json"
	"errors"
	"strings"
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
	a := GateApproval{ID: "approval", Run: in.ID, StepID: "gate-run-turn-1", ExpectedWriterEpoch: 1, Digest: ArtifactDigest("action"), Level: "L2", Title: "action", Host: "example.test", Path: "/action", Rollback: "restore", Expires: k.clock.Now().Add(time.Hour)}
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

func TestGateApprovalRegistrationBindsOriginalStepAndEpoch(t *testing.T) {
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	ctx := t.Context()
	in := startInput("two-gates", "single_agent")
	in.Plan.Single.SoftPromptTurns = 1
	must(t, k.StartOrchestratedRun(ctx, in))
	advance := func() string {
		e := settleStep(t, k, in.ID, true, StepResult{Continue: true})
		must(t, k.ApplyStrategyEvent(ctx, in.ID, e))
		return e.SourceID
	}
	stepA := advance()
	epoch := snapshot(t, k, in.ID).WriterEpoch
	a := GateApproval{ID: "delayed", Run: in.ID, StepID: stepA, ExpectedWriterEpoch: epoch, Digest: ArtifactDigest("first intent"), Level: "L2", Host: "fixture.invalid", Path: "/fixture", Rollback: "restore", Expires: k.clock.Now().Add(time.Hour)}
	must(t, k.ApplyStrategyEvent(ctx, in.ID, StrategyEvent{Kind: GateDecided, SourceID: stepA + "/continue", Payload: json.RawMessage(`{"approved":true}`)}))
	stepB := advance()
	if stepA == stepB {
		t.Fatal(stepA)
	}
	if err := k.RegisterGateApproval(ctx, a); !errors.Is(err, ErrTransition) {
		t.Fatal("stale step", err)
	}
	a.StepID = stepB
	a.ExpectedWriterEpoch = snapshot(t, k, in.ID).WriterEpoch + 1
	if err := k.RegisterGateApproval(ctx, a); !errors.Is(err, ErrTransition) {
		t.Fatal("stale epoch", err)
	}
	a.ExpectedWriterEpoch = snapshot(t, k, in.ID).WriterEpoch
	must(t, k.RegisterGateApproval(ctx, a))
}
func TestMixedSpaceGateReceiptKeepsDecisionPrivate(t *testing.T) {
	ctx := t.Context()
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	grant(t, k, "owner", "project", "write", 3)
	grant(t, k, "owner", "project", "read_full", 3)
	grant(t, k, "reader", "project", "read_full", 3)
	must(t, k.CreateSpace(ctx, Space{ID: "foreign", Kind: "project", MaxEgressRank: 3}))
	in := startInput("mixed", "single_agent")
	in.Plan.Single.RequireGate = true
	must(t, k.StartOrchestratedRun(ctx, in))
	for _, id := range []string{"owner", "run:" + in.ID} {
		grant(t, k, id, "foreign", "read_full", 3)
	}
	must(t, k.RecordRunInput(ctx, in.ID, "foreign", 0))
	stepEvent(t, k, in.ID, true)
	a := GateApproval{ID: "mixed-approval", Run: in.ID, StepID: "mixed-turn-1", ExpectedWriterEpoch: 1, Digest: ArtifactDigest("private decision"), Level: "L2", Host: "fixture.invalid", Path: "/private", Rollback: "restore", Expires: k.clock.Now().Add(time.Hour)}
	must(t, k.RegisterGateApproval(ctx, a))
	must(t, k.DecideGateApproval(ctx, GateApprovalDecision{ID: a.ID, Digest: a.Digest, Decision: "approve", Actor: AuthenticatedIdentity("owner", "human")}, func(_ string, _ int64, commit func() error) error { return commit() }))
	var applied bool
	must(t, k.db.QueryRow("SELECT decision='approve' AND applied_at_ms IS NOT NULL AND digest=? FROM l2_approvals WHERE id=?", a.Digest, a.ID).Scan(&applied))
	if !applied || snapshot(t, k, in.ID).State != "succeeded" {
		t.Fatal("gate did not advance with its receipt")
	}
	entries, err := k.ListBlackboard(ctx, AuthenticatedIdentity("reader", "human"), "m", 3)
	must(t, err)
	for _, e := range entries {
		if e.Kind == "gate_receipt" {
			t.Fatal("receipt exposed", e)
		}
	}
}

func TestLegacyMixedSpaceApprovalMigration(t *testing.T) {
	ctx := t.Context()
	k := testKernel(t, KernelOptions{})
	orchestrationMatter(t, k)
	grant(t, k, "owner", "project", "write", 3)
	in := startInput("legacy", "single_agent")
	in.Plan.Single.RequireGate = true
	must(t, k.StartOrchestratedRun(ctx, in))
	stepEvent(t, k, in.ID, true)
	a := GateApproval{ID: "legacy-intent", Run: in.ID, StepID: "legacy-turn-1", ExpectedWriterEpoch: 1, Digest: ArtifactDigest("legacy"), Level: "L2", Host: "fixture.invalid", Path: "/private", Rollback: "restore", Expires: k.clock.Now().Add(time.Hour)}
	must(t, k.RegisterGateApproval(ctx, a))
	must(t, k.DecideGateApproval(ctx, GateApprovalDecision{ID: a.ID, Digest: a.Digest, Decision: "reject", Actor: AuthenticatedIdentity("owner", "human")}, func(_ string, _ int64, commit func() error) error { return commit() }))
	// Rebuild the exact pre-pass-2 schema and disclosure in this fixture. The
	// migration must retain the foreign key of the legacy receipt.
	must(t, k.CreateSpace(ctx, Space{ID: "foreign", Kind: "project", MaxEgressRank: 3}))
	tx, err := k.db.Begin()
	must(t, err)
	defer tx.Rollback()
	legacyDDL := strings.Replace(gateApprovalSchema, "(decision!='' OR receipt IS NULL)", "(decision='')=(receipt IS NULL)", 1)
	_, err = tx.Exec("ALTER TABLE l2_approvals RENAME TO fixture_current;" + legacyDDL + `
 INSERT INTO l2_approvals SELECT * FROM fixture_current;
 DROP TABLE fixture_current;
 INSERT INTO run_input_spaces VALUES('legacy','foreign');`)
	must(t, err)
	must(t, migrateGateApprovals(tx))
	var cleared bool
	must(t, tx.QueryRow(`SELECT a.digest=? AND a.decision='reject' AND b.summary='' FROM l2_approvals a JOIN blackboard_entries b ON b.ref_id=a.receipt WHERE a.id=?`, a.Digest, a.ID).Scan(&cleared))
	if !cleared {
		t.Fatal("legacy decision or cleared projection missing")
	}
	must(t, tx.Commit())
}
