package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

type liveFeishu struct {
	recoveryMu sync.Mutex
	lifetime   context.Context
	slots      chan struct{}
	app        *application
	config     feishu.Config
	inbox      *feishu.Inbox
	bridge     *feishu.Bridge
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
	live := &liveFeishu{lifetime: ctx, slots: make(chan struct{}, 32), app: a, config: f, inbox: inbox, bridge: b}
	a.feishu = live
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
func (f *liveFeishu) chatRank(c caller) axis.EgressRank {
	if f.config.SurfaceMode == "project_group" {
		return axis.T2Shareable
	}
	if c.subject == "owner" && f.app.providers.deepseekKey != "" {
		return axis.T0TrustedAPI
	}
	return axis.T1OwnerCloud
}

func (f *liveFeishu) message(ctx context.Context, msg feishu.InboundMessage) error {
	a := f.app
	if msg.SenderOpenID == "" {
		return axis.ErrAccessDenied
	}
	if command, args := splitCommand(msg.Text); command == "/codex" {
		return f.codexCommand(ctx, msg, args)
	}
	c := caller{subject: f.subject(msg.SenderOpenID)}
	rank := f.chatRank(c)
	title := humanSnippet(msg.Text, 36)
	if title == "" {
		title = untitledMatter
	}
	m := axis.Matter{ID: surfaceID("matter", msg.Tenant, msg.App, msg.ChatID, msg.SpaceID, msg.ThreadKey), Title: title, SpaceID: msg.SpaceID, Domain: "user.task", MaxEgressRank: rank}
	run := surfaceID("run", msg.Tenant, msg.App, msg.ChatID, msg.MessageID)
	existing, lookupErr := a.kernel.GetMatter(ctx, m.ID)
	if lookupErr == nil {
		if existing.SpaceID != m.SpaceID || existing.MaxEgressRank > rank {
			return axis.ErrAccessDenied
		}
		// A prior thread retains its original privacy ceiling.
		rank = existing.MaxEgressRank
		m = existing
	} else if !errors.Is(lookupErr, sql.ErrNoRows) {
		return lookupErr
	}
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
	if a.providers.deepseekKey != "" {
		input.LiveChat = true
		input.Plan.Single.AdapterKind = a.chatAdapterKind()
		input.Plan.Single.Model = deepSeekRoute
	}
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
		if errors.Is(lookupErr, sql.ErrNoRows) {
			err = a.kernel.StartMatterRun(checked, m, input)
		} else {
			err = a.kernel.StartOrchestratedRun(checked, input)
		}
		if err != nil {
			return err
		}
	default:
		return err
	}
	cmds, err := a.kernel.StrategyCommands(ctx, run, 0)
	if err != nil {
		return err
	}
	step, lease, err := chatDispatch(cmds)
	if err != nil {
		return err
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
	var chat *chatAttempt
	if a.providers.deepseekKey != "" && step.Model == deepSeekRoute {
		grant, ok := axis.HumanGrantFrom(checked)
		if !ok {
			return axis.ErrAccessDenied
		}
		chat = &chatAttempt{inbound: &msg, evidence: &chatEvidence{}, DispatchStep: step, lease: lease, run: run, matter: m.ID, space: m.SpaceID, rank: rank, grant: grant, externalGroup: f.config.SurfaceMode == "project_group"}
	}
	if !msg.ReplyReserved {
		if chat != nil {
			a.serving.Go(func() {
				if _, err := a.executeChat(f.lifetime, *chat, nil); err != nil {
					log.Printf("Feishu live chat stopped run=%q: %v", run, err)
				}
			})
		}
		return nil
	}
	claimed, err := f.inbox.ReplyClaimed(ctx, msg)
	if err != nil {
		return err
	}
	if claimed {
		// The deterministic run belongs to this exact inbound message.
		// A durable card_runs row confirms both the IM reply and its binding.
		if chat != nil {
			var card attachedCard
			err := card.scan(a.cockpitDB.QueryRowContext(ctx, selectAttachedCard+" WHERE tenant=? AND app=? AND run=? AND step=? ORDER BY message IS NULL LIMIT 1", msg.Tenant, msg.App, run, step.ID))
			if err != nil {
				return err
			}
			done, err := f.reconcileCard(ctx, &card)
			if err != nil {
				return err
			}
			if !done || card.message == "" {
				return errors.New("Feishu card awaits final receipt")
			}
			return f.inbox.TrackReactionTarget(ctx, msg.App, card.message, feishu.ThreadAddress{Tenant: msg.Tenant, Chat: msg.ChatID, Key: msg.ThreadKey})
		}
		var mid, state string
		err = a.cockpitDB.QueryRowContext(ctx, "SELECT coalesce(message,''),coalesce(state,'') FROM card_runs WHERE tenant=? AND app=? AND run=? AND step=? ORDER BY message IS NULL LIMIT 1", msg.Tenant, msg.App, run, step.ID).Scan(&mid, &state)
		if err == nil && mid == "" && state == "abandoned" {
			return feishu.ErrPermanent
		}
		if errors.Is(err, sql.ErrNoRows) || err == nil && mid == "" {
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
	var updates <-chan web.StreamEvent
	var unsubscribe func()
	if chat == nil {
		updates, unsubscribe = a.stream.Subscribe(web.TicketTarget{MatterID: m.ID, RunID: run})
	}
	attached := make(chan struct{})
	finished := make(chan error, 1)
	a.serving.Go(func() {
		defer func() { <-f.slots }()
		if unsubscribe != nil {
			defer unsubscribe()
		}
		started := time.Now()
		err := f.runCard(f.lifetime, msg, run, step.ID, c, m, rank, read.GrantEpoch, updates, attached, chat)
		if err != nil && chat != nil {
			a.failUnstartedChat(f.lifetime, *chat, started)
		}
		finished <- err
		if err != nil && f.lifetime.Err() == nil {
			log.Print("Feishu card delivery stopped")
		}
	})
	if chat != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-finished:
			return err
		}
	}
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

// The IM binding follows the run from its first dispatch, including gates on later steps.
func (f *liveFeishu) cardRunStep(ctx context.Context, run string) (axis.DispatchStep, error) {
	cmds, err := f.app.kernel.StrategyCommands(ctx, run, 0)
	if err != nil {
		return axis.DispatchStep{}, err
	}
	step, _, err := chatDispatch(cmds)
	return step, err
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
func (f *liveFeishu) runCard(ctx context.Context, msg feishu.InboundMessage, run, step string, c caller, m axis.Matter, rank axis.EgressRank, grantEpoch int64, updates <-chan web.StreamEvent, attached chan<- struct{}, chat *chatAttempt) error {
	a := f.app
	delivery := func(ctx context.Context) (bool, error) {
		if chat != nil {
			state, err := a.kernel.GetRun(ctx, run)
			if err != nil || state.WriterEpoch != 1 || state.State == "canceled" {
				return false, err
			}
		}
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
		commandStage := 0
		if command, _ := splitCommand(msg.Text); command == "/codex" {
			commandStage = 1
		}
		if mid == "" {
			_, err := a.cockpitDB.ExecContext(ctx, `INSERT INTO card_runs(tenant,app,run,step,epoch,card_id,sequence,chat,actor,space,rank,needs_disable,inbound,thread,state,final_digest,command_stage) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, msg.Tenant, msg.App, run, step, grantEpoch, card, seq, msg.ChatID, msg.SenderOpenID, m.SpaceID, rank, u.Streaming, msg.MessageID, msg.ThreadKey, state, digest, commandStage)
			return err
		}
		_, err := a.cockpitDB.ExecContext(ctx, "UPDATE card_runs SET message=? WHERE tenant=? AND app=? AND card_id=? AND message IS NULL", mid, msg.Tenant, msg.App, card)
		return err
	}
	session.BeforeUpdate = f.reserveCardUpdate(run)
	opts := feishu.CardOptions{Tenant: msg.Tenant, App: msg.App, Chat: msg.ChatID}
	ready := make(chan struct{})
	if chat != nil {
		opts.TruncationNotice = "回复超过卡片显示上限，已截短。"
		opts.Ready = func() { close(ready) }
	}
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
		if chat != nil {
			select {
			case <-ready:
			case <-cardCtx.Done():
				return
			}
			reply, err := a.executeChat(cardCtx, *chat, func(delta string) { send(feishu.CardEvent{Delta: delta}) })
			if err != nil {
				reply = "回复生成失败"
				if errors.Is(err, errLocalChat) {
					reply = errLocalChat.Error()
				}
			}
			send(feishu.CardEvent{Final: &feishu.CardFinal{Body: reply, Summary: chatSummary(reply), ClearanceDenied: errors.Is(err, errLocalChat)}})
			return
		}
		if command, _ := splitCommand(msg.Text); command == "/codex" {
			// A Cockpit decision can win before CardKit attaches. PrepareFinal
			// resolves live bindings; a terminal run is reconciled after attachment.
			send(feishu.CardEvent{Final: &feishu.CardFinal{Body: "请在 Cockpit 查看任务状态", Summary: "请在 Cockpit 查看任务状态"}})
			return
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
				publish := func() error { return f.publishAttached(frame, session, mid, u) }
				if chat != nil && chat.evidence != nil {
					if err := chat.evidence.deliver(frame, a, vessel.EgressRank(rank), publish); errors.Is(err, strata.ErrProjection) {
						u.JSON = u.StatusOnlyJSON
						return publish()
					} else {
						return err
					}
				}
				return publish()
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
			targetPath := item.Path
			if src, ok := f.app.kernel.RepositorySource(item.Path); ok && (src.MinEgressRank > axis.T1OwnerCloud || src.SourceSpaceID != m.SpaceID) {
				targetPath = filepath.Base(item.Path)
			}
			final.Body = item.Title + " · " + item.Host + " " + targetPath + " · " + item.Rollback
			if strings.HasPrefix(item.ID, "codex-") {
				final.Body += " · SHA256 " + item.Digest[:12]
				if origin := f.app.cockpitOrigin; origin != "" {
					final.CockpitURL = origin + "/#approvals"
				}
			}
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
			var cardRank axis.EgressRank
			err := f.app.cockpitDB.QueryRowContext(ctx, "SELECT epoch,coalesce(rank,1) FROM card_runs WHERE tenant=? AND app=? AND message=? AND run=?", event.Tenant, event.App, event.MessageID, run).Scan(&bound, &cardRank)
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
			ok, err := f.allowDelivery(ctx, run, space, c, min(cardRank, f.chatRank(c)), bound)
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
		var cardRank axis.EgressRank
		var run string
		err := f.app.cockpitDB.QueryRowContext(ctx, `SELECT c.run,c.epoch,coalesce(c.rank,1) FROM card_runs c JOIN approvals a ON a.run=c.run
			WHERE c.tenant=? AND c.app=? AND c.message=? AND a.id=? AND a.digest=?`, event.Tenant, event.App, event.MessageID, event.ApprovalID, event.ActionDigest).Scan(&run, &bound, &cardRank)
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
		ok, err := f.allowDelivery(ctx, run, space, c, min(cardRank, f.chatRank(c)), bound)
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

const maxCardRecoveryAttempts = 3

var errCardRecoveryLimit = errors.New("CardKit recovery limit reached")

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
 ALTER TABLE card_runs ADD COLUMN needs_disable INTEGER NOT NULL DEFAULT 1;`)
		if err != nil {
			return err
		}
	}
	var current bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('card_runs') WHERE name='recovery_attempts')").Scan(&current); err != nil {
		return err
	}
	if !current {
		if present {
			// Replace the previous two-value state CHECK without losing its journal.
			if _, err := tx.Exec("DROP INDEX card_recovery; ALTER TABLE card_runs RENAME COLUMN state TO old_state"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`ALTER TABLE card_runs ADD COLUMN state TEXT CHECK(state IN ('streaming','finalized','abandoned'));
 ALTER TABLE card_runs ADD COLUMN recovery_attempts INTEGER NOT NULL DEFAULT 0;
 CREATE INDEX card_recovery ON card_runs(tenant,app,chat) WHERE state='streaming'`); err != nil {
			return err
		}
		if present {
			if _, err := tx.Exec("UPDATE card_runs SET state=old_state; ALTER TABLE card_runs DROP COLUMN old_state"); err != nil {
				return err
			}
		}
	}
	var commandStage bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('card_runs') WHERE name='command_stage')").Scan(&commandStage); err != nil {
		return err
	}
	if !commandStage {
		if _, err := tx.Exec("ALTER TABLE card_runs ADD COLUMN command_stage INTEGER NOT NULL DEFAULT 0"); err != nil {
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
	run, step, card, message, actor, space, inbound, thread string
	id                                                      int64
	retryAt                                                 time.Time
	retryDelay                                              time.Duration
	epoch                                                   int64
	rank                                                    axis.EgressRank
}

const selectAttachedCard = `SELECT rowid,run,step,coalesce(card_id,''),coalesce(message,''),coalesce(actor,''),coalesce(space,''),epoch,coalesce(rank,0),coalesce(inbound,''),coalesce(thread,'')
 FROM card_runs`

func (c *attachedCard) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&c.id, &c.run, &c.step, &c.card, &c.message, &c.actor, &c.space, &c.epoch, &c.rank, &c.inbound, &c.thread)
}

// Only rows present at startup have lost their live stream owner. Poll those
// attachments until a decision is ready, including gates registered later.
func (f *liveFeishu) resumeCards(ctx context.Context) error {
	if err := f.recoverPiNotifications(ctx); err != nil {
		return err
	}
	rows, err := f.app.cockpitDB.QueryContext(ctx, selectAttachedCard+` WHERE tenant=? AND app=? AND state IS NOT 'abandoned' AND
 ((chat=? AND (state='streaming' OR command_stage=1 OR message IS NULL)) OR (coalesce(card_id,'')='' AND state IS NOT 'finalized' AND (chat IS NULL OR chat=?)))`, f.config.TenantKey, f.config.AppID, f.config.ChatID, f.config.ChatID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []attachedCard
	for rows.Next() {
		var c attachedCard
		if err := c.scan(rows); err != nil {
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
func (f *liveFeishu) reconcileCardWrite(ctx context.Context, c attachedCard, reserve func(context.Context) error) (bool, error) {
	cfg := f.config
	var op, digest string
	if err := f.app.cockpitDB.QueryRowContext(ctx, "SELECT coalesce(pending_op,''),coalesce(pending_digest,'') FROM card_runs WHERE tenant=? AND app=? AND message=?", cfg.TenantKey, cfg.AppID, c.message).Scan(&op, &digest); err != nil {
		return false, err
	}
	if op == "" {
		return false, nil
	}
	remote, streaming, err := f.bridge.ReadAttachedCard(ctx, c.message, reserve)
	if err != nil {
		return false, err
	}
	finalized := op == "final" && remote == digest
	if !finalized && ((op == "disable_streaming" && streaming) || op == "final") {
		if err := reserve(ctx); err != nil {
			return false, err
		}
	}
	_, err = f.app.cockpitDB.ExecContext(ctx, `UPDATE card_runs SET pending_op=NULL,pending_digest=NULL,wire_digest=NULL,needs_disable=?,
 state=CASE WHEN ? THEN 'finalized' ELSE state END, final_digest=CASE WHEN ? THEN wire_digest ELSE final_digest END
 WHERE tenant=? AND app=? AND message=? AND pending_op=?`, streaming, finalized, finalized, cfg.TenantKey, cfg.AppID, c.message, op)
	return finalized, err
}

// Preserve the old IM binding for feedback. Once the replacement entity is
// journaled, the ordinary lost-receipt path owns it, even across a crash.
func (f *liveFeishu) replaceLegacyCard(ctx context.Context, c *attachedCard, msg feishu.InboundMessage) error {
	db := f.app.cockpitDB
	oldID := c.id
	// Count even a failed token fetch. Only the create POST needs an intent.
	var attempt int
	err := db.QueryRowContext(ctx, `UPDATE card_runs SET recovery_attempts=recovery_attempts+1
 WHERE rowid=? AND state IS NOT 'finalized' AND state IS NOT 'abandoned' AND pending_op IS NULL
 AND recovery_attempts<? RETURNING recovery_attempts`, oldID, maxCardRecoveryAttempts).Scan(&attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return errCardRecoveryLimit
	}
	if err != nil {
		return err
	}
	claimCreate := func(ctx context.Context) error {
		result, err := db.ExecContext(ctx, `UPDATE card_runs SET pending_op='legacy_create'
 WHERE rowid=? AND state IS NOT 'finalized' AND state IS NOT 'abandoned' AND pending_op IS NULL AND recovery_attempts=?`, oldID, attempt)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n != 1 {
			return errCardRecoveryLimit
		}
		return err
	}
	return f.bridge.AttachReplacement(ctx, msg, claimCreate, func(ctx context.Context, card, mid string, seq int, _ feishu.CardUpdate, _ string) error {
		if mid != "" {
			if err := f.inbox.TrackReactionTarget(ctx, msg.App, mid, feishu.ThreadAddress{Tenant: msg.Tenant, Chat: msg.ChatID, Key: msg.ThreadKey}); err != nil {
				return err
			}
			if _, err := db.ExecContext(ctx, "UPDATE card_runs SET message=? WHERE rowid=?", mid, c.id); err != nil {
				return err
			}
			c.message = mid
			return nil
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO card_runs(tenant,app,run,step,epoch,card_id,sequence,chat,actor,space,rank,needs_disable,inbound,thread,state)
 SELECT tenant,app,run,step,epoch,?,?,?,?,?,?,0,?,?,'streaming' FROM card_runs WHERE rowid=? AND state IS NOT 'finalized' AND state IS NOT 'abandoned' RETURNING rowid`,
			card, seq, msg.ChatID, c.actor, c.space, c.rank, c.inbound, c.thread, oldID).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE card_runs SET state='finalized',pending_op=NULL WHERE rowid=?", oldID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		c.id, c.card, c.message = id, card, ""
		return nil
	})
}

func (f *liveFeishu) reconcileCard(ctx context.Context, c *attachedCard) (done bool, err error) {
	// Startup recovery and a redelivered live job may refer to the same card.
	f.recoveryMu.Lock()
	defer f.recoveryMu.Unlock()
	var state string
	var stage int
	if err := f.app.cockpitDB.QueryRowContext(ctx, "SELECT coalesce(state,''),coalesce(message,''),command_stage FROM card_runs WHERE rowid=?", c.id).Scan(&state, &c.message, &stage); err != nil {
		return false, err
	}
	if state == "abandoned" {
		return true, feishu.ErrPermanent
	}
	if state == "finalized" && c.message != "" {
		if stage != 1 {
			return true, nil
		}
		run, err := f.app.kernel.GetRun(ctx, c.run)
		if err != nil {
			return false, err
		}
		if run.State != "succeeded" && run.State != "failed" && run.State != "canceled" {
			return true, nil
		}
		if err := f.bridge.ReserveRecoveryCall(ctx); err != nil {
			return false, err
		}
		if _, err := f.app.cockpitDB.ExecContext(ctx, "UPDATE card_runs SET command_stage=2,state='streaming' WHERE rowid=? AND state='finalized'", c.id); err != nil {
			return false, err
		}

	}
	// Debit the durable budget before every charged lookup, including each
	// page and entity conversion. A crash may consume a slot, never refill it.
	reserve := func(ctx context.Context) error {
		var attempts int
		err := f.app.cockpitDB.QueryRowContext(ctx, `UPDATE card_runs SET recovery_attempts=recovery_attempts+1
 WHERE rowid=? AND recovery_attempts<? AND state IS NOT 'abandoned' RETURNING recovery_attempts`, c.id, maxCardRecoveryAttempts).Scan(&attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return errCardRecoveryLimit
		}
		if err != nil {
			return err
		}
		return f.bridge.ReserveRecoveryCall(ctx)
	}
	defer func() {
		if err == nil || ctx.Err() != nil {
			return
		}
		definitive := errors.Is(err, errCardRecoveryLimit) || (c.card != "" && errors.Is(err, feishu.ErrNotFound)) || (c.card == "" && errors.Is(err, feishu.ErrConflict))
		result, updateErr := f.app.cockpitDB.ExecContext(ctx, "UPDATE card_runs SET state='abandoned' WHERE rowid=? AND (state IS NOT 'finalized' OR message IS NULL) AND (? OR pending_op='legacy_create' OR recovery_attempts>=?)", c.id, definitive, maxCardRecoveryAttempts)
		if updateErr == nil {
			var n int64
			n, updateErr = result.RowsAffected()
			done = n == 1
		}
		err = errors.Join(err, updateErr)
	}()
	cfg := f.config
	space := cfg.SpaceID
	if space == "" {
		space = "owner:personal"
	}
	if c.card != "" && c.space != space {
		return false, feishu.ErrScope
	}
	msg := feishu.InboundMessage{Tenant: cfg.TenantKey, App: cfg.AppID, ChatID: cfg.ChatID, SenderOpenID: c.actor}
	actor := caller{subject: f.subject(c.actor)}
	frame, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if c.card != "" && c.message == "" {
		mid, err := f.bridge.ResolveAttachment(frame, c.inbound, c.card, reserve)
		if err != nil {
			return false, err
		}
		if err := f.inbox.TrackReactionTarget(frame, cfg.AppID, mid, feishu.ThreadAddress{Tenant: cfg.TenantKey, Chat: cfg.ChatID, Key: c.thread}); err != nil {
			return false, err
		}
		var state string
		if err := f.app.cockpitDB.QueryRowContext(frame, "UPDATE card_runs SET message=?,recovery_attempts=0 WHERE tenant=? AND app=? AND card_id=? AND message IS NULL RETURNING state", mid, cfg.TenantKey, cfg.AppID, c.card).Scan(&state); err != nil {
			return false, err
		}
		c.message = mid
		if state == "finalized" {
			return true, nil
		}
	}
	err = f.app.kernel.WithGrantEpoch(frame, func(epoch int64) error {
		if c.card != "" {
			var err error
			done, err = f.reconcileCardWrite(frame, *c, reserve)
			if err != nil || done {
				return err
			}
		}
		run, err := f.app.kernel.GetRun(frame, c.run)
		if err != nil {
			return err
		}
		check := func(ctx context.Context) (bool, error) {
			if cfg.SurfaceMode == "project_group" && c.rank > axis.T2Shareable {
				return false, nil
			}
			return f.allowDelivery(ctx, c.run, c.space, actor, c.rank, c.epoch)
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
			if c.card == "" {
				origin, err := f.cardRunStep(frame, c.run)
				if err != nil {
					return err
				}
				if origin.ID != c.step {
					return feishu.ErrConflict
				}
				msg, err = f.bridge.LegacyCardOrigin(frame, c.message, func(mid string) bool {
					return surfaceID("run", cfg.TenantKey, cfg.AppID, cfg.ChatID, mid) == c.run
				})
				if err != nil {
					return err
				}
				c.actor, c.space, c.inbound, c.thread = msg.SenderOpenID, msg.SpaceID, msg.MessageID, msg.ThreadKey
				c.rank = axis.T1OwnerCloud
				if cfg.SurfaceMode == "project_group" {
					c.rank = axis.T2Shareable
				}
				actor = caller{subject: f.subject(c.actor)}
				if err := f.replaceLegacyCard(frame, c, msg); err != nil {
					return err
				}
			}
			final.Body, final.Summary = "Decision requested", "Decision requested"
			allowed, err := check(frame)
			if err != nil {
				return err
			}
			if allowed {
				if err := f.prepareFinal(frame, msg, c.run, c.message, actor, m, &final); err != nil {
					return err
				}
			}
		case "completed", "succeeded", "failed", "canceled":
			if c.card == "" {
				_, err := f.app.cockpitDB.ExecContext(frame, "UPDATE card_runs SET state='finalized' WHERE rowid=?", c.id)
				done = err == nil
				return err
			}
			if run.State == "succeeded" && run.WriterEpoch == 1 {
				allowed, err := check(frame)
				if err != nil {
					return err
				}
				if allowed {
					entries, err := f.app.kernel.ListBlackboard(frame, actor.actor(), run.MatterID, c.rank)
					if err != nil {
						return err
					}
					for _, entry := range entries {
						if entry.ProducerRunID == run.ID && entry.RefID == "chat-assistant:"+c.step && entry.Kind == "assistant_message" && entry.SpaceID == c.space {
							final.Body, final.Summary = entry.Summary, entry.Summary
							break
						}
					}
				}
			}
		default:
			return nil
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

// A spawned run needs its own IM binding. Reserve a status-only reply, persist
// the entity and message receipts, then use normal L2 finalization and callbacks.
func (f *liveFeishu) notifyPiChild(ctx context.Context, msg feishu.InboundMessage, j chatAttempt, item axis.GateApproval) error {
	if f.config.SurfaceMode == "project_group" || f.subject(msg.SenderOpenID) != "owner" || msg.App != f.config.AppID || msg.ChatID != f.config.ChatID || msg.Tenant != f.config.TenantKey || msg.SpaceID != j.space {
		return axis.ErrAccessDenied
	}
	db := f.app.cockpitDB
	var card attachedCard
	find := func() error {
		return card.scan(db.QueryRowContext(ctx, selectAttachedCard+" WHERE tenant=? AND app=? AND run=? AND step=?", msg.Tenant, msg.App, item.Run, item.StepID))
	}
	if err := find(); errors.Is(err, sql.ErrNoRows) {
		var id int64
		claim := func(ctx context.Context) error {
			return db.QueryRowContext(ctx, `INSERT INTO card_runs(tenant,app,run,step,epoch,chat,actor,space,rank,inbound,thread,needs_disable,state,pending_op,command_stage)
 SELECT ?,?,?,?,?,?,?,?,?,?,?,0,'streaming','pi_create',1 WHERE NOT EXISTS(SELECT 1 FROM card_runs WHERE run=? AND step=?) RETURNING rowid`, msg.Tenant, msg.App, item.Run, item.StepID, j.grant.Epoch, msg.ChatID, msg.SenderOpenID, j.space, j.rank, msg.MessageID, msg.ThreadKey, item.Run, item.StepID).Scan(&id)
		}
		err = f.bridge.AttachReplacement(ctx, msg, claim, func(ctx context.Context, entity, mid string, seq int, _ feishu.CardUpdate, _ string) error {
			if mid == "" {
				_, e := db.ExecContext(ctx, "UPDATE card_runs SET card_id=?,sequence=?,pending_op=NULL WHERE rowid=?", entity, seq, id)
				return e
			}
			if _, e := db.ExecContext(ctx, "UPDATE card_runs SET message=? WHERE rowid=? AND card_id=?", mid, id, entity); e != nil {
				return e
			}
			return f.inbox.TrackReactionTarget(ctx, msg.App, mid, feishu.ThreadAddress{Tenant: msg.Tenant, Chat: msg.ChatID, Key: msg.ThreadKey})
		})
		if err != nil {
			return err
		}
		if err = find(); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if card.card == "" {
		return errors.New("approval card awaits entity receipt")
	}
	_, err := f.reconcileCard(ctx, &card)
	return err
}

// Reconcile the two stores after a restart. A claimed create without a
// CardKit entity ID has an unknown external result and must never be resent.
func (f *liveFeishu) recoverPiNotifications(ctx context.Context) error {
	cfg := f.config
	if cfg.SurfaceMode == "project_group" {
		return nil
	}
	db := f.app.cockpitDB
	if _, err := db.ExecContext(ctx, "UPDATE card_runs SET state='abandoned' WHERE tenant=? AND app=? AND pending_op='pi_create' AND card_id IS NULL", cfg.TenantKey, cfg.AppID); err != nil {
		return err
	}
	pending, err := f.app.kernel.PendingGateApprovals(ctx, "")
	if err != nil {
		return err
	}
	for _, item := range pending {
		child, err := f.app.kernel.GetRun(ctx, item.Run)
		if err != nil {
			return err
		}
		if child.ParentRunID == "" {
			continue
		}
		var msg feishu.InboundMessage
		var j chatAttempt
		err = db.QueryRowContext(ctx, `SELECT tenant,app,chat,inbound,thread,actor,space,rank,epoch FROM pi_gate_origins WHERE parent=? AND tenant=? AND app=? AND chat=? AND NOT EXISTS(SELECT 1 FROM card_runs WHERE run=?)`, child.ParentRunID, cfg.TenantKey, cfg.AppID, cfg.ChatID, item.Run).Scan(&msg.Tenant, &msg.App, &msg.ChatID, &msg.MessageID, &msg.ThreadKey, &msg.SenderOpenID, &msg.SpaceID, &j.rank, &j.grant.Epoch)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		j.space = msg.SpaceID
		f.app.serving.Go(func() {
			frame, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := f.notifyPiChild(frame, msg, j, item); err != nil {
				log.Print("Feishu child approval remains available in Cockpit")
			}
		})
	}
	return nil
}
