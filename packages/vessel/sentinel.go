package vessel

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

var errDestination = errors.New("destination outside egress policy")

// SentinelMiddleware receives only the authorized routing metadata.
type SentinelMiddleware interface {
	Authorize(providerID string, rank EgressRank) error
}

type Sentinel struct {
	policy     *EgressPolicy
	middleware SentinelMiddleware
}

func NewSentinel(policy *EgressPolicy, profile string, middleware SentinelMiddleware) (*Sentinel, error) {
	if policy == nil || len(policy.providers) == 0 {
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
	return &Sentinel{policy, middleware}, nil
}

// DestinationClearance supplies the server-side ceiling used at token issuance.
func (s *Sentinel) DestinationClearance(providerID string) (EgressRank, error) {
	p, ok := s.policy.providers[providerID]
	if !ok {
		return 0, errDestination
	}
	return p.MaxEgressRank, nil
}

func (s *Sentinel) ValidateHotSwap(currentTaint EgressRank, nextProviderID string) error {
	cap, err := s.DestinationClearance(nextProviderID)
	if err != nil || !currentTaint.valid() || currentTaint > cap {
		return errDestination
	}
	return nil
}

func (s *Sentinel) AuthorizeDestination(providerID, targetURL string, dataRank EgressRank) error {
	if err := s.ValidateHotSwap(dataRank, providerID); err != nil {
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
		if (u.Scheme != "http" && u.Scheme != "https") || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") {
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

// CheckRedirect binds http.Client redirects to the original provider and origin.
// Call AuthorizeDestination on the initial URL before issuing the request.
func (s *Sentinel) CheckRedirect(providerID string, dataRank EgressRank) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) == 0 || len(via) >= 10 || req.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return errDestination
		}
		return s.AuthorizeDestination(providerID, req.URL.String(), dataRank)
	}
}
