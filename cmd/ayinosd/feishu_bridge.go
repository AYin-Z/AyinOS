package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"time"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/lens"
	"ayinos/web"
)

type liveFeishu struct {
	lifetime context.Context
	slots    chan struct{}
	app      *application
	config   feishu.Config
	inbox    *feishu.Inbox
	bridge   *feishu.Bridge
}

func (a *application) startFeishu(ctx context.Context, c config) error {
	if c.feishuConfig == nil && c.feishuEnv == "" {
		return nil
	}
	var f feishu.Config
	var err error
	if c.feishuConfig != nil {
		f = *c.feishuConfig
	} else {
		f, err = feishu.LoadEnvFile(c.feishuEnv)
		if err != nil {
			return err
		}
	}
	file := filepath.Join(c.dir, "feishu-inbox.db")
	var inbox *feishu.Inbox
	if f.SurfaceMode == "project_group" {
		if !strings.HasPrefix(f.SpaceID, "external:") {
			return feishu.ErrScope
		}
		inbox, err = feishu.OpenProject(file, feishu.DefaultMonthlyLimit, feishu.GroupBinding{App: f.AppID, Tenant: f.TenantKey, Chat: f.ChatID, Space: f.SpaceID})
	} else {
		inbox, err = feishu.OpenDefault(file)
	}
	if err != nil {
		return err
	}
	a.closeStores = append(a.closeStores, inbox.Close)
	b, err := feishu.NewBridge(f, inbox)
	if err != nil {
		return err
	}
	live := &liveFeishu{ctx, make(chan struct{}, 32), a, f, inbox, b}
	if err := live.resumeCards(ctx); err != nil {
		return err
	}
	b.MessageHandler = live.message
	b.FeedbackHandler = live.feedback
	b.ApprovalHandler = live.approve
	a.serving.Go(func() {
		if err := b.Run(ctx); ctx.Err() == nil && err != nil {
			a.serveErr <- err
		}
	})
	return nil
}

func surfaceID(prefix string, parts ...string) string {
	// Arrays of strings are always JSON-encodable and preserve tuple boundaries.
	raw, err := json.Marshal(parts)
	if err != nil {
		panic(err)
	}
	return prefix + "-" + axis.ArtifactDigest(string(raw))
}
func (f *liveFeishu) subject(openID string) string {
	if f.config.SurfaceMode != "project_group" && f.config.OwnerOpenID != "" && openID == f.config.OwnerOpenID {
		return "owner"
	}
	return surfaceID("feishu", f.config.TenantKey, f.config.AppID, openID)
}
func (f *liveFeishu) message(ctx context.Context, msg feishu.InboundMessage) error {
	a := f.app
	if msg.SenderOpenID == "" {
		return axis.ErrAccessDenied
	}
	rank := axis.T1OwnerCloud
	if f.config.SurfaceMode == "project_group" {
		rank = axis.T2Shareable
	}
	c := caller{subject: f.subject(msg.SenderOpenID)}
	m := axis.Matter{ID: surfaceID("matter", msg.Tenant, msg.App, msg.ChatID, msg.SpaceID, msg.ThreadKey), Title: "Feishu thread", SpaceID: msg.SpaceID, Domain: "user.task", MaxEgressRank: rank}
	run := surfaceID("run", msg.Tenant, msg.App, msg.ChatID, msg.MessageID)
	checked, err := a.writable(ctx, c, m)
	if err != nil {
		return err
	}
	read, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: c.subject, SpaceID: m.SpaceID, Role: "read_full"}, rank)
	if err != nil {
		return err
	}
	if !read.Allowed {
		return axis.ErrAccessDenied
	}
	input := axis.StartRunInput{RunInput: axis.RunInput{ID: run, MatterID: m.ID, Strategy: "single_agent", TaintEgressRank: rank}, Plan: axis.RunPlan{Goal: msg.Text, Single: axis.SingleAgentConfig{ReadOnly: true, DestClearance: &rank}}}
	input.ContextBucket = m.SpaceID
	if err := a.rsi.EvaluateCanaries(ctx); err != nil {
		return err
	}
	// Reconcile the deterministic run ID before issuing another Axis write.
	receipt, err := a.kernel.GetRun(ctx, run)
	switch {
	case err == nil:
		if receipt.MatterID != m.ID {
			return feishu.ErrConflict
		}
	case errors.Is(err, sql.ErrNoRows):
		existing, err := a.kernel.GetMatter(ctx, m.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			err = a.kernel.StartMatterRun(checked, m, input)
		case err == nil:
			if existing.SpaceID != m.SpaceID || existing.MaxEgressRank != rank {
				return axis.ErrAccessDenied
			}
			err = a.kernel.StartOrchestratedRun(checked, input)
		}
		if err != nil {
			return err
		}
	default:
		return err
	}
	commands, err := a.kernel.StrategyCommands(ctx, run, 0)
	if err != nil {
		return err
	}
	var step axis.DispatchStep
	for _, cmd := range commands {
		if cmd.Kind == "DispatchStep" {
			if err := json.Unmarshal(cmd.Arguments, &step); err != nil {
				return err
			}
			break
		}
	}
	if step.ID == "" {
		return axis.ErrTransition
	}
	a.stream.Publish(web.StreamEvent{Type: "dag.node_state", MatterID: m.ID, RunID: run, StepID: step.ID, State: "dispatched"})
	traceID := surfaceID("dispatch", run)
	trace, err := a.traces.Get(ctx, traceID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = a.traces.Put(ctx, lens.Trace{ID: traceID, Domain: "run.dispatch", Reference: run, RecordedAt: time.Now(), Detail: "run.dispatch"})
	case err == nil && (trace.Reference != run || trace.Domain != "run.dispatch"):
		return feishu.ErrConflict
	}
	if err != nil {
		return err
	}
	if !msg.ReplyReserved {
		return nil
	}
	claimed, err := f.inbox.ReplyClaimed(ctx, msg)
	if err != nil {
		return err
	}
	if claimed {
		// The deterministic run belongs to this exact inbound message.
		// A durable card_runs row confirms both the IM reply and its binding.
		var mid string
		err = a.cockpitDB.QueryRowContext(ctx, "SELECT message FROM card_runs WHERE tenant=? AND app=? AND run=? AND step=? AND message IS NOT NULL", msg.Tenant, msg.App, run, step.ID).Scan(&mid)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("Feishu reply claim awaits an IM receipt")
		}
		if err != nil {
			return err
		}
		return f.inbox.TrackReactionTarget(ctx, msg.App, mid, feishu.ThreadAddress{Tenant: msg.Tenant, Chat: msg.ChatID, Key: msg.ThreadKey})
	}
	select {
	case f.slots <- struct{}{}:
	default:
		return feishu.ErrCardQuota
	}
	updates, unsubscribe := a.stream.Subscribe(web.TicketTarget{MatterID: m.ID, RunID: run})
	attached := make(chan struct{})
	finished := make(chan error, 1)
	a.serving.Go(func() {
		defer func() { <-f.slots }()
		defer unsubscribe()
		err := f.runCard(f.lifetime, msg, run, step.ID, c, m, rank, read.GrantEpoch, updates, attached)
		finished <- err
		if err != nil && f.lifetime.Err() == nil {
			log.Print("Feishu card delivery stopped")
		}
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-attached:
		return nil
	case err := <-finished:
		select {
		case <-attached:
			return nil
		default:
		}
		if err == nil {
			return errors.New("Feishu card ended before its reply receipt")
		}
		return err
	}
}
func (f *liveFeishu) allowDelivery(ctx context.Context, run, space string, c caller, rank axis.EgressRank, grantEpoch int64) (bool, error) {
	state, err := f.app.kernel.GetRun(ctx, run)
	if err != nil {
		return false, err
	}
	if state.TaintEgressRank > rank {
		return false, nil
	}
	inputs, err := f.app.kernel.RunInputSpaces(ctx, run)
	if err != nil {
		return false, err
	}
	if len(inputs) != 1 || inputs[0] != space {
		return false, nil
	}
	d, err := f.app.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: c.subject, SpaceID: space, Role: "read_full"}, state.TaintEgressRank)
	return d.Allowed && d.GrantEpoch == grantEpoch, err
}
func (f *liveFeishu) runCard(ctx context.Context, msg feishu.InboundMessage, run, step string, c caller, m axis.Matter, rank axis.EgressRank, grantEpoch int64, updates <-chan web.StreamEvent, attached chan<- struct{}) error {
	a := f.app
	delivery := func(ctx context.Context) (bool, error) {
		return f.allowDelivery(ctx, run, m.SpaceID, c, rank, grantEpoch)
	}
	session, err := f.bridge.NewCardPublisher(ctx, msg, delivery)
	if err != nil {
		return err
	}
	session.AttachmentReceipt = func(ctx context.Context, card, mid string, seq int, u feishu.CardUpdate, digest string) error {
		state := "streaming"
		if u.Final {
			state = "finalized"
		} else {
			digest = ""
		}
		if mid == "" {
			_, err := a.cockpitDB.ExecContext(ctx, `INSERT INTO card_runs(tenant,app,run,step,epoch,card_id,sequence,chat,actor,space,rank,needs_disable,inbound,thread,state,final_digest) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, msg.Tenant, msg.App, run, step, grantEpoch, card, seq, msg.ChatID, msg.SenderOpenID, m.SpaceID, rank, u.Streaming, msg.MessageID, msg.ThreadKey, state, digest)
			return err
		}
		_, err := a.cockpitDB.ExecContext(ctx, "UPDATE card_runs SET message=? WHERE tenant=? AND app=? AND card_id=? AND message IS NULL", mid, msg.Tenant, msg.App, card)
		return err
	}
	session.BeforeUpdate = f.reserveCardUpdate(run)
	opts := feishu.CardOptions{Tenant: msg.Tenant, App: msg.App, Chat: msg.ChatID}
	opts.PrepareFinal = func(ctx context.Context, final *feishu.CardFinal) error {
		_, mid := session.IDs()
		return f.prepareFinal(ctx, msg, run, mid, c, m, final)
	}
	cardCtx, cancel := context.WithCancel(ctx)
	events := make(chan feishu.CardEvent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(events)
		send := func(event feishu.CardEvent) bool {
			select {
			case events <- event:
				return true
			case <-cardCtx.Done():
				return false
			}
		}
		// Subscribe before querying the first snapshot so new approvals cannot be missed.
		var pending bool
		err := a.cockpitDB.QueryRowContext(cardCtx, "SELECT EXISTS(SELECT 1 FROM approvals WHERE level='L1' AND run=? AND decision='' AND expires>?)", run, time.Now().UnixMilli()).Scan(&pending)
		if err != nil {
			return
		}
		if !pending {
			approvals, err := a.kernel.PendingGateApprovals(cardCtx, run)
			if err != nil {
				return
			}
			pending = len(approvals) > 0
		}
		if !send(feishu.CardEvent{Delta: "Run dispatched: " + run}) {
			return
		}
		for !pending {
			select {
			case <-cardCtx.Done():
				return
			case event, ok := <-updates:
				if !ok {
					return
				}
				switch event.Type {
				case "step.delta":
					if !send(feishu.CardEvent{Delta: event.Delta}) {
						return
					}
				case "approval.pending":
					pending = true
				case "dag.node_state":
					if event.State == "succeeded" || event.State == "failed" || event.State == "canceled" || event.State == axis.StepCompleted || event.State == axis.StepFailed {
						send(feishu.CardEvent{Final: &feishu.CardFinal{Body: event.State}})
						return
					}
				}
			}
		}
		send(feishu.CardEvent{Final: &feishu.CardFinal{Body: "Decision requested", Summary: "Decision requested"}})
	}()
	defer func() { cancel(); <-done }()
	return f.inbox.RunCard(cardCtx, opts, events, func(ctx context.Context, u feishu.CardUpdate) error {
		frame, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		// A shutdown leaves the confirmed attachment available for reconciliation.
		if cardCtx.Err() != nil {
			return cardCtx.Err()
		}
		return a.kernel.WithGrantEpoch(frame, func(epoch int64) error {
			if u.Operation != feishu.CardCreate {
				_, mid := session.IDs()
				return f.publishAttached(frame, session, mid, u)
			}
			if err := session.Publish(frame, u); err != nil {
				return err
			}
			close(attached)
			return nil
		})
	})
}
func (f *liveFeishu) prepareFinal(ctx context.Context, msg feishu.InboundMessage, run, mid string, c caller, m axis.Matter, final *feishu.CardFinal) error {
	if f.config.SurfaceMode == "project_group" {
		return nil
	}

	for _, level := range []string{"L2", "L1"} {
		list, err := f.app.pending(ctx, level)
		if err != nil {
			return err
		}
		for _, item := range list {
			if item.Run != run {
				continue
			}
			target, err := f.app.runMatter(ctx, item.Run)
			if err != nil {
				return err
			}
			if target.ID != m.ID {
				continue
			}
			if _, err := f.app.writable(ctx, c, target); err != nil {
				if !errors.Is(err, axis.ErrAccessDenied) {
					return err
				}
				continue
			}
			kinds := []feishu.ActionKind{feishu.ActionApprove, feishu.ActionReject}
			if level == "L1" {
				kinds = []feishu.ActionKind{feishu.ActionUndo}
			}
			final.Body = item.Title + " · " + item.Host + " " + item.Path + " · " + item.Rollback
			final.Summary = final.Body
			for _, kind := range kinds {
				button, err := f.inbox.BindCardAction(ctx, feishu.ActionBinding{Tenant: msg.Tenant, App: msg.App, Chat: msg.ChatID, MessageID: mid, Actor: msg.SenderOpenID, ApprovalID: item.ID, ActionDigest: item.Digest, Kind: kind, Level: feishu.ActionLevel(level)})
				if err != nil {
					return err
				}
				final.Actions = append(final.Actions, button)
			}
			return nil
		}
	}
	return nil
}

func (f *liveFeishu) approve(ctx context.Context, event feishu.ApprovalAction) error {
	if f.config.SurfaceMode == "project_group" || event.Actor == "" {
		return axis.ErrAccessDenied
	}
	if event.Level == feishu.LevelL2 {
		if event.EventID == "" {
			return axis.ErrAccessDenied
		}
		c := caller{subject: f.subject(event.Actor)}
		return f.app.decideL2(ctx, c, axis.GateApprovalDecision{ID: event.ApprovalID, Digest: event.ActionDigest, Decision: string(event.Kind), DeliveryID: surfaceID("approval-event", event.Tenant, event.App, event.EventID)}, func(run string, epoch int64, apply func() error) error {
			var bound int64
			err := f.app.cockpitDB.QueryRowContext(ctx, "SELECT epoch FROM card_runs WHERE tenant=? AND app=? AND message=? AND run=?", event.Tenant, event.App, event.MessageID, run).Scan(&bound)
			if errors.Is(err, sql.ErrNoRows) {
				return axis.ErrAccessDenied
			}
			if err != nil {
				return err
			}
			if bound != epoch {
				return axis.ErrAccessDenied
			}
			space := f.config.SpaceID
			if space == "" {
				space = "owner:personal"
			}
			ok, err := f.allowDelivery(ctx, run, space, c, axis.T1OwnerCloud, bound)
			if err != nil {
				return err
			}
			if !ok {
				return axis.ErrAccessDenied
			}
			return apply()
		})
	}
	return f.app.kernel.WithGrantEpoch(ctx, func(epoch int64) error {
		var bound int64
		var run string
		err := f.app.cockpitDB.QueryRowContext(ctx, `SELECT c.run,c.epoch FROM card_runs c JOIN approvals a ON a.run=c.run
			WHERE c.tenant=? AND c.app=? AND c.message=? AND a.id=? AND a.digest=?`, event.Tenant, event.App, event.MessageID, event.ApprovalID, event.ActionDigest).Scan(&run, &bound)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || epoch != bound {
			return axis.ErrAccessDenied
		}
		space := f.config.SpaceID
		if space == "" {
			space = "owner:personal"
		}
		c := caller{subject: f.subject(event.Actor)}
		ok, err := f.allowDelivery(ctx, run, space, c, axis.T1OwnerCloud, bound)
		if err != nil {
			return err
		}
		if !ok {
			return axis.ErrAccessDenied
		}
		return f.app.decideApproval(ctx, c, event.ApprovalID, event.ActionDigest, string(event.Level), string(event.Kind), space)
	})
}
func (f *liveFeishu) feedback(ctx context.Context, event feishu.ReworkFeedback) error {
	return f.app.kernel.WithGrantEpoch(ctx, func(epoch int64) error {
		var bound int64
		var run, step string
		err := f.app.cockpitDB.QueryRowContext(ctx, "SELECT run,step,epoch FROM card_runs WHERE tenant=? AND app=? AND message=?", event.Tenant, f.config.AppID, event.MessageID).Scan(&run, &step, &bound)
		if err != nil {
			return err
		}
		if epoch != bound {
			return axis.ErrAccessDenied
		}
		m, err := f.app.runMatter(ctx, run)
		if err != nil {
			return err
		}
		if _, err := f.app.writable(ctx, caller{subject: f.subject(event.SenderOpenID)}, m); err != nil {
			return err
		}
		key := surfaceID("rework", event.Tenant, f.config.AppID, event.EventID)
		if err := f.app.traces.RecordRunRework(ctx, lens.Trace{ID: key, Domain: "run.rework", Reference: run, RecordedAt: event.RecordedAt, Detail: "run.rework"}, step); err != nil {
			return err
		}
		f.app.stream.Publish(web.StreamEvent{Type: "lens.metrics", MatterID: m.ID, RunID: run, StepID: step, State: "rework"})
		return nil
	})
}

// Older bindings have no CardKit entity ID. Preserve them for callbacks and
// feedback but do not guess which remote card they could update.
func migrateCardRuns(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var present bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('card_runs') WHERE name='card_id')").Scan(&present); err != nil {
		return err
	}
	if !present {
		_, err = tx.Exec(`ALTER TABLE card_runs ADD COLUMN card_id TEXT;
 ALTER TABLE card_runs ADD COLUMN sequence INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE card_runs ADD COLUMN state TEXT CHECK(state IN ('streaming','finalized'));
 ALTER TABLE card_runs ADD COLUMN final_digest TEXT;
 ALTER TABLE card_runs ADD COLUMN chat TEXT;
 ALTER TABLE card_runs ADD COLUMN inbound TEXT;
 ALTER TABLE card_runs ADD COLUMN thread TEXT;
 ALTER TABLE card_runs ADD COLUMN actor TEXT;
 ALTER TABLE card_runs ADD COLUMN space TEXT;
 ALTER TABLE card_runs ADD COLUMN rank INTEGER;
 CREATE UNIQUE INDEX card_entity ON card_runs(tenant,app,card_id) WHERE card_id IS NOT NULL;
 ALTER TABLE card_runs ADD COLUMN pending_op TEXT;
 ALTER TABLE card_runs ADD COLUMN pending_digest TEXT;
 ALTER TABLE card_runs ADD COLUMN wire_digest TEXT;
 ALTER TABLE card_runs ADD COLUMN needs_disable INTEGER NOT NULL DEFAULT 1;
 CREATE INDEX card_recovery ON card_runs(tenant,app,chat) WHERE state='streaming';`)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// A confirmed attachment has one ordered publisher. Persist the exact intent
// before transmission so recovery can compare an uncertain call to remote IM.
func (f *liveFeishu) reserveCardUpdate(run string) func(context.Context, feishu.CardUpdate, int, []byte) error {
	return func(ctx context.Context, u feishu.CardUpdate, seq int, body []byte) error {
		op := string(u.Operation)
		var digest string
		if u.Final {
			op = "final"
			var err error
			digest, err = feishu.ReplacementDigest(body)
			if err != nil {
				return err
			}
		}
		result, err := f.app.cockpitDB.ExecContext(ctx, `UPDATE card_runs SET sequence=?,pending_op=?,pending_digest=?,wire_digest=?
 WHERE tenant=? AND app=? AND run=? AND state='streaming' AND sequence<? AND pending_op IS NULL`, seq, op, digest, axis.ArtifactDigest(string(body)), f.config.TenantKey, f.config.AppID, run, seq)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n != 1 {
			return feishu.ErrConflict
		}
		return err
	}
}
func (f *liveFeishu) publishAttached(ctx context.Context, session *feishu.CardSession, mid string, u feishu.CardUpdate) error {
	seq, _ := session.Receipt(u.Sequence)
	cfg := f.config
	if err := session.Publish(ctx, u); err != nil {
		return err
	}
	_, err := f.app.cockpitDB.ExecContext(ctx, `UPDATE card_runs SET needs_disable=CASE WHEN pending_op='disable_streaming' THEN 0 ELSE needs_disable END,
 state=CASE WHEN pending_op='final' THEN 'finalized' ELSE state END,
 final_digest=CASE WHEN pending_op='final' THEN wire_digest ELSE final_digest END,pending_op=NULL,pending_digest=NULL,wire_digest=NULL
 WHERE tenant=? AND app=? AND message=? AND sequence=?`, cfg.TenantKey, cfg.AppID, mid, seq)
	return err
}

type attachedCard struct {
	run, card, message, actor, space, inbound, thread string
	retryAt                                           time.Time
	retryDelay                                        time.Duration
	epoch                                             int64
	rank                                              axis.EgressRank
}

// Only rows present at startup have lost their live stream owner. Poll those
// attachments until a decision is ready, including gates registered later.
func (f *liveFeishu) resumeCards(ctx context.Context) error {
	rows, err := f.app.cockpitDB.QueryContext(ctx, `SELECT run,card_id,coalesce(message,''),actor,space,epoch,rank,inbound,thread FROM card_runs WHERE card_id IS NOT NULL AND (state='streaming' OR message IS NULL) AND tenant=? AND app=? AND chat=?`, f.config.TenantKey, f.config.AppID, f.config.ChatID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []attachedCard
	for rows.Next() {
		var c attachedCard
		if err := rows.Scan(&c.run, &c.card, &c.message, &c.actor, &c.space, &c.epoch, &c.rank, &c.inbound, &c.thread); err != nil {
			return err
		}
		pending = append(pending, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	f.app.serving.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for len(pending) > 0 && ctx.Err() == nil {
			remaining := pending[:0]
			for _, c := range pending {
				if time.Now().Before(c.retryAt) {
					remaining = append(remaining, c)
					continue
				}
				done, err := f.reconcileCard(ctx, &c)
				if err != nil && ctx.Err() == nil {
					log.Print("Feishu attached card awaits reconciliation")
					c.retryDelay = min(time.Minute, max(time.Second, 2*c.retryDelay))
					c.retryAt = time.Now().Add(c.retryDelay)
				}
				if !done {
					remaining = append(remaining, c)
				}
			}
			pending = remaining
			if len(pending) > 0 {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}
	})
	return nil
}

// Only a verified remote receipt can clear an uncertain call. A replacement
// after a mismatch uses a fresh sequence and a separate quota reservation.
func (f *liveFeishu) reconcileCardWrite(ctx context.Context, c attachedCard) (bool, error) {
	cfg := f.config
	var op, digest string
	if err := f.app.cockpitDB.QueryRowContext(ctx, "SELECT coalesce(pending_op,''),coalesce(pending_digest,'') FROM card_runs WHERE tenant=? AND app=? AND message=?", cfg.TenantKey, cfg.AppID, c.message).Scan(&op, &digest); err != nil {
		return false, err
	}
	if op == "" {
		return false, nil
	}
	remote, streaming, err := f.bridge.ReadAttachedCard(ctx, c.message)
	if err != nil {
		return false, err
	}
	finalized := op == "final" && remote == digest
	if !finalized && ((op == "disable_streaming" && streaming) || op == "final") {
		if err := f.bridge.ReserveRecoveryCall(ctx); err != nil {
			return false, err
		}
	}
	_, err = f.app.cockpitDB.ExecContext(ctx, `UPDATE card_runs SET pending_op=NULL,pending_digest=NULL,wire_digest=NULL,needs_disable=?,
 state=CASE WHEN ? THEN 'finalized' ELSE state END, final_digest=CASE WHEN ? THEN wire_digest ELSE final_digest END
 WHERE tenant=? AND app=? AND message=? AND pending_op=?`, streaming, finalized, finalized, cfg.TenantKey, cfg.AppID, c.message, op)
	return finalized, err
}
func (f *liveFeishu) reconcileCard(ctx context.Context, c *attachedCard) (bool, error) {
	cfg := f.config
	space := cfg.SpaceID
	if space == "" {
		space = "owner:personal"
	}
	if c.space != space {
		return false, feishu.ErrScope
	}
	msg := feishu.InboundMessage{Tenant: cfg.TenantKey, App: cfg.AppID, ChatID: cfg.ChatID, SenderOpenID: c.actor}
	actor := caller{subject: f.subject(c.actor)}
	done := false
	frame, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if c.message == "" {
		mid, err := f.bridge.ResolveAttachment(frame, c.inbound, c.card)
		if err != nil {
			return false, err
		}
		if err := f.inbox.TrackReactionTarget(frame, cfg.AppID, mid, feishu.ThreadAddress{Tenant: cfg.TenantKey, Chat: cfg.ChatID, Key: c.thread}); err != nil {
			return false, err
		}
		var state string
		if err := f.app.cockpitDB.QueryRowContext(frame, "UPDATE card_runs SET message=? WHERE tenant=? AND app=? AND card_id=? AND message IS NULL RETURNING state", mid, cfg.TenantKey, cfg.AppID, c.card).Scan(&state); err != nil {
			return false, err
		}
		c.message = mid
		if state == "finalized" {
			return true, nil
		}
	}
	err := f.app.kernel.WithGrantEpoch(frame, func(epoch int64) error {
		var err error
		done, err = f.reconcileCardWrite(frame, *c)
		if err != nil || done {
			return err
		}
		run, err := f.app.kernel.GetRun(frame, c.run)
		if err != nil {
			return err
		}
		final := feishu.CardFinal{Body: run.State, Summary: run.State}
		switch run.State {
		case "waiting_gate":
			m, err := f.app.kernel.GetMatter(frame, run.MatterID)
			if err != nil {
				return err
			}
			list, err := f.app.kernel.PendingGateApprovals(frame, c.run)
			if err != nil || len(list) == 0 {
				return err
			}
			final.Body, final.Summary = "Decision requested", "Decision requested"
			if err := f.prepareFinal(frame, msg, c.run, c.message, actor, m, &final); err != nil {
				return err
			}
		case "completed", "succeeded", "failed", "canceled":
		default:
			return nil
		}
		check := func(ctx context.Context) (bool, error) {
			if cfg.SurfaceMode == "project_group" && c.rank > axis.T2Shareable {
				return false, nil
			}
			return f.allowDelivery(ctx, c.run, c.space, actor, c.rank, c.epoch)
		}
		session, err := f.bridge.AttachedPublisher(frame, cfg.ChatID, c.card, c.message, check)
		if err != nil {
			return err
		}
		session.BeforeUpdate = f.reserveCardUpdate(c.run)
		var seq int
		var streaming bool
		if err := f.app.cockpitDB.QueryRowContext(frame, "SELECT sequence,needs_disable FROM card_runs WHERE tenant=? AND app=? AND message=?", cfg.TenantKey, cfg.AppID, c.message).Scan(&seq, &streaming); err != nil {
			return err
		}
		err = f.bridge.FinalizeAttached(frame, cfg.ChatID, c.card, c.message, seq, streaming, final, func(ctx context.Context, u feishu.CardUpdate) error {
			return f.publishAttached(ctx, session, c.message, u)
		})
		done = err == nil
		return err
	})
	return done, err
}
