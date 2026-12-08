// RFC 6455 transport for Feishu's binary subprotocol. The session loop is
// the sole writer; one reader delivers complete messages or control frames.
package feishu

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

var errWS = errors.New("invalid Feishu WebSocket protocol")

type webSocket struct {
	net.Conn
	reader     *bufio.Reader
	partial    []byte
	fragmented bool
}

func acceptsToken(h http.Header, key, token string) bool {
	for _, line := range h.Values(key) {
		for _, part := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func dialWS(ctx context.Context, u *url.URL) (*webSocket, error) {
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	port := u.Port()
	if port == "" {
		if u.Scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	addr := net.JoinHostPort(u.Hostname(), port)
	d := net.Dialer{}
	var conn net.Conn
	var err error
	if u.Scheme == "wss" {
		td := tls.Dialer{NetDialer: &d, Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}}
		conn, err = td.DialContext(handshake, "tcp", addr)
	} else {
		conn, err = d.DialContext(handshake, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			conn.Close()
		}
	}()
	stop := context.AfterFunc(handshake, func() { conn.Close() })
	defer stop()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	req := http.Request{Method: "GET", URL: u, Host: u.Host, Header: http.Header{}}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	limit := &io.LimitedReader{R: conn, N: 16 << 10}
	reader := bufio.NewReader(limit)
	resp, err := http.ReadResponse(reader, &req)
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + wsGUID)) // RFC 6455 handshake challenge.
	if resp.StatusCode != 101 || resp.ProtoMajor != 1 || resp.ProtoMinor != 1 ||
		!acceptsToken(resp.Header, "Connection", "Upgrade") || !acceptsToken(resp.Header, "Upgrade", "websocket") ||
		len(resp.Header.Values("Sec-WebSocket-Accept")) != 1 || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) ||
		len(resp.Header.Values("Sec-WebSocket-Extensions")) != 0 || len(resp.Header.Values("Sec-WebSocket-Protocol")) != 0 {
		return nil, errWS
	}
	limit.N = 1 << 62
	success = true
	return &webSocket{Conn: conn, reader: reader}, nil
}

func (w *webSocket) write(op byte, data []byte, deadline time.Time) error {
	if len(data) > MaxFramePayload || op >= 8 && len(data) > 125 {
		return errWS
	}
	if err := w.SetWriteDeadline(deadline); err != nil {
		return err
	}
	packet := make([]byte, 1, len(data)+14)
	packet[0] = 0x80 | op
	switch n := len(data); {
	case n < 126:
		packet = append(packet, 0x80|byte(n))
	case n <= 65535:
		packet = binary.BigEndian.AppendUint16(append(packet, 0xfe), uint16(n))
	default:
		packet = binary.BigEndian.AppendUint64(append(packet, 0xff), uint64(n))
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	packet = append(packet, mask[:]...)
	for i, b := range data {
		packet = append(packet, b^mask[i%4])
	}
	_, err := w.Write(packet)
	return err
}

func validClose(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	if len(p) < 2 || !utf8.Valid(p[2:]) {
		return false
	}
	code := binary.BigEndian.Uint16(p)
	return code >= 3000 && code < 5000 || code >= 1000 && code <= 1014 && code != 1004 && code != 1005 && code != 1006
}

func (w *webSocket) read() (byte, []byte, error) {
	var h [8]byte
	for {
		if _, err := io.ReadFull(w.reader, h[:2]); err != nil {
			return 0, nil, err
		}
		final, op := h[0]&0x80 != 0, h[0]&15
		n := uint64(h[1] & 127)
		if h[0]&0x70 != 0 || h[1]&128 != 0 || op >= 8 && (!final || n > 125) {
			return 0, nil, errWS
		}
		switch n {
		case 126:
			if _, err := io.ReadFull(w.reader, h[:2]); err != nil {
				return 0, nil, err
			}
			n = uint64(binary.BigEndian.Uint16(h[:]))
			if n < 126 {
				return 0, nil, errWS
			}
		case 127:
			if _, err := io.ReadFull(w.reader, h[:]); err != nil {
				return 0, nil, err
			}
			n = binary.BigEndian.Uint64(h[:])
			if n <= 65535 {
				return 0, nil, errWS
			}
		}
		switch op {
		case 0, 2:
			if (op == 0) != w.fragmented || n > uint64(MaxFramePayload-len(w.partial)) {
				return 0, nil, errWS
			}
		case 8, 9, 10:
		default:
			return 0, nil, errWS
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(w.reader, p); err != nil {
			return 0, nil, err
		}
		if op >= 8 {
			if op == 8 && !validClose(p) {
				return 0, nil, errWS
			}
			return op, p, nil
		}
		if op == 2 && final {
			return op, p, nil
		}
		w.partial = append(w.partial, p...)
		w.fragmented = !final
		if final {
			msg := w.partial
			w.partial = nil
			return 2, msg, nil
		}
	}
}
