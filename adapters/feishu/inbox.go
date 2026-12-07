// Package feishu consumes offline im.message.receive_v1 envelopes.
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
	_ "github.com/mattn/go-sqlite3"
)

var ErrConflict = errors.New("delivery or message identity conflict")

type event struct {
	Schema string
	Header struct {
		Tenant string `json:"tenant_key"`
		ID     string `json:"event_id"`
		Type   string `json:"event_type"`
	}
	Event struct {
		Sender struct {
			ID struct {
				Open string `json:"open_id"`
			} `json:"sender_id"`
		}
		Message struct {
			ID      string `json:"message_id"`
			Content string
			Type    string `json:"message_type"`
		}
	}
}
type Inbox struct {
	db    *sql.DB
	limit int
}
type ACK struct {
	Tenant, Message string
	ReplyReserved   bool
}

func Open(path string, monthlyLimit int) (*Inbox, error) {
	if path == "" || monthlyLimit < 1 {
		return nil, errors.New("persistent inbox and positive quota required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "_txlock=immediate&_busy_timeout=5000&_synchronous=FULL"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS messages(tenant TEXT, message TEXT, sender TEXT NOT NULL, body TEXT NOT NULL, month TEXT NOT NULL, reserved INTEGER NOT NULL, PRIMARY KEY(tenant,message));
 CREATE INDEX IF NOT EXISTS monthly_replies ON messages(tenant,month) WHERE reserved=1;
 CREATE TABLE IF NOT EXISTS deliveries_seen(tenant TEXT, delivery TEXT, message TEXT NOT NULL, PRIMARY KEY(tenant,delivery));`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Inbox{db, monthlyLimit}, nil
}
func (i *Inbox) Close() error { return i.db.Close() }

// Receive commits the replayable command, both identities and the monthly
// simulated reply reservation together. Re-delivery never consumes a unit.
func (i *Inbox) Receive(ctx context.Context, raw []byte, at time.Time) (ACK, error) {
	var e event
	if err := json.Unmarshal(raw, &e); err != nil {
		return ACK{}, err
	}
	h, m, s := e.Header, e.Event.Message, e.Event.Sender.ID.Open
	var content struct{ Text string }
	if e.Schema != "2.0" || h.Type != "im.message.receive_v1" || h.Tenant == "" || h.ID == "" || s == "" || m.ID == "" || m.Type != "text" || json.Unmarshal([]byte(m.Content), &content) != nil || content.Text == "" || at.IsZero() {
		return ACK{}, errors.New("invalid offline text event")
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return ACK{}, err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(ctx, "SELECT message FROM deliveries_seen WHERE tenant=? AND delivery=?", h.Tenant, h.ID).Scan(&previous)
	if err == nil && previous != m.ID {
		return ACK{}, ErrConflict
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ACK{}, err
	}
	var sender, body string
	var reserved bool
	err = tx.QueryRowContext(ctx, "SELECT sender,body,reserved FROM messages WHERE tenant=? AND message=?", h.Tenant, m.ID).Scan(&sender, &body, &reserved)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		month := at.UTC().Format("2006-01")
		var used int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE tenant=? AND month=? AND reserved=1", h.Tenant, month).Scan(&used); err != nil {
			return ACK{}, err
		}
		reserved = used < i.limit
		_, err = tx.ExecContext(ctx, "INSERT INTO messages VALUES(?,?,?,?,?,?)", h.Tenant, m.ID, s, content.Text, month, reserved)
	case err == nil && (sender != s || body != content.Text):
		return ACK{}, ErrConflict
	}
	if err != nil {
		return ACK{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO deliveries_seen VALUES(?,?,?)", h.Tenant, h.ID, m.ID); err != nil {
		return ACK{}, err
	}
	if err = tx.Commit(); err != nil {
		return ACK{}, err
	}
	return ACK{h.Tenant, m.ID, reserved}, nil
}

// Book replays a committed message safely across the inbox/axis boundary.
func (i *Inbox) Book(ctx context.Context, ack ACK, l *axis.Ledger) (task, query string, err error) {
	var sender string
	err = i.db.QueryRowContext(ctx, "SELECT sender,body FROM messages WHERE tenant=? AND message=?", ack.Tenant, ack.Message).Scan(&sender, &query)
	if err != nil {
		return
	}
	key, _ := json.Marshal([]string{"feishu", ack.Tenant, ack.Message})
	owner, _ := json.Marshal([]string{ack.Tenant, sender})
	task, err = l.CreateTaskOnce(ctx, string(key), string(owner), query)
	return
}
