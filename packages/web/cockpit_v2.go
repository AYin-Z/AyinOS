package web

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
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
	ExpiresAt                 time.Time
	Subject, LeaseID, Session string
	WriterEpoch, GrantEpoch   int64
}

type PTYTicket struct {
	TicketTarget
	TicketIdentity
}

// CockpitAuthority holds the grant and writer fences through bounded delivery.
type CockpitAuthority interface {
	AuthorizePTYInput(context.Context, PTYTicket, func() error) error
}

// PTYInputSink delivers one authorized frame to the run. It must honor ctx.
type PTYInputSink func(ctx context.Context, runID string, input []byte) error

type CockpitConfig struct {
	Origin, Profile    string
	TrustedAccessEmail string
	MintOwnerSession   func(http.ResponseWriter, *http.Request) error
	Authorize          func(*http.Request, TicketTarget) (TicketIdentity, error)
	Authority          CockpitAuthority
	PTYInputSink       PTYInputSink
	Orchestration      http.Handler
	Stream             *StreamHub
	DeliverEvent       func(context.Context, PTYTicket, func() error) error
	VisibleMatters     func(*http.Request) ([]string, error)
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
	assets := cockpitAssets()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		jwt := r.Header.Values("Cf-Access-Jwt-Assertion")
		if config.TrustedAccessEmail != "" && config.Profile == "prod" && strings.HasPrefix(config.Origin, "https://") && r.Method == "GET" && r.URL.EscapedPath() == "/" && c.originHost(r) && exactHeader(r.Header, "Cf-Access-Authenticated-User-Email", config.TrustedAccessEmail) && len(jwt) == 1 && strings.TrimSpace(jwt[0]) != "" && !strings.Contains(jwt[0], ",") {
			if config.MintOwnerSession == nil || config.MintOwnerSession(w, r) != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Cache-Control", "private, no-store")
		}
		assets.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/v1/profile", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"profile": config.Profile})
	})
	mux.HandleFunc("GET /api/v1/matters", func(w http.ResponseWriter, r *http.Request) {
		legacyGET := r.Method == http.MethodGet && len(r.Header.Values("Origin")) == 0 && len(r.Header.Values("Sec-Fetch-Site")) == 0 && c.originHost(r)
		if !legacyGET && !c.sameOriginGET(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if config.VisibleMatters == nil {
			if config.Orchestration == nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			config.Orchestration.ServeHTTP(w, r)
			return
		}
		matters, err := config.VisibleMatters(r)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeJSON(w, map[string][]string{"matters": matters})
	})
	registerOrchestration(mux, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if config.Orchestration == nil || !(c.sameOrigin(r) || r.Method == http.MethodGet && c.sameOriginGET(r)) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		config.Orchestration.ServeHTTP(w, r)
	}))
	mux.HandleFunc("POST /api/v1/ws-ticket", c.issue)
	mux.HandleFunc("GET /api/v1/stream", c.handshake)
	mux.HandleFunc("GET /api/v1/runs/{id}/pty", c.handshake)
	return mux
}

// LocalCockpit exposes only the direct-drive routes on the authenticated Unix listener.
func LocalCockpit(h http.Handler) http.Handler {
	mux := http.NewServeMux()
	registerOrchestration(mux, h)
	mux.Handle("POST /api/v1/runs/{id}/approval-intents", h)
	mux.Handle("POST /api/v1/matters/{id}/evaluate-ring2", h)
	return mux
}
func registerOrchestration(mux *http.ServeMux, h http.Handler) {
	for _, pattern := range []string{"GET /api/v1/matters/{id}/tree", "GET /api/v1/approvals", "POST /api/v1/approvals/{id}/decide",
		"GET /api/v1/evolutions/daily-digest", "POST /api/v1/evolutions/{id}/rollback",
		"GET /api/v1/previews", "POST /api/v1/runs/{id}/preview/decide", "GET /api/v1/lens/summary",
		"GET /api/v1/assets/nodes", "GET /api/v1/runs/{id}/trace", "GET /api/v1/strata/provenance/{id}",
		"GET /api/v1/envoys", "GET /api/v1/matters/{id}/blackboard", "POST /api/v1/runs", "POST /api/v1/matters/adopt", "POST /api/v1/runs/{id}/attach", "POST /api/v1/runs/{id}/handoff", "POST /api/v1/runs/{id}/cancel"} {
		mux.Handle(pattern, h)
	}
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

func (c *cockpit) originHost(r *http.Request) bool {
	origin, err := url.Parse(c.config.Origin)
	return err == nil && origin.Host != "" && r.Host == origin.Host
}

func (c *cockpit) sameOriginGET(r *http.Request) bool {
	return r.Method == http.MethodGet && c.originHost(r) && exactHeader(r.Header, "Sec-Fetch-Site", "same-origin") &&
		(len(r.Header.Values("Origin")) == 0 || exactHeader(r.Header, "Origin", c.config.Origin))
}

func (c *cockpit) sameOrigin(r *http.Request) bool {
	return c.originHost(r) && exactHeader(r.Header, "Origin", c.config.Origin) && exactHeader(r.Header, "Sec-Fetch-Site", "same-origin")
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
	if r.PathValue("id") == "" && len(r.Header.Values("Upgrade")) == 0 && strings.Contains(strings.Join(r.Header.Values("Accept"), ","), "text/event-stream") {
		c.serveSSE(w, r)
		return
	}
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
	var events <-chan StreamEvent
	if endpoint == "stream" && c.config.Stream != nil {
		ch, stop := c.config.Stream.Subscribe(t.TicketTarget)
		defer stop()
		events = ch
	}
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
	if err := rw.Flush(); err != nil {
		return
	}
	if endpoint == "pty" {
		c.servePTY(r.Context(), conn, rw.Reader, PTYTicket{t.TicketTarget, t.TicketIdentity})
		return
	}
	if c.config.Stream == nil {
		sendControl(conn, wsClose, closeCode(1000))
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// A disconnected peer must release an idle subscription too.
	controls := make(chan streamControl)
	go func() {
		defer cancel()
		for {
			op, p, _, failure, e := readPTYFrame(rw.Reader)
			if e != nil {
				return
			}
			if failure != 0 {
				op, p = wsClose, closeCode(failure)
			} else {
				switch op {
				case wsPong:
					continue
				case wsPing:
					op = wsPong
				case wsClose:
					p = closeReply(p)
				default:
					op, p = wsClose, closeCode(1008)
				}
			}
			select {
			case controls <- streamControl{op, p}:
			case <-ctx.Done():
				return
			}
			if op == wsClose {
				return
			}
		}
	}()
	err = c.stream(r.WithContext(ctx), PTYTicket{t.TicketTarget, t.TicketIdentity}, events, controls, func(op byte, p []byte) error {
		if op != wsText {
			return sendControl(conn, op, p)
		}
		if err := conn.SetWriteDeadline(t.writeDeadline()); err != nil {
			return err
		}
		header := []byte{0x81}
		switch {
		case len(p) < 126:
			header = append(header, byte(len(p)))
		case len(p) <= 65535:
			header = binary.BigEndian.AppendUint16(append(header, 126), uint16(len(p)))
		default:
			header = binary.BigEndian.AppendUint64(append(header, 127), uint64(len(p)))
		}
		_, err := conn.Write(append(header, p...))
		return err
	}, nil)
	if err != nil {
		sendControl(conn, wsClose, closeCode(1008))
	}
}

func singleParam(q url.Values, key, expected string) bool {
	return len(q[key]) == 1 && q[key][0] == expected
}

const (
	wsText      = 1
	wsBinary    = 2
	wsClose     = 8
	wsPing      = 9
	wsPong      = 10
	maxPTYFrame = 16 << 10
)

func closeCode(code uint16) []byte {
	return binary.BigEndian.AppendUint16(nil, code)
}

func sendControl(conn net.Conn, opcode byte, payload []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	_, err := conn.Write(append([]byte{0x80 | opcode, byte(len(payload))}, payload...))
	return err
}

// Control and data frames from a browser must be masked. Inspect extended
// lengths before allocating or reading payload bytes.
func readPTYFrame(r io.Reader) (opcode byte, payload []byte, final bool, failure uint16, err error) {
	var header [2]byte
	if _, err = io.ReadFull(r, header[:]); err != nil {
		return
	}
	final = header[0]&0x80 != 0
	opcode = header[0] & 15
	size := uint64(header[1] & 127)
	if header[0]&0x70 != 0 || header[1]&0x80 == 0 || (opcode >= 8 && (!final || size > 125)) {
		failure = 1002
		return
	}
	switch opcode {
	case 0, wsText, wsBinary, wsClose, wsPing, wsPong:
	default:
		failure = 1002
		return
	}
	switch size {
	case 126:
		var n uint16
		err = binary.Read(r, binary.BigEndian, &n)
		size = uint64(n)
		if size < 126 {
			failure = 1002
		}
	case 127:
		err = binary.Read(r, binary.BigEndian, &size)
		if size < 65536 || size>>63 != 0 {
			failure = 1002
		}
	}
	if err != nil || failure != 0 {
		return
	}
	if size > maxPTYFrame {
		failure = 1009
		return
	}
	var mask [4]byte
	if _, err = io.ReadFull(r, mask[:]); err != nil {
		return
	}
	payload = make([]byte, int(size))
	if _, err = io.ReadFull(r, payload); err != nil {
		return
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return
}

func closeReply(payload []byte) []byte {
	if len(payload) == 0 {
		return nil
	}
	if len(payload) < 2 {
		return closeCode(1002)
	}
	code := binary.BigEndian.Uint16(payload)
	if code < 1000 || code == 1004 || code == 1005 || code == 1006 || (code > 1014 && code < 3000) || code >= 5000 {
		return closeCode(1002)
	}
	if !utf8.Valid(payload[2:]) {
		return closeCode(1007)
	}
	return payload
}

func (c *cockpit) servePTY(ctx context.Context, conn net.Conn, r io.Reader, t PTYTicket) {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var fragment byte
	var pending []byte
	for {
		if err := conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
			return
		}
		op, payload, final, failure, err := readPTYFrame(r)
		if err != nil {
			return
		}
		if failure != 0 {
			sendControl(conn, wsClose, closeCode(failure))
			return
		}
		switch op {
		case wsClose:
			sendControl(conn, wsClose, closeReply(payload))
			return
		case wsPing:
			if sendControl(conn, wsPong, payload) != nil {
				return
			}
			continue
		case wsPong:
			continue
		}
		if t.Purpose != "pty.write" || c.config.Authority == nil {
			sendControl(conn, wsClose, closeCode(1008))
			return
		}
		if (op == 0) != (fragment != 0) {
			sendControl(conn, wsClose, closeCode(1002))
			return
		}
		if len(pending)+len(payload) > maxPTYFrame {
			sendControl(conn, wsClose, closeCode(1009))
			return
		}
		if op != 0 {
			fragment = op
		}
		// Authorize even intermediate fragments. Deliver only a complete
		// message so rejected or malformed input never reaches the terminal.
		frameCtx, cancel := context.WithTimeout(ctx, time.Second)
		failure = 1008
		err = c.config.Authority.AuthorizePTYInput(frameCtx, t, func() error {
			pending = append(pending, payload...)
			if !final {
				return nil
			}
			if fragment == wsText && !utf8.Valid(pending) {
				failure = 1007
				return fmt.Errorf("invalid UTF-8")
			}
			failure = 1011
			if c.config.PTYInputSink == nil {
				return fmt.Errorf("PTY input unavailable")
			}
			return c.config.PTYInputSink(frameCtx, t.RunID, pending)
		})
		cancel()
		if err != nil {
			sendControl(conn, wsClose, closeCode(failure))
			return
		}
		if final {
			fragment, pending = 0, nil
		}
	}
}

type StreamEvent struct {
	WithActive  func(context.Context, func() error) error `json:"-"`
	WriterEpoch int64                                     `json:"-"`
	GrantEpoch  int64                                     `json:"-"`
	Type        string                                    `json:"type"`
	MatterID    string                                    `json:"matter_id"`
	RunID       string                                    `json:"run_id"`
	StepID      string                                    `json:"step_id,omitempty"`
	Delta       string                                    `json:"delta,omitempty"`
	State       string                                    `json:"state,omitempty"`
}

// Slow consumers reconnect and refresh their projections. Never block a kernel
// transition on a browser or silently deliver an incomplete delta sequence.
type StreamHub struct {
	mu   sync.Mutex
	subs map[chan StreamEvent]TicketTarget
}

func (h *StreamHub) Subscribe(t TicketTarget) (<-chan StreamEvent, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = make(map[chan StreamEvent]TicketTarget)
	}
	ch := make(chan StreamEvent, 32)
	h.subs[ch] = t
	return ch, func() { h.mu.Lock(); defer h.mu.Unlock(); delete(h.subs, ch) }
}
func (h *StreamHub) Publish(e StreamEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch, t := range h.subs {
		if t.MatterID != e.MatterID || t.RunID != e.RunID {
			continue
		}
		select {
		case ch <- e:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

type streamControl struct {
	op      byte
	payload []byte
}

func (c *cockpit) stream(r *http.Request, t PTYTicket, events <-chan StreamEvent, controls <-chan streamControl, send func(byte, []byte) error, open func() error) error {
	visit := func(write func() error) error {
		if c.config.DeliverEvent != nil {
			return c.config.DeliverEvent(r.Context(), t, write)
		}
		id, err := c.config.Authorize(r, t.TicketTarget)
		if err != nil || id != t.TicketIdentity {
			return fmt.Errorf("stream authorization changed")
		}
		return write()
	}
	if open != nil {
		if err := visit(open); err != nil {
			return err
		}
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case ctrl := <-controls:
			if err := send(ctrl.op, ctrl.payload); err != nil || ctrl.op == wsClose {
				return err
			}
		case <-tick.C:
			if err := visit(func() error { return nil }); err != nil {
				return err
			}
		case event, ok := <-events:
			if !ok {
				return fmt.Errorf("stream overflow")
			}
			if event.WriterEpoch != 0 && (event.WriterEpoch != t.WriterEpoch || event.GrantEpoch != t.GrantEpoch) {
				continue
			}
			p, err := json.Marshal(event)
			if err != nil {
				return err
			}
			if err := visit(func() error {
				write := func() error { return send(wsText, p) }
				if event.WithActive != nil {
					return event.WithActive(r.Context(), write)
				}
				return write()
			}); err != nil {
				return err
			}
			if event.Type == "dag.node_state" && (event.State == "succeeded" || event.State == "failed") && event.WriterEpoch != 0 {
				return nil
			}
		}
	}
}
func (c *cockpit) serveSSE(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	t := TicketTarget{"stream", q.Get("matter_id"), q.Get("run_id"), "events"}
	if c.config.Stream == nil || c.config.Authorize == nil || !c.sameOriginGET(r) || !t.valid() || !singleParam(q, "matter_id", t.MatterID) || !singleParam(q, "run_id", t.RunID) {
		w.WriteHeader(403)
		return
	}
	id, err := c.config.Authorize(r, t)
	if err != nil || id.Subject == "" || id.WriterEpoch < 1 {
		w.WriteHeader(403)
		return
	}
	rc := http.NewResponseController(w)
	opened := false
	events, stop := c.config.Stream.Subscribe(t)
	defer stop()
	err = c.stream(r, PTYTicket{t, id}, events, nil, func(_ byte, p []byte) error {
		if err := rc.SetWriteDeadline(id.writeDeadline()); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", p); err != nil {
			return err
		}
		if err := rc.Flush(); err != nil {
			return err
		}
		return rc.SetWriteDeadline(time.Time{})
	}, func() error {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		if err := rc.SetWriteDeadline(id.writeDeadline()); err != nil {
			return err
		}
		opened = true
		if err := rc.Flush(); err != nil {
			return err
		}
		return rc.SetWriteDeadline(time.Time{})
	})
	if err != nil && !opened {
		w.WriteHeader(403)
	}
}

func (id TicketIdentity) writeDeadline() time.Time {
	deadline := time.Now().Add(time.Second)
	if !id.ExpiresAt.IsZero() && id.ExpiresAt.Before(deadline) {
		return id.ExpiresAt
	}
	return deadline
}
