package feishu

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const messageEventType = "im.message.receive_v1"
const reactionEventType = "im.message.reaction.created_v1"

var (
	ErrInvalidEvent = errors.New("invalid Feishu event")
	ErrIgnored      = errors.New("Feishu event ignored")
)

type wireEnvelope[T any] struct {
	Schema string
	Type   string // Legacy top-level event type.
	Header struct {
		Tenant string `json:"tenant_key"`
		App    string `json:"app_id"`
		ID     string `json:"event_id"`
		Type   string `json:"event_type"`
	}
	Event T
}

type messageEvent struct {
	Sender struct {
		Type   string `json:"sender_type"`
		Tenant string `json:"tenant_key"`
		ID     struct {
			Open string `json:"open_id"`
		} `json:"sender_id"`
	}
	Message struct {
		ID          string `json:"message_id"`
		Chat        string `json:"chat_id"`
		Thread      string `json:"thread_id"`
		RootMessage string `json:"root_message_id"`
		RootID      string `json:"root_id"`
		Content     string
		Type        string `json:"message_type"`
	}
}

// CanonicalThreadKey returns the external thread component of a ThreadAddress.
func CanonicalThreadKey(threadID, rootMessageID, messageID string) string {
	if threadID != "" {
		return threadID
	}
	if rootMessageID != "" {
		return rootMessageID
	}
	return messageID
}

// ThreadAddress scopes the external thread key to the tenant and chat.
type ThreadAddress struct {
	Tenant, Chat, Key string
}

// ParseMessageThread resolves the routing address of an authenticated v2
// message envelope. The transport is responsible for authenticating the App.
func ParseMessageThread(raw []byte) (ThreadAddress, error) {
	var e wireEnvelope[messageEvent]
	if err := json.Unmarshal(raw, &e); err != nil {
		return ThreadAddress{}, err
	}
	return messageThread(e)
}

func messageThread(e wireEnvelope[messageEvent]) (ThreadAddress, error) {
	if e.Schema != "2.0" || e.Header.Type != messageEventType ||
		e.Header.Tenant == "" || e.Header.ID == "" {
		return ThreadAddress{}, ErrInvalidEvent
	}
	if e.Event.Sender.Type != "user" {
		return ThreadAddress{}, ErrIgnored
	}
	if tenant := e.Event.Sender.Tenant; tenant != "" && tenant != e.Header.Tenant {
		return ThreadAddress{}, ErrScope
	}
	m := e.Event.Message
	if m.Chat == "" || m.ID == "" || e.Event.Sender.ID.Open == "" {
		return ThreadAddress{}, ErrInvalidEvent
	}
	// Feishu calls the root_message_id field root_id on the wire.
	root := m.RootMessage
	if root == "" {
		root = m.RootID
	}
	return ThreadAddress{e.Header.Tenant, m.Chat, CanonicalThreadKey(m.Thread, root, m.ID)}, nil
}

const reactionSchema = `
CREATE TABLE IF NOT EXISTS reaction_targets(
 tenant TEXT NOT NULL, app TEXT NOT NULL, message TEXT NOT NULL,
 chat TEXT NOT NULL, thread TEXT NOT NULL, PRIMARY KEY(tenant,app,message)
);
CREATE TABLE IF NOT EXISTS reactions_seen(
 tenant TEXT NOT NULL, event_id TEXT NOT NULL, app TEXT NOT NULL,
 message TEXT NOT NULL, actor TEXT NOT NULL, PRIMARY KEY(tenant,event_id)
);`

// TrackReactionTarget records a sent message receipt and its authorized thread.
// Feishu reactions carry a message ID but no chat or thread ID.
func (i *Inbox) TrackReactionTarget(ctx context.Context, app, message string, thread ThreadAddress) error {
	if app == "" || message == "" || thread.Tenant == "" || thread.Chat == "" || thread.Key == "" {
		return ErrInvalidEvent
	}
	if g := i.group; g != (GroupBinding{}) && (g.App != app || g.Tenant != thread.Tenant || g.Chat != thread.Chat) {
		return ErrScope
	}
	res, err := i.db.ExecContext(ctx, `
INSERT INTO reaction_targets VALUES(?,?,?,?,?)
ON CONFLICT(tenant,app,message) DO UPDATE SET chat=excluded.chat
 WHERE chat=excluded.chat AND thread=excluded.thread`, thread.Tenant, app, message, thread.Chat, thread.Key)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrConflict
	}
	return err
}

type Feedback struct {
	Thread           ThreadAddress
	App, EventID     string
	MessageID, Actor string
	Signal           string
	PromptCorrection bool
}

type reactionEvent struct {
	Message  string `json:"message_id"`
	Operator string `json:"operator_type"`
	User     struct {
		Open string `json:"open_id"`
	} `json:"user_id"`
	Reaction struct {
		Emoji string `json:"emoji_type"`
	} `json:"reaction_type"`
}

// ReceiveReaction returns a Lens rework signal once for each human thumbs-down
// delivery. Duplicates and irrelevant reactions return a nil signal.
func (i *Inbox) ReceiveReaction(ctx context.Context, raw []byte) (*Feedback, error) {
	return i.receiveReaction(ctx, raw, i.db, "")
}

func (i *Inbox) receiveReaction(ctx context.Context, raw []byte, db *sql.DB, chat string) (*Feedback, error) {
	var e wireEnvelope[reactionEvent]
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, err
	}
	h, r := e.Header, e.Event
	if e.Schema != "2.0" || h.Type != reactionEventType || h.Tenant == "" || h.App == "" || h.ID == "" {
		return nil, ErrInvalidEvent
	}
	if r.Operator != "user" || r.Reaction.Emoji != "THUMBSDOWN" {
		return nil, nil
	}
	if r.Message == "" || r.User.Open == "" {
		return nil, ErrInvalidEvent
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	f := Feedback{
		Thread: ThreadAddress{Tenant: h.Tenant}, App: h.App, EventID: h.ID,
		MessageID: r.Message, Actor: r.User.Open, Signal: "rework", PromptCorrection: true,
	}
	if err := tx.QueryRowContext(ctx, `
SELECT chat,thread FROM reaction_targets WHERE tenant=? AND app=? AND message=?`,
		h.Tenant, h.App, r.Message).Scan(&f.Thread.Chat, &f.Thread.Key); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrScope
		}
		return nil, err
	}
	if chat != "" && f.Thread.Chat != chat {
		return nil, ErrScope
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO reactions_seen VALUES(?,?,?,?,?) ON CONFLICT(tenant,event_id) DO NOTHING`,
		h.Tenant, h.ID, h.App, r.Message, r.User.Open)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		var app, message, actor string
		if err := tx.QueryRowContext(ctx, `
SELECT app,message,actor FROM reactions_seen WHERE tenant=? AND event_id=?`,
			h.Tenant, h.ID).Scan(&app, &message, &actor); err != nil {
			return nil, err
		}
		if app != h.App || message != r.Message || actor != r.User.Open {
			return nil, ErrConflict
		}
		return nil, nil
	}
	feedback := ReworkFeedback{f.EventID, h.Tenant, f.MessageID, f.Actor, "THUMBSDOWN", time.Now().UTC()}
	if err := enqueue(ctx, tx, "reaction", h.Tenant, h.App, f.Thread.Chat, f.MessageID, h.ID, feedback, true); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &f, nil
}
