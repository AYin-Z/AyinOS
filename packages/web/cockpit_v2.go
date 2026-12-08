package web

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TicketTarget is the requested object. Subject and epochs come exclusively
// from the authentication adapter on both issuance and redemption.
type TicketTarget struct {
	Endpoint string `json:"endpoint"`
	MatterID string `json:"matter_id"`
	RunID    string `json:"run_id"`
	Purpose  string `json:"purpose"`
}

func (t TicketTarget) valid() bool {
	return t.MatterID != "" && t.RunID != "" && ((t.Endpoint == "stream" && t.Purpose == "events") ||
		(t.Endpoint == "pty" && (t.Purpose == "pty.read" || t.Purpose == "pty.write")))
}

type TicketIdentity struct {
	Subject, LeaseID        string
	WriterEpoch, GrantEpoch int64
}

type CockpitConfig struct {
	Origin, Profile string
	Authorize       func(*http.Request, TicketTarget) (TicketIdentity, error)
	VisibleMatters  func(*http.Request) ([]string, error)
}

type ticket struct {
	TicketTarget
	TicketIdentity
	expires time.Time
}

type cockpit struct {
	config  CockpitConfig
	mu      sync.Mutex
	tickets map[string]ticket
	now     func() time.Time
}

func NewCockpit(config CockpitConfig) http.Handler {
	c := &cockpit{config: config, tickets: make(map[string]ticket), now: time.Now}
	mux := http.NewServeMux()
	mux.Handle("GET /", cockpitAssets())
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/v1/profile", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"profile": config.Profile})
	})
	mux.HandleFunc("GET /api/v1/matters", func(w http.ResponseWriter, r *http.Request) {
		if config.VisibleMatters == nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		matters, err := config.VisibleMatters(r)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeJSON(w, map[string][]string{"matters": matters})
	})
	mux.HandleFunc("POST /api/v1/ws-ticket", c.issue)
	mux.HandleFunc("GET /api/v1/stream", c.handshake)
	mux.HandleFunc("GET /api/v1/runs/{id}/pty", c.handshake)
	return mux
}

func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func exactHeader(h http.Header, key, value string) bool {
	values := h.Values(key)
	return len(values) == 1 && values[0] == value
}

func (c *cockpit) sameOrigin(r *http.Request) bool {
	origin, err := url.Parse(c.config.Origin)
	return err == nil && origin.Host != "" && r.Host == origin.Host &&
		exactHeader(r.Header, "Origin", c.config.Origin) && exactHeader(r.Header, "Sec-Fetch-Site", "same-origin")
}

func (c *cockpit) issue(w http.ResponseWriter, r *http.Request) {
	if !c.sameOrigin(r) || c.config.Authorize == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	var target TicketTarget
	if dec.Decode(&target) != nil || dec.Decode(&struct{}{}) != io.EOF || !target.valid() {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	identity, err := c.config.Authorize(r, target)
	if err != nil || identity.Subject == "" || identity.WriterEpoch < 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	id := rand.Text()
	c.mu.Lock()
	now := c.now()
	for key, t := range c.tickets {
		if !now.Before(t.expires) {
			delete(c.tickets, key)
		}
	}
	if len(c.tickets) >= 4096 {
		c.mu.Unlock()
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	c.tickets[id] = ticket{target, identity, now.Add(30 * time.Second)}
	c.mu.Unlock()
	writeJSON(w, map[string]string{"ticket": id})
}

func websocketKey(r *http.Request) (string, bool) {
	keys := r.Header.Values("Sec-WebSocket-Key")
	if len(keys) != 1 || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		!exactHeader(r.Header, "Sec-WebSocket-Version", "13") || r.ProtoMajor != 1 || r.ProtoMinor != 1 {
		return "", false
	}
	nonce, err := base64.StdEncoding.DecodeString(keys[0])
	if err != nil || len(nonce) != 16 {
		return "", false
	}
	for _, v := range strings.Split(strings.Join(r.Header.Values("Connection"), ","), ",") {
		if strings.EqualFold(strings.TrimSpace(v), "upgrade") {
			return keys[0], true
		}
	}
	return "", false
}

func (c *cockpit) handshake(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !c.sameOrigin(r) || c.config.Authorize == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	key, ok := websocketKey(r)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	id := q.Get("ticket")
	c.mu.Lock()
	t, found := c.tickets[id]
	c.mu.Unlock()
	endpoint := "stream"
	if run := r.PathValue("id"); run != "" {
		endpoint = "pty"
		if run != t.RunID {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	}
	if !found || endpoint != t.Endpoint || !c.now().Before(t.expires) ||
		(q.Has("matter_id") && !singleParam(q, "matter_id", t.MatterID)) ||
		(q.Has("run_id") && !singleParam(q, "run_id", t.RunID)) ||
		(q.Has("writer_epoch") && !singleParam(q, "writer_epoch", strconv.FormatInt(t.WriterEpoch, 10))) ||
		(q.Has("purpose") && !singleParam(q, "purpose", t.Purpose)) || !singleParam(q, "ticket", id) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	current, err := c.config.Authorize(r, t.TicketTarget)
	if err != nil || current != t.TicketIdentity {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	c.mu.Lock()
	_, found = c.tickets[id]
	delete(c.tickets, id)
	valid := found && c.now().Before(t.expires)
	c.mu.Unlock()
	if !valid {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// Sprint 1C negotiates the upgrade and closes normally. Event and terminal
	// producers attach in a later sprint.
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer conn.Close()
	if err := conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return
	}
	digest := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if _, err := fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(digest[:])); err != nil {
		return
	}
	if _, err := rw.Write([]byte{0x88, 2, 3, 232}); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}
}

func singleParam(q url.Values, key, expected string) bool {
	return len(q[key]) == 1 && q[key][0] == expected
}
