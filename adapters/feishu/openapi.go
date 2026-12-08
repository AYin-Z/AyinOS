package feishu

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

const defaultBaseURL = "https://open.feishu.cn"

type Config struct {
	OwnerOpenID                               string
	AppID, AppSecret, TenantKey, BaseURL      string
	SurfaceMode, ChatID, SpaceID, ForgeOrigin string
	AllowLoopbackInsecure                     bool
}

func (c Config) origin() string {
	if c.BaseURL == "" {
		return defaultBaseURL
	}
	return strings.TrimSuffix(c.BaseURL, "/")
}

var errEndpoint = errors.New("invalid or insecure Feishu endpoint")

func endpointURL(raw, scheme string, loopback bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errEndpoint
	}
	if scheme == "https" && (u.RawQuery != "" || u.ForceQuery || u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return nil, errEndpoint
	}
	if u.Scheme == scheme {
		return u, nil
	}
	host := strings.ToLower(u.Hostname())
	if loopback && (host == "127.0.0.1" || host == "::1" || host == "localhost") && u.Scheme == strings.TrimSuffix(scheme, "s") {
		return u, nil
	}
	return nil, errEndpoint
}

func LoadEnvFile(path string) (Config, error) {
	// Check the open descriptor, and reject symlinks/FIFOs without following or blocking.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Config{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return Config{}, errors.New("Feishu credentials require a private regular file")
	}
	c := Config{BaseURL: defaultBaseURL, SurfaceMode: "owner"}
	fields := map[string]*string{
		"FEISHU_OWNER_OPEN_ID": &c.OwnerOpenID,
		"FEISHU_APP_ID":        &c.AppID,
		"FEISHU_APP_SECRET":    &c.AppSecret,
		"FEISHU_TENANT_KEY":    &c.TenantKey,
		"FEISHU_BASE_URL":      &c.BaseURL,
		"FEISHU_SURFACE_MODE":  &c.SurfaceMode,
		"FEISHU_CHAT_ID":       &c.ChatID,
		"FEISHU_SPACE_ID":      &c.SpaceID,
		"FEISHU_FORGE_ORIGIN":  &c.ForgeOrigin,
	}
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return Config{}, errors.New("invalid Feishu environment assignment")
		}
		if dst := fields[strings.TrimSpace(key)]; dst != nil {
			*dst = strings.TrimSpace(value)
		}
	}
	if err := s.Err(); err != nil {
		return Config{}, err
	}
	if c.AppID == "" || c.AppSecret == "" {
		return Config{}, errors.New("missing Feishu application credentials")
	}
	switch c.SurfaceMode {
	case "project_group":
		if c.ChatID == "" || c.SpaceID == "" || c.TenantKey == "" {
			return Config{}, ErrScope
		}
	case "owner":
	default:
		return Config{}, ErrScope
	}
	if _, err := endpointURL(c.origin(), "https", false); err != nil {
		return Config{}, err
	}
	return c, nil
}

var feishuHTTP = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

var ErrNotFound = errors.New("Feishu resource not found")

// Never return response bodies or URLs that might carry credentials.
func (c Config) request(ctx context.Context, method, path, token string, body []byte, out any) error {
	if _, err := endpointURL(c.origin(), "https", c.AllowLoopbackInsecure); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin()+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := feishuHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("Feishu HTTP status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxFramePayload+1))
	if err != nil {
		return err
	}
	if len(data) > MaxFramePayload {
		return errFrame
	}
	var envelope struct{ Code *int }
	if err := json.Unmarshal(data, &envelope); err != nil {
		return err
	}
	if envelope.Code == nil {
		return errors.New("missing Feishu response code")
	}
	if *envelope.Code != 0 {
		return fmt.Errorf("Feishu response code %d", *envelope.Code)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

type tokenFlight struct {
	done  chan struct{}
	token string
	err   error
}

type OpenAPIClient struct {
	config    Config
	mu        sync.Mutex
	token     string
	refreshAt time.Time
	flight    *tokenFlight
}

func NewOpenAPIClient(c Config) *OpenAPIClient { return &OpenAPIClient{config: c} }

func (c *OpenAPIClient) TenantAccessToken(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	c.mu.Lock()
	if time.Now().Before(c.refreshAt) {
		token := c.token
		c.mu.Unlock()
		return token, nil
	}
	if pending := c.flight; pending != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-pending.done:
			return pending.token, pending.err
		}
	}
	f := &tokenFlight{done: make(chan struct{})}
	c.flight = f
	c.mu.Unlock()
	body, err := json.Marshal(map[string]string{"app_id": c.config.AppID, "app_secret": c.config.AppSecret})
	var result struct {
		Token  string `json:"tenant_access_token"`
		Expire int64
	}
	start := time.Now()
	if err == nil {
		err = c.config.request(ctx, "POST", "/open-apis/auth/v3/tenant_access_token/internal", "", body, &result)
	}
	if err == nil && (result.Token == "" || result.Expire <= 0) {
		err = errors.New("invalid tenant token response")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		f.token = result.Token
		c.token = result.Token
		c.refreshAt = start.Add(time.Duration(min(result.Expire, 86400)-120) * time.Second)
	}
	f.err = err
	c.flight = nil
	close(f.done)
	return f.token, err
}

func (c *OpenAPIClient) api(ctx context.Context, method, path string, body any, out any) error {
	token, err := c.TenantAccessToken(ctx)
	if err != nil {
		return err
	}
	var data []byte
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	return c.config.request(ctx, method, "/open-apis/"+path, token, data, out)
}

func validID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\?#\r\n")
}

func messagePath(id string) string { return "im/v1/messages/" + url.PathEscape(id) }

func (c *OpenAPIClient) AddReaction(ctx context.Context, messageID, emojiType string) (string, error) {
	if !validID(messageID) || emojiType == "" {
		return "", ErrInvalidEvent
	}
	var out struct {
		Data struct {
			ID string `json:"reaction_id"`
		}
	}
	err := c.api(ctx, "POST", messagePath(messageID)+"/reactions", map[string]any{"reaction_type": map[string]string{"emoji_type": emojiType}}, &out)
	if err == nil && !validID(out.Data.ID) {
		err = errors.New("missing reaction receipt")
	}
	return out.Data.ID, err
}

func (c *OpenAPIClient) DeleteReaction(ctx context.Context, messageID, reactionID string) error {
	if !validID(messageID) || !validID(reactionID) {
		return ErrInvalidEvent
	}
	return c.api(ctx, "DELETE", messagePath(messageID)+"/reactions/"+url.PathEscape(reactionID), nil, nil)
}

func (c *OpenAPIClient) SendCardMessage(ctx context.Context, chatID, replyToMessageID, cardID string) (string, error) {
	token, err := c.TenantAccessToken(ctx)
	if err != nil {
		return "", err
	}
	return c.sendCard(ctx, token, chatID, replyToMessageID, cardID)
}

func (c *OpenAPIClient) sendCard(ctx context.Context, token, chat, reply, id string) (string, error) {
	if c.config.ChatID != "" && c.config.ChatID != chat {
		return "", ErrScope
	}
	if !validID(id) || !validID(chat) || (reply != "" && !validID(reply)) {
		return "", ErrInvalidEvent
	}
	content, err := json.Marshal(map[string]any{"type": "card", "data": map[string]string{"card_id": id}})
	if err != nil {
		return "", err
	}
	body := map[string]any{"msg_type": "interactive", "content": string(content)}
	path := "im/v1/messages?receive_id_type=chat_id"
	if reply != "" {
		path = messagePath(reply) + "/reply"
		body["reply_in_thread"] = true
	} else {
		body["receive_id"] = chat
	}
	data, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	var out struct {
		Data struct {
			ID string `json:"message_id"`
		}
	}
	err = c.config.request(ctx, "POST", "/open-apis/"+path, token, data, &out)
	if err == nil && !validID(out.Data.ID) {
		err = errors.New("missing sent message receipt")
	}
	return out.Data.ID, err
}

type PublisherOptions struct {
	ChatID, ReplyToMessageID string
	DeliveryCheck            func(context.Context) (bool, error)
}

// CardSession supplies a CardPublisher (Publish) and confirmed IM/CardKit receipts.
// One RunCard owns the ordered stream. IDs is safe to call from another goroutine.
type CardSession struct {
	// Persist the entity before IM attachment, then record the confirmed reply
	// before any auxiliary thread projection. An empty message means no IM receipt.
	AttachmentReceipt func(ctx context.Context, card, message string, sequence int, update CardUpdate, digest string) error
	// Reserve a mutation's sequence and payload identity before the API call.
	BeforeUpdate      func(ctx context.Context, update CardUpdate, sequence int, body []byte) error
	client            *OpenAPIClient
	opts              PublisherOptions
	publishMu         sync.Mutex
	receipts          sync.RWMutex
	cardID, messageID string
	started           bool
	sequenceOffset    int
	lastDigest        string
	onSent            func(context.Context, string) error
	reserveRedaction  func(context.Context) error
	claimReply        func(context.Context) error
}

func (c *OpenAPIClient) NewCardPublisher(ctx context.Context, opts PublisherOptions) (*CardSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validID(opts.ChatID) || opts.ReplyToMessageID != "" && !validID(opts.ReplyToMessageID) {
		return nil, ErrInvalidEvent
	}
	if c.config.ChatID != "" && c.config.ChatID != opts.ChatID {
		return nil, ErrScope
	}
	return &CardSession{client: c, opts: opts}, nil
}

func (s *CardSession) IDs() (cardID, messageID string) {
	s.receipts.RLock()
	defer s.receipts.RUnlock()
	return s.cardID, s.messageID
}

// Receipt reports the wire sequence (including a pre-attachment redaction)
// and the digest of the latest confirmed payload.
func (s *CardSession) Receipt(sequence int) (int, string) {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	return sequence + s.sequenceOffset, s.lastDigest
}
func (s *CardSession) recordDigest(body []byte) {
	sum := sha256.Sum256(body)
	s.lastDigest = hex.EncodeToString(sum[:])
}

func (s *CardSession) authorized(ctx context.Context) (bool, error) {
	if s.opts.DeliveryCheck == nil {
		return true, nil
	}
	return s.opts.DeliveryCheck(ctx)
}

func (s *CardSession) Publish(ctx context.Context, u CardUpdate) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	token, err := s.client.TenantAccessToken(ctx)
	if err != nil {
		return err
	}
	const path = "/open-apis/cardkit/v1/cards"
	id, message := s.IDs()
	if u.Operation == CardCreate {
		if s.started {
			return ErrConflict
		}
		if s.claimReply != nil {
			if err := s.claimReply(ctx); err != nil {
				return err
			}
		}
	}
	full, err := s.authorized(ctx)
	if err != nil {
		if u.Final {
			return err
		}
		full = false
	}
	body := u.JSON
	if !full {
		body = u.StatusOnlyJSON
	}
	if len(body) == 0 || len(body) > MaxCardPayload {
		return ErrInvalidEvent
	}
	if u.Operation != CardCreate {
		if message == "" {
			return ErrInvalidEvent
		}
		dest := path + "/" + url.PathEscape(id)
		method := http.MethodPut
		switch u.Operation {
		case CardReplace:
		case CardDisableStreaming:
			method = http.MethodPatch
			dest += "/settings"
		default:
			return ErrInvalidEvent
		}
		if s.sequenceOffset != 0 {
			var r cardRequest
			if err := json.Unmarshal(body, &r); err != nil {
				return err
			}
			r.Sequence += s.sequenceOffset
			body, err = json.Marshal(r)
			if err != nil {
				return err
			}
		}
		if s.BeforeUpdate != nil {
			if err := s.BeforeUpdate(ctx, u, u.Sequence+s.sequenceOffset, body); err != nil {
				return err
			}
		}
		if err := s.client.config.request(ctx, method, dest, token, body, nil); err != nil {
			return err
		}
		s.recordDigest(body)
		return nil
	}
	s.started = true // Do not retry a create whose outcome is unknown.
	var out struct {
		Data struct {
			ID string `json:"card_id"`
		}
	}
	if err := s.client.config.request(ctx, "POST", path, token, body, &out); err != nil {
		return err
	}
	id = out.Data.ID
	if !validID(id) {
		return errors.New("missing created card receipt")
	}
	s.receipts.Lock()
	s.cardID = id
	s.receipts.Unlock()
	// Creation and attachment to IM are distinct deliveries. Redact the
	// unattached entity if its clearance changed while CardCreate was in flight.
	allowed, err := s.authorized(ctx)
	if err != nil {
		allowed = false
	}
	if !allowed && full && !bytes.Equal(body, u.StatusOnlyJSON) {
		if s.reserveRedaction != nil {
			if err := s.reserveRedaction(ctx); err != nil {
				return err
			}
		}
		var safe cardData
		if err := json.Unmarshal(u.StatusOnlyJSON, &safe); err != nil {
			return err
		}
		s.sequenceOffset = 1
		redacted, err := json.Marshal(cardRequest{Card: &safe, Sequence: 1})
		if err != nil {
			return err
		}
		body = redacted
		if err := s.client.config.request(ctx, "PUT", path+"/"+url.PathEscape(id), token, redacted, nil); err != nil {
			return err
		}
	}
	s.recordDigest(body)
	if s.AttachmentReceipt != nil {
		if err := s.AttachmentReceipt(ctx, id, "", s.sequenceOffset, u, s.lastDigest); err != nil {
			return err
		}
	}
	message, err = s.client.sendCard(ctx, token, s.opts.ChatID, s.opts.ReplyToMessageID, id)
	if err != nil {
		return err
	}
	s.receipts.Lock()
	s.messageID = message
	s.receipts.Unlock()
	if s.AttachmentReceipt != nil {
		if err := s.AttachmentReceipt(ctx, id, message, s.sequenceOffset, u, s.lastDigest); err != nil {
			return err
		}
	}
	if s.onSent != nil {
		return s.onSent(ctx, message)
	}
	return nil
}

// ReplacementDigest identifies the card content independent of request sequence
// and JSON object key order, for comparison to an IM read-back receipt.
func ReplacementDigest(body []byte) (string, error) {
	var req cardRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return "", err
	}
	if req.Card == nil {
		return "", ErrInvalidEvent
	}
	return cardContentDigest(req.Card.Data)
}
func cardContentDigest(raw string) (string, error) {
	var content map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&content); err != nil {
		return "", err
	}
	if content["schema"] != "2.0" {
		return "", ErrInvalidEvent
	}
	data, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
