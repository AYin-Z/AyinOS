package axis

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	ChildCompleted = "child_completed"
	ChildFailed    = "child_failed"
	StepCompleted  = "step_completed"
	StepFailed     = "step_failed"
	JoinResolved   = "join_resolved"
	GateDecided    = "gate_decided"
	HumanOverride  = "human_override"
)

// Nil limits inherit the available root budget. A child reserves only its
// explicit subcap. Its reservation is carved out of its parent's reservation.
type BudgetReservation struct {
	MicroUSD int64 `json:"micro_usd"`
	Tokens   int64 `json:"tokens"`
}
type RunPlan struct {
	Goal          string             `json:"goal"`
	Scopes        []string           `json:"scopes"`
	ContextRefs   []string           `json:"context_refs"`
	MaxEgressRank *EgressRank        `json:"max_egress_rank"`
	Budget        *BudgetReservation `json:"budget"`
	Single        SingleAgentConfig  `json:"single"`
	DAG           DAGConfig          `json:"dag"`
}
type StartRunInput struct {
	LiveChat bool `json:"-"`
	RunInput
	Plan RunPlan `json:"plan"`
}
type SpawnRun struct {
	ID       string  `json:"id"`
	Strategy string  `json:"strategy"`
	Plan     RunPlan `json:"plan"`
}
type DispatchStep struct {
	ID            string     `json:"id"`
	AdapterKind   string     `json:"adapter_kind"`
	Goal          string     `json:"goal"`
	Model         string     `json:"model"`
	ReadOnly      bool       `json:"read_only"`
	ContextRefs   []string   `json:"context_refs"`
	DestClearance EgressRank `json:"dest_clearance"`
}
type JoinRuns struct {
	ID     string   `json:"id"`
	Mode   string   `json:"mode"`
	RunIDs []string `json:"run_i_ds"`
	Quorum int      `json:"quorum"`
}
type WriteBlackboard struct {
	Entry BlackboardEntry `json:"entry"`
}
type RouteMessage struct {
	Target  string `json:"target"`
	Message string `json:"message"`
}
type RequestGate struct {
	StepID string `json:"step_id,omitempty"`
	ID     string `json:"id"`
	Reason string `json:"reason"`
}
type RequestHandoff struct {
	Principal string `json:"principal"`
	Reason    string `json:"reason"`
}
type ChildResult struct {
	Canceled bool `json:"canceled"`
}
type GateDecision struct {
	FailureTail string `json:"failure_tail,omitempty"`
	Approved    bool   `json:"approved"`
}
type StepResult struct {
	Continue   bool `json:"continue"`
	NeedsWrite bool `json:"needs_write"`
}

// Stable (run, checkpoint, ordinal) keys let coordinators reconcile external
// deliveries after restart. LeaseID identifies the already reserved attempt.
type CommittedCommand struct {
	Command
	Checkpoint int64
	Ordinal    int
	LeaseID    string
}

func (k *Kernel) StrategyCommands(ctx context.Context, run string, after int64) ([]CommittedCommand, error) {
	var out []CommittedCommand
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT seq,ordinal,kind,args,coalesce(lease,'') FROM strategy_commands WHERE run=? AND seq>? ORDER BY seq,ordinal", run, after)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c CommittedCommand
			var args string
			if err := rows.Scan(&c.Checkpoint, &c.Ordinal, &c.Kind, &args, &c.LeaseID); err != nil {
				return err
			}
			c.Arguments = json.RawMessage(args)
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

func (k *Kernel) RegisterStrategy(s OrchestrationStrategy) error {
	if s == nil || s.Name() == "" {
		return ErrTransition
	}
	k.strategyMu.Lock()
	defer k.strategyMu.Unlock()
	if _, ok := k.strategies[s.Name()]; ok {
		return fmt.Errorf("%w: duplicate strategy %s", ErrTransition, s.Name())
	}
	k.strategies[s.Name()] = s
	return nil
}

type childNotice struct {
	parent string
	event  StrategyEvent
}

type transition struct {
	notices *[]childNotice
	k       *Kernel
	ctx     context.Context
	tx      *sql.Tx
}

func (k *Kernel) orchestrationTx(ctx context.Context, f func(transition) error) error {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	return k.orchestrationWithinDelivery(ctx, f)
}

func (k *Kernel) orchestrationWithinDelivery(ctx context.Context, f func(transition) error) error {
	k.writers.Lock()
	defer k.writers.Unlock()
	return k.submit(ctx, func(tx *sql.Tx) error {
		if grant, ok := ctx.Value(humanGrantKey{}).(HumanGrant); ok {
			if err := grant.check(ctx, tx); err != nil {
				return err
			}
		}
		var notices []childNotice
		t := transition{k: k, ctx: ctx, tx: tx, notices: &notices}
		if err := f(t); err != nil {
			return err
		}
		// A child may finish in Init. Notify only after the parent has committed
		// its own checkpoint and installed all joins in this transaction.
		for i := 0; i < len(notices); i++ {
			n := notices[i]
			if err := t.event(n.parent, n.event, true); err != nil {
				return err
			}
		}
		return nil
	})
}
func (k *Kernel) StartOrchestratedRun(ctx context.Context, in StartRunInput) error {
	return k.orchestrationTx(ctx, func(t transition) error { return t.start(in) })
}
func (t transition) strategy(name string, p RunPlan, rank EgressRank) (OrchestrationStrategy, error) {
	t.k.strategyMu.RLock()
	s := t.k.strategies[name]
	t.k.strategyMu.RUnlock()
	if s == nil {
		switch name {
		case "single_agent":
			s = SingleAgentStrategy{}
		case "supervisor_dag":
			s = SupervisorDAGStrategy{}
		}
	}
	if configured, ok := s.(interface {
		withPlan(RunPlan, EgressRank) OrchestrationStrategy
	}); ok {
		s = configured.withPlan(p, rank)
	}
	if s == nil {
		return nil, fmt.Errorf("unknown orchestration strategy %q", name)
	}
	return s, nil
}
func (t transition) start(in StartRunInput) error {
	if in.Plan.Single.AdapterKind == "pi" && (!in.LiveChat || in.Strategy != "single_agent" || !in.Plan.Single.ReadOnly || in.Plan.Single.RequireGate) {
		return ErrAccessDenied
	}

	var cap EgressRank
	var available BudgetReservation
	if err := t.tx.QueryRowContext(t.ctx, `SELECT max_egress_rank,budget_limit_microusd-budget_spent_microusd,token_limit-token_spent FROM matters WHERE id=? AND space_id!='system:legacy'`, in.MatterID).Scan(&cap, &available.MicroUSD, &available.Tokens); err != nil {
		return err
	}
	if in.ParentRunID != "" {
		var parentPlan string
		if err := t.tx.QueryRowContext(t.ctx, `SELECT ceiling,money,tokens,plan FROM strategy_runs WHERE run=?`, in.ParentRunID).Scan(&cap, &available.MicroUSD, &available.Tokens, &parentPlan); err != nil {
			return err
		}
		var p RunPlan
		if err := json.Unmarshal([]byte(parentPlan), &p); err != nil {
			return err
		}
		for _, scope := range in.Plan.Scopes {
			if !slices.Contains(p.Scopes, scope) {
				return ErrAccessDenied
			}
		}
		for _, ref := range in.Plan.ContextRefs {
			if p.ContextRefs != nil && !slices.Contains(p.ContextRefs, ref) {
				return ErrAccessDenied
			}
		}
		if in.Plan.ContextRefs == nil {
			in.Plan.ContextRefs = []string{}
		}
	}
	var held BudgetReservation
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(sum(s.money),0),coalesce(sum(s.tokens),0) FROM strategy_runs s JOIN v2_runs r ON r.id=s.run
 WHERE r.matter_id=? AND coalesce(r.parent_run_id,'')=? AND r.state NOT IN ('succeeded','failed','canceled')`, in.MatterID, in.ParentRunID).Scan(&held.MicroUSD, &held.Tokens)
	if err != nil {
		return err
	}
	available.MicroUSD -= held.MicroUSD
	available.Tokens -= held.Tokens
	requested := BudgetReservation{}
	if in.Plan.Budget != nil {
		requested = *in.Plan.Budget
	} else if in.ParentRunID == "" {
		requested = available
	}
	if requested.MicroUSD < 0 || requested.Tokens < 0 || requested.MicroUSD > available.MicroUSD || requested.Tokens > available.Tokens {
		return ErrBudget
	}
	if in.Plan.MaxEgressRank != nil {
		v := *in.Plan.MaxEgressRank
		if !v.valid() || v > cap {
			return ErrAccessDenied
		}
		cap = v
	}
	if grant, ok := t.ctx.Value(humanGrantKey{}).(HumanGrant); ok {
		var space string
		if err := t.tx.QueryRowContext(t.ctx, "SELECT space_id FROM matters WHERE id=?", in.MatterID).Scan(&space); err != nil {
			return err
		}
		if in.LiveChat {
			if err := t.delegateRead(grant, in.ID, space, min(grant.Rank, cap)); err != nil {
				return err
			}
		}
		if err := t.delegateSummary(grant, in.ID, space, cap); err != nil {
			return err
		}
	}
	if err = t.k.createRunTx(t.ctx, t.tx, in.RunInput); err != nil {
		return err
	}
	if err = t.tx.QueryRowContext(t.ctx, "SELECT taint_egress_rank,route_floor,context_bucket FROM v2_runs WHERE id=?", in.ID).Scan(&in.TaintEgressRank, &in.MaxEgressRank, &in.ContextBucket); err != nil {
		return err
	}
	if in.TaintEgressRank > cap {
		return ErrAccessDenied
	}
	plan, err := json.Marshal(in.Plan)
	if err != nil {
		return err
	}
	if _, err = t.tx.ExecContext(t.ctx, "INSERT INTO strategy_runs VALUES(?,?,?,?,?)", in.ID, string(plan), cap, requested.MicroUSD, requested.Tokens); err != nil {
		return err
	}
	for _, ref := range in.Plan.ContextRefs {
		var rank EgressRank
		if err = t.tx.QueryRowContext(t.ctx, `SELECT b.egress_rank FROM blackboard_entries b JOIN matters m ON m.id=b.matter_id AND m.space_id=b.space_id WHERE b.ref_id=? AND m.id=? AND b.egress_rank<=?`, ref, in.MatterID, cap).Scan(&rank); err != nil {
			return err
		}
		in.TaintEgressRank = max(in.TaintEgressRank, rank)
	}
	view, err := t.readView(&in.RunInput, in.Plan, 0)
	if err != nil {
		return err
	}
	s, err := t.strategy(in.Strategy, in.Plan, in.TaintEgressRank)
	if err != nil {
		return err
	}
	blob, cmds, err := s.Init(view, in.RunInput)
	if err != nil {
		return err
	}
	if err := t.commit(in.RunInput, view, 1, blob, cmds); err != nil {
		return err
	}
	if in.LiveChat {
		return changed(t.tx.ExecContext(t.ctx, `INSERT INTO live_chat_leases SELECT l.id FROM leases l JOIN steps s ON s.id=l.step_id WHERE s.run_id=? AND l.kind='in_process' AND l.state='reserved'`, in.ID))
	}
	return nil
}

type snapshotClock struct{ instant time.Time }

func (c snapshotClock) Now() time.Time { return c.instant }

// Build the value snapshot before entering strategy code. The callback has
// neither a database handle nor a live clock. Only summaries are projected.
func (t transition) readView(r *RunInput, p RunPlan, seq int64) (StrategyReadView, error) {
	view := StrategyReadView{Clock: snapshotClock{t.k.clock.Now()}, CheckpointSeq: seq}
	var space string
	var cap EgressRank
	if err := t.tx.QueryRowContext(t.ctx, "SELECT m.space_id,s.ceiling FROM strategy_runs s JOIN matters m ON m.id=? WHERE s.run=?", r.MatterID, r.ID).Scan(&space, &cap); err != nil {
		return view, err
	}
	allowed, err := summaryClearance(t.ctx, t.tx, r.ID, space, cap)
	if err != nil {
		return view, err
	}
	canRead := allowed >= r.TaintEgressRank
	if canRead || t.k.selectDispatch != nil {
		refs, err := json.Marshal(p.ContextRefs)
		if err != nil {
			return view, err
		}
		rows, err := t.tx.QueryContext(t.ctx, `SELECT b.ref_id,b.kind,b.summary,b.egress_rank,b.content_sha256,coalesce(b.producer_run_id,'')
 FROM blackboard_entries b JOIN blackboard_sequence s ON s.ref=b.ref_id
 WHERE b.space_id=? AND b.matter_id=? AND (b.ref_id IN (SELECT value FROM json_each(?)) OR b.kind IN ('human_override','human_worktree_delta'))
 ORDER BY s.seq DESC`, space, r.MatterID, string(refs))
		if err != nil {
			return view, err
		}
		defer rows.Close()
		seen := map[string]bool{}
		for rows.Next() {
			e := BlackboardEntry{MatterID: r.MatterID, SpaceID: space}
			if err = rows.Scan(&e.RefID, &e.Kind, &e.Summary, &e.EgressRank, &e.ContentSHA256, &e.ProducerRunID); err != nil {
				return view, err
			}
			if e.Kind == HumanOverride || e.Kind == "human_worktree_delta" {
				if seen[e.Kind] && !slices.Contains(p.ContextRefs, e.RefID) {
					continue
				}
				seen[e.Kind] = true
			}
			if !canRead || e.EgressRank > allowed {
				view.unreadableDispatchInput = true
			} else {
				view.Inputs = append(view.Inputs, e)
				r.TaintEgressRank = max(r.TaintEgressRank, e.EgressRank)
			}
		}
		if err = rows.Err(); err != nil {
			return view, err
		}
	}
	return view, t.k.promote(t.ctx, t.tx, r.ID, r.TaintEgressRank)
}

// SettleStrategyStep commits the physical exit and its strategy event together.
func (k *Kernel) SettleStrategyStep(ctx context.Context, run, step, lease string, epoch int64, kind string) error {
	return k.settleStrategyStep(ctx, run, step, lease, epoch, kind, nil, false)
}

// FailUnstartedChat cannot cancel another delivery that has already claimed the lease.
func (k *Kernel) FailUnstartedChat(ctx context.Context, run, step, lease string, epoch int64) error {
	return k.settleStrategyStep(ctx, run, step, lease, epoch, StepFailed, nil, true)
}

// CompleteChatStep publishes the cleared conversation and releases the exact
// writer attempt in one transaction. The original human grant is rechecked.
func (k *Kernel) CompleteChatStep(ctx context.Context, run, step, lease string, epoch int64, matter string, rank EgressRank, prompt, reply string) error {
	g, ok := ctx.Value(humanGrantKey{}).(HumanGrant)
	if !ok {
		return ErrAccessDenied
	}
	entries := []BlackboardEntry{
		{RefID: "chat-user:" + run, Kind: "human_message", Summary: prompt},
		{RefID: "chat-assistant:" + step, Kind: "assistant_message", Summary: reply},
	}
	for i := range entries {
		entries[i].MatterID = matter
		entries[i].SpaceID = g.SpaceID
		entries[i].ProducerRunID = run
		entries[i].EgressRank = rank
	}
	return k.settleStrategyStep(ctx, run, step, lease, epoch, StepCompleted, entries, false)
}

func (k *Kernel) settleStrategyStep(ctx context.Context, run, step, lease string, epoch int64, kind string, entries []BlackboardEntry, reservedOnly bool) error {
	outcome := "succeeded"
	if kind == StepFailed {
		outcome = "failed"
	} else if kind != StepCompleted {
		return ErrTransition
	}
	return k.orchestrationTx(ctx, func(t transition) error {
		var valid bool
		if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM leases l JOIN steps s ON s.id=l.step_id JOIN v2_runs r ON r.id=s.run_id
 WHERE l.id=? AND s.id=? AND r.id=? AND r.writer_epoch=? AND l.owner_instance_id=? AND l.state IN ('reserved','running') AND (NOT ? OR (l.state='reserved' AND EXISTS(SELECT 1 FROM live_chat_leases WHERE lease=l.id))))`, lease, step, run, epoch, k.instanceID, reservedOnly).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return ErrTransition
		}
		for _, entry := range entries {
			grant := ctx.Value(humanGrantKey{}).(HumanGrant)
			if err := k.insertBlackboardTx(ctx, t.tx, grant.Actor, entry, "", true); err != nil {
				return err
			}
		}
		if err := t.recordApprovedOutcome(run, step, lease, outcome); err != nil {
			return err
		}
		if err := releaseLeaseTx(ctx, t.tx, lease, outcome, k.timestamp()); err != nil {
			return err
		}
		return t.event(run, StrategyEvent{Kind: kind, SourceID: step}, false)
	})
}

// FailInterruptedChats runs under the new daemon's instance lock before any
// listener starts. A previous process cannot resume its provider stream.
func (k *Kernel) FailInterruptedChats(ctx context.Context) error {
	return k.orchestrationTx(ctx, func(t transition) error {
		rows, err := t.tx.QueryContext(ctx, `SELECT r.id,s.id,l.id FROM live_chat_leases c JOIN leases l ON l.id=c.lease JOIN steps s ON s.id=l.step_id JOIN v2_runs r ON r.id=s.run_id WHERE l.owner_instance_id!=? AND r.state='running' AND r.writer_epoch=1`, k.instanceID)
		if err != nil {
			return err
		}
		type interrupted struct{ run, step, lease string }
		var pending []interrupted
		defer rows.Close()
		for rows.Next() {
			var v interrupted
			if err := rows.Scan(&v.run, &v.step, &v.lease); err != nil {
				return err
			}
			pending = append(pending, v)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, v := range pending {
			if err := releaseLeaseTx(ctx, t.tx, v.lease, "failed", k.timestamp()); err != nil {
				return err
			}
			if err := t.event(v.run, StrategyEvent{Kind: StepFailed, SourceID: v.step}, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// ApplyStrategyEvent consumes an authenticated coordinator event. A step
// outcome must already have a settled lease. Source IDs are replay keys.
func (k *Kernel) ApplyStrategyEvent(ctx context.Context, run string, e StrategyEvent) error {
	return k.orchestrationTx(ctx, func(t transition) error { return t.event(run, e, false) })
}

func (t transition) event(run string, e StrategyEvent, internal bool) error {
	if e.SourceID == "" {
		return ErrTransition
	}
	if len(e.Payload) == 0 {
		e.Payload = json.RawMessage("{}")
	}
	if !json.Valid(e.Payload) {
		return ErrTransition
	}
	var prior string
	err := t.tx.QueryRowContext(t.ctx, "SELECT payload FROM strategy_events WHERE run=? AND kind=? AND source=?", run, e.Kind, e.SourceID).Scan(&prior)
	if err == nil {
		if prior != string(e.Payload) {
			return ErrTransition
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var r RunInput
	var phase, blob, plan string
	var seq int64
	err = t.tx.QueryRowContext(t.ctx, `SELECT r.id,r.matter_id,coalesce(r.parent_run_id,''),r.strategy,r.taint_egress_rank,r.route_floor,r.context_bucket,r.state,r.state_blob,r.checkpoint_seq,s.plan,coalesce(r.experiment_id,''),coalesce(r.treatment_arm,''),r.seed,r.epoch_idx
 FROM v2_runs r JOIN strategy_runs s ON s.run=r.id WHERE r.id=?`, run).Scan(&r.ID, &r.MatterID, &r.ParentRunID, &r.Strategy, &r.TaintEgressRank, &r.MaxEgressRank, &r.ContextBucket, &phase, &blob, &seq, &plan, &r.ExperimentID, &r.TreatmentArm, &r.Seed, &r.EpochIdx)
	if err != nil {
		return err
	}
	storedRank := r.TaintEgressRank
	switch e.Kind {
	case envoySpawn:
		if !internal || phase != "running" {
			return ErrAccessDenied
		}
	case StepCompleted, StepFailed:
		if phase != "running" {
			return ErrTransition
		}
		var status string
		if err = t.tx.QueryRowContext(t.ctx, "SELECT status FROM steps WHERE id=? AND run_id=?", e.SourceID, run).Scan(&status); err != nil {
			return err
		}
		if (e.Kind == StepCompleted && status != "succeeded") || (e.Kind == StepFailed && status != "failed" && status != "timed_out" && status != "canceled") {
			return ErrTransition
		}
	case ChildCompleted, ChildFailed:
		if phase != "running" && phase != "waiting_children" {
			return ErrTransition
		}
		var state string
		var rank EgressRank
		if err = t.tx.QueryRowContext(t.ctx, "SELECT state,taint_egress_rank FROM v2_runs WHERE id=? AND parent_run_id=?", e.SourceID, run).Scan(&state, &rank); err != nil {
			return err
		}
		if (e.Kind == ChildCompleted && state != "succeeded") || (e.Kind == ChildFailed && state != "failed" && state != "canceled") {
			return ErrTransition
		}
		r.TaintEgressRank = max(r.TaintEgressRank, rank)
		if _, err = t.tx.ExecContext(t.ctx, "INSERT OR IGNORE INTO run_input_spaces SELECT ?,space_id FROM run_input_spaces WHERE run_id=?", run, e.SourceID); err != nil {
			return err
		}
	case JoinResolved:
		if !internal || phase != "waiting_children" {
			return ErrTransition
		}
	case GateDecided:
		var decision struct{ Approved *bool }
		if err = json.Unmarshal(e.Payload, &decision); err != nil {
			return err
		}
		if decision.Approved == nil {
			return ErrTransition
		}
		if strings.HasSuffix(e.SourceID, "/authorize") && !internal {
			return ErrAccessDenied
		}
		if phase != "waiting_gate" {
			return ErrTransition
		}
		if err = changed(t.tx.ExecContext(t.ctx, "DELETE FROM strategy_gates WHERE run=? AND gate=?", run, e.SourceID)); err != nil {
			return err
		}
	case HumanOverride:
		if phase != "running" && phase != "waiting_children" && phase != "waiting_gate" {
			return ErrTransition
		}
		var exists bool
		if err = t.tx.QueryRowContext(t.ctx, "SELECT EXISTS(SELECT 1 FROM blackboard_entries WHERE matter_id=? AND ref_id=? AND kind='human_override')", r.MatterID, e.SourceID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrAccessDenied
		}
	default:
		return ErrTransition
	}
	if _, err = t.tx.ExecContext(t.ctx, "INSERT INTO strategy_events VALUES(?,?,?,?)", run, e.Kind, e.SourceID, string(e.Payload)); err != nil {
		return err
	}
	if _, err = t.tx.ExecContext(t.ctx, "UPDATE v2_runs SET state='running' WHERE id=?", run); err != nil {
		return err
	}
	if e.Kind == GateDecided {
		var d GateDecision
		if err = json.Unmarshal(e.Payload, &d); err != nil {
			return err
		}
		if !d.Approved && d.FailureTail != "" {
			tail := []rune(d.FailureTail)
			if len(tail) > 800 {
				tail = tail[len(tail)-800:]
			}
			b := BlackboardEntry{RefID: fmt.Sprintf("%s/gate/%d/failure", run, seq+1), MatterID: r.MatterID, ProducerRunID: run, Kind: "gate_failure", Summary: string(tail)}
			if err = t.tx.QueryRowContext(t.ctx, "SELECT space_id FROM matters WHERE id=?", r.MatterID).Scan(&b.SpaceID); err != nil {
				return err
			}
			if err = t.k.writeBlackboardTx(t.ctx, t.tx, AuthenticatedIdentity("run:"+run, "agent"), b, ""); err != nil {
				return err
			}
		}
	}
	var p RunPlan
	if err = json.Unmarshal([]byte(plan), &p); err != nil {
		return err
	}
	var view StrategyReadView
	// Quarantine may exceed a Matter ceiling. Finishing its existing join
	// consumes only child outcomes and never assembles another dispatch.
	if internal && phase == "waiting_children" && storedRank == T0LocalOnly && p.Single.AdapterKind == "pi" && (e.Kind == ChildCompleted || e.Kind == ChildFailed || e.Kind == JoinResolved) {
		view = StrategyReadView{Clock: snapshotClock{t.k.clock.Now()}, CheckpointSeq: seq}
	} else {
		view, err = t.readView(&r, p, seq)
	}
	if err != nil {
		return err
	}
	s, err := t.strategy(r.Strategy, p, r.TaintEgressRank)
	if err != nil {
		return err
	}
	next, cmds, err := s.OnEvent(view, json.RawMessage(blob), e)
	if err != nil {
		return err
	}
	if err = t.commit(r, view, seq+1, next, cmds); err != nil {
		return err
	}
	if e.Kind == ChildCompleted || e.Kind == ChildFailed {
		return t.resolveJoin(run)
	}
	return nil
}

// An optional top-level outcome ("succeeded" or "failed") in the next
// checkpoint finishes the run after all owned work has settled.
func (t transition) commit(r RunInput, view StrategyReadView, seq int64, blob json.RawMessage, cmds []Command) error {
	var status struct{ Outcome string }
	if !json.Valid(blob) {
		return ErrTransition
	}
	if len(blob) > 0 && blob[0] == '{' {
		if err := json.Unmarshal(blob, &status); err != nil {
			return err
		}
	}
	for i, c := range cmds {
		lease, err := t.apply(r, view, &c)
		if err != nil {
			return fmt.Errorf("%s command %d: %w", c.Kind, i, err)
		}
		if _, err = t.tx.ExecContext(t.ctx, "INSERT INTO strategy_commands VALUES(?,?,?,?,?,nullif(?,''))", r.ID, seq, i, c.Kind, string(c.Arguments), lease); err != nil {
			return err
		}
	}
	if err := changed(t.tx.ExecContext(t.ctx, `UPDATE v2_runs SET state_blob=?,checkpoint_seq=checkpoint_seq+1,updated_at=?,state=CASE
 WHEN EXISTS(SELECT 1 FROM strategy_gates WHERE run=id) THEN 'waiting_gate'
 WHEN EXISTS(SELECT 1 FROM strategy_joins WHERE run=id) THEN 'waiting_children' ELSE state END WHERE id=? AND checkpoint_seq=?`, string(blob), t.k.timestamp(), r.ID, seq-1)); err != nil {
		return err
	}
	if status.Outcome == "" {
		for _, cmd := range cmds {
			if cmd.Kind == "JoinRuns" {
				return t.resolveJoin(r.ID)
			}
		}
		return nil
	}
	if status.Outcome != "succeeded" && status.Outcome != "failed" && status.Outcome != "canceled" {
		return ErrTransition
	}
	if err := changed(t.tx.ExecContext(t.ctx, `UPDATE v2_runs SET state=? WHERE id=? AND state='running' AND NOT EXISTS
 (SELECT 1 FROM steps WHERE run_id=? AND status IN ('pending','leased','running')) AND NOT EXISTS
 (SELECT 1 FROM v2_runs WHERE parent_run_id=? AND state NOT IN ('succeeded','failed','canceled'))`, status.Outcome, r.ID, r.ID, r.ID)); err != nil {
		return err
	}
	if r.ParentRunID == "" {
		return nil
	}
	kind := ChildCompleted
	if status.Outcome == "failed" || status.Outcome == "canceled" {
		kind = ChildFailed
	}
	*t.notices = append(*t.notices, childNotice{r.ParentRunID, StrategyEvent{Kind: kind, SourceID: r.ID}})
	return nil
}

func (t transition) apply(r RunInput, view StrategyReadView, c *Command) (string, error) {
	switch c.Kind {
	case "SpawnRun":
		var a SpawnRun
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return "", err
		}
		child := RunInput{ID: a.ID, MatterID: r.MatterID, ParentRunID: r.ID, Strategy: a.Strategy, TaintEgressRank: r.TaintEgressRank, ExperimentID: r.ExperimentID, TreatmentArm: r.TreatmentArm, Seed: r.Seed, EpochIdx: r.EpochIdx}
		return "", t.start(StartRunInput{RunInput: child, Plan: a.Plan})
	case "DispatchStep":
		var a DispatchStep
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return "", err
		}
		var rank EgressRank
		var plan, space string
		var matterFloor EgressRank
		if err := t.tx.QueryRowContext(t.ctx, `SELECT r.taint_egress_rank,s.plan,m.space_id,m.max_egress_rank
 FROM strategy_runs s JOIN v2_runs r ON r.id=s.run JOIN matters m ON m.id=r.matter_id WHERE r.id=?`, r.ID).Scan(&rank, &plan, &space, &matterFloor); err != nil {
			return "", err
		}
		if !a.DestClearance.valid() || a.DestClearance < rank {
			return "", ErrAccessDenied
		}
		var p RunPlan
		if err := json.Unmarshal([]byte(plan), &p); err != nil {
			return "", err
		}
		for _, ref := range a.ContextRefs {
			if !slices.Contains(p.ContextRefs, ref) {
				return "", ErrAccessDenied
			}
		}
		var route DispatchRoute
		if t.k.selectDispatch != nil {
			if view.unreadableDispatchInput {
				return "", ErrAccessDenied
			}
			r.TaintEgressRank = max(rank, r.TaintEgressRank)
			r.MaxEgressRank = max(r.MaxEgressRank, matterFloor)
			var err error
			route, err = t.k.selectDispatch(t.ctx, view, r, space, a)
			if err != nil {
				return "", err
			}
			if route.ModelID == "" || !route.Clearance.valid() || route.Clearance < max(r.MaxEgressRank, r.TaintEgressRank) {
				return "", ErrAccessDenied
			}
			a.Model = route.ModelID
			a.DestClearance = min(a.DestClearance, route.Clearance)
			c.Arguments, err = json.Marshal(a)
			if err != nil {
				return "", err
			}
		}
		_, err := t.tx.ExecContext(t.ctx, `INSERT INTO steps(id,run_id,kind,adapter_kind,egress_rank,metadata_json) VALUES(?,?,'strategy',?,?,?)`, a.ID, r.ID, a.AdapterKind, rank, string(c.Arguments))
		if err != nil {
			return "", err
		}
		if route.EvolutionID != "" {
			if err := recordCohort(t.ctx, t.tx, route.EvolutionID, route.TreatmentArm, r.MatterID, space, r.ID, a.ID, a.Model, view.Clock.Now()); err != nil {
				return "", err
			}
		}
		kind := "subprocess"
		// Live chats have a coordinator-owned lease. Pi owns a private, parent-bound PID namespace.
		if a.AdapterKind == "in_process" || a.AdapterKind == "pi" {
			kind = "in_process"
		}
		lease, err := t.k.reserveLeaseTx(t.ctx, t.tx, a.ID, kind, 30*time.Second)
		return lease.ID, err
	case "JoinRuns":
		var a JoinRuns
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return "", err
		}
		needed, err := joinThreshold(a.Mode, a.Quorum, len(a.RunIDs))
		if err != nil {
			return "", err
		}
		if a.ID == "" {
			return "", ErrTransition
		}
		members, err := json.Marshal(a.RunIDs)
		if err != nil {
			return "", err
		}
		return "", changed(t.tx.ExecContext(t.ctx, `INSERT INTO strategy_joins SELECT ?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM strategy_events WHERE run=? AND source=? AND kind='join_resolved') AND
 (SELECT count(*) FROM v2_runs WHERE parent_run_id=? AND id IN (SELECT value FROM json_each(?)))=?`, r.ID, a.ID, string(members), needed, r.ID, a.ID, r.ID, string(members), len(a.RunIDs)))
	case "WriteBlackboard":
		var a WriteBlackboard
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return "", err
		}
		a.Entry.ProducerRunID = r.ID
		a.Entry.MatterID = r.MatterID
		return "", t.k.writeBlackboardTx(t.ctx, t.tx, AuthenticatedIdentity("run:"+r.ID, "agent"), a.Entry, "")
	case "RouteMessage":
		var a RouteMessage
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return "", err
		}
		if a.Target == "" || a.Message == "" {
			return "", ErrTransition
		}
		// Enqueue only. The delivering surface checks its live grant and clearance.
		return "", nil
	case "RequestGate":
		var a RequestGate
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return "", err
		}
		if a.ID == "" || a.Reason == "" {
			return "", ErrTransition
		}
		return "", changed(t.tx.ExecContext(t.ctx, `INSERT INTO strategy_gates SELECT ?,? WHERE NOT EXISTS (SELECT 1 FROM strategy_events WHERE run=? AND kind='gate_decided' AND source=?)`, r.ID, a.ID, r.ID, a.ID))
	case "RequestHandoff":
		var a RequestHandoff
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return "", err
		}
		if a.Principal == "" || a.Reason == "" {
			return "", ErrTransition
		}
		if err := requireSettledActions(t.ctx, t.tx, r.ID); err != nil {
			return "", err
		}
		return "", changed(t.tx.ExecContext(t.ctx, "UPDATE v2_runs SET state='handoff',writer_epoch=writer_epoch+1 WHERE id=? AND state='running'", r.ID))
	default:
		return "", fmt.Errorf("unknown strategy command %q", c.Kind)
	}
}

func joinThreshold(mode string, quorum, count int) (int, error) {
	if count <= 0 {
		return 0, ErrTransition
	}
	switch mode {
	case "all":
		return count, nil
	case "any":
		return 1, nil
	case "quorum":
		if quorum > 0 && quorum <= count {
			return quorum, nil
		}
	}
	return 0, ErrTransition
}

type JoinResult struct {
	Succeeded []string `json:"succeeded"`
	Failed    []string `json:"failed"`
	Met       bool     `json:"met"`
}

func (t transition) resolveJoin(run string) error {
	var join, members string
	var needed int
	err := t.tx.QueryRowContext(t.ctx, "SELECT join_id,members,needed FROM strategy_joins WHERE run=?", run).Scan(&join, &members, &needed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := t.tx.QueryContext(t.ctx, "SELECT r.id,CASE WHEN EXISTS(SELECT 1 FROM strategy_events e WHERE e.source=r.id AND e.run=? AND e.kind IN ('child_completed','child_failed')) THEN r.state ELSE 'running' END FROM v2_runs r WHERE r.id IN (SELECT value FROM json_each(?)) ORDER BY r.id", run, members)
	if err != nil {
		return err
	}
	defer rows.Close()
	var result JoinResult
	pending := 0
	for rows.Next() {
		var id, state string
		if err := rows.Scan(&id, &state); err != nil {
			return err
		}
		switch state {
		case "succeeded":
			result.Succeeded = append(result.Succeeded, id)
		case "failed", "canceled":
			result.Failed = append(result.Failed, id)
		default:
			pending++
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	result.Met = len(result.Succeeded) >= needed
	if !result.Met && len(result.Succeeded)+pending >= needed {
		return nil
	}
	if _, err = t.tx.ExecContext(t.ctx, "DELETE FROM strategy_joins WHERE run=?", run); err != nil {
		return err
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return t.event(run, StrategyEvent{Kind: JoinResolved, SourceID: join, Payload: payload}, true)
}

type CascadeResult struct {
	DescendantIDs []string // Includes already-terminal runs whose capabilities must also be retired.
	RunIDs        []string
	ActiveLeases  []Lease
}

// Active leases retain process identity until the host confirms cleanup with
// ReleaseLease. Repeating cancellation recovers the outstanding cleanup work.
func (k *Kernel) CancelRunCascade(ctx context.Context, run, reason string) (CascadeResult, error) {
	var out CascadeResult
	if reason == "" {
		return out, ErrTransition
	}
	err := k.orchestrationTx(ctx, func(t transition) error {
		rows, err := t.tx.QueryContext(ctx, `WITH RECURSIVE tree(id,depth) AS (
 SELECT r.id,0 FROM v2_runs r JOIN matters m ON m.id=r.matter_id WHERE r.id=? AND m.space_id!='system:legacy' UNION ALL SELECT r.id,t.depth+1 FROM v2_runs r JOIN tree t ON r.parent_run_id=t.id)
 SELECT t.id,r.state FROM tree t JOIN v2_runs r ON r.id=t.id ORDER BY depth,t.id`, run)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, state string
			if err := rows.Scan(&id, &state); err != nil {
				return err
			}
			out.DescendantIDs = append(out.DescendantIDs, id)
			if state != "succeeded" && state != "failed" {
				out.RunIDs = append(out.RunIDs, id)
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if len(out.RunIDs) == 0 {
			return sql.ErrNoRows
		}
		ids, err := json.Marshal(out.RunIDs)
		if err != nil {
			return err
		}
		leases, err := t.tx.QueryContext(ctx, `SELECT l.id,l.step_id,l.kind,l.state,l.boot_id,l.owner_instance_id,l.cgroup_path,l.pid,l.start_ticks,l.expires_mono_ns
 FROM leases l JOIN steps s ON s.id=l.step_id WHERE l.state!='released' AND s.run_id IN (SELECT value FROM json_each(?)) ORDER BY l.id`, string(ids))
		if err != nil {
			return err
		}
		defer leases.Close()
		for leases.Next() {
			var l Lease
			if err = leases.Scan(&l.ID, &l.StepID, &l.Kind, &l.State, &l.BootID, &l.OwnerInstanceID, &l.CgroupPath, &l.PID, &l.StartTicks, &l.ExpiresMonoNS); err != nil {
				return err
			}
			out.ActiveLeases = append(out.ActiveLeases, l)
		}
		if err = leases.Err(); err != nil {
			return err
		}
		if _, err = t.tx.ExecContext(ctx, `INSERT INTO run_cancellations SELECT id,? FROM v2_runs WHERE id IN (SELECT value FROM json_each(?)) AND state NOT IN ('succeeded','failed','canceled')`, reason, string(ids)); err != nil {
			return err
		}
		if _, err = t.tx.ExecContext(ctx, `UPDATE v2_runs SET state='canceled',writer_epoch=writer_epoch+1,updated_at=? WHERE id IN (SELECT value FROM json_each(?)) AND state NOT IN ('succeeded','failed','canceled')`, k.timestamp(), string(ids)); err != nil {
			return err
		}
		_, err = t.tx.ExecContext(ctx, `UPDATE steps SET status='canceled',finished_at=? WHERE status='pending' AND run_id IN (SELECT value FROM json_each(?))`, k.timestamp(), string(ids))
		if err != nil {
			return err
		}
		// Only spawned children have a strategy waiting for a child outcome.
		var parent string
		err = t.tx.QueryRowContext(ctx, `SELECT p.id FROM v2_runs r JOIN v2_runs p ON p.id=r.parent_run_id WHERE r.id=? AND r.state='canceled'
 AND p.state IN ('running','waiting_children') AND EXISTS (SELECT 1 FROM strategy_commands c WHERE c.run=p.id AND c.kind='SpawnRun' AND json_extract(c.args,'$.id')=r.id)`, run).Scan(&parent)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		*t.notices = append(*t.notices, childNotice{parent, StrategyEvent{Kind: ChildFailed, SourceID: run, Payload: json.RawMessage(`{"canceled":true}`)}})
		return nil
	})
	if err != nil {
		return CascadeResult{}, err
	}
	return out, nil
}

// FailBeforeSpawn reconciles host setup errors only while Axis still has
// proof that the attempt could not have spawned into a prepared cgroup.
func (k *Kernel) FailBeforeSpawn(ctx context.Context, run, step, lease string, epoch int64) error {
	return k.orchestrationTx(ctx, func(t transition) error {
		var ok bool
		if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pre_cgroup_leases p JOIN leases l ON l.id=p.lease JOIN steps s ON s.id=l.step_id JOIN v2_runs r ON r.id=s.run_id WHERE l.id=? AND l.state='reserved' AND l.owner_instance_id=? AND s.id=? AND r.id=? AND r.writer_epoch=?)`, lease, k.instanceID, step, run, epoch).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrTransition
		}
		if err := t.recordApprovedOutcome(run, step, lease, "failed"); err != nil {
			return err
		}
		if err := releaseLeaseTx(ctx, t.tx, lease, "failed", k.timestamp()); err != nil {
			return err
		}
		return t.event(run, StrategyEvent{Kind: StepFailed, SourceID: step}, false)
	})
}

// FailInterruptedApprovals runs at startup after physical lease reconciliation.
// A prior boot proves exit without consulting a reused PID or cgroup path.
func (k *Kernel) FailInterruptedApprovals(ctx context.Context) error {
	return k.orchestrationTx(ctx, func(t transition) error {
		rows, err := t.tx.QueryContext(ctx, `SELECT r.id,s.id,l.id,l.state FROM l2_approvals a JOIN v2_runs r ON r.id=a.run JOIN steps s ON s.id=a.step AND s.run_id=r.id JOIN leases l ON l.step_id=s.id
 WHERE a.gate=a.step||'/authorize' AND a.decision='approve' AND r.state='running' AND r.writer_epoch=a.writer_epoch AND l.kind='subprocess' AND l.owner_instance_id!=? AND (s.status IN ('failed','canceled','timed_out') OR l.boot_id!=?)`, k.instanceID, k.bootID)
		if err != nil {
			return err
		}
		defer rows.Close()
		var attempts [][4]string
		for rows.Next() {
			var v [4]string
			if err := rows.Scan(&v[0], &v[1], &v[2], &v[3]); err != nil {
				return err
			}
			attempts = append(attempts, v)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, v := range attempts {
			if err := t.recordApprovedOutcome(v[0], v[1], v[2], "failed"); err != nil {
				return err
			}
			if v[3] != "released" {
				if err := releaseLeaseTx(ctx, t.tx, v[2], "failed", k.timestamp()); err != nil {
					return err
				}
			}
			if err := t.event(v[0], StrategyEvent{Kind: StepFailed, SourceID: v[1]}, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// recordApprovedOutcome projects host-confirmed status only into single-source Matters.
func (t transition) recordApprovedOutcome(run, step, lease, outcome string) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO blackboard_entries(ref_id,matter_id,producer_run_id,kind,space_id,egress_rank,summary,created_at)
 SELECT ?,m.id,r.id,'step_result',m.space_id,r.taint_egress_rank,?,? FROM v2_runs r JOIN matters m ON m.id=r.matter_id
 WHERE r.id=? AND EXISTS(SELECT 1 FROM l2_approvals a WHERE a.run=r.id AND a.step=? AND a.decision='approve' AND a.gate=a.step||'/authorize')
 AND NOT EXISTS(SELECT 1 FROM run_input_spaces i WHERE i.run_id=r.id AND i.space_id!=m.space_id)`, "s1:"+lease, "S1 "+outcome, t.k.timestamp(), run, step)
	return err
}
