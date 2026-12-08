package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

type InboundMessage struct {
	Tenant, App, ChatID, MessageID, ThreadKey, SenderOpenID, SpaceID, Text string
	ReplyReserved                                                          bool
}
type ReworkFeedback struct {
	EventID                                    string
	Tenant, MessageID, SenderOpenID, EmojiType string
	RecordedAt                                 time.Time
}
type ApprovalAction struct {
	Tenant, App, ChatID, MessageID, Actor, ApprovalID, ActionDigest, EventID string
	Kind                                                                     ActionKind
	Level                                                                    ActionLevel
}

type MessageHandler func(context.Context, InboundMessage)
type FeedbackHandler func(context.Context, ReworkFeedback)
type ApprovalHandler func(context.Context, ApprovalAction)

type Bridge struct {
	client          LongConnClient
	inbox           *Inbox
	api             *OpenAPIClient
	space           string
	MessageHandler  MessageHandler
	FeedbackHandler FeedbackHandler
	ApprovalHandler ApprovalHandler
}

func NewBridge(config Config, inbox *Inbox) (*Bridge, error) {
	if inbox == nil || config.AppID == "" || config.TenantKey == "" || config.ChatID == "" {
		return nil, ErrScope
	}
	var group GroupBinding
	switch config.SurfaceMode {
	case "", "owner":
	case "project_group":
		if config.SpaceID == "" {
			return nil, ErrScope
		}
		group = GroupBinding{config.AppID, config.TenantKey, config.ChatID, config.SpaceID}
	default:
		return nil, ErrScope
	}
	if group != inbox.group {
		return nil, ErrScope
	}
	space := config.SpaceID
	if space == "" {
		space = "owner:personal"
	}
	return &Bridge{client: LongConnClient{Config: config}, inbox: inbox, api: NewOpenAPIClient(config), space: space}, nil
}

// NewCardPublisher uses the inbound reply reservation, then binds the sent
// receipt to its originating thread before any progress or buttons are sent.
func (b *Bridge) NewCardPublisher(ctx context.Context, m InboundMessage, check func(context.Context) (bool, error)) (*CardSession, error) {
	c := b.client.Config
	if !m.ReplyReserved {
		return nil, ErrCardQuota
	}
	if m.Tenant != c.TenantKey || m.App != c.AppID || m.ChatID != c.ChatID || m.SpaceID != b.space || m.MessageID == "" || m.ThreadKey == "" {
		return nil, ErrScope
	}
	s, err := b.api.NewCardPublisher(ctx, PublisherOptions{m.ChatID, m.MessageID, check})
	if err != nil {
		return nil, err
	}
	// Claim the actual SQLite reservation once. A daemon retry after an
	// uncertain external write must reconcile the IM receipt first.
	s.claimReply = func(ctx context.Context) error {
		res, err := b.inbox.db.ExecContext(ctx, `UPDATE message_routes SET reply_claimed=1
WHERE tenant=? AND message=? AND app=? AND chat=? AND thread=? AND reply_claimed=0
AND EXISTS (SELECT 1 FROM messages WHERE tenant=message_routes.tenant AND message=message_routes.message AND reserved=1)`,
			m.Tenant, m.MessageID, m.App, m.ChatID, m.ThreadKey)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n != 1 {
			return ErrScope
		}
		return err
	}
	s.reserveRedaction = func(ctx context.Context) error {
		n, err := b.inbox.reserveCalls(ctx, m.Tenant, time.Now(), cardRedaction)
		if err == nil && n == 0 {
			return ErrCardQuota
		}
		return err
	}
	s.onSent = func(ctx context.Context, id string) error {
		return b.inbox.TrackReactionTarget(ctx, m.App, id, ThreadAddress{m.Tenant, m.ChatID, m.ThreadKey})
	}
	return s, nil
}

const bridgeQueueSize = 32

type bridgeJob func(context.Context)

// Run owns a bounded, ordered worker queue. Configure handlers before Run.
// Shutdown gives committed jobs two seconds to drain, then cancels their
// shared context. Handlers must honor that cancellation.
func (b *Bridge) Run(ctx context.Context) error {
	workers, cancelWorkers := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelWorkers()
	jobs := make(chan bridgeJob, bridgeQueueSize)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for job := range jobs {
			job(workers)
		}
	}()
	active := make(chan struct{}, 1)
	err := b.client.run(ctx, active, func(ctx context.Context, kind string, payload []byte, written <-chan struct{}) ([]byte, error) {
		// The single ingestion slot is the only producer. Reserve capacity
		// before committing either dedup key so backpressure is retryable.
		if len(jobs) == cap(jobs) {
			return nil, errors.New("Feishu worker queue full")
		}
		data, job, err := b.ingest(ctx, kind, payload)
		if err == nil && job != nil {
			jobs <- func(ctx context.Context) { <-written; job(ctx) }
		}
		return data, err
	})
	grace := time.AfterFunc(2*time.Second, cancelWorkers)
	defer grace.Stop()
	active <- struct{}{} // Join any deadline-canceled ingestion before closing the queue.
	close(jobs)
	<-done
	return err
}

func (b *Bridge) ingest(ctx context.Context, kind string, raw []byte) ([]byte, bridgeJob, error) {
	var e wireEnvelope[json.RawMessage]
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, nil, err
	}
	h, c := e.Header, b.client.Config
	if e.Type == legacyCallbackType || h.Type == legacyCallbackType {
		return nil, nil, ErrLegacyCallback
	}
	if e.Schema != "2.0" || h.Tenant != c.TenantKey || h.App != c.AppID || h.ID == "" {
		return nil, nil, ErrScope
	}
	if kind == "card" && h.Type != callbackType {
		return nil, nil, ErrInvalidEvent
	}
	switch h.Type {
	case messageEventType:
		var m wireEnvelope[messageEvent]
		m.Header, m.Schema = h, e.Schema
		if err := json.Unmarshal(e.Event, &m.Event); err != nil {
			return nil, nil, err
		}
		thread, err := messageThread(m)
		if errors.Is(err, ErrIgnored) {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		if thread.Chat != c.ChatID {
			return nil, nil, ErrScope
		}
		if m.Event.Message.Type != "text" {
			return nil, nil, nil
		}
		var content struct{ Text string }
		if json.Unmarshal([]byte(m.Event.Message.Content), &content) != nil || content.Text == "" {
			return nil, nil, ErrInvalidEvent
		}
		if b.MessageHandler == nil {
			return nil, nil, errors.New("missing Feishu message handler")
		}
		ack, fresh, err := b.inbox.storeMessage(ctx, b.inbox.callbackDB, m, content.Text, time.Now(), &thread)
		if err != nil || !fresh {
			return nil, nil, err
		}
		msg := InboundMessage{
			Tenant: h.Tenant, App: h.App, ChatID: thread.Chat, MessageID: ack.Message, ThreadKey: thread.Key,
			SenderOpenID: m.Event.Sender.ID.Open, SpaceID: b.space, Text: content.Text, ReplyReserved: ack.ReplyReserved,
		}
		return nil, func(ctx context.Context) { b.handleMessage(ctx, msg) }, nil
	case reactionEventType:
		if b.FeedbackHandler == nil {
			return nil, nil, nil
		}
		f, err := b.inbox.receiveReaction(ctx, raw, b.inbox.callbackDB, c.ChatID)
		if err != nil || f == nil {
			return nil, nil, err
		}
		feedback := ReworkFeedback{f.EventID, f.Thread.Tenant, f.MessageID, f.Actor, "THUMBSDOWN", time.Now().UTC()}
		return nil, func(ctx context.Context) { b.FeedbackHandler(ctx, feedback) }, nil
	case callbackType:
		if b.inbox.group != (GroupBinding{}) || b.ApprovalHandler == nil {
			return nil, nil, ErrScope
		}
		var action actionEvent
		if err := json.Unmarshal(e.Event, &action); err != nil {
			return nil, nil, err
		}
		if action.Context.Chat != c.ChatID || action.Action.Value.Kind.callbackLevel() == "" {
			return nil, nil, ErrScope
		}
		ack, intent, err := b.inbox.cardCallback(ctx, raw)
		if err != nil {
			return nil, nil, err
		}
		data, err := json.Marshal(ack)
		if err != nil || intent == nil {
			return data, nil, err
		}
		a := ApprovalAction{
			Tenant: intent.Tenant, App: intent.App, ChatID: intent.Chat, MessageID: intent.MessageID, Actor: intent.Actor,
			ApprovalID: intent.ApprovalID, ActionDigest: intent.ActionDigest, EventID: intent.EventID, Kind: intent.Kind, Level: intent.Level,
		}
		return data, func(ctx context.Context) { b.ApprovalHandler(ctx, a) }, nil
	default:
		return nil, nil, nil
	}
}

func (b *Bridge) handleMessage(ctx context.Context, m InboundMessage) {
	// Reactions are advisory. The application command is independent of IM availability.
	if n, err := b.inbox.reserveCalls(ctx, m.Tenant, time.Now(), messageReactions); err != nil || n == 0 {
		b.MessageHandler(ctx, m)
		return
	}
	typing, err := b.api.AddReaction(ctx, m.MessageID, "Typing")
	b.MessageHandler(ctx, m)
	if err == nil {
		_ = b.api.DeleteReaction(ctx, m.MessageID, typing)
	}
	_, _ = b.api.AddReaction(ctx, m.MessageID, "DONE")
}
