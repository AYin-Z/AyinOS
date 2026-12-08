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
	if err != nil || !read.Allowed {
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
		var bound bool
		err = a.cockpitDB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM card_runs WHERE tenant=? AND app=? AND run=? AND step=?)", msg.Tenant, msg.App, run, step.ID).Scan(&bound)
		if err == nil && !bound {
			return errors.New("Feishu reply claim awaits an IM receipt")
		}
		return err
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
	opts := feishu.CardOptions{Tenant: msg.Tenant, App: msg.App, Chat: msg.ChatID}
	opts.PrepareFinal = func(ctx context.Context, final *feishu.CardFinal) error {
		if f.config.SurfaceMode == "project_group" {
			return nil
		}
		_, mid := session.IDs()
		for _, level := range []string{"L2", "L1"} {
			list, err := a.pending(ctx, level)
			if err != nil {
				return err
			}
			for _, item := range list {
				if item.Run != run {
					continue
				}
				target, err := a.runMatter(ctx, item.Run)
				if err != nil {
					return err
				}
				if target.ID != m.ID {
					continue
				}
				if _, err := a.writable(ctx, c, target); err != nil {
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
		return a.kernel.WithGrantEpoch(frame, func(epoch int64) error {
			if err := session.Publish(frame, u); err != nil {
				return err
			}
			if u.Operation == feishu.CardCreate {
				_, mid := session.IDs()
				_, err := a.cockpitDB.ExecContext(frame, "INSERT INTO card_runs(tenant,app,message,run,step,epoch) VALUES(?,?,?,?,?,?)", msg.Tenant, msg.App, mid, run, step, grantEpoch)
				if err == nil {
					close(attached)
				}
				return err
			}
			return nil
		})
	})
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
		if err != nil || epoch != bound {
			return axis.ErrAccessDenied
		}
		space := f.config.SpaceID
		if space == "" {
			space = "owner:personal"
		}
		c := caller{subject: f.subject(event.Actor)}
		ok, err := f.allowDelivery(ctx, run, space, c, axis.T1OwnerCloud, bound)
		if err != nil || !ok {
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
