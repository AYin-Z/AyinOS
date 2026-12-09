package feishu

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	DefaultMonthlyLimit = 10_000
	MaxCardPayload      = 28 * 1024
	cardWindow          = 300 * time.Millisecond
	streamTimeout       = 10 * time.Minute
	compactTextBytes    = 1024
)

var (
	ErrCardQuota     = errors.New("Feishu monthly API quota exhausted")
	ErrCardTooLarge  = errors.New("CardKit fixed content exceeds payload limit")
	ErrStreamTimeout = errors.New("CardKit stream reached its time limit")
)

const cardQuotaSchema = `
CREATE TABLE IF NOT EXISTS card_quota(
 tenant TEXT NOT NULL, month TEXT NOT NULL, reserved INTEGER NOT NULL,
 PRIMARY KEY(tenant,month)
);`

type quotaReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func monthlyUsed(ctx context.Context, db quotaReader, tenant, month string) (int, error) {
	var used int
	err := db.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM messages WHERE tenant=? AND month=? AND reserved=1)
     + coalesce((SELECT reserved FROM card_quota WHERE tenant=? AND month=?),0)`,
		tenant, month, tenant, month).Scan(&used)
	return used, err
}

type reservationKind uint8

const (
	cardStart reservationKind = iota
	cardProgress
	messageReactions
	cardRedaction
	cardReplacement
)

// Reserve the whole initial path atomically. Streaming uses create, disable
// and final update. Compact mode uses create and final update or, with one
// unit left, a single terminal create. Progress spends one unit below 80%.
func (i *Inbox) reserveCalls(ctx context.Context, tenant string, at time.Time, kind reservationKind) (int, error) {
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	month := at.UTC().Format("2006-01")
	used, err := monthlyUsed(ctx, tx, tenant, month)
	if err != nil {
		return 0, err
	}
	remaining := i.limit - used
	belowThreshold := used < i.compactThreshold()
	var count int
	switch {
	case kind == cardStart && i.compactThreshold()-used >= 3:
		count = 3
	case kind == cardStart && remaining > 0:
		count = min(2, remaining)
	case kind == cardStart:
		return 0, ErrCardQuota
	case kind == messageReactions && i.compactThreshold()-used >= 3:
		count = 3 // Typing, removal and DONE share the tenant's monthly quota.
	case kind == cardReplacement && remaining >= 3:
		count = 3 // Replacement entity, IM reply and final PUT.
	case kind == cardRedaction && remaining > 0:
		count = 1
	case kind == cardProgress && remaining > 0 && belowThreshold:
		count = 1
	default:
		return 0, nil
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO card_quota VALUES(?,?,?)
ON CONFLICT(tenant,month) DO UPDATE SET reserved=reserved+excluded.reserved`, tenant, month, count); err != nil {
		return 0, err
	}
	return count, tx.Commit()
}

func (i *Inbox) compactThreshold() int {
	return i.limit - i.limit/5 // ceil(80% of the limit)
}

type CardOperation string

const (
	CardCreate           CardOperation = "create"
	CardReplace          CardOperation = "replace"
	CardDisableStreaming CardOperation = "disable_streaming"
)

// CardUpdate carries the complete CardKit API request body for an operation.
// StatusOnlyJSON is a version with fixed public status text and no actions.
type CardUpdate struct {
	Streaming      bool
	Final          bool
	Operation      CardOperation
	Sequence       int
	JSON           []byte
	StatusOnlyJSON []byte
}

// CardPublisher must synchronously deliver one CardKit API call and confirm
// success, honoring ctx. Select JSON only while holding the controller's
// delivery fence with current destination, space and taint checks. Use
// StatusOnlyJSON if the content or actions are unauthorized. The caller
// separately sends the created card message with its Inbox reply reservation.
type CardPublisher func(ctx context.Context, update CardUpdate) error

type CardOptions struct {
	// Ready starts the producer after quota reservation and any initial IM attachment.
	Ready func()
	// Bind actions only after IM has confirmed the created card receipt.
	PrepareFinal      func(context.Context, *CardFinal) error
	Ring0             bool // Immutable projection chosen before the initial frame.
	Tenant, App, Chat string
	TruncationNotice  string // Optional notice for surfaces that retain only a summary.
	BlackboardURL     string // Optional cleared link. Omission uses a text placeholder.
	ForgeOrigin       string // Trusted HTTPS origin of the independent ayin-forge service.
}

// Send deltas in order. Close the channel for a text-only finish or send one
// Final event. The caller owns the producer and stops it when RunCard returns.
type CardEvent struct {
	Delta string
	Final *CardFinal
}

const ClearanceNotice = "云端对话已停止：当前运行的数据超出出口清关等级。"

type CardFinal struct {
	ClearanceDenied bool
	CockpitURL      string
	Body            string
	Summary         string // Caller-cleared for this destination.
	Actions         []CardAction
	// ForgeURL is accepted only on a preclassified Ring-0 session.
	ForgeURL string
}

type cardRenderer struct {
	clearanceDenied bool
	final           bool
	options         CardOptions
	publish         CardPublisher
	streaming       bool
	created         bool
	sequence        int
}

func (i *Inbox) RunCard(ctx context.Context, options CardOptions, events <-chan CardEvent, publish CardPublisher) error {
	return i.runCard(ctx, options, events, publish, cardWindow, streamTimeout)
}

func (i *Inbox) runCard(ctx context.Context, o CardOptions, events <-chan CardEvent, publish CardPublisher, window, timeout time.Duration) (result error) {
	if o.ForgeOrigin != "" && !o.Ring0 {
		return ErrScope
	}
	if o.Tenant == "" || o.App == "" || o.Chat == "" || events == nil || publish == nil ||
		(o.BlackboardURL != "" && httpsLink(o.BlackboardURL) == nil) {
		return ErrInvalidEvent
	}
	if g := i.group; g != (GroupBinding{}) && (g.Tenant != o.Tenant || g.App != o.App || g.Chat != o.Chat) {
		return ErrScope
	}
	budget, err := i.reserveCalls(ctx, o.Tenant, time.Now(), cardStart)
	if err != nil {
		return err
	}
	r := cardRenderer{options: o, publish: publish}
	compact := budget < 3
	finish := func(f CardFinal, clipped bool) error {
		if !compact {
			month := time.Now().UTC().Format("2006-01")
			used, err := monthlyUsed(ctx, i.db, o.Tenant, month)
			if err != nil {
				return err
			}
			compact = used >= i.compactThreshold()
		}
		if r.created && o.PrepareFinal != nil {
			if err := o.PrepareFinal(ctx, &f); err != nil {
				return err
			}
		}
		return r.finish(ctx, f, compact, clipped)
	}
	active, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if budget >= 2 {
		if err := r.send(active, "处理中", !compact, false, nil); err != nil {
			return err
		}
	}
	defer func() {
		if r.streaming {
			// Close a confirmed stream on cancellation or failed progress. This
			// sends a new operation and never retries an uncertain mutation.
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer stop()
			result = errors.Join(result, r.disable(cleanup))
		}
	}()
	if o.Ready != nil {
		o.Ready()
	}
	timer := time.NewTimer(window)
	defer timer.Stop()
	var accumulated strings.Builder
	var clipped, dirty bool
	for {
		if active.Err() != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			return errors.Join(ErrStreamTimeout, r.finish(ctx, CardFinal{
				Body: "进度更新已超时", Summary: "进度更新已超时",
			}, true, true))
		}
		select {
		case <-active.Done():
			continue // The deadline takes precedence over pending deltas.
		case event, ok := <-events:
			if active.Err() != nil {
				continue
			}
			if !ok {
				return finish(CardFinal{Body: accumulated.String()}, clipped)
			}
			if event.Final != nil {
				return finish(*event.Final, false)
			}
			if o.Ring0 {
				dirty = dirty || event.Delta != ""
				continue
			}
			n := min(len(event.Delta), MaxCardPayload-accumulated.Len())
			accumulated.WriteString(event.Delta[:n])
			clipped = clipped || n < len(event.Delta)
			dirty = dirty || n > 0
		case <-timer.C:
			if !compact && dirty && active.Err() == nil {
				count, err := i.reserveCalls(active, o.Tenant, time.Now(), cardProgress)
				if err != nil && active.Err() == nil {
					return err
				}
				if active.Err() != nil {
					continue
				}
				text := accumulated.String()
				if o.Ring0 {
					text = "处理中"
				}
				if count == 0 {
					if err := r.disable(ctx); err != nil {
						return err
					}
					compact = true
				} else if err := r.send(active, text, true, clipped, nil); err != nil {
					if active.Err() != nil {
						continue
					}
					return err
				}
				dirty = false
			}
			if !compact {
				timer.Reset(window)
			}
		}
	}
}

func (r *cardRenderer) finish(ctx context.Context, f CardFinal, compact, clipped bool) error {
	r.final = true
	if err := r.disable(ctx); err != nil {
		return err
	}
	if f.ClearanceDenied {
		r.clearanceDenied = true
		return r.send(ctx, ClearanceNotice, false, false, nil)
	}
	if r.options.Ring0 && len(f.Actions) != 0 || !r.options.Ring0 && f.ForgeURL != "" {
		return ErrScope
	}
	if r.options.Ring0 && f.ForgeURL == "" {
		return r.send(ctx, utf8Prefix(f.Summary, compactTextBytes), false, false, nil)
	}
	if f.ForgeURL != "" {
		forge, origin := httpsLink(f.ForgeURL), httpsLink(r.options.ForgeOrigin)
		if forge == nil || origin == nil || !strings.EqualFold(forge.Host, origin.Host) ||
			!strings.HasPrefix(forge.Path, "/") || forge.Path == "/" || len(f.Actions) != 0 {
			return ErrScope
		}
		link := linkElement("在 Forge 查看审批", f.ForgeURL)
		return r.send(ctx, utf8Prefix(f.Summary, compactTextBytes), false, false, []cardElement{link})
	}
	body := f.Body
	if compact && f.Summary != "" {
		body = f.Summary
	}
	if compact && len(body) > compactTextBytes {
		body = utf8Prefix(body, compactTextBytes)
		clipped = true
	}
	elements := make([]cardElement, 0, len(f.Actions))
	for _, action := range f.Actions {
		b := action.binding
		if !r.created || b.Tenant != r.options.Tenant || b.App != r.options.App || b.Chat != r.options.Chat ||
			action.value.Token == "" {
			return ErrScope
		}
		elements = append(elements, cardElement{
			Tag: "button", Text: plainText(b.Kind.label()),
			Behaviors: []cardBehavior{{Type: "callback", Value: action.value}},
		})
	}
	if f.CockpitURL != "" {
		if httpsLink(f.CockpitURL) == nil {
			return ErrScope
		}
		elements = append(elements, linkElement("在 Cockpit 查看审批", f.CockpitURL))
	}
	return r.send(ctx, body, false, clipped, elements)
}

func (r *cardRenderer) disable(ctx context.Context) error {
	if !r.streaming {
		return nil
	}
	r.streaming = false // An uncertain result must not be retried blindly.
	r.sequence++
	settings, err := json.Marshal(cardSettings{Config: cardConfig{Streaming: false}})
	if err != nil {
		return err
	}
	payload, err := json.Marshal(cardRequest{Settings: string(settings), Sequence: r.sequence})
	if err != nil {
		return err
	}
	return r.publish(ctx, CardUpdate{Operation: CardDisableStreaming, Sequence: r.sequence, JSON: payload, StatusOnlyJSON: payload})
}

func (r *cardRenderer) send(ctx context.Context, body string, streaming, clipped bool, extras []cardElement) error {
	op := CardCreate
	if r.created {
		op = CardReplace
		r.sequence++
	}
	placeholder := cardElement{Tag: "div", Text: plainText("完整正文见黑板（链接待提供）")}
	if r.options.TruncationNotice != "" {
		placeholder.Text = plainText(r.options.TruncationNotice)
	}
	if r.options.BlackboardURL != "" {
		placeholder = linkElement("查看黑板", r.options.BlackboardURL)
	}
	payload, err := cappedCard(op, r.sequence, body, streaming, clipped, extras, placeholder)
	if err != nil {
		return err
	}
	status := "状态已更新"
	if r.clearanceDenied {
		status = ClearanceNotice
	}
	if streaming {
		status = "处理中"
	}
	safe, err := marshalCard(op, r.sequence, status, streaming, nil)
	if err != nil {
		return err
	}
	if err := r.publish(ctx, CardUpdate{Streaming: streaming, Final: r.final, Operation: op, Sequence: r.sequence, JSON: payload, StatusOnlyJSON: safe}); err != nil {
		return err
	}
	r.created, r.streaming = true, streaming
	return nil
}

type cardConfig struct {
	Streaming bool `json:"streaming_mode"`
}

type cardSettings struct {
	Config cardConfig `json:"config"`
}

type card struct {
	Schema string `json:"schema"`
	cardSettings
	Body struct {
		Elements []cardElement `json:"elements"`
	} `json:"body"`
}

type cardText struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

type cardElement struct {
	Tag       string         `json:"tag"`
	Text      *cardText      `json:"text,omitempty"`
	Content   string         `json:"content,omitempty"`
	Behaviors []cardBehavior `json:"behaviors,omitempty"`
}

type cardBehavior struct {
	Type  string      `json:"type"`
	Value actionValue `json:"value"`
}

type cardData struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

type cardRequest struct {
	Card     *cardData `json:"card,omitempty"`
	Sequence int       `json:"sequence"`
	Settings string    `json:"settings,omitempty"`
}

func plainText(s string) *cardText { return &cardText{Tag: "plain_text", Content: s} }

func linkElement(label, link string) cardElement {
	return cardElement{Tag: "markdown", Content: "[" + label + "](" + link + ")"}
}

func httpsLink(raw string) *url.URL {
	if len(raw) > 2048 || strings.ContainsAny(raw, " \t\r\n()<>\\") {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil
	}
	return u
}

func marshalCard(op CardOperation, seq int, text string, streaming bool, extras []cardElement) ([]byte, error) {
	c := card{Schema: "2.0", cardSettings: cardSettings{Config: cardConfig{Streaming: streaming}}}
	c.Body.Elements = append([]cardElement{{Tag: "div", Text: plainText(text)}}, extras...)
	data, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	wire := cardData{Type: "card_json", Data: string(data)}
	if op == CardCreate {
		return json.Marshal(wire)
	}
	return json.Marshal(cardRequest{Card: &wire, Sequence: seq})
}

func utf8Prefix(s string, limit int) string {
	n := min(len(s), limit)
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func cappedCard(op CardOperation, seq int, text string, streaming, clipped bool, extras []cardElement, link cardElement) ([]byte, error) {
	if len(text) > MaxCardPayload {
		text, clipped = utf8Prefix(text, MaxCardPayload), true
	}
	text = strings.ToValidUTF8(text, "�")
	render := func(text string, extra []cardElement) ([]byte, error) {
		return marshalCard(op, seq, text, streaming, extra)
	}
	if !clipped {
		payload, err := render(text, extras)
		if err != nil || len(payload) <= MaxCardPayload {
			return payload, err
		}
	}
	extras = append([]cardElement{link}, extras...)
	best, err := render("", extras)
	if err != nil {
		return nil, err
	}
	if len(best) > MaxCardPayload {
		return nil, ErrCardTooLarge
	}
	// Search the serialized wire size, including JSON escaping at both layers.
	for lo, hi := 1, len(text); lo <= hi; {
		mid := lo + (hi-lo)/2
		data, err := render(utf8Prefix(text, mid), extras)
		if err != nil {
			return nil, err
		}
		if len(data) <= MaxCardPayload {
			best, lo = data, mid+1
		} else {
			hi = mid - 1
		}
	}
	return best, nil
}
