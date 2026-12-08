package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"ayinos/axis"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

// Axis and S1 call in opposite directions. Both pointers are set during
// assembly before any listener starts or any step can be dispatched.
type sandboxFence struct{ sandbox *vessel.S1Sandbox }

func (f *sandboxFence) BeforeRevoke(context.Context, axis.GrantKey, int64) error {
	if f.sandbox == nil {
		return errors.New("sandbox fence unavailable")
	}
	return f.sandbox.RevokeAdmitted()
}

type mountRecorder struct{ kernel *axis.Kernel }

func (m mountRecorder) InheritMountTaint(ctx context.Context, id string, rank vessel.EgressRank) (vessel.EgressRank, error) {
	high, err := m.kernel.InheritStepMount(ctx, id, axis.EgressRank(rank))
	return vessel.EgressRank(high), err
}

// issueToken binds a trusted dispatch scope to the policy's destination limit
// and the live grant epoch. Issuance has no HTTP route.
func (a *application) issueToken(ctx context.Context, provider string, scope vessel.TokenScope) (vessel.ScopedToken, error) {
	clearance, err := a.sentinel.DestinationClearance(provider)
	if err != nil {
		return vessel.ScopedToken{}, err
	}
	scope.DestClearance = min(scope.DestClearance, clearance)
	var token vessel.ScopedToken
	err = a.kernel.WithGrantEpoch(ctx, func(epoch int64) error {
		if scope.GrantEpoch != epoch {
			return axis.ErrAccessDenied
		}
		var err error
		token, err = a.tokens.Issue(scope)
		return err
	})
	return token, err
}

func (a *application) search(ctx context.Context, scope vessel.TokenScope, raw json.RawMessage) (vessel.ToolResult, error) {
	var args struct {
		Space string `json:"space_id"`
		Query string `json:"query"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&args); err != nil {
		return vessel.ToolResult{}, err
	}
	cap, ok := scope.AllowedSpaces[args.Space]
	if !ok {
		return vessel.ToolResult{}, axis.ErrAccessDenied
	}
	key := axis.GrantKey{PrincipalID: scope.Subject, SpaceID: args.Space, Role: "read_full"}
	// The caller picks a space and search expression. Both privacy ceilings
	// come from the server. Ask Axis for the highest authorized rank in it.
	cap = min(cap, scope.DestClearance)
	for ; cap >= vessel.T2Shareable; cap-- {
		d, err := a.kernel.EvaluateSpaceACL(ctx, key, axis.EgressRank(cap))
		if err != nil {
			return vessel.ToolResult{}, err
		}
		if d.GrantEpoch != scope.GrantEpoch {
			return vessel.ToolResult{}, axis.ErrAccessDenied
		}
		if d.Allowed {
			break
		}
	}
	if cap < vessel.T2Shareable {
		return vessel.ToolResult{}, axis.ErrAccessDenied
	}
	records, err := a.user.QueryActive(ctx, strata.QueryFilter{SpaceIDs: []string{args.Space}, MaxEgressRank: int(cap), Query: args.Query, Limit: 100})
	if err != nil {
		return vessel.ToolResult{}, err
	}
	type hit struct {
		EventID string `json:"event_id"`
		Text    string `json:"text"`
	}
	hits := make([]hit, 0, len(records))
	result := vessel.ToolResult{SpaceID: args.Space}
	for _, row := range records {
		hits = append(hits, hit{row.Envelope.EventID, row.Text})
		result.EgressRank = max(result.EgressRank, vessel.EgressRank(row.Envelope.EgressRank))
	}
	if len(hits) > 0 {
		// Commit provenance and run taint before any result can reach a worker
		// or be used to generate a preview.
		if err := a.kernel.RecordRunInput(ctx, scope.RunID, args.Space, axis.EgressRank(result.EgressRank)); err != nil {
			return vessel.ToolResult{}, err
		}
	}
	body, err := json.Marshal(hits)
	result.Text = string(body)
	return result, err
}

// Browser cookies carry opaque registry capabilities provisioned by the
// trusted launcher. Each surface has a distinct cookie and tool permission.
func (a *application) session(r *http.Request, cookie, permission string) (vessel.TokenScope, error) {
	c, err := r.Cookie(cookie)
	if err != nil {
		return vessel.TokenScope{}, err
	}
	var scope vessel.TokenScope
	err = a.tokens.WithScope(r.Context(), c.Value, func(s vessel.TokenScope) error {
		if _, ok := s.AllowedTools[permission]; !ok {
			return axis.ErrAccessDenied
		}
		scope = s
		return nil
	})
	return scope, err
}

func (a *application) visibleMatters(r *http.Request) ([]string, error) {
	s, err := a.session(r, "__Host-ayinos", "cockpit.matters")
	if err != nil {
		return nil, err
	}
	run, err := a.kernel.GetRun(r.Context(), s.RunID)
	if err != nil || run.MatterID != s.MatterID {
		return nil, axis.ErrAccessDenied
	}
	return []string{run.MatterID}, nil
}

func (a *application) authorize(r *http.Request, target web.TicketTarget) (web.TicketIdentity, error) {
	s, err := a.session(r, "__Host-ayinos", "cockpit."+target.Purpose)
	if err != nil || s.RunID != target.RunID || s.MatterID != target.MatterID {
		return web.TicketIdentity{}, axis.ErrAccessDenied
	}
	run, err := a.kernel.GetRun(r.Context(), s.RunID)
	if err != nil || run.MatterID != s.MatterID || run.State != "running" || run.TaintEgressRank > axis.EgressRank(s.DestClearance) {
		return web.TicketIdentity{}, axis.ErrAccessDenied
	}
	return web.TicketIdentity{Subject: s.Subject, WriterEpoch: run.WriterEpoch, GrantEpoch: s.GrantEpoch}, nil
}

func (a *application) preview(r *http.Request, id string) (web.PreviewRun, error) {
	s, err := a.session(r, "__Host-ayinos-preview", "preview")
	if err != nil || s.RunID != id {
		return web.PreviewRun{}, axis.ErrAccessDenied
	}
	run, err := a.kernel.GetRun(r.Context(), id)
	if err != nil || run.State != "running" || run.MatterID != s.MatterID || run.TaintEgressRank > axis.EgressRank(s.DestClearance) {
		return web.PreviewRun{}, axis.ErrAccessDenied
	}
	// id is one validated DNS label. Routes never take a URL from the worker
	// or browser. The dispatcher owns the per-run Unix socket directory.
	socket := filepath.Join(a.runDir, "previews", id+".sock")
	return web.PreviewRun{Private: run.TaintEgressRank > axis.T2Shareable, Transport: &http.Transport{
		DisableKeepAlives: true, ResponseHeaderTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}, nil
}
