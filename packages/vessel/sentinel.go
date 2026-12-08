package vessel

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

var errDestination = errors.New("destination outside egress policy")

// SentinelMiddleware receives only the authorized routing metadata.
type SentinelMiddleware interface {
	Authorize(providerID string, rank EgressRank) error
}

type RunRankFence func(context.Context, string, func(EgressRank) error) error

type Sentinel struct {
	cassette   map[string]string
	profile    string
	ranks      RunRankFence
	policy     *EgressPolicy
	middleware SentinelMiddleware
}

func NewSentinel(policy *EgressPolicy, profile string, middleware SentinelMiddleware, ranks RunRankFence) (*Sentinel, error) {
	if ranks == nil || policy == nil || len(policy.providers) == 0 {
		return nil, errPolicy
	}
	switch profile {
	case "prod", "private-bench":
		if middleware != nil {
			return nil, errors.New("middleware disabled in this profile")
		}
	case "eval", "demo":
	default:
		return nil, errors.New("unknown Sentinel profile")
	}
	return &Sentinel{profile: profile, ranks: ranks, policy: policy, middleware: middleware}, nil
}

// NewDemoSentinel replays synthetic POST bodies from a launcher-supplied
// fixture. A demo instance has no network transport for any provider.
func NewDemoSentinel(policy *EgressPolicy, ranks RunRankFence, cassette map[string]string) (*Sentinel, error) {
	s, err := NewSentinel(policy, "demo", nil, ranks)
	if err != nil {
		return nil, err
	}
	s.cassette = maps.Clone(cassette)
	return s, nil
}

var ErrMissingCassette = errors.New("missing cassette fixture or request entry")

// DestinationClearance supplies the server-side ceiling used at token issuance.
func (s *Sentinel) DestinationClearance(providerID string) (EgressRank, error) {
	if s.profile == "demo" && providerID == "cassette" {
		return T2Shareable, nil
	}
	p, ok := s.policy.providers[providerID]
	if !ok || s.profile == "demo" || (s.profile == "private-bench" && !p.local && p.kind != "official_compliant_direct") {
		return 0, errDestination
	}
	return p.MaxEgressRank, nil
}

func (s *Sentinel) checkRank(currentTaint EgressRank, nextProviderID string) error {
	cap, err := s.DestinationClearance(nextProviderID)
	if err != nil || !currentTaint.valid() || currentTaint > cap {
		return errDestination
	}
	return nil
}

func (s *Sentinel) authorizeDestination(providerID, targetURL string, dataRank EgressRank) error {
	if err := s.checkRank(dataRank, providerID); err != nil {
		return err
	}
	p := s.policy.providers[providerID]
	u, err := url.Parse(targetURL)
	if err != nil || u.User != nil || u.Fragment != "" || s.policy.blocks(strings.ToLower(u.Hostname())) {
		return errDestination
	}
	// Pins use ASCII DNS labels. Unicode case folding is broader than DNS ASCII case folding.
	for _, c := range u.Host {
		if c >= utf8.RuneSelf {
			return errDestination
		}
	}
	if p.local {
		if u.Scheme+"://"+u.Host != p.endpoint {
			return errDestination
		}
	} else if u.Scheme != "https" || (!strings.EqualFold(u.Host, p.host) && !strings.EqualFold(u.Host, p.host+":443")) {
		return errDestination
	}
	if s.middleware != nil {
		return s.middleware.Authorize(providerID, dataRank)
	}
	return nil
}

// ValidateHotSwap reads the committed floor for this run.
func (s *Sentinel) ValidateHotSwap(ctx context.Context, run, provider string) error {
	return s.ranks(ctx, run, func(rank EgressRank) error { return s.checkRank(rank, provider) })
}

// Client checks the initial send and every redirect at the transport boundary.
// Direct transport has no environment proxy or caller-controlled dial hook.
func (s *Sentinel) Client(run, provider string, dataRank EgressRank) *http.Client {
	t := &sentinelTransport{sentinel: s, run: run, provider: provider, dataRank: dataRank}
	if s.profile != "demo" {
		t.direct = &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: 30 * time.Second}
	}
	return &http.Client{Transport: t,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) == 0 || len(via) >= 10 || req.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				return errDestination
			}
			return nil
		}}
}

type sentinelTransport struct {
	sentinel      *Sentinel
	run, provider string
	dataRank      EgressRank
	direct        *http.Transport
}

func (t *sentinelTransport) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	sent := false
	defer func() {
		if !sent && req.Body != nil {
			err = errors.Join(err, req.Body.Close())
		}
	}()
	if !t.dataRank.valid() || req.URL == nil || req.URL.Opaque != "" || req.URL.Host == "" || (req.Host != "" && req.Host != req.URL.Host) {
		return nil, errDestination
	}
	if t.sentinel.profile == "demo" {
		return t.replay(req)
	}
	err = t.sentinel.ranks(req.Context(), t.run, func(rank EgressRank) error {
		if !rank.valid() {
			return errDestination
		}
		if err := t.sentinel.authorizeDestination(t.provider, req.URL.String(), max(rank, t.dataRank)); err != nil {
			return err
		}
		var sendErr error
		sent = true
		written := make(chan error, 1)
		trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
			select {
			case written <- info.Err:
			default:
			}
		}}
		resp, sendErr = t.direct.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
		if sendErr != nil {
			return sendErr
		}
		// The upstream can respond before net/http finishes its request writer.
		select {
		case sendErr = <-written:
		case <-req.Context().Done():
			sendErr = req.Context().Err()
		}
		if resp.StatusCode == http.StatusSwitchingProtocols {
			sendErr = errDestination
		}
		if sendErr != nil {
			closeErr := resp.Body.Close()
			resp = nil
			return errors.Join(sendErr, closeErr)
		}
		return nil
	})
	return resp, err
}

// replay looks up the exact synthetic POST body. Only the final lookup and
// response selection run inside the rank fence.
func (t *sentinelTransport) replay(req *http.Request) (*http.Response, error) {
	if t.provider != "cassette" || req.Method != http.MethodPost || req.URL.String() != "http://cassette/replay" {
		return nil, errDestination
	}
	if req.Body == nil {
		return nil, ErrMissingCassette
	}
	const maxBody = 1 << 20
	body, err := io.ReadAll(io.LimitReader(req.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, ErrMissingCassette
	}
	var reply string
	err = t.sentinel.ranks(req.Context(), t.run, func(rank EgressRank) error {
		if !rank.valid() {
			return errDestination
		}
		if err := t.sentinel.checkRank(max(rank, t.dataRank), t.provider); err != nil {
			return err
		}
		var ok bool
		reply, ok = t.sentinel.cassette[string(body)]
		if !ok {
			return ErrMissingCassette
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader(reply)), Request: req}, nil
}
