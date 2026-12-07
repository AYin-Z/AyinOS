package vessel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"ayinos/strata"
)

// Lookup binds one read-only request to its approved intent. The receipt is
// the space and immutable event ID chosen from search results in the configured space.
type Lookup struct {
	archive             *strata.Store
	space, query, event string
	key, intent         string
}

func NewLookup(archive *strata.Store, run, space, query, event string) *Lookup {
	encoded, _ := json.Marshal([]string{"search", space, query, event})
	intent := fmt.Sprintf("%x", sha256.Sum256(encoded))
	return &Lookup{archive: archive, space: space, query: query, event: event, key: run + "/search/" + intent, intent: intent}
}
func (p *Lookup) Intent() string { return p.intent }
func (p *Lookup) Key() string    { return p.key }

type Citation struct {
	Space string
	Event string
}

func (p *Lookup) Execute(ctx context.Context, key string) (string, error) { return p.Query(ctx, key) }
func (p *Lookup) Query(ctx context.Context, key string) (string, error) {
	if key != p.key {
		return "", errors.New("lookup outside approved intent")
	}
	records, err := p.archive.Search(ctx, p.space, p.query, 100)
	if err != nil {
		return "", strata.ErrProjection
	}
	for _, r := range records {
		if r.Envelope.EventID == p.event {
			receipt, err := json.Marshal(Citation{Space: p.space, Event: p.event})
			return string(receipt), err
		}
	}
	return "", errors.New("selected reference absent from search results")
}
