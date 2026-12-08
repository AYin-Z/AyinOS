// Package feishu handles Feishu events and CardKit projections.
package feishu

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"time"

	"ayinos/axis"
	_ "modernc.org/sqlite"
)

var ErrConflict = errors.New("delivery or message identity conflict")

type Inbox struct {
	path       string
	db         *sql.DB
	callbackDB *sql.DB
	limit      int
	group      GroupBinding
}
type ACK struct {
	Tenant, Message string
	ReplyReserved   bool
}

// OpenDefault uses the repository's baseline Feishu quota.
func OpenDefault(path string) (*Inbox, error) {
	return Open(path, DefaultMonthlyLimit)
}

func Open(path string, monthlyLimit int) (*Inbox, error) {
	return open(path, monthlyLimit, GroupBinding{})
}

// GroupBinding comes from the server's configuration for one offline ingress.
// External groups only get a project read command, with no personal action tools.
type GroupBinding struct {
	App, Tenant, Chat, Space string
}

func OpenProject(path string, monthlyLimit int, group GroupBinding) (*Inbox, error) {
	if group.App == "" || group.Tenant == "" || group.Chat == "" || group.Space == "" {
		return nil, ErrScope
	}
	return open(path, monthlyLimit, group)
}

var ErrScope = errors.New("offline ingress outside configured scope")

func open(path string, monthlyLimit int, group GroupBinding) (*Inbox, error) {
	if path == "" || monthlyLimit < 1 {
		return nil, errors.New("persistent inbox and positive quota required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{
		Scheme: "file", Path: abs,
		RawQuery: "_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_txlock=immediate",
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS messages(tenant TEXT, message TEXT, sender TEXT NOT NULL, body TEXT NOT NULL, month TEXT NOT NULL, reserved INTEGER NOT NULL, PRIMARY KEY(tenant,message));
 CREATE TABLE IF NOT EXISTS message_routes(tenant TEXT, message TEXT, app TEXT NOT NULL, chat TEXT NOT NULL, thread TEXT NOT NULL, reply_claimed INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(tenant,message));
 CREATE INDEX IF NOT EXISTS monthly_replies ON messages(tenant,month) WHERE reserved=1;
 CREATE TABLE IF NOT EXISTS deliveries_seen(tenant TEXT, delivery TEXT, message TEXT NOT NULL, PRIMARY KEY(tenant,delivery));` + reactionSchema + cardQuotaSchema + callbackSchema + bridgeJobsSchema)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err = bindScope(db, group); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	// Keep callback lock waits short without changing legacy ingestion.
	uri.RawQuery = "_pragma=busy_timeout(100)&_pragma=synchronous(FULL)&_txlock=immediate"
	callbackDB, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	callbackDB.SetMaxOpenConns(1)
	return &Inbox{path: abs, db: db, callbackDB: callbackDB, limit: monthlyLimit, group: group}, nil
}
func (i *Inbox) Close() error { return errors.Join(i.callbackDB.Close(), i.db.Close()) }

// Receive commits the replayable command, both identities and the monthly
// simulated reply reservation together. Re-delivery never consumes a unit.
func (i *Inbox) Receive(ctx context.Context, raw []byte, at time.Time) (ACK, error) {
	var e wireEnvelope[messageEvent]
	if err := json.Unmarshal(raw, &e); err != nil {
		return ACK{}, err
	}
	h, m, s := e.Header, e.Event.Message, e.Event.Sender.ID.Open
	// Legacy offline fixtures omitted sender_type. Live Feishu messages carry it.
	if typ := e.Event.Sender.Type; typ != "user" && (typ != "" || i.group != (GroupBinding{})) {
		return ACK{}, ErrIgnored
	}
	if i.group == (GroupBinding{}) {
		// The legacy offline fixture has no group routing information.
		if m.Chat != "" || h.App != "" {
			return ACK{}, ErrScope
		}
	} else if h.App != i.group.App || h.Tenant != i.group.Tenant || m.Chat != i.group.Chat {
		return ACK{}, ErrScope
	}
	var content struct{ Text string }
	if e.Schema != "2.0" || h.Type != messageEventType || h.Tenant == "" || h.ID == "" || s == "" || m.ID == "" || m.Type != "text" || json.Unmarshal([]byte(m.Content), &content) != nil || content.Text == "" || at.IsZero() {
		return ACK{}, errors.New("invalid offline text event")
	}
	ack, _, err := i.storeMessage(ctx, i.db, e, content.Text, at, nil, i.group.Space)
	return ack, err
}

// Store both dedup keys, the live route and quota in one writer transaction.
// The fresh bit distinguishes a new command from an identical delivery.
func (i *Inbox) storeMessage(ctx context.Context, db *sql.DB, e wireEnvelope[messageEvent], bodyText string, at time.Time, live *ThreadAddress, space string) (ACK, bool, error) {
	h, m, s := e.Header, e.Event.Message, e.Event.Sender.ID.Open
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ACK{}, false, err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(ctx, "SELECT message FROM deliveries_seen WHERE tenant=? AND delivery=?", h.Tenant, h.ID).Scan(&previous)
	if err == nil && previous != m.ID {
		return ACK{}, false, ErrConflict
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ACK{}, false, err
	}
	var sender, body string
	var reserved bool
	err = tx.QueryRowContext(ctx, "SELECT sender,body,reserved FROM messages WHERE tenant=? AND message=?", h.Tenant, m.ID).Scan(&sender, &body, &reserved)
	fresh := errors.Is(err, sql.ErrNoRows)
	switch {
	case fresh:
		month := at.UTC().Format("2006-01")
		used, quotaErr := monthlyUsed(ctx, tx, h.Tenant, month)
		if quotaErr != nil {
			return ACK{}, false, quotaErr
		}
		reserved = used < i.limit
		_, err = tx.ExecContext(ctx, "INSERT INTO messages VALUES(?,?,?,?,?,?)", h.Tenant, m.ID, s, bodyText, month, reserved)
	case err == nil && (sender != s || body != bodyText):
		return ACK{}, false, ErrConflict
	}
	if err != nil {
		return ACK{}, false, err
	}
	if live != nil {
		if fresh {
			_, err = tx.ExecContext(ctx, "INSERT INTO message_routes(tenant,message,app,chat,thread) VALUES(?,?,?,?,?)", h.Tenant, m.ID, h.App, m.Chat, live.Key)
		} else {
			var app, chat, thread string
			err = tx.QueryRowContext(ctx, "SELECT app,chat,thread FROM message_routes WHERE tenant=? AND message=?", h.Tenant, m.ID).Scan(&app, &chat, &thread)
			if errors.Is(err, sql.ErrNoRows) {
				// Pre-transport deliveries have already consumed this identity.
				err = nil
			} else if err == nil && (app != h.App || chat != m.Chat || thread != live.Key) {
				err = ErrConflict
			}
		}
		if err != nil {
			return ACK{}, false, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO deliveries_seen VALUES(?,?,?)", h.Tenant, h.ID, m.ID); err != nil {
		return ACK{}, false, err
	}
	if fresh {
		kind := "offline_message"
		thread := ""
		if live != nil {
			kind, thread = "message", live.Key
		}
		msg := InboundMessage{Tenant: h.Tenant, App: h.App, ChatID: m.Chat, MessageID: m.ID, ThreadKey: thread, SenderOpenID: s, SpaceID: space, Text: bodyText, ReplyReserved: reserved}
		if err = enqueue(ctx, tx, kind, h.Tenant, h.App, m.Chat, m.ID, h.ID, msg, live != nil); err != nil {
			return ACK{}, false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return ACK{}, false, err
	}
	return ACK{h.Tenant, m.ID, reserved}, fresh, nil
}

// Book replays a committed message safely across the inbox/axis boundary.
func (i *Inbox) Book(ctx context.Context, ack ACK, l *axis.Ledger) (task, query string, err error) {
	if i.group != (GroupBinding{}) {
		return "", "", ErrScope
	}
	var sender string
	err = i.db.QueryRowContext(ctx, "SELECT sender,body FROM messages WHERE tenant=? AND message=?", ack.Tenant, ack.Message).Scan(&sender, &query)
	if err != nil {
		return
	}
	key, _ := json.Marshal([]string{"feishu", ack.Tenant, ack.Message})
	owner, _ := json.Marshal([]string{ack.Tenant, sender})
	task, err = l.CreateTaskOnce(ctx, string(key), string(owner), query)
	if err == nil {
		err = i.completeOffline(ctx, ack)
	}
	return
}

type ProjectCommand struct {
	Space, Query  string
	ReplyReserved bool
}

// ProjectQuery returns a committed command scoped to the configured project.
func (i *Inbox) ProjectQuery(ctx context.Context, ack ACK) (ProjectCommand, error) {
	if i.group == (GroupBinding{}) || ack.Tenant != i.group.Tenant {
		return ProjectCommand{}, ErrScope
	}
	cmd := ProjectCommand{Space: i.group.Space}
	err := i.db.QueryRowContext(ctx, "SELECT body,reserved FROM messages WHERE tenant=? AND message=?", ack.Tenant, ack.Message).Scan(&cmd.Query, &cmd.ReplyReserved)
	if err != nil {
		return ProjectCommand{}, ErrScope
	}
	return cmd, i.completeOffline(ctx, ack)
}

func (i *Inbox) completeOffline(ctx context.Context, ack ACK) error {
	_, err := i.db.ExecContext(ctx, "UPDATE bridge_jobs SET status='done', updated_at_ms=? WHERE job_id=? AND status='pending'", time.Now().UnixMilli(), jobID("offline_message", ack.Tenant, ack.Message))
	return err
}

func bindScope(db *sql.DB, group GroupBinding) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS inbox_scope(id INTEGER PRIMARY KEY CHECK(id=1), app TEXT, tenant TEXT, chat TEXT, space TEXT)"); err != nil {
		return err
	}
	var stored GroupBinding
	err = tx.QueryRow("SELECT app,tenant,chat,space FROM inbox_scope WHERE id=1").Scan(&stored.App, &stored.Tenant, &stored.Chat, &stored.Space)
	if errors.Is(err, sql.ErrNoRows) {
		var legacyMessages bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM messages)").Scan(&legacyMessages); err != nil {
			return err
		}
		if legacyMessages && group != (GroupBinding{}) {
			return ErrScope
		}
		if _, err = tx.Exec("INSERT INTO inbox_scope VALUES(1,?,?,?,?)", group.App, group.Tenant, group.Chat, group.Space); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if stored != group {
		return ErrScope
	}
	return tx.Commit()
}

// ReplyClaimed reports whether an outbound entity creation or attachment may
// already have occurred. A claim without a bound receipt needs reconciliation.
func (i *Inbox) ReplyClaimed(ctx context.Context, m InboundMessage) (bool, error) {
	var claimed bool
	err := i.db.QueryRowContext(ctx, "SELECT reply_claimed FROM message_routes WHERE tenant=? AND message=? AND app=? AND chat=? AND thread=?", m.Tenant, m.MessageID, m.App, m.ChatID, m.ThreadKey).Scan(&claimed)
	return claimed, err
}
