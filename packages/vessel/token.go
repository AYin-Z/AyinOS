package vessel

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

var errUnauthorized = errors.New("step authorization is no longer valid")

// GrantEpochProvider holds the Axis grant-change fence until visit returns.
// The epoch is the live committed value. Lookup failures must skip visit.
type GrantEpochProvider interface {
	WithGrantEpoch(context.Context, func(int64) error) error
}

type TokenScope struct {
	HumanSession                     bool // Set only by the trusted human-session issuer.
	Subject, MatterID, RunID, StepID string
	DestClearance                    EgressRank
	AllowedSpaces                    map[string]EgressRank
	AllowedTools                     map[string]struct{}
	GrantEpoch, WriterEpoch          int64
	LeaseID, PreviewID               string
	PreviewRank                      EgressRank
	ExpiresAt                        time.Time
}

// OwnerCockpit identifies an unbound browser session. Worker and PTY
// capabilities always retain their individual dispatch bindings.
func (s TokenScope) OwnerCockpit() bool {
	return s.HumanSession && s.Subject == "owner" && s.MatterID == "" && s.RunID == "" && s.StepID == ""
}

func (s TokenScope) clone() TokenScope {
	s.AllowedSpaces = maps.Clone(s.AllowedSpaces)
	s.AllowedTools = maps.Clone(s.AllowedTools)
	return s
}

type ScopedToken struct {
	JTI string
	TokenScope
}

type tokenEntry struct {
	scope    TokenScope
	delivery sync.RWMutex
	revoked  bool
}

type TokenRegistry struct {
	mu      sync.Mutex
	entries map[string]*tokenEntry
	epochs  GrantEpochProvider
}

func NewTokenRegistry(epochs GrantEpochProvider) *TokenRegistry {
	return &TokenRegistry{epochs: epochs, entries: make(map[string]*tokenEntry)}
}

func (r *TokenRegistry) Issue(scope TokenScope) (ScopedToken, error) {
	if r.epochs == nil || scope.Subject == "" || !scope.OwnerCockpit() && (scope.MatterID == "" || scope.RunID == "" || scope.StepID == "") ||
		!scope.DestClearance.valid() || scope.GrantEpoch < 0 || !time.Now().Before(scope.ExpiresAt) {
		return ScopedToken{}, errUnauthorized
	}
	if scope.OwnerCockpit() {
		for tool := range scope.AllowedTools {
			if !strings.HasPrefix(tool, "cockpit.") {
				return ScopedToken{}, errUnauthorized
			}
		}
	}
	for space, cap := range scope.AllowedSpaces {
		if space == "" || !cap.valid() {
			return ScopedToken{}, errUnauthorized
		}
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return ScopedToken{}, err
	}
	jti := base64.RawURLEncoding.EncodeToString(key[:])
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for id, e := range r.entries {
		if !now.Before(e.scope.ExpiresAt) {
			delete(r.entries, id)
		}
	}
	r.entries[jti] = &tokenEntry{scope: scope.clone()}
	return ScopedToken{jti, scope.clone()}, nil
}

func (r *TokenRegistry) entry(jti string) *tokenEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[jti]
}

func (e *tokenEntry) revoke() {
	e.delivery.Lock()
	defer e.delivery.Unlock()
	e.revoked = true
}

func (r *TokenRegistry) Revoke(jti string) {
	r.mu.Lock()
	e := r.entries[jti]
	delete(r.entries, jti)
	r.mu.Unlock()
	if e != nil {
		e.revoke()
	}
}

func (r *TokenRegistry) RevokeByRun(runID string) {
	r.RevokeRuns([]string{runID})
}

func (r *TokenRegistry) RevokeWorkers(runID string) { r.revokeRuns([]string{runID}, false) }

// RevokeRuns removes every descendant capability in one lookup-table update
// before waiting for bounded deliveries already using any of those tokens.
func (r *TokenRegistry) RevokeRuns(ids []string) { r.revokeRuns(ids, true) }
func (r *TokenRegistry) revokeRuns(ids []string, includeHuman bool) {
	var removed []*tokenEntry
	r.mu.Lock()
	for id, e := range r.entries {
		if slices.Contains(ids, e.scope.RunID) && (includeHuman || !e.scope.HumanSession) {
			delete(r.entries, id)
			removed = append(removed, e)
		}
	}
	r.mu.Unlock()
	for _, e := range removed {
		e.revoke()
	}
}

// WithScope checks the live epoch and scope for a bounded, non-reentrant visitor.
// It never holds the registry lock during I/O. Tool execution takes
// place between two visits, outside both the epoch and token delivery fences.
func (r *TokenRegistry) WithScope(ctx context.Context, jti string, visit func(TokenScope) error) error {
	return r.epochs.WithGrantEpoch(ctx, func(epoch int64) error {
		return r.WithScopeAtEpoch(ctx, jti, epoch, visit)
	})
}

// WithScopeAtEpoch checks the session while the coordinator already holds an
// Axis delivery fence. Gate transitions require the exclusive form of that fence.
func (r *TokenRegistry) WithScopeAtEpoch(ctx context.Context, jti string, epoch int64, visit func(TokenScope) error) error {
	e := r.entry(jti)
	if e == nil {
		return errUnauthorized
	}
	e.delivery.RLock()
	defer e.delivery.RUnlock()
	if ctx.Err() != nil || e.revoked || epoch != e.scope.GrantEpoch || !time.Now().Before(e.scope.ExpiresAt) {
		return errUnauthorized
	}
	if step, bound := ctx.Value(socketStepKey{}).(string); bound && e.scope.StepID != step {
		return errUnauthorized
	}
	return visit(e.scope.clone())
}

// Active inspects registry membership without re-entering the grant fence.
// A caller using this for a projection must already hold the live grant epoch.
func (r *TokenRegistry) Active(id string) bool {
	e := r.entry(id)
	return e != nil && time.Now().Before(e.scope.ExpiresAt)
}

// WithActivePreview holds the registration through a parent-frame decision.
// Called inside the grant fence. Refuse a draining token immediately because
// an existing preview delivery may already be waiting for the decision lock.
func (r *TokenRegistry) WithActivePreview(id, preview string, decide func() error) error {
	entry := r.entry(id)
	if entry == nil || !entry.delivery.TryRLock() {
		return errUnauthorized
	}
	defer entry.delivery.RUnlock()
	if entry.revoked || entry.scope.PreviewID != preview || !time.Now().Before(entry.scope.ExpiresAt) {
		return errUnauthorized
	}
	return decide()
}
