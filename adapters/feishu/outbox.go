package feishu

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"ayinos/axis"
)

const bridgeJobsSchema = `
CREATE TABLE IF NOT EXISTS bridge_jobs(
 job_id TEXT PRIMARY KEY, kind TEXT NOT NULL, tenant TEXT NOT NULL, app TEXT NOT NULL,
 chat TEXT NOT NULL, message TEXT NOT NULL, event_id TEXT NOT NULL, payload_json TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('pending','done','failed')),
 created_at_ms INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL, reactions_claimed INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS bridge_pending ON bridge_jobs(tenant,app,chat) WHERE status='pending';`

// ErrPermanent marks handler failures whose durable job cannot succeed on replay.
var ErrPermanent = errors.New("permanent Feishu job failure")

func IsPermanent(err error) bool {
	return errors.Is(err, ErrPermanent) || errors.Is(err, axis.ErrAccessDenied) || errors.Is(err, ErrScope) || errors.Is(err, ErrInvalidEvent)
}

const bridgeQueueSize = 32

func jobID(kind, tenant, key string) string {
	// An array of strings always marshals, and preserves arbitrary tuple boundaries.
	raw, err := json.Marshal([3]string{kind, tenant, key})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func enqueue(ctx context.Context, tx *sql.Tx, kind, tenant, app, chat, message, eventID string, payload any, bounded bool) error {
	key := eventID
	if kind == "message" || kind == "offline_message" {
		key = message
	}
	// Keep the prior bound of one executing and 32 waiting jobs. The same
	// transaction rolls back the dedup key if the durable queue is full.
	if bounded {
		var count int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM bridge_jobs WHERE status='pending' AND tenant=? AND app=? AND chat=? AND kind!='offline_message'`, tenant, app, chat).Scan(&count)
		if err != nil {
			return err
		}
		if count >= bridgeQueueSize+1 {
			return errors.New("Feishu pending queue full")
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	_, err = tx.ExecContext(ctx, `INSERT INTO bridge_jobs(job_id,kind,tenant,app,chat,message,event_id,payload_json,status,created_at_ms,updated_at_ms)
VALUES(?,?,?,?,?,?,?,?,'pending',?,?)`, jobID(kind, tenant, key), kind, tenant, app, chat, message, eventID, string(raw), now, now)
	return err
}

// drain makes one ordered pass. A transient handler error keeps its job
// pending without preventing later, independent jobs from running.
func (b *Bridge) drain(ctx context.Context, messages bool) error {
	c := b.client.Config
	var after int64
	for ctx.Err() == nil {
		var id, kind, message, eventID string
		var payload []byte
		err := b.inbox.db.QueryRowContext(ctx, `SELECT rowid,job_id,kind,message,event_id,payload_json
FROM bridge_jobs WHERE status='pending' AND rowid>? AND tenant=? AND app=? AND chat=? AND kind!='offline_message' AND (kind='message')=? ORDER BY rowid LIMIT 1`,
			after, c.TenantKey, c.AppID, c.ChatID, messages).Scan(&after, &id, &kind, &message, &eventID, &payload)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		err = b.execute(ctx, kind, message, eventID, payload)
		status := "done"
		if IsPermanent(err) {
			status = "failed"
		} else if err != nil {
			continue
		}
		if _, err = b.inbox.db.ExecContext(ctx, "UPDATE bridge_jobs SET status=?,updated_at_ms=? WHERE job_id=? AND status='pending'", status, time.Now().UnixMilli(), id); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (b *Bridge) execute(ctx context.Context, kind, message, eventID string, raw []byte) error {
	c := b.client.Config
	switch kind {
	case "message":
		var m InboundMessage
		if json.Unmarshal(raw, &m) != nil || m.Tenant != c.TenantKey || m.App != c.AppID || m.ChatID != c.ChatID || m.SpaceID != b.space || m.MessageID != message {
			return ErrScope
		}
		if b.MessageHandler == nil {
			return errors.New("missing message handler")
		}
		return b.handleMessage(ctx, m)
	case "reaction":
		var f ReworkFeedback
		if json.Unmarshal(raw, &f) != nil || f.Tenant != c.TenantKey || f.MessageID != message || f.EventID != eventID {
			return ErrScope
		}
		if b.FeedbackHandler == nil {
			return errors.New("missing reaction handler")
		}
		return b.FeedbackHandler(ctx, f)
	case "approval":
		var intent ActionIntent
		if json.Unmarshal(raw, &intent) != nil || b.inbox.group != (GroupBinding{}) || intent.Tenant != c.TenantKey || intent.App != c.AppID || intent.Chat != c.ChatID || intent.MessageID != message || intent.EventID != eventID || intent.Level == "" {
			return ErrScope
		}
		current, expires, err := b.inbox.lookupAction(ctx, c.TenantKey, eventID)
		if err != nil {
			return err
		}
		if intent != current || time.Now().UnixMilli() >= expires {
			return ErrScope
		}
		if b.ApprovalHandler == nil {
			return errors.New("missing approval handler")
		}
		return b.ApprovalHandler(ctx, ApprovalAction{Tenant: intent.Tenant, App: intent.App, ChatID: intent.Chat, MessageID: intent.MessageID, Actor: intent.Actor, ApprovalID: intent.ApprovalID, ActionDigest: intent.ActionDigest, EventID: intent.EventID, Kind: intent.Kind, Level: intent.Level})
	default:
		return ErrInvalidEvent
	}
}
