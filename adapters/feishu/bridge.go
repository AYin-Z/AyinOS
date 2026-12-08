package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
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

// FinalizeAttached renders only the remaining operations against a confirmed
// attachment. The original RunCard reservation covers disable and replacement.
func (b *Bridge) FinalizeAttached(ctx context.Context, chat, card, message string, sequence int, streaming bool, final CardFinal, publish func(context.Context, CardUpdate) error) error {
	if !validID(card) || !validID(message) || chat != b.client.Config.ChatID || sequence < 0 {
		return ErrScope
	}
	o := CardOptions{Tenant: b.client.Config.TenantKey, App: b.client.Config.AppID, Chat: chat}
	r := cardRenderer{options: o, publish: publish, created: true, streaming: streaming, sequence: sequence}
	return r.finish(ctx, final, false, false)
}
func (b *Bridge) AttachedPublisher(ctx context.Context, chat, card, message string, check func(context.Context) (bool, error)) (*CardSession, error) {
	if !validID(card) || !validID(message) {
		return nil, ErrScope
	}
	s, err := b.api.NewCardPublisher(ctx, PublisherOptions{ChatID: chat, DeliveryCheck: check})
	if err != nil {
		return nil, err
	}
	s.started, s.cardID, s.messageID = true, card, message
	return s, nil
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
	s.beforeCreate = func(ctx context.Context) error {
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

// Legacy bindings retain the IM receipt. Match its recorded thread and the
// deterministic run identity to recover the sender of the original request.
func (b *Bridge) LegacyCardOrigin(ctx context.Context, mid string, matches func(string) bool) (InboundMessage, error) {
	cfg := b.client.Config
	rows, err := b.inbox.db.QueryContext(ctx, `SELECT r.message,r.thread,m.sender FROM reaction_targets t
 JOIN message_routes r USING(tenant,app,chat,thread) JOIN messages m ON m.tenant=r.tenant AND m.message=r.message
 WHERE t.tenant=? AND t.app=? AND t.chat=? AND t.message=? AND r.reply_claimed=1`, cfg.TenantKey, cfg.AppID, cfg.ChatID, mid)
	if err != nil {
		return InboundMessage{}, err
	}
	defer rows.Close()
	m := InboundMessage{Tenant: cfg.TenantKey, App: cfg.AppID, ChatID: cfg.ChatID, SpaceID: b.space}
	for rows.Next() {
		if err := rows.Scan(&m.MessageID, &m.ThreadKey, &m.SenderOpenID); err != nil {
			return InboundMessage{}, err
		}
		if matches(m.MessageID) {
			return m, nil
		}
	}
	if err := rows.Err(); err != nil {
		return InboundMessage{}, err
	}
	return InboundMessage{}, ErrScope
}

// Attach a status-only replacement. Bind buttons only after IM confirms its
// message ID. Reserve the create, reply and final PUT before starting.
func (b *Bridge) AttachReplacement(ctx context.Context, m InboundMessage, claimCreate func(context.Context) error, receipt func(context.Context, string, string, int, CardUpdate, string) error) error {
	s, err := b.api.NewCardPublisher(ctx, PublisherOptions{ChatID: m.ChatID, ReplyToMessageID: m.MessageID})
	if err != nil {
		return err
	}
	s.beforeCreate = func(ctx context.Context) error {
		n, err := b.inbox.reserveCalls(ctx, m.Tenant, time.Now(), cardReplacement)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCardQuota
		}
		return claimCreate(ctx)
	}
	s.AttachmentReceipt = receipt
	r := cardRenderer{publish: s.Publish}
	return r.send(ctx, "状态已更新", false, false, nil)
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

// ReadAttachedCard reconciles a mutation with the exact IM attachment. Both
// reads and replacement attempts beyond the initial reservation spend quota.
func (b *Bridge) ReadAttachedCard(ctx context.Context, mid string, reserve func(context.Context) error) (string, bool, error) {
	if !validID(mid) {
		return "", false, ErrInvalidEvent
	}
	if err := reserve(ctx); err != nil {
		return "", false, err
	}
	item, err := b.getCardMessage(ctx, mid)
	if err != nil {
		return "", false, err
	}
	var state struct {
		Config struct {
			Streaming *bool `json:"streaming_mode"`
		}
	}
	if err := json.Unmarshal([]byte(item.Body.Content), &state); err != nil {
		return "", false, err
	}
	if state.Config.Streaming == nil {
		return "", false, ErrInvalidEvent
	}
	digest, err := cardContentDigest(item.Body.Content)
	return digest, *state.Config.Streaming, err
}
func (b *Bridge) ReserveRecoveryCall(ctx context.Context) error {
	n, err := b.inbox.reserveCalls(ctx, b.client.Config.TenantKey, time.Now(), cardRedaction)
	if err == nil && n == 0 {
		return ErrCardQuota
	}
	return err
}

type imMessage struct {
	ID     string `json:"message_id"`
	Chat   string `json:"chat_id"`
	Thread string `json:"thread_id"`
	Kind   string `json:"msg_type"`
	Sender struct {
		ID string `json:"id"`
	}
	Body struct{ Content string }
}
type imPage struct {
	Data struct {
		Items []imMessage
		More  bool   `json:"has_more"`
		Next  string `json:"page_token"`
	}
}

func (b *Bridge) getCardMessage(ctx context.Context, id string) (imMessage, error) {
	var out imPage
	if !validID(id) {
		return imMessage{}, ErrInvalidEvent
	}
	if err := b.api.api(ctx, "GET", messagePath(id)+"?card_msg_content_type=user_card_content", nil, &out); err != nil {
		return imMessage{}, err
	}
	if len(out.Data.Items) != 1 || out.Data.Items[0].ID != id || out.Data.Items[0].Chat != b.client.Config.ChatID {
		return imMessage{}, ErrScope
	}
	return out.Data.Items[0], nil
}

// ResolveAttachment handles a crash after IM accepted the reply but before the
// daemon saved its message ID. Match the provider's entity ID within the
// original conversation. Never create another card or send another reply.
func (b *Bridge) ResolveAttachment(ctx context.Context, inbound, card string, reserve func(context.Context) error) (string, error) {
	if err := reserve(ctx); err != nil {
		return "", err
	}
	original, err := b.getCardMessage(ctx, inbound)
	if err != nil {
		return "", err
	}
	q := url.Values{"container_id_type": {"chat"}, "container_id": {original.Chat}, "page_size": {"50"}, "sort_type": {"ByCreateTimeDesc"}}
	if original.Thread != "" {
		q.Set("container_id_type", "thread")
		q.Set("container_id", original.Thread)
	}
	for {
		if err := reserve(ctx); err != nil {
			return "", err
		}
		var page imPage
		if err := b.api.api(ctx, "GET", "im/v1/messages?"+q.Encode(), nil, &page); err != nil {
			return "", err
		}
		for _, item := range page.Data.Items {
			if item.Chat != original.Chat || (item.Kind != "interactive" && item.Kind != "card") || item.Sender.ID != b.client.Config.AppID || !validID(item.ID) {
				continue
			}
			var entity struct {
				Data struct {
					ID string `json:"card_id"`
				}
			}
			if err := reserve(ctx); err != nil {
				return "", err
			}
			if err := b.api.api(ctx, "POST", "cardkit/v1/cards/id_convert", map[string]string{"message_id": item.ID}, &entity); err != nil {
				return "", err
			}
			if entity.Data.ID == card {
				return item.ID, nil
			}
		}
		if !page.Data.More {
			return "", ErrNotFound
		}
		if page.Data.Next == "" || page.Data.Next == q.Get("page_token") {
			return "", ErrInvalidEvent
		}
		q.Set("page_token", page.Data.Next)
	}
}
