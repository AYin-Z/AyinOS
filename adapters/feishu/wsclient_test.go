package feishu

import (
	"ayinos/axis"
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPbbp2Wire(t *testing.T) {
	// Independent protobuf vector, including a required zero, repeated
	// key/value submessage, 2-byte varint, bytes and all optional strings.
	golden := []byte{8, 0xac, 2, 16, 0, 24, 3, 32, 1, 42, 6, 10, 1, 'k', 18, 1, 'v', 50, 1, 'e', 58, 1, 't', 66, 2, 0, 255, 74, 1, 'n'}
	f := Frame{300, 0, 3, 1, []Header{{"k", "v"}}, "e", "t", []byte{0, 255}, "n"}
	data, err := f.MarshalBinary()
	if err != nil || !bytes.Equal(data, golden) {
		t.Fatalf("wire %x, %v", data, err)
	}
	var got Frame
	withUnknown := append(bytes.Clone(golden), 0x50, 1, 0x59, 0, 1, 2, 3, 4, 5, 6, 7, 0x65, 0, 1, 2, 3)
	if err := got.UnmarshalBinary(withUnknown); err != nil || !reflect.DeepEqual(got, f) {
		t.Fatalf("%+v %v", got, err)
	}
	got.SetHeader("k", "next")
	got.SetHeader("new", "value")
	if len(got.Headers) != 2 || got.Header("k") != "next" || got.Header("new") != "value" {
		t.Fatal(got.Headers)
	}
	if err := got.UnmarshalBinary([]byte{24, 3, 32, 1}); err != nil || got.Method != 1 || got.Service != 3 || got.SeqID != 0 || got.LogID != 0 {
		t.Fatal("proto3 omitted zero fields", err)
	}
	minimal := []byte{8, 0, 16, 0, 24, 0, 32, 0}
	excess := bytes.Clone(minimal)
	for range 129 {
		excess = append(excess, 42, 4, 10, 0, 18, 0)
	}
	for _, b := range [][]byte{nil, {0}, {8, 128}, append(bytes.Clone(minimal), 67), append(bytes.Clone(minimal), 66, 128), append(bytes.Clone(minimal), 66, 2, 1), append(bytes.Clone(minimal), 42, 1, 10), append(bytes.Clone(minimal), 0x55, 0), append(bytes.Clone(minimal), 66, 255, 255, 255, 255, 255, 255, 255, 255, 255, 2), excess, make([]byte, MaxFramePayload+1)} {
		if err := got.UnmarshalBinary(b); err == nil {
			t.Fatal("accepted malformed wire")
		}
	}
	for _, f := range []Frame{{Payload: make([]byte, MaxFramePayload)}, {Headers: make([]Header, 129)}} {
		if _, err := f.MarshalBinary(); err == nil {
			t.Fatal("encoded oversized frame")
		}
	}
}

func testConfig() Config {
	return Config{AppID: "app-a", AppSecret: "fixture", TenantKey: "tenant-a", SurfaceMode: "owner", ChatID: "chat-a"}
}

func TestSecretFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.env")
	contents := "# fixture\nFEISHU_APP_ID=app-a\nFEISHU_APP_SECRET=fixture\nFEISHU_TENANT_KEY=tenant-a\nFEISHU_CHAT_ID=chat-a\nFEISHU_SPACE_ID=external:test\nFEISHU_SURFACE_MODE=project_group\nFEISHU_FORGE_ORIGIN=https://forge.example.invalid\n"
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadEnvFile(path)
	want := testConfig()
	want.SurfaceMode = "project_group"
	want.SpaceID = "external:test"
	want.ForgeOrigin = "https://forge.example.invalid"
	want.BaseURL = defaultBaseURL
	if err != nil || got != want {
		t.Fatal("private config did not roundtrip", err)
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{path + ".link", filepath.Dir(path)} {
		if _, err := LoadEnvFile(bad); err == nil {
			t.Fatal("accepted nonregular credential path")
		}
	}
	for _, mode := range []os.FileMode{0700, 0644, 0640, 0400} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadEnvFile(path); err == nil {
			t.Fatal("accepted non-private file")
		}
	}
}

func TestEndpointPolicyAndRedirect(t *testing.T) {
	var leaks atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaks.Add(1) }))
	defer sink.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	cfg := testConfig()
	c := LongConnClient{Config: cfg}
	for _, base := range []string{sink.URL, "http://outside.example.invalid", "https://user@outside.example.invalid", "https://outside.example.invalid/?x=1"} {
		c.Config.BaseURL = base
		if _, err := c.bootstrap(t.Context(), &ClientConfig{}); !errors.Is(err, errEndpoint) {
			t.Fatal(base, err)
		}
	}
	c.Config.BaseURL = redirect.URL
	c.Config.AllowLoopbackInsecure = true
	if _, err := c.bootstrap(t.Context(), &ClientConfig{}); err == nil {
		t.Fatal("redirect accepted")
	}
	if _, err := NewOpenAPIClient(c.Config).TenantAccessToken(t.Context()); err == nil {
		t.Fatal("token redirected")
	}
	if leaks.Load() != 0 {
		t.Fatal("credentials reached redirect destination")
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":0,"data":{"URL":"ws://outside.example.invalid/ws"}}`)
	}))
	defer mock.Close()
	c.Config.BaseURL = mock.URL
	if _, err := c.bootstrap(t.Context(), &ClientConfig{}); !errors.Is(err, errEndpoint) {
		t.Fatal(err)
	}
	c.Config.BaseURL = "http://outside.example.invalid"
	if _, err := c.bootstrap(t.Context(), &ClientConfig{}); !errors.Is(err, errEndpoint) {
		t.Fatal(err)
	}
	for _, raw := range []string{"ws://localhost:8080/ws", "ws://[::1]/ws"} {
		if _, err := endpointURL(raw, "wss", true); err != nil {
			t.Fatal(err)
		}
		if _, err := endpointURL(raw, "wss", false); err == nil {
			t.Fatal("missing opt-in")
		}
	}
}

type mockPeer struct {
	net.Conn
	in *bufio.Reader
}
type apiCall struct {
	method, path, query string
	body                []byte
}
type mockFeishu struct {
	server       *httptest.Server
	peers        chan mockPeer
	calls        chan apiCall
	boot, tokens atomic.Int32
	config       Config
}

func newMockFeishu(t *testing.T) *mockFeishu {
	t.Helper()
	m := &mockFeishu{peers: make(chan mockPeer, 4), calls: make(chan apiCall, 64), config: testConfig()}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/callback/ws/endpoint":
			var auth struct{ AppID, AppSecret string }
			if err := json.Unmarshal(body, &auth); err != nil || auth.AppID != "app-a" || auth.AppSecret != "fixture" || r.Method != "POST" {
				t.Error("bad bootstrap")
			}
			m.boot.Add(1)
			fmt.Fprintf(w, `{"code":0,"data":{"URL":"ws://%s/socket?service_id=42","ClientConfig":{"ReconnectCount":2,"ReconnectInterval":1,"PingInterval":60}}}`, r.Host)
			return
		case "/socket":
			key, err := base64.StdEncoding.DecodeString(r.Header.Get("Sec-WebSocket-Key"))
			if err != nil || len(key) != 16 || r.Header.Get("Sec-WebSocket-Version") != "13" || r.URL.Query().Get("service_id") != "42" {
				t.Error("bad upgrade")
				return
			}
			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + wsGUID))
			_, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
			if err != nil || rw.Flush() != nil {
				t.Error("handshake write failed")
				conn.Close()
				return
			}
			m.peers <- mockPeer{conn, rw.Reader}
			return
		case "/open-apis/auth/v3/tenant_access_token/internal":
			var auth map[string]string
			if json.Unmarshal(body, &auth) != nil || auth["app_id"] != "app-a" || auth["app_secret"] != "fixture" || r.Method != "POST" {
				t.Error("bad token request")
			}
			m.tokens.Add(1)
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture-bearer","expire":7200}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture-bearer" {
			t.Error("missing token")
		}
		m.calls <- apiCall{r.Method, r.URL.Path, r.URL.RawQuery, body}
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/reactions"):
			fmt.Fprint(w, `{"code":0,"data":{"reaction_id":"reaction"}}`)
		case r.URL.Path == "/open-apis/cardkit/v1/cards" && r.Method == "POST":
			fmt.Fprint(w, `{"code":0,"data":{"card_id":"entity"}}`)
		case strings.HasSuffix(r.URL.Path, "/reply") || r.URL.Path == "/open-apis/im/v1/messages":
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"reply"}}`)
		case strings.HasSuffix(r.URL.Path, "/settings"):
			if r.Method != http.MethodPatch {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			fmt.Fprint(w, `{"code":0}`)
		case r.Method == "PUT" || r.Method == "DELETE":
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error("unexpected API request", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(m.server.Close)
	m.config.BaseURL = m.server.URL
	m.config.AllowLoopbackInsecure = true
	return m
}

func take[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for mock")
		var z T
		return z
	}
}

func (m *mockFeishu) call(t *testing.T, method, path string) apiCall {
	t.Helper()
	c := take(t, m.calls)
	if c.method != method || c.path != "/open-apis/"+path {
		t.Fatalf("expected %s %s, got %s %s", method, path, c.method, c.path)
	}
	return c
}

func (p mockPeer) send(t *testing.T, opcode byte, body []byte) {
	t.Helper()
	packet := []byte{opcode}
	switch n := len(body); {
	case n < 126:
		packet = append(packet, byte(n))
	case n <= 65535:
		packet = binary.BigEndian.AppendUint16(append(packet, 126), uint16(n))
	default:
		packet = binary.BigEndian.AppendUint64(append(packet, 127), uint64(n))
	}
	if _, err := p.Write(append(packet, body...)); err != nil {
		t.Fatal(err)
	}
}

func (p mockPeer) read(t *testing.T, opcode byte) []byte {
	t.Helper()
	if err := p.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var h [8]byte
	if _, err := io.ReadFull(p.in, h[:2]); err != nil {
		t.Fatal(err)
	}
	if h[0] != 0x80|opcode || h[1]&128 == 0 {
		t.Fatalf("unexpected opcode, fragmentation or masking: %x", h[:2])
	}
	n := uint64(h[1] & 127)
	switch n {
	case 126:
		if _, err := io.ReadFull(p.in, h[:2]); err != nil {
			t.Fatal(err)
		}
		n = uint64(binary.BigEndian.Uint16(h[:]))
	case 127:
		if _, err := io.ReadFull(p.in, h[:]); err != nil {
			t.Fatal(err)
		}
		n = binary.BigEndian.Uint64(h[:])
	}
	if n > MaxFramePayload {
		t.Fatal("oversize client output")
	}
	var mask [4]byte
	if _, err := io.ReadFull(p.in, mask[:]); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(p.in, body); err != nil {
		t.Fatal(err)
	}
	for i := range body {
		body[i] ^= mask[i%4]
	}
	return body
}

func packet(t *testing.T, f Frame) []byte {
	t.Helper()
	p, err := f.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (p mockPeer) frame(t *testing.T) Frame {
	t.Helper()
	var f Frame
	if err := f.UnmarshalBinary(p.read(t, 2)); err != nil {
		t.Fatal(err)
	}
	return f
}

func (p mockPeer) ack(t *testing.T, f Frame, budget time.Duration) CallbackResponse {
	t.Helper()
	start := time.Now()
	p.send(t, 0x82, packet(t, f))
	got := p.frame(t)
	if elapsed := time.Since(start); elapsed >= budget || got.SeqID != f.SeqID || got.LogID != f.LogID || got.Service != f.Service {
		t.Fatalf("ack identity or time, elapsed %v", elapsed)
	}
	var response CallbackResponse
	if err := json.Unmarshal(got.Payload, &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func dataFrame(kind string, p []byte) Frame {
	return Frame{Method: 1, Service: 42, SeqID: 22, LogID: 33, Headers: []Header{{"type", kind}}, Payload: p}
}

func TestWSBridgeEndToEnd(t *testing.T) {
	i, _ := testInbox(t, DefaultMonthlyLimit)
	m := newMockFeishu(t)
	b, err := NewBridge(m.config, i)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	received := make(chan InboundMessage, 3)
	publisher := make(chan *CardSession, 1)
	events := make(chan CardEvent, 4)
	result := make(chan error, 1)
	var authorized atomic.Bool
	authorized.Store(true)
	b.MessageHandler = func(ctx context.Context, msg InboundMessage) error {
		received <- msg
		session, err := b.NewCardPublisher(ctx, msg, func(context.Context) (bool, error) { return authorized.Load(), nil })
		if err == nil {
			publisher <- session
			err = i.RunCard(ctx, CardOptions{Tenant: msg.Tenant, App: msg.App, Chat: msg.ChatID}, events, session.Publish)
		}
		result <- err
		return err
	}
	feedback := make(chan ReworkFeedback, 2)
	approvals := make(chan ApprovalAction, 2)
	b.FeedbackHandler = func(_ context.Context, f ReworkFeedback) error { feedback <- f; return nil }
	b.ApprovalHandler = func(_ context.Context, a ApprovalAction) error { approvals <- a; return nil }
	stopped := make(chan error, 1)
	go func() { stopped <- b.Run(ctx) }()
	p := take(t, m.peers)
	defer p.Close()
	raw := messageJSON("user", "thread", "root", "", "chat-a", "app-a", "in")
	// Both levels of fragmentation. Interleave a WS ping inside a binary
	// message, then deliver the application chunks out of sequence.
	f := dataFrame("event", raw[len(raw)/2:])
	f.SetHeader("sum", "2")
	f.SetHeader("seq", "1")
	f.SetHeader("message_id", "envelope")
	wire := packet(t, f)
	p.send(t, 2, wire[:7])
	p.send(t, 0x89, []byte("ping"))
	if string(p.read(t, 10)) != "ping" {
		t.Fatal("bad WS pong")
	}
	p.send(t, 0x80, wire[7:])
	f.SetHeader("seq", "0")
	f.Payload = raw[:len(raw)/2]
	if r := p.ack(t, f, 500*time.Millisecond); r.Code != 200 {
		t.Fatal(r)
	}
	msg := take(t, received)
	if msg != (InboundMessage{"tenant-a", "app-a", "chat-a", "in", "thread", "human", "owner:personal", "hello", true}) {
		t.Fatalf("message %+v", msg)
	}
	var exists int
	if err := i.db.QueryRow("SELECT count(*) FROM messages WHERE message='in'").Scan(&exists); err != nil || exists != 1 {
		t.Fatal("handler preceded commit", err)
	}
	const reactions = "im/v1/messages/in/reactions"
	if c := m.call(t, "POST", reactions); !strings.Contains(string(c.body), `"emoji_type":"Typing"`) {
		t.Fatal(string(c.body))
	}
	const cards = "cardkit/v1/cards"
	create := m.call(t, "POST", cards)
	if !decodeCard(t, CardUpdate{JSON: create.body, Operation: CardCreate}).Config.Streaming {
		t.Fatal("initial streaming disabled")
	}
	sent := m.call(t, "POST", "im/v1/messages/in/reply")
	var send struct {
		Content, MsgType string
		InThread         bool `json:"reply_in_thread"`
	}
	if json.Unmarshal(sent.body, &send) != nil || !send.InThread || !strings.Contains(send.Content, `"card_id":"entity"`) {
		t.Fatal(string(sent.body))
	}
	// Disconnect while the worker is still waiting for model output.
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p = take(t, m.peers)
	defer p.Close()
	if r := p.ack(t, dataFrame("event", raw), 500*time.Millisecond); r.Code != 200 {
		t.Fatal("duplicate", r)
	}
	if m.boot.Load() != 2 {
		t.Fatal("missing fresh bootstrap")
	}
	session := take(t, publisher)
	if id, mid := session.IDs(); id != "entity" || mid != "reply" {
		t.Fatal(id, mid)
	}
	events <- CardEvent{Delta: "progress"}
	progress := m.call(t, "PUT", cards+"/entity")
	card := decodeCard(t, CardUpdate{Operation: CardReplace, Sequence: 1, JSON: progress.body})
	if card.Body.Elements[0].Text.Content != "progress" {
		t.Fatal("missing progress")
	}
	authorized.Store(false)
	events <- CardEvent{Delta: "-restricted"}
	redacted := m.call(t, "PUT", cards+"/entity")
	card = decodeCard(t, CardUpdate{Operation: CardReplace, Sequence: 2, JSON: redacted.body})
	if card.Body.Elements[0].Text.Content != "处理中" || len(card.Body.Elements) != 1 {
		t.Fatal("revoked projection exposed progress")
	}
	action := bindTestAction(t, i, ActionApprove)
	authorized.Store(true)
	events <- CardEvent{Final: &CardFinal{Body: "finished", Actions: []CardAction{action}}}
	disable := m.call(t, "PATCH", cards+"/entity/settings")
	decodeCard(t, CardUpdate{Operation: CardDisableStreaming, Sequence: 3, JSON: disable.body})
	final := m.call(t, "PUT", cards+"/entity")
	card = decodeCard(t, CardUpdate{Operation: CardReplace, Sequence: 4, JSON: final.body})
	if card.Config.Streaming || len(card.Body.Elements) != 2 || card.Body.Elements[1].Behaviors[0].Value != action.value {
		t.Fatal("missing terminal button")
	}
	if err := take(t, result); err != nil {
		t.Fatal(err)
	}
	m.call(t, "DELETE", reactions+"/reaction")
	if c := m.call(t, "POST", reactions); !strings.Contains(string(c.body), `"emoji_type":"DONE"`) {
		t.Fatal("missing DONE")
	}
	if r := p.ack(t, dataFrame("event", reactionJSON("tenant-a", "user", "THUMBSDOWN")), 500*time.Millisecond); r.Code != 200 {
		t.Fatal(r)
	}
	if f := take(t, feedback); f.Tenant != "tenant-a" || f.MessageID != "reply" || f.SenderOpenID != "human" || f.EmojiType != "THUMBSDOWN" || f.RecordedAt.IsZero() {
		t.Fatal(f)
	}
	for j, expected := range []string{"success", "info"} {
		cb := callbackJSON(t, callbackType, strconv.Itoa(j), "human", action.value)
		r := p.ack(t, dataFrame("card", cb), 400*time.Millisecond)
		var toast CallbackACK
		if r.Code != 200 || json.Unmarshal(r.Data, &toast) != nil || toast.Toast.Type != expected {
			t.Fatal("unexpected callback ACK", r.Code, string(r.Data))
		}
	}
	if a := take(t, approvals); a.Kind != ActionApprove || a.Level != LevelL2 || a.ActionDigest != action.binding.ActionDigest || a.Actor != "human" || a.EventID != "0" {
		t.Fatal(a)
	}
	legacy := callbackJSON(t, legacyCallbackType, "old", "human", action.value)
	if r := p.ack(t, dataFrame("card", legacy), 400*time.Millisecond); r.Code == 200 {
		t.Fatal("legacy action accepted")
	}
	ping := Frame{Headers: []Header{{"type", "ping"}}, Payload: []byte(`{"PingInterval":1}`)}
	p.send(t, 0x82, packet(t, ping))
	if pong := p.frame(t); pong.Method != 0 || pong.Header("type") != "pong" {
		t.Fatal(pong)
	}
	if tick := p.frame(t); tick.Method != 0 || tick.Header("type") != "ping" || tick.Service != 42 {
		t.Fatal(tick)
	}
	cancel()
	goodbye := p.read(t, 8)
	p.send(t, 0x88, goodbye)
	if err := take(t, stopped); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(received) != 0 || len(approvals) != 0 || m.tokens.Load() != 1 {
		t.Fatal("duplicate handler or token fetch")
	}
}

func TestProjectBridgeAndQueueBackpressure(t *testing.T) {
	m := newMockFeishu(t)
	c := m.config
	c.SurfaceMode = "project_group"
	c.SpaceID = "external:test"
	i, err := OpenProject(filepath.Join(t.TempDir(), "project.db"), DefaultMonthlyLimit, GroupBinding{c.AppID, c.TenantKey, c.ChatID, c.SpaceID})
	if err != nil {
		t.Fatal(err)
	}
	defer i.Close()
	if _, err := NewBridge(m.config, i); !errors.Is(err, ErrScope) {
		t.Fatal("owner bridge on group inbox", err)
	}
	b, err := NewBridge(c, i)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	hold := make(chan struct{})
	started := make(chan InboundMessage, 1)
	var handled atomic.Int32
	b.MessageHandler = func(ctx context.Context, msg InboundMessage) error {
		if handled.Add(1) == 1 {
			started <- msg
			select {
			case <-hold:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	b.ApprovalHandler = func(context.Context, ApprovalAction) error { return errors.New("unexpected group approval") }
	stopped := make(chan error, 1)
	go func() { stopped <- b.Run(ctx) }()
	p := take(t, m.peers)
	defer p.Close()
	raw := messageJSON("user", "", "root", "", "chat-a", "app-a", "group")
	for _, typ := range []string{"bot", "app", ""} {
		if r := p.ack(t, dataFrame("event", messageJSON(typ, "", "root", "", "chat-a", "app-a", "group")), 500*time.Millisecond); r.Code != 200 {
			t.Fatal(r)
		}
	}
	for _, replace := range []string{"tenant-a", "app-a", "chat-a"} {
		if r := p.ack(t, dataFrame("event", bytes.ReplaceAll(raw, []byte(replace), []byte("other"))), 500*time.Millisecond); r.Code == 200 {
			t.Fatal("accepted mismatched", replace)
		}
	}
	foreignSender := bytes.Replace(raw, []byte(`"sender_type":"user"`), []byte(`"sender_type":"user","tenant_key":"other"`), 1)
	if r := p.ack(t, dataFrame("event", foreignSender), 500*time.Millisecond); r.Code != 403 {
		t.Fatal("accepted mismatched sender tenant")
	}
	owner, _ := testInbox(t, 100)
	a := bindTestAction(t, owner, ActionUndo)
	if r := p.ack(t, dataFrame("card", callbackJSON(t, callbackType, "click", "human", a.value)), 400*time.Millisecond); r.Code == 200 {
		t.Fatal("accepted personal callback")
	}
	if r := p.ack(t, dataFrame("event", raw), 500*time.Millisecond); r.Code != 200 {
		t.Fatal(r)
	}
	if msg := take(t, started); msg.ThreadKey != "root" || msg.SpaceID != c.SpaceID {
		t.Fatal(msg)
	}
	for n := range bridgeQueueSize {
		g := messageJSON("user", "", "", "", "chat-a", "app-a", strconv.Itoa(n))
		if r := p.ack(t, dataFrame("event", g), 500*time.Millisecond); r.Code != 200 {
			t.Fatal("capacity", n, r)
		}
	}
	full := messageJSON("user", "", "", "", "chat-a", "app-a", "overflow")
	if r := p.ack(t, dataFrame("event", full), 500*time.Millisecond); r.Code == 200 {
		t.Fatal("lost job on queue overflow")
	}
	var n int
	if err := i.db.QueryRow("SELECT count(*) FROM messages").Scan(&n); err != nil || n != bridgeQueueSize+1 {
		t.Fatal(n, err)
	}
	cancel()
	p.send(t, 0x88, p.read(t, 8))
	if err := take(t, stopped); !errors.Is(err, context.Canceled) || handled.Load() != 1 {
		t.Fatal("in-flight handler did not stop cleanly", handled.Load(), err)
	}
	if err := i.db.QueryRow("SELECT count(*) FROM bridge_jobs WHERE status='pending'").Scan(&n); err != nil || n != bridgeQueueSize+1 {
		t.Fatal("lost pending jobs after cancel", n, err)
	}
}

func TestRing0OpenAPICard(t *testing.T) {
	m := newMockFeishu(t)
	i, _ := testInbox(t, 100)
	api := NewOpenAPIClient(m.config)
	s, err := api.NewCardPublisher(t.Context(), PublisherOptions{ChatID: "chat-a"})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan CardEvent, 1)
	o := CardOptions{Tenant: "tenant-a", App: "app-a", Chat: "chat-a", Ring0: true, ForgeOrigin: "https://forge.example.invalid"}
	result := make(chan error, 1)
	go func() { result <- i.RunCard(t.Context(), o, events, s.Publish) }()
	const path = "cardkit/v1/cards"
	initial := m.call(t, "POST", path)
	sent := m.call(t, "POST", "im/v1/messages")
	if sent.query != "receive_id_type=chat_id" || !strings.Contains(string(sent.body), `"receive_id":"chat-a"`) {
		t.Fatal("incorrect chat destination")
	}
	events <- CardEvent{Delta: "restricted body"}
	progress := m.call(t, "PUT", path+"/entity")
	link := o.ForgeOrigin + "/review/fixture"
	events <- CardEvent{Final: &CardFinal{Body: "restricted body", Summary: "cleared", ForgeURL: link}}
	m.call(t, "PATCH", path+"/entity/settings")
	final := m.call(t, "PUT", path+"/entity")
	for _, c := range []apiCall{initial, progress, final} {
		if bytes.Contains(c.body, []byte("restricted")) || bytes.Contains(c.body, []byte("action_token")) || bytes.Contains(c.body, []byte("button")) {
			t.Fatal("Ring-0 detail or action leaked")
		}
	}
	last := decodeCard(t, CardUpdate{Operation: CardReplace, Sequence: 3, JSON: final.body})
	if len(last.Body.Elements) != 2 || last.Body.Elements[0].Text.Content != "cleared" || !strings.Contains(last.Body.Elements[1].Content, link) {
		t.Fatal("missing cleared summary or Forge link")
	}
	if err := take(t, result); err != nil {
		t.Fatal(err)
	}
}

func TestChunkCacheBounds(t *testing.T) {
	now := time.Now()
	cache := chunkCache{}
	f := dataFrame("event", []byte{1})
	f.SetHeader("sum", "2")
	f.SetHeader("seq", "0")
	for n := range maxPendingMessages {
		f.SetHeader("message_id", strconv.Itoa(n))
		if _, ready, err := cache.accept(f, now); err != nil || ready {
			t.Fatal(n, err)
		}
	}
	f.SetHeader("message_id", "another")
	if _, _, err := cache.accept(f, now); err == nil {
		t.Fatal("unbounded chunks")
	}
	now = now.Add(chunkTTL)
	if _, _, err := cache.accept(f, now); err != nil || len(cache) != 1 {
		t.Fatal("expired cache", len(cache), err)
	}
	if _, ready, err := cache.accept(f, now); err != nil || ready {
		t.Fatal("identical chunk replay")
	}
	f.Payload = []byte{2}
	if _, _, err := cache.accept(f, now); err == nil {
		t.Fatal("conflicting chunk replay")
	}
	f.SetHeader("seq", "1")
	f.Payload = make([]byte, MaxFramePayload)
	if _, _, err := cache.accept(f, now); err == nil {
		t.Fatal("oversized assembled message")
	}
	for _, v := range []string{"-1", "129", "nan"} {
		f.SetHeader("sum", v)
		if _, _, err := cache.accept(f, now); err == nil {
			t.Fatal("invalid chunk count", v)
		}
	}
}

func TestWSReaderAndHandshakeRejection(t *testing.T) {
	for _, wire := range [][]byte{{0x82, 128}, {0x82, 126, 0, 1}, {0x82, 127, 0x80, 0, 0, 0, 0, 0, 0, 1}, {0x89, 126}, {9, 0}, {0x80, 0}, {0x85, 0}, {0xc2, 0}, {0x88, 1, 1}, {0x88, 2, 3, 238}, {2, 0, 0x82, 0}} {
		w := webSocket{reader: bufio.NewReader(bytes.NewReader(wire))}
		if _, _, err := w.read(); !errors.Is(err, errWS) {
			t.Fatal(wire, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "websocket")
		w.Header().Set("Sec-WebSocket-Accept", "wrong")
		w.WriteHeader(101)
	}))
	defer server.Close()
	u, err := endpointURL("ws"+strings.TrimPrefix(server.URL, "http"), "wss", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dialWS(t.Context(), u); !errors.Is(err, errWS) {
		t.Fatal("invalid accept digest", err)
	}
}

func TestSlowIngestionAndReconnectCancellation(t *testing.T) {
	m := newMockFeishu(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	unblock := make(chan struct{})
	defer close(unblock)
	var called atomic.Int32
	c := LongConnClient{Config: m.config, OnEvent: func(ctx context.Context, _ string, _ []byte) ([]byte, error) {
		called.Add(1)
		<-unblock
		return nil, ctx.Err()
	}}
	stopped := make(chan error, 1)
	go func() { stopped <- c.Run(ctx) }()
	p := take(t, m.peers)
	defer p.Close()
	f := dataFrame("event", []byte("input"))
	for range 3 {
		if r := p.ack(t, f, 500*time.Millisecond); r.Code == 200 {
			t.Fatal("slow ingestion ACKed as committed")
		}
	}
	if called.Load() != 1 {
		t.Fatal("unbounded blocked handlers")
	}
	p.send(t, 0x88, []byte{3, 232})
	p.read(t, 8)
	start := time.Now()
	cancel()
	if err := take(t, stopped); !errors.Is(err, context.Canceled) || time.Since(start) > 500*time.Millisecond {
		t.Fatal("reconnect delay ignored cancellation", err)
	}
}

func TestTokenSingleFlightRefreshAndCancellation(t *testing.T) {
	var hits atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		fmt.Fprintf(w, `{"code":0,"tenant_access_token":"token-%d","expire":3600}`, n)
	}))
	defer server.Close()
	c := testConfig()
	c.AllowLoopbackInsecure = true
	c.BaseURL = server.URL
	api := NewOpenAPIClient(c)
	type result struct {
		token string
		err   error
	}
	results := make(chan result, 16)
	for range cap(results) {
		go func() { token, err := api.TenantAccessToken(t.Context()); results <- result{token, err} }()
	}
	take(t, entered)
	wait, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := api.TenantAccessToken(wait)
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("waiting token caller ignored context", err)
	}
	for range cap(results) {
		r := take(t, results)
		if r.err != nil || r.token != "token-1" {
			t.Fatal(r)
		}
	}
	if hits.Load() != 1 || time.Until(api.refreshAt) < 3470*time.Second || time.Until(api.refreshAt) > 3480*time.Second {
		t.Fatal("incorrect refresh schedule")
	}
	api.refreshAt = time.Now()
	if token, err := api.TenantAccessToken(t.Context()); err != nil || token != "token-2" || hits.Load() != 2 {
		t.Fatal("token did not refresh", err)
	}
}

func TestCardCreateRevokedBeforeAttachment(t *testing.T) {
	m := newMockFeishu(t)
	n := 0
	s, err := NewOpenAPIClient(m.config).NewCardPublisher(t.Context(), PublisherOptions{ChatID: "chat-a", DeliveryCheck: func(context.Context) (bool, error) {
		n++
		if n == 1 {
			return true, nil
		}
		return false, errors.New("policy unavailable")
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := cardRenderer{publish: s.Publish}
	if err := r.send(t.Context(), "private", false, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.send(t.Context(), "private again", false, false, nil); err != nil {
		t.Fatal(err)
	}
	const path = "cardkit/v1/cards"
	m.call(t, "POST", path)
	for seq := 1; seq <= 2; seq++ {
		update := m.call(t, "PUT", path+"/entity")
		c := decodeCard(t, CardUpdate{Operation: CardReplace, Sequence: seq, JSON: update.body})
		if c.Body.Elements[0].Text.Content != "状态已更新" {
			t.Fatal("published full content after revocation")
		}
		if seq == 1 {
			m.call(t, "POST", "im/v1/messages")
		}
	}
}

func TestLiveReplyReservationAndRoute(t *testing.T) {
	m := newMockFeishu(t)
	i, _ := testInbox(t, 3)
	b, err := NewBridge(m.config, i)
	if err != nil {
		t.Fatal(err)
	}
	handler := make(chan InboundMessage, 1)
	b.MessageHandler = func(_ context.Context, msg InboundMessage) error { handler <- msg; return nil }
	raw := messageJSON("user", "", "", "", "chat-a", "app-a", "msg")
	_, err = b.ingest(t.Context(), "event", raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.drain(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	msg := take(t, handler)
	if msg.ThreadKey != "msg" || !msg.ReplyReserved || len(m.calls) != 0 {
		t.Fatal("reaction quota exceeded or missing route")
	}
	alias := bytes.Replace(raw, []byte("delivery-msg"), []byte("delivery-alias"), 1)
	if _, err := b.ingest(t.Context(), "event", alias); err != nil {
		t.Fatal("replayed message under another event ID", err)
	}
	collision := messageJSON("user", "different", "", "", "chat-a", "app-a", "msg")
	if _, err := b.ingest(t.Context(), "event", collision); !errors.Is(err, ErrConflict) {
		t.Fatal("message rerouted", err)
	}
	send := func(msg InboundMessage) error {
		s, err := b.NewCardPublisher(t.Context(), msg, nil)
		if err != nil {
			return err
		}
		r := cardRenderer{publish: s.Publish}
		return r.send(t.Context(), "terminal", false, false, nil)
	}
	forged := msg
	forged.MessageID = "outside"
	if err := send(forged); !errors.Is(err, ErrScope) {
		t.Fatal("unbound reply", err)
	}
	if err := send(msg); err != nil {
		t.Fatal(err)
	}
	if err := send(msg); !errors.Is(err, ErrScope) {
		t.Fatal("reused reply reservation", err)
	}
	m.call(t, "POST", "cardkit/v1/cards")
	m.call(t, "POST", "im/v1/messages/msg/reply")
	if len(m.calls) != 0 {
		t.Fatal("extra IM writes")
	}
}

// The first process can lose its in-memory response at either side of the
// downstream commit. Restarting without WS redelivery must reconcile both.
func TestBridgeReconcilesPendingAfterACKAndRestart(t *testing.T) {
	mock := newMockFeishu(t)
	path := filepath.Join(t.TempDir(), "inbox.db")
	var messageEffects, approvalEffects atomic.Int32
	var messageCalls, approvalCalls atomic.Int32
	for round := 1; round <= 3; round++ {
		inbox, err := Open(path, 1)
		if err != nil {
			t.Fatal(err)
		}
		b, err := NewBridge(mock.config, inbox)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		received := make(chan string, 4)
		b.MessageHandler = func(ctx context.Context, m InboundMessage) error {
			messageCalls.Add(1)
			messageEffects.CompareAndSwap(0, 1)
			received <- "message"
			if round == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		b.ApprovalHandler = func(ctx context.Context, a ApprovalAction) error {
			approvalCalls.Add(1)
			received <- "approval"
			if round == 1 {
				return errors.New("daemon unavailable")
			}
			approvalEffects.Add(1)
			return nil
		}
		stopped := make(chan error, 1)
		go func() { stopped <- b.Run(ctx) }()
		peer := take(t, mock.peers)
		if round == 1 {
			action := bindTestAction(t, inbox, ActionApprove)
			ack := peer.ack(t, dataFrame("card", callbackJSON(t, callbackType, "click", "human", action.value)), 400*time.Millisecond)
			if ack.Code != 200 || take(t, received) != "approval" {
				t.Fatal("missing accepted approval")
			}
			ack = peer.ack(t, dataFrame("event", messageJSON("user", "", "", "", "chat-a", "app-a", "run")), 500*time.Millisecond)
			if ack.Code != 200 {
				t.Fatal(ack)
			}
			for take(t, received) != "message" {
			}
		}
		if round == 2 {
			if take(t, received) == take(t, received) {
				t.Fatal("startup did not replay both pending jobs")
			}
		}
		if round > 1 {
			deadline := time.Now().Add(2 * time.Second)
			for {
				var done int
				if err := inbox.db.QueryRow("SELECT count(*) FROM bridge_jobs WHERE status='done'").Scan(&done); err != nil {
					t.Fatal(err)
				}
				if done == 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("jobs did not reach done")
				}
				time.Sleep(time.Millisecond)
			}
			// A duplicate ACK must not run a completed handler.
			if ack := peer.ack(t, dataFrame("event", messageJSON("user", "", "", "", "chat-a", "app-a", "run")), 500*time.Millisecond); ack.Code != 200 {
				t.Fatal(ack)
			}
		}
		cancel()
		peer.send(t, 0x88, peer.read(t, 8))
		if err := take(t, stopped); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		if round == 1 {
			var pending int
			if err := inbox.db.QueryRow("SELECT count(*) FROM bridge_jobs WHERE status='pending'").Scan(&pending); err != nil || pending != 2 {
				t.Fatal(pending, err)
			}
		}
		if err := inbox.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if messageEffects.Load() != 1 || approvalEffects.Load() != 1 || messageCalls.Load() != 2 || approvalCalls.Load() < 2 {
		t.Fatal(messageEffects.Load(), approvalEffects.Load(), messageCalls.Load(), approvalCalls.Load())
	}
}

func TestOutboxAtomicConsumptionAndReplayAuthorization(t *testing.T) {
	i, _ := testInbox(t, 2)
	b, err := NewBridge(testConfig(), i)
	if err != nil {
		t.Fatal(err)
	}
	b.ApprovalHandler = func(context.Context, ApprovalAction) error { t.Fatal("expired intent executed"); return nil }
	b.MessageHandler = func(context.Context, InboundMessage) error { return nil }
	if _, err := i.db.Exec("CREATE TRIGGER refuse BEFORE INSERT ON bridge_jobs BEGIN SELECT RAISE(ABORT,'offline'); END"); err != nil {
		t.Fatal(err)
	}
	action := bindTestAction(t, i, ActionApprove)
	cb := callbackJSON(t, callbackType, "event", "human", action.value)
	if _, err := b.ingest(t.Context(), "card", cb); err == nil {
		t.Fatal("consumed callback without job")
	}
	if _, err := b.ingest(t.Context(), "event", messageJSON("user", "", "", "", "chat-a", "app-a", "m")); err == nil {
		t.Fatal("consumed message without job")
	}
	if err := i.TrackReactionTarget(t.Context(), "app-a", "reply", ThreadAddress{"tenant-a", "chat-a", "thread"}); err != nil {
		t.Fatal(err)
	}
	if _, err := i.ReceiveReaction(t.Context(), reactionJSON("tenant-a", "user", "THUMBSDOWN")); err == nil {
		t.Fatal("consumed reaction without job")
	}
	for _, table := range []string{"messages", "deliveries_seen", "card_action_events", "reactions_seen"} {
		var count int
		if err := i.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatal(table, count, err)
		}
	}
	if _, err := i.db.Exec("DROP TRIGGER refuse"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ingest(t.Context(), "card", cb); err != nil {
		t.Fatal(err)
	}
	if _, err := i.db.Exec("UPDATE card_actions SET expires_ms=1"); err != nil {
		t.Fatal(err)
	}
	if err := b.drain(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := i.db.QueryRow("SELECT status FROM bridge_jobs").Scan(&status); err != nil || status != "failed" {
		t.Fatal(status, err)
	}
}

func TestWSQueuedFrameKeepsArrivalDeadline(t *testing.T) {
	m := newMockFeishu(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	remaining := make(chan time.Duration, 1)
	c := LongConnClient{Config: m.config, OnEvent: func(ctx context.Context, _ string, p []byte) ([]byte, error) {
		if string(p) == "first" {
			close(entered)
			time.Sleep(180 * time.Millisecond)
		} else {
			deadline, ok := ctx.Deadline()
			if !ok {
				return nil, errors.New("missing deadline")
			}
			remaining <- time.Until(deadline)
		}
		return nil, nil
	}}
	stopped := make(chan error, 1)
	go func() { stopped <- c.Run(ctx) }()
	peer := take(t, m.peers)
	defer peer.Close()
	peer.send(t, 0x82, packet(t, dataFrame("card", []byte("first"))))
	<-entered
	start := time.Now()
	peer.send(t, 0x82, packet(t, dataFrame("card", []byte("second"))))
	for range 2 {
		var ack CallbackResponse
		if err := json.Unmarshal(peer.frame(t).Payload, &ack); err != nil || ack.Code != 200 {
			t.Fatal(ack, err)
		}
	}
	if left := take(t, remaining); left <= 0 || left > 245*time.Millisecond || time.Since(start) >= 400*time.Millisecond {
		t.Fatal("dequeue reset the ACK deadline", left, time.Since(start))
	}
	cancel()
	peer.send(t, 0x88, peer.read(t, 8))
	if err := take(t, stopped); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWSHalfOpenPartialFrameReconnects(t *testing.T) {
	m := newMockFeishu(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan error, 1)
	c := LongConnClient{Config: m.config, OnEvent: func(context.Context, string, []byte) ([]byte, error) { return nil, nil }}
	go func() { stopped <- c.Run(ctx) }()
	p := take(t, m.peers)
	defer p.Close()
	ping := Frame{Headers: []Header{{"type", "ping"}}, Payload: []byte(`{"PingInterval":1}`)}
	p.send(t, 0x82, packet(t, ping))
	if p.frame(t).Header("type") != "pong" {
		t.Fatal("missing pong")
	}
	if _, err := p.Write([]byte{0x82, 0x20, 'x'}); err != nil {
		t.Fatal(err)
	}
	var next mockPeer
	select {
	case next = <-m.peers:
	case <-time.After(11 * time.Second):
		t.Fatal("partial frame remained connected despite missing reads and successful ping writes")
	}
	defer next.Close()
	// Prove the replacement socket is serving before canceling its handshake.
	next.send(t, 0x89, []byte("alive"))
	if string(next.read(t, 10)) != "alive" {
		t.Fatal("replacement connection did not respond")
	}
	cancel()
	next.send(t, 0x88, next.read(t, 8))
	if err := take(t, stopped); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDeniedOutboxJobsReleaseQueueCapacity(t *testing.T) {
	i, _ := testInbox(t, 2)
	b, err := NewBridge(testConfig(), i)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	count := 0
	b.MessageHandler = func(ctx context.Context, m InboundMessage) error {
		if m.MessageID != "allowed" {
			return fmt.Errorf("daemon denied message: %w", axis.ErrAccessDenied)
		}
		count++
		return nil
	}
	for n := range 37 {
		id := fmt.Sprintf("denied-%d", n)
		if n == 36 {
			id = "allowed"
		}
		if _, err := b.ingest(ctx, "event", messageJSON("user", "", "", "", "chat-a", "app-a", id)); err != nil {
			t.Fatal(n, err)
		}
		if err := b.drain(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	action := bindTestAction(t, i, ActionApprove)
	b.ApprovalHandler = func(context.Context, ApprovalAction) error { count++; return nil }
	if _, err := b.ingest(ctx, "card", callbackJSON(t, callbackType, "after-denials", "human", action.value)); err != nil {
		t.Fatal(err)
	}
	if err := b.drain(ctx, false); err != nil {
		t.Fatal(err)
	}
	var failed, done, pending int
	if err := i.db.QueryRow("SELECT sum(status='failed'),sum(status='done'),sum(status='pending') FROM bridge_jobs").Scan(&failed, &done, &pending); err != nil || failed != 36 || done != 2 || pending != 0 || count != 2 {
		t.Fatal(failed, done, pending, count, err)
	}
}
