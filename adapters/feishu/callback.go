package feishu

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

const (
	callbackType       = "card.action.trigger"
	legacyCallbackType = "card.action.trigger_v1"
	actionTTL          = 30 * time.Minute
	callbackBudget     = 400 * time.Millisecond
)

var ErrLegacyCallback = errors.New("legacy card callback rejected")

const callbackSchema = `
CREATE TABLE IF NOT EXISTS card_actions(
 tenant TEXT NOT NULL, token_hash BLOB NOT NULL, app TEXT NOT NULL,
 chat TEXT NOT NULL, message TEXT NOT NULL, actor TEXT NOT NULL,
 approval_id TEXT NOT NULL, action_digest TEXT NOT NULL, kind TEXT NOT NULL,
 expires_ms INTEGER NOT NULL, first_event TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(tenant,token_hash)
);
CREATE TABLE IF NOT EXISTS card_action_events(
 tenant TEXT NOT NULL, event_id TEXT NOT NULL, token_hash BLOB NOT NULL,
 PRIMARY KEY(tenant,event_id)
);`

type ActionLevel string

const (
	LevelL1    ActionLevel = "L1"
	LevelL2    ActionLevel = "L2"
	LevelRing0 ActionLevel = "Ring-0"
)

type ActionKind string

const (
	ActionUndo    ActionKind = "undo"
	ActionApprove ActionKind = "approve"
	ActionReject  ActionKind = "reject"
	ActionHandoff ActionKind = "handoff"
)

func (k ActionKind) callbackLevel() ActionLevel {
	switch k {
	case ActionUndo:
		return LevelL1
	case ActionApprove, ActionReject:
		return LevelL2
	default:
		return "" // Handoff is a direct human action without an approval level.
	}
}

func (k ActionKind) label() string {
	switch k {
	case ActionUndo:
		return "撤销"
	case ActionApprove:
		return "批准"
	case ActionReject:
		return "驳回"
	case ActionHandoff:
		return "交接"
	default:
		return ""
	}
}

// ActionBinding is supplied by the trusted controller after the message is
// sent. It binds the selected operation to one human and one sent card.
type ActionBinding struct {
	Tenant, App, Chat, MessageID, Actor string
	ApprovalID, ActionDigest            string
	Kind                                ActionKind
	Level                               ActionLevel
}

type actionValue struct {
	Token        string     `json:"action_token"`
	ApprovalID   string     `json:"approval_id"`
	ActionDigest string     `json:"action_digest"`
	Kind         ActionKind `json:"kind"`
}

// CardAction is an opaque callback button created by BindCardAction.
type CardAction struct {
	binding ActionBinding
	value   actionValue
}

func (i *Inbox) BindCardAction(ctx context.Context, b ActionBinding) (CardAction, error) {
	if i.group != (GroupBinding{}) {
		return CardAction{}, ErrScope
	}
	digest, err := hex.DecodeString(b.ActionDigest)
	if b.Tenant == "" || b.App == "" || b.Chat == "" || b.MessageID == "" || b.Actor == "" ||
		b.ApprovalID == "" || b.Kind.label() == "" || b.Level != b.Kind.callbackLevel() || err != nil || len(digest) != sha256.Size {
		return CardAction{}, ErrInvalidEvent
	}
	var nonce [sha256.Size]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return CardAction{}, err
	}
	v := actionValue{hex.EncodeToString(nonce[:]), b.ApprovalID, b.ActionDigest, b.Kind}
	hash := sha256.Sum256([]byte(v.Token))
	_, err = i.db.ExecContext(ctx, `
INSERT INTO card_actions(tenant,token_hash,app,chat,message,actor,approval_id,action_digest,kind,expires_ms)
VALUES(?,?,?,?,?,?,?,?,?,?)`, b.Tenant, hash[:], b.App, b.Chat, b.MessageID, b.Actor,
		b.ApprovalID, b.ActionDigest, b.Kind, time.Now().Add(actionTTL).UnixMilli())
	if err != nil {
		return CardAction{}, err
	}
	return CardAction{binding: b, value: v}, nil
}

type actionEvent struct {
	Operator struct {
		Tenant string `json:"tenant_key"`
		OpenID string `json:"open_id"`
	}
	Context struct {
		Chat    string `json:"open_chat_id"`
		Message string `json:"open_message_id"`
	}
	Action struct {
		Tag   string
		Value actionValue
	}
}

type CallbackACK struct {
	Toast Toast `json:"toast"`
}

type Toast struct {
	Type    string `json:"type"`
	Content string `json:"content"`
}

// ActionIntent is a request for the controller to verify and dispatch.
// EventID with Tenant is the stable identity for downstream idempotency.
type ActionIntent struct {
	ActionBinding
	EventID string
}

// HandleCardCallback accepts authenticated v2 callback envelopes. It returns
// a toast and, on first acceptance only, a durable intent. It performs no
// application action. On storage failure the transport should request retry.
func (i *Inbox) HandleCardCallback(ctx context.Context, raw []byte) (CallbackACK, *ActionIntent, error) {
	ctx, cancel := context.WithTimeout(ctx, callbackBudget)
	defer cancel()
	type result struct {
		ack    CallbackACK
		intent *ActionIntent
		err    error
	}
	done := make(chan result, 1)
	go func() {
		ack, intent, err := i.cardCallback(ctx, raw)
		done <- result{ack, intent, err}
	}()
	select {
	case <-ctx.Done():
		return CallbackACK{}, nil, ctx.Err()
	case r := <-done:
		return r.ack, r.intent, r.err
	}
}

// The live transport already owns the deadline and joins its ingestion worker.
// Keep a committed intent available to that worker even if the socket times out.
func (i *Inbox) cardCallback(ctx context.Context, raw []byte) (CallbackACK, *ActionIntent, error) {
	if len(raw) > 64*1024 {
		return CallbackACK{}, nil, ErrInvalidEvent
	}
	var e wireEnvelope[actionEvent]
	if err := json.Unmarshal(raw, &e); err != nil {
		return CallbackACK{}, nil, err
	}
	if e.Header.Type == legacyCallbackType || e.Type == legacyCallbackType {
		return CallbackACK{}, nil, ErrLegacyCallback
	}
	h, a := e.Header, e.Event
	v := a.Action.Value
	if e.Schema != "2.0" || h.Type != callbackType || h.Tenant == "" || h.App == "" || h.ID == "" ||
		(a.Operator.Tenant != "" && a.Operator.Tenant != h.Tenant) ||
		a.Operator.OpenID == "" || a.Context.Chat == "" || a.Context.Message == "" ||
		a.Action.Tag != "button" || len(v.Token) != 2*sha256.Size {
		return CallbackACK{}, nil, ErrInvalidEvent
	}
	if i.group != (GroupBinding{}) {
		return CallbackACK{}, nil, ErrScope
	}
	b := ActionBinding{
		Tenant: h.Tenant, App: h.App, Chat: a.Context.Chat, MessageID: a.Context.Message,
		Actor: a.Operator.OpenID, ApprovalID: v.ApprovalID, ActionDigest: v.ActionDigest,
		Kind: v.Kind, Level: v.Kind.callbackLevel(),
	}
	hash := sha256.Sum256([]byte(v.Token))
	intent, err := i.acceptAction(ctx, b, h.ID, hash)
	if err != nil {
		return CallbackACK{}, nil, err
	}
	if intent == nil {
		return CallbackACK{Toast{"info", "已收到此操作"}}, nil, nil
	}
	return CallbackACK{Toast{"success", "已收到，等待处理"}}, intent, nil
}

func (i *Inbox) acceptAction(ctx context.Context, b ActionBinding, eventID string, hash [sha256.Size]byte) (*ActionIntent, error) {
	tx, err := i.callbackDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var stored ActionIntent
	stored.Tenant = b.Tenant
	var expires int64
	err = tx.QueryRowContext(ctx, `
SELECT app,chat,message,actor,approval_id,action_digest,kind,expires_ms,first_event
FROM card_actions WHERE tenant=? AND token_hash=?`, b.Tenant, hash[:]).Scan(
		&stored.App, &stored.Chat, &stored.MessageID, &stored.Actor, &stored.ApprovalID,
		&stored.ActionDigest, &stored.Kind, &expires, &stored.EventID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScope
	}
	if err != nil {
		return nil, err
	}
	stored.Level = stored.Kind.callbackLevel()
	if stored.ActionBinding != b || b.Kind.label() == "" {
		return nil, ErrScope
	}
	if stored.EventID == "" && time.Now().UnixMilli() >= expires {
		return nil, ErrScope
	}
	var eventHash []byte
	err = tx.QueryRowContext(ctx, "SELECT token_hash FROM card_action_events WHERE tenant=? AND event_id=?",
		b.Tenant, eventID).Scan(&eventHash)
	switch {
	case err == nil:
		if string(eventHash) != string(hash[:]) {
			return nil, ErrConflict
		}
		return nil, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO card_action_events VALUES(?,?,?)", b.Tenant, eventID, hash[:]); err != nil {
		return nil, err
	}
	if stored.EventID != "" {
		return nil, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, "UPDATE card_actions SET first_event=? WHERE tenant=? AND token_hash=?",
		eventID, b.Tenant, hash[:]); err != nil {
		return nil, err
	}
	stored.EventID = eventID
	if err := enqueue(ctx, tx, "approval", b.Tenant, b.App, b.Chat, b.MessageID, eventID, stored, true); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &stored, nil
}

// LookupActionIntent recovers a committed intent by a known delivery ID.
// A replay alias resolves to the same downstream identity as the first click.
func (i *Inbox) LookupActionIntent(ctx context.Context, tenant, eventID string) (ActionIntent, error) {
	intent, _, err := i.lookupAction(ctx, tenant, eventID)
	return intent, err
}

func (i *Inbox) lookupAction(ctx context.Context, tenant, eventID string) (ActionIntent, int64, error) {
	var expires int64
	if i.group != (GroupBinding{}) {
		return ActionIntent{}, 0, ErrScope
	}
	intent := ActionIntent{ActionBinding: ActionBinding{Tenant: tenant}}
	err := i.db.QueryRowContext(ctx, `
SELECT app,chat,message,actor,approval_id,action_digest,kind,first_event,expires_ms
FROM card_actions JOIN card_action_events USING(tenant,token_hash)
WHERE tenant=? AND event_id=?`, tenant, eventID).Scan(
		&intent.App, &intent.Chat, &intent.MessageID, &intent.Actor,
		&intent.ApprovalID, &intent.ActionDigest, &intent.Kind, &intent.EventID, &expires)
	intent.Level = intent.Kind.callbackLevel()
	return intent, expires, err
}
