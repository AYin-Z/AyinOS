package axis

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const envoySpawn = "envoy_spawn"

// A Pi tool can act only for the current human-authorized coordinator lease.
// This check and the mutation share the Axis writer transaction.
type PiChatAttempt struct {
	Run, Step, Lease, Matter string
	Rank                     EgressRank
}

func (q PiChatAttempt) check(t transition) (HumanGrant, error) {
	g, ok := HumanGrantFrom(t.ctx)
	if !ok || g.Actor != AuthenticatedIdentity("owner", "human") || q.Rank > g.Rank {
		return g, ErrAccessDenied
	}
	var live bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM live_chat_leases c JOIN leases l ON c.lease=l.id JOIN steps s ON s.id=l.step_id JOIN v2_runs r ON r.id=s.run_id JOIN matters m ON m.id=r.matter_id WHERE l.id=? AND s.id=? AND s.adapter_kind='pi' AND l.state='running' AND l.owner_instance_id=? AND r.id=? AND r.state='running' AND r.writer_epoch=1 AND r.taint_egress_rank<=? AND m.id=? AND m.space_id=?)`, q.Lease, q.Step, t.k.instanceID, q.Run, q.Rank, q.Matter, g.SpaceID).Scan(&live)
	if err != nil {
		return g, err
	}
	if !live {
		return g, ErrAccessDenied
	}
	return g, requireGrant(t.ctx, t.tx, GrantKey{g.Actor.id, g.SpaceID, "read_full"}, q.Rank)
}

func (k *Kernel) WritePiNote(ctx context.Context, q PiChatAttempt, kind, summary, ref string) error {
	if (kind != "summary" && kind != "artifact") || strings.TrimSpace(summary) == "" {
		return ErrTransition
	}
	return k.orchestrationTx(ctx, func(t transition) error {
		g, err := q.check(t)
		if err != nil {
			return err
		}
		var exists bool
		if err := t.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM blackboard_entries WHERE ref_id=? AND producer_run_id=? AND matter_id=? AND space_id=? AND kind=? AND summary=? AND egress_rank=?)", ref, q.Run, q.Matter, g.SpaceID, kind, summary, q.Rank).Scan(&exists); err != nil || exists {
			return err
		}
		// The original human delegates this bounded note under the current
		// lease. Attribution stays with the producing run.
		return k.insertBlackboardTx(ctx, t.tx, g.Actor, BlackboardEntry{RefID: ref, MatterID: q.Matter, ProducerRunID: q.Run, SpaceID: g.SpaceID, Kind: kind, Summary: summary, EgressRank: q.Rank}, "", true)
	})
}

// Commit the parent checkpoint, child gate and digest-bound approval together.
// One gated write per chat step keeps retries and parent/child joins deterministic.
func (k *Kernel) SpawnPiChild(ctx context.Context, q PiChatAttempt, repo, goal string) (GateApproval, error) {
	var item GateApproval
	err := k.orchestrationTx(ctx, func(t transition) error {
		g, err := q.check(t)
		if err != nil {
			return err
		}
		src, ok := k.RepositorySource(repo)
		if !ok || src.SourceSpaceID != g.SpaceID || src.MinEgressRank > q.Rank || strings.TrimSpace(goal) == "" || len(goal) > 8192 {
			return ErrAccessDenied
		}
		child := "child-" + ArtifactDigest(q.Step)
		step := strategyStepID(child, 1)
		item = GateApproval{ID: "codex-" + ArtifactDigest(child), Run: child, StepID: step, ExpectedWriterEpoch: 1, Level: "L2", Host: "S1", Path: repo, Title: goal, Rollback: CodexRollback, Digest: CodexActionDigest(repo, goal, step, 1), Expires: k.clock.Now().Add(30 * time.Minute)}
		spawn := SpawnRun{ID: child, Strategy: "single_agent", Plan: RunPlan{Goal: goal, Single: SingleAgentConfig{Repository: repo, AdapterKind: "codex", Model: "local-gpu", RequireGate: true, DestClearance: &q.Rank}}}
		payload, err := json.Marshal(spawn)
		if err != nil {
			return err
		}
		if err = t.event(q.Run, StrategyEvent{Kind: envoySpawn, SourceID: q.Step, Payload: payload}, true); err != nil {
			return err
		}
		var existing bool
		if err = t.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM l2_approvals WHERE id=? AND digest=? AND decision='' AND expires_ms>?)", item.ID, item.Digest, k.clock.Now().UnixMilli()).Scan(&existing); err != nil || existing {
			return err
		}
		return k.registerGateApprovalTx(ctx, t.tx, item)
	})
	return item, err
}
