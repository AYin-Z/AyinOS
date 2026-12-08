package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"syscall"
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

type MessageHandler func(context.Context, InboundMessage) error
type FeedbackHandler func(context.Context, ReworkFeedback) error
type ApprovalHandler func(context.Context, ApprovalAction) error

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

// Run has one outbox consumer per underlying inbox, including across processes.
// Flock is independent of SQLite's byte-range locks and drops on process exit.
func (b *Bridge) Run(ctx context.Context) error {
	lock, err := os.Open(b.inbox.path)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	// Card attachment can wait for OpenAPI. Callbacks and feedback have a
	// separate ordered consumer so an approval can unblock a running card.
	wakes := [2]chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1)}
	worker := make(chan error, len(wakes))
	signal := func() {
		for _, wake := range wakes {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
	signal()
	for idx, wake := range wakes {
		go func() {
			retry := time.NewTicker(5 * time.Second)
			defer retry.Stop()
			for {
				select {
				case <-lifetime.Done():
					worker <- lifetime.Err()
					return
				case <-wake:
				case <-retry.C:
				}
				if err := b.drain(lifetime, idx == 0); err != nil {
					cancel()
					worker <- err
					return
				}
			}
		}()
	}
	client := b.client
	client.afterACK = signal
	active := make(chan struct{}, 1)
	err = client.run(lifetime, active, b.ingest)
	cancel()
	active <- struct{}{} // Join the last deadline-cancelled SQLite writer.
	for range wakes {
		if workerErr := <-worker; workerErr != nil && !errors.Is(workerErr, context.Canceled) {
			err = errors.Join(err, workerErr)
		}
	}
	return err
}

func (b *Bridge) ingest(ctx context.Context, kind string, raw []byte) ([]byte, error) {
	var e wireEnvelope[json.RawMessage]
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, err
	}
	h, c := e.Header, b.client.Config
	if e.Type == legacyCallbackType || h.Type == legacyCallbackType {
		return nil, ErrLegacyCallback
	}
	if e.Schema != "2.0" || h.Tenant != c.TenantKey || h.App != c.AppID || h.ID == "" {
		return nil, ErrScope
	}
	if kind == "card" && h.Type != callbackType {
		return nil, ErrInvalidEvent
	}
	switch h.Type {
	case messageEventType:
		var m wireEnvelope[messageEvent]
		m.Header, m.Schema = h, e.Schema
		if err := json.Unmarshal(e.Event, &m.Event); err != nil {
			return nil, err
		}
		thread, err := messageThread(m)
		if errors.Is(err, ErrIgnored) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if thread.Chat != c.ChatID {
			return nil, ErrScope
		}
		if m.Event.Message.Type != "text" {
			return nil, nil
		}
		var content struct{ Text string }
		if json.Unmarshal([]byte(m.Event.Message.Content), &content) != nil || content.Text == "" {
			return nil, ErrInvalidEvent
		}
		if b.MessageHandler == nil {
			return nil, errors.New("missing Feishu message handler")
		}
		_, _, err = b.inbox.storeMessage(ctx, b.inbox.callbackDB, m, content.Text, time.Now(), &thread, b.space)
		return nil, err
	case reactionEventType:
		if b.FeedbackHandler == nil {
			return nil, nil
		}
		_, err := b.inbox.receiveReaction(ctx, raw, b.inbox.callbackDB, c.ChatID)
		return nil, err
	case callbackType:
		if b.inbox.group != (GroupBinding{}) || b.ApprovalHandler == nil {
			return nil, ErrScope
		}
		var action actionEvent
		if err := json.Unmarshal(e.Event, &action); err != nil {
			return nil, err
		}
		if action.Context.Chat != c.ChatID || action.Action.Value.Kind.callbackLevel() == "" {
			return nil, ErrScope
		}
		ack, _, err := b.inbox.cardCallback(ctx, raw)
		if err != nil {
			return nil, err
		}
		return json.Marshal(ack)
	default:
		return nil, nil
	}
}

func (b *Bridge) handleMessage(ctx context.Context, m InboundMessage) error {
	// Each advisory IM write batch is attempted at most once, even if its
	// response is lost and the application command is later replayed.
	claim, err := b.inbox.db.ExecContext(ctx, "UPDATE bridge_jobs SET reactions_claimed=1 WHERE job_id=? AND reactions_claimed=0", jobID("message", m.Tenant, m.MessageID))
	if err != nil {
		return err
	}
	claimed, err := claim.RowsAffected()
	if err != nil {
		return err
	}
	if claimed == 0 {
		return b.MessageHandler(ctx, m)
	}
	if n, err := b.inbox.reserveCalls(ctx, m.Tenant, time.Now(), messageReactions); err != nil || n == 0 {
		return b.MessageHandler(ctx, m)
	}
	typing, err := b.api.AddReaction(ctx, m.MessageID, "Typing")
	handlerErr := b.MessageHandler(ctx, m)
	if err == nil {
		_ = b.api.DeleteReaction(ctx, m.MessageID, typing)
	}
	if handlerErr == nil {
		_, _ = b.api.AddReaction(ctx, m.MessageID, "DONE")
	}
	return handlerErr
}
