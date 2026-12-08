package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func browserRequest(t *testing.T, method, addr, origin, site string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, addr, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Sec-Fetch-Site", site)
	if method == "GET" {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	}
	return req
}

func TestCockpitTicketHandshake(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	var epoch atomic.Int64
	epoch.Store(1)
	srv.Config.Handler = NewCockpit(CockpitConfig{Origin: origin, Profile: "eval", Authorize: func(r *http.Request, target TicketTarget) (TicketIdentity, error) {
		c, err := r.Cookie("test-session")
		if err != nil {
			return TicketIdentity{}, err
		}
		return TicketIdentity{Subject: c.Value, WriterEpoch: epoch.Load()}, nil
	}})
	srv.Start()
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 3 * time.Second
	issue := func(endpoint, purpose, from, site string, want int) string {
		t.Helper()
		body := `{"endpoint":"` + endpoint + `","matter_id":"m","run_id":"r","purpose":"` + purpose + `"}`
		req := browserRequest(t, "POST", origin+"/api/v1/ws-ticket", from, site, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "test-session", Value: "owner"})
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("issue: %s", resp.Status)
		}
		if want != 200 {
			return ""
		}
		var result struct{ Ticket string }
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || result.Ticket == "" {
			t.Fatalf("issue ticket: %v", err)
		}
		return result.Ticket
	}
	upgrade := func(path, id, from, site, subject, extra string) int {
		req := browserRequest(t, "GET", origin+path+"?ticket="+id+extra, from, site, nil)
		req.AddCookie(&http.Cookie{Name: "test-session", Value: subject})
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return 0
		}
		defer resp.Body.Close()
		if resp.StatusCode == 101 && resp.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
			t.Error("bad handshake digest")
		}
		return resp.StatusCode
	}
	const stream = "/api/v1/stream"
	const pty = "/api/v1/runs/r/pty"
	issue("stream", "events", origin+".example", "same-origin", 403)
	issue("stream", "events", origin, "same-site", 403)
	id := issue("stream", "events", origin, "same-origin", 200)
	for _, v := range [][5]string{
		{pty, origin, "same-origin", "owner", ""}, {stream, "", "same-origin", "owner", ""},
		{stream, origin, "cross-site", "owner", ""}, {stream, origin, "same-origin", "other", ""},
		{stream, origin, "same-origin", "owner", "&matter_id=other"}, {stream, origin, "same-origin", "owner", "&run_id=other"},
		{stream, origin, "same-origin", "owner", "&purpose=pty.write"},
		{stream, origin, "same-origin", "owner", "&writer_epoch=2"},
	} {
		if got := upgrade(v[0], id, v[1], v[2], v[3], v[4]); got != 403 {
			t.Fatalf("%v: HTTP %d", v, got)
		}
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			switch got := upgrade(stream, id, origin, "same-origin", "owner", "&matter_id=m"); got {
			case 101:
				wins.Add(1)
			case 403:
			default:
				t.Errorf("concurrent upgrade: %d", got)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("successful upgrades: %d", wins.Load())
	}
	p := issue("pty", "pty.read", origin, "same-origin", 200)
	if got := upgrade("/api/v1/runs/other/pty", p, origin, "same-origin", "owner", ""); got != 403 {
		t.Fatalf("wrong PTY run: %d", got)
	}
	epoch.Add(1)
	if got := upgrade(pty, p, origin, "same-origin", "owner", ""); got != 403 {
		t.Fatalf("stale writer epoch: %d", got)
	}
	if got := upgrade(pty, issue("pty", "pty.read", origin, "same-origin", 200), origin, "same-origin", "owner", ""); got != 101 {
		t.Fatalf("fresh PTY: %d", got)
	}
}

func TestTicketExpiresAtThirtySeconds(t *testing.T) {
	now := time.Now()
	const origin = "http://cockpit.localhost"
	c := cockpit{now: func() time.Time { return now }, tickets: map[string]ticket{}, config: CockpitConfig{Origin: origin, Authorize: func(*http.Request, TicketTarget) (TicketIdentity, error) {
		return TicketIdentity{Subject: "s", WriterEpoch: 1}, nil
	}}}
	issued := httptest.NewRecorder()
	c.issue(issued, browserRequest(t, "POST", origin+"/api/v1/ws-ticket", origin, "same-origin", strings.NewReader(`{"endpoint":"stream","run_id":"r","matter_id":"m","purpose":"events"}`)))
	var result struct{ Ticket string }
	if err := json.Unmarshal(issued.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if ttl := c.tickets[result.Ticket].expires.Sub(now); ttl != 30*time.Second {
		t.Fatalf("ticket TTL = %v", ttl)
	}
	now = now.Add(30 * time.Second)
	redeemed := httptest.NewRecorder()
	c.handshake(redeemed, browserRequest(t, "GET", origin+"/api/v1/stream?ticket="+result.Ticket, origin, "same-origin", nil))
	if redeemed.Code != 403 {
		t.Fatalf("expired: %d", redeemed.Code)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type previewRecorder struct{ *httptest.ResponseRecorder }

func (previewRecorder) SetWriteDeadline(time.Time) error { return nil }

func TestPreviewBoundary(t *testing.T) {
	const origin = "https://cockpit.example"
	const csp = "default-src 'self'; script-src 'self' 'unsafe-inline'; connect-src 'self' wss://r.preview.example; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; form-action 'none'; frame-ancestors https://cockpit.example; base-uri 'none'"
	calls := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("Remote-User") != "" || req.Host != "preview" {
			t.Fatalf("unsafe upstream request: %v", req)
		}
		if req.URL.Path == "/fail" {
			return nil, errors.New("worker unavailable")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}, "Set-Cookie": {"unsafe=1"}, "Content-Security-Policy": {"default-src *"}}, Body: io.NopCloser(strings.NewReader("worker document"))}, nil
	})
	handler := NewPreview(PreviewConfig{Domain: "example", CockpitOrigin: origin, Resolve: func(_ *http.Request, id string) (PreviewRun, error) {
		if id != "r" {
			return PreviewRun{}, errors.New("unknown run")
		}
		return PreviewRun{Context: t.Context(), Deliver: func(send func() error) error { return send() }, Private: true, Transport: transport}, nil
	}})
	for _, test := range []struct {
		path string
		code int
	}{{"/", 200}, {"/fail", 502}, {"/api/v1/health", 404}, {"/api/v1/ws-ticket", 404}} {
		req := httptest.NewRequest("GET", "https://r.preview.example"+test.path, nil)
		req.Header.Set("Cookie", "__Host-ayinos=opaque; __Host-ayinos-preview=preview")
		req.Header.Set("Authorization", "Bearer synthetic")
		req.Header.Set("Remote-User", "owner")
		out := httptest.NewRecorder()
		handler.ServeHTTP(previewRecorder{out}, req)
		if out.Code != test.code || out.Header().Get("Content-Security-Policy") != csp || out.Header().Get("Referrer-Policy") != "no-referrer" || out.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" || out.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s: %d %v", test.path, out.Code, out.Header())
		}
		if out.Code == 200 && (out.Body.String() != "worker document" || !strings.HasPrefix(out.Header().Get("Content-Type"), "text/plain")) {
			t.Fatal("private document forwarding")
		}
	}
	if calls != 2 {
		t.Fatalf("unexpected worker calls: %d", calls)
	}
}

func TestCockpitIndex(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	out := httptest.NewRecorder()
	NewCockpit(CockpitConfig{}).ServeHTTP(out, r)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "AyinOS Cockpit") {
		t.Fatalf("index: %d %q", out.Code, out.Body.String())
	}
}

type writerAuthority struct{ epoch atomic.Int64 }

func (a *writerAuthority) AuthorizePTYInput(ctx context.Context, ticket PTYTicket, deliver func() error) error {
	if a.epoch.Load() != ticket.WriterEpoch {
		return errors.New("writer changed")
	}
	return deliver()
}

func TestPTYFrames(t *testing.T) {
	for _, purpose := range []string{"pty.write", "pty.read"} {
		t.Run(purpose, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			authority := &writerAuthority{}
			authority.epoch.Store(1)
			delivered := make(chan string, 8)
			c := cockpit{config: CockpitConfig{Authority: authority, PTYInputSink: func(_ context.Context, run string, data []byte) error {
				delivered <- run + ":" + string(data)
				return nil
			}}}
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				c.servePTY(t.Context(), server, server, PTYTicket{TicketTarget{Endpoint: "pty", Purpose: purpose, RunID: "r"}, TicketIdentity{WriterEpoch: 1}})
			}()
			send := func(op byte, data string) {
				t.Helper()
				frame := []byte{op, 0x80 | byte(len(data)), 5, 6, 7, 8}
				for i, b := range []byte(data) {
					frame = append(frame, b^frame[2+i%4])
				}
				if _, err := client.Write(frame); err != nil {
					t.Fatal(err)
				}
			}
			expect := func(want []byte) {
				t.Helper()
				got := make([]byte, len(want))
				if _, err := io.ReadFull(client, got); err != nil || !bytes.Equal(want, got) {
					t.Fatalf("response %x, want %x (%v)", got, want, err)
				}
			}
			send(0x89, "hi")
			expect([]byte{0x8a, 2, 'h', 'i'})
			if purpose == "pty.write" {
				send(0x1, "te")
				send(0x80, "xt")
				send(0x82, "binary")
				for _, want := range []string{"r:text", "r:binary"} {
					select {
					case got := <-delivered:
						if got != want {
							t.Fatalf("delivered %q, want %q", got, want)
						}
					case <-time.After(time.Second):
						t.Fatal("no input delivery")
					}
				}
				authority.epoch.Add(1)
			}
			send(0x81, "denied")
			expect([]byte{0x88, 2, 3, 240})
			<-done
			if len(delivered) != 0 {
				t.Fatal("denied input reached sink")
			}
		})
	}
}

func TestPTYFrameBounds(t *testing.T) {
	for _, tc := range []struct {
		header []byte
		code   uint16
	}{
		{[]byte{0x82, 1}, 1002},             // unmasked
		{[]byte{0x89, 0xfe}, 1002},          // oversized control
		{[]byte{0x82, 0xfe, 0, 7}, 1002},    // non-minimal encoding
		{[]byte{0x82, 0xfe, 0x40, 1}, 1009}, // above the PTY input limit
		{[]byte{0x82, 0xff, 0, 0, 0, 0, 0, 1, 0, 0}, 1009},
	} {
		_, _, _, code, err := readPTYFrame(bytes.NewReader(tc.header))
		if err != nil || code != tc.code {
			t.Fatalf("header %x: close %d, err %v", tc.header, code, err)
		}
	}
}

func TestOrchestrationBrowserOrigin(t *testing.T) {
	const origin = "http://127.0.0.1:8780"
	h := NewCockpit(CockpitConfig{Origin: origin, Orchestration: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })})
	for _, path := range []string{"runs", "runs/r/attach", "matters/adopt", "runs/r/handoff", "runs/r/cancel"} {
		for _, tc := range []struct {
			origin, site string
			want         int
		}{{"", "", 403}, {origin, "", 403}, {"http://localhost:8781", "same-origin", 403}, {origin, "cross-site", 403}, {origin, "same-origin", 204}} {
			r := httptest.NewRequest("POST", origin+"/api/v1/"+path, nil)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Sec-Fetch-Site", tc.site)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Errorf("%s %q %q: %d", path, tc.origin, tc.site, w.Code)
			}
		}
	}
}
