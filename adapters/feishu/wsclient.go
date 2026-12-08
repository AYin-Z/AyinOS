package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/url"
	"strconv"
	"sync"
	"time"
)

type ClientConfig struct{ ReconnectCount, ReconnectInterval, ReconnectNonce, PingInterval int }

// OnEvent performs only bounded ingestion and must honor ctx. Returning an
// error requests redelivery. Run owns this client until cancellation.
type LongConnClient struct {
	afterACK func()
	Config   Config
	OnEvent  func(ctx context.Context, frameType string, payload []byte) ([]byte, error)
}

func (c *LongConnClient) bootstrap(ctx context.Context, cc *ClientConfig) (*url.URL, error) {
	body, err := json.Marshal(struct{ AppID, AppSecret string }{c.Config.AppID, c.Config.AppSecret})
	if err != nil {
		return nil, err
	}
	var out struct {
		Data struct {
			URL          string
			ClientConfig json.RawMessage
		}
	}
	if err := c.Config.request(ctx, "POST", "/callback/ws/endpoint", "", body, &out); err != nil {
		return nil, err
	}
	u, err := endpointURL(out.Data.URL, "wss", c.Config.AllowLoopbackInsecure)
	if err != nil {
		return nil, err
	}
	if out.Data.ClientConfig != nil {
		if err := json.Unmarshal(out.Data.ClientConfig, cc); err != nil {
			return nil, err
		}
	}
	return u, nil
}

type eventReceiver func(context.Context, string, []byte) ([]byte, error)

func (c *LongConnClient) Run(ctx context.Context) error {
	if c.OnEvent == nil {
		return ErrInvalidEvent
	}
	return c.run(ctx, make(chan struct{}, 1), func(ctx context.Context, kind string, p []byte) ([]byte, error) {
		return c.OnEvent(ctx, kind, p)
	})
}

func (c *LongConnClient) run(ctx context.Context, active chan struct{}, receive eventReceiver) error {
	if c.Config.AppID == "" || c.Config.AppSecret == "" {
		return errors.New("missing Feishu application credentials")
	}
	cc := ClientConfig{ReconnectCount: -1, ReconnectInterval: 1, PingInterval: 120}
	// One active ingestion slot spans reconnects.
	attempt := 0
	for ctx.Err() == nil {
		u, err := c.bootstrap(ctx, &cc)
		if err == nil {
			var socket *webSocket
			socket, err = dialWS(ctx, u)
			if err == nil {
				opened := time.Now()
				var service int64
				if raw := u.Query().Get("service_id"); raw != "" {
					service, err = strconv.ParseInt(raw, 10, 32)
					if err != nil {
						socket.Close()
						return errEndpoint
					}
				}
				err = c.session(ctx, socket, int32(service), &cc, active, receive)
				// Rapid upgrade/disconnect cycles also use exponential backoff.
				if time.Since(opened) >= time.Minute {
					attempt = 0
				}
			}
		}
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, errEndpoint) || cc.ReconnectCount >= 0 && attempt >= cc.ReconnectCount {
			return err
		}
		base := time.Duration(max(1, min(cc.ReconnectInterval, 60))) * time.Second
		backoff := min(base<<min(attempt, 8), time.Minute)
		jitter := backoff/4 + time.Duration(max(0, min(cc.ReconnectNonce, 60)))*time.Second
		delay := time.NewTimer(backoff + rand.N(jitter+1))
		select {
		case <-ctx.Done():
			delay.Stop()
		case <-delay.C:
		}
		attempt++
	}
	return ctx.Err()
}

const maxPendingMessages = 32
const chunkTTL = 10 * time.Second

type chunks struct {
	kind        string
	expires     time.Time
	parts       [][]byte
	size, count int
}
type chunkCache map[string]*chunks

func (c chunkCache) evict(now time.Time) {
	for k, p := range c {
		if !now.Before(p.expires) {
			delete(c, k)
		}
	}
}

func (c chunkCache) accept(f Frame, now time.Time) ([]byte, bool, error) {
	c.evict(now)
	sum, seq := 1, 0
	var err error
	if s := f.Header("sum"); s != "" {
		sum, err = strconv.Atoi(s)
		if err != nil || sum < 1 || sum > 128 {
			return nil, false, errFrame
		}
	}
	if s := f.Header("seq"); s != "" {
		seq, err = strconv.Atoi(s)
		if err != nil || seq < 0 || seq >= sum {
			return nil, false, errFrame
		}
	} else if sum > 1 {
		return nil, false, errFrame
	}
	if sum == 1 {
		return f.Payload, true, nil
	}
	id := f.Header("message_id")
	if id == "" || len(id) > 256 || len(f.Payload) == 0 {
		return nil, false, errFrame
	}
	p := c[id]
	if p == nil {
		if len(c) >= maxPendingMessages {
			return nil, false, errFrame
		}
		p = &chunks{kind: f.Header("type"), expires: now.Add(chunkTTL), parts: make([][]byte, sum)}
		c[id] = p
	}
	if len(p.parts) != sum || p.kind != f.Header("type") {
		return nil, false, errFrame
	}
	if prev := p.parts[seq]; prev != nil {
		if !bytes.Equal(prev, f.Payload) {
			return nil, false, errFrame
		}
		return nil, false, nil
	}
	if len(f.Payload) > MaxFramePayload-p.size {
		return nil, false, errFrame
	}
	p.parts[seq] = f.Payload
	p.count++
	p.size += len(f.Payload)
	if p.count < sum {
		return nil, false, nil
	}
	delete(c, id)
	return bytes.Join(p.parts, nil), true, nil
}

type wsRead struct {
	op      byte
	data    []byte
	err     error
	arrived time.Time
}

func writeFrame(w *webSocket, f Frame, deadline time.Time) error {
	data, err := f.MarshalBinary()
	if err != nil {
		return err
	}
	return w.write(2, data, deadline)
}

func pingPeriod(cc ClientConfig) time.Duration {
	return time.Duration(min(max(cc.PingInterval, 1), 86400)) * time.Second
}

func (c *LongConnClient) session(ctx context.Context, w *webSocket, service int32, cc *ClientConfig, active chan struct{}, receive eventReceiver) error {
	// Read ahead without resetting the ACK budget when dispatch dequeues a frame.
	in := make(chan wsRead, 8)
	var deadlineMu sync.Mutex
	readPeriod := pingPeriod(*cc)
	refresh := func(period time.Duration) error {
		deadlineMu.Lock()
		defer deadlineMu.Unlock()
		if period != 0 {
			readPeriod = period
		}
		return w.SetReadDeadline(time.Now().Add(2*readPeriod + 5*time.Second))
	}
	if err := refresh(0); err != nil {
		w.Close()
		return err
	}
	overloaded := make(chan struct{})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			op, data, err := w.read()
			arrived := time.Now()
			if err == nil {
				err = refresh(0)
			}
			select {
			case in <- wsRead{op, data, err, arrived}:
			case <-stop:
				return
			default:
				close(overloaded)
				return
			}
			if err != nil || op == 8 {
				return
			}
		}
	}()
	defer func() { close(stop); w.Close(); <-done }()
	ping := time.NewTicker(pingPeriod(*cc))
	defer ping.Stop()
	evict := time.NewTicker(time.Second)
	defer evict.Stop()
	cache := chunkCache{}
	for {
		select {
		case <-overloaded:
			return errors.New("Feishu frame queue full")
		case <-ctx.Done():
			deadline := time.Now().Add(100 * time.Millisecond)
			if err := w.write(8, []byte{3, 232}, deadline); err != nil {
				return err
			}
			if err := w.SetReadDeadline(deadline); err != nil {
				return err
			}
			grace := time.NewTimer(time.Until(deadline))
			defer grace.Stop()
			for {
				select {
				case <-grace.C:
					return ctx.Err()
				case <-done:
					return ctx.Err()
				case msg := <-in:
					if msg.err != nil || msg.op == 8 {
						return ctx.Err()
					}
				}
			}
		case now := <-evict.C:
			cache.evict(now)
		case <-ping.C:
			f := Frame{Service: service}
			f.SetHeader("type", "ping")
			if err := writeFrame(w, f, time.Now().Add(100*time.Millisecond)); err != nil {
				return err
			}
		case msg := <-in:
			if msg.err != nil {
				return msg.err
			}
			start := msg.arrived
			switch msg.op {
			case 8:
				if err := w.write(8, msg.data, start.Add(100*time.Millisecond)); err != nil {
					return err
				}
				return io.EOF
			case 9:
				if err := w.write(10, msg.data, start.Add(100*time.Millisecond)); err != nil {
					return err
				}
			case 2:
				var f Frame
				if err := f.UnmarshalBinary(msg.data); err != nil {
					return err
				}
				kind := f.Header("type")
				switch {
				case f.Method == 0 && (kind == "ping" || kind == "pong"):
					if len(f.Payload) > 0 {
						if err := json.Unmarshal(f.Payload, cc); err != nil {
							return err
						}
						ping.Reset(pingPeriod(*cc))
						if err := refresh(pingPeriod(*cc)); err != nil {
							return err
						}
					}
					if kind == "ping" {
						f.SetHeader("type", "pong")
						f.Payload = nil
						if err := writeFrame(w, f, start.Add(100*time.Millisecond)); err != nil {
							return err
						}
					}
				case f.Method == 1 && (kind == "event" || kind == "card"):
					payload, ready, err := cache.accept(f, start)
					if err != nil {
						return err
					}
					if ready {
						if err := ackEvent(ctx, w, f, payload, start, active, receive); err != nil {
							return err
						}
						if c.afterACK != nil {
							c.afterACK()
						}
					}
				}
			}
		}
	}
}

func ackEvent(ctx context.Context, w *webSocket, f Frame, p []byte, start time.Time, active chan struct{}, receive eventReceiver) error {
	// Leave room for encoding, masking and the actual socket write.
	work, cancel := context.WithDeadline(ctx, start.Add(330*time.Millisecond))
	defer cancel()
	response := CallbackResponse{Code: 503}
	if work.Err() == nil {
		select {
		case active <- struct{}{}:
			result := make(chan CallbackResponse, 1)
			kind := f.Header("type")
			go func() {
				data, err := receive(work, kind, p)
				reply := CallbackResponse{Code: 200, Data: data}
				switch {
				case errors.Is(err, ErrScope):
					reply = CallbackResponse{Code: 403}
				case errors.Is(err, ErrLegacyCallback), errors.Is(err, ErrInvalidEvent):
					reply = CallbackResponse{Code: 400}
				case errors.Is(err, ErrConflict):
					reply = CallbackResponse{Code: 409}
				case err != nil || len(data) > MaxFramePayload*3/4:
					reply = CallbackResponse{Code: 500}
				}
				<-active
				result <- reply
			}()
			select {
			case response = <-result:
			case <-work.Done():
			}
		default:
		}
	}
	data, err := json.Marshal(response)
	if err != nil {
		return err
	}
	f.Payload = data
	return writeFrame(w, f, start.Add(390*time.Millisecond))
}
