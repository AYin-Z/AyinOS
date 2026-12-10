package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ayinos/axis"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

// Axis and S1 call in opposite directions. Both pointers are set during
// assembly before any listener starts or any step can be dispatched.
type sandboxFence struct {
	sandbox *vessel.S1Sandbox
	app     *application
}

func (f *sandboxFence) BeforeRevoke(ctx context.Context, key axis.GrantKey, epoch int64) error {
	if f.sandbox == nil {
		return errors.New("sandbox fence unavailable")
	}
	f.app.previews.invalidate("", 0)
	if err := f.sandbox.RevokeEpoch(epoch); err != nil {
		return err
	}
	return f.app.reconcileStaleLeases(ctx)
}

func (f *sandboxFence) promote(ctx context.Context, run string, rank axis.EgressRank) error {
	f.app.previews.invalidate(run, rank)
	return f.sandbox.Promote(run, vessel.EgressRank(rank))
}

func (a *application) withRunRank(ctx context.Context, id string, visit func(vessel.EgressRank) error) error {
	return a.kernel.WithGrantEpoch(ctx, func(epoch int64) error {
		run, err := a.kernel.GetRun(ctx, id)
		if j, ok := ctx.Value(chatAttemptKey{}).(chatAttempt); ok && err == nil && run.ID == j.run && (run.State == "failed" || run.State == "waiting_children") && run.TaintEgressRank == axis.T0LocalOnly {
			return errLocalChat
		}
		if err != nil || run.State != "running" {
			return axis.ErrAccessDenied
		}
		if j, ok := ctx.Value(chatAttemptKey{}).(chatAttempt); ok {
			if j.grant.Epoch != epoch || run.MatterID != j.matter || run.WriterEpoch != 1 || run.ID != j.run {
				return axis.ErrAccessDenied
			}
			if run.TaintEgressRank > j.rank {
				return errLocalChat
			}
			spaces, err := a.kernel.RunInputSpaces(ctx, id)
			if err != nil {
				return err
			}
			if len(spaces) != 1 || spaces[0] != j.space {
				return axis.ErrAccessDenied
			}
		}
		send := func() error { return visit(vessel.EgressRank(run.TaintEgressRank)) }
		if jti, ok := ctx.Value(sandboxModelTokenKey{}).(string); ok {
			return a.tokens.WithScopeAtEpoch(ctx, jti, epoch, func(scope vessel.TokenScope) error {
				if scope.RunID != run.ID || scope.MatterID != run.MatterID || scope.WriterEpoch != run.WriterEpoch || vessel.EgressRank(run.TaintEgressRank) > scope.DestClearance {
					return axis.ErrAccessDenied
				}
				return send()
			})
		}
		if evidence, ok := ctx.Value(chatEvidenceKey{}).(*chatEvidence); ok {
			if evidence.localOnly.Load() {
				return errLocalChat
			}
			return a.tokens.WithScopeAtEpoch(ctx, evidence.token, epoch, func(scope vessel.TokenScope) error {
				return evidence.deliver(ctx, a, scope.DestClearance, send)
			})
		}
		return send()
	})
}

type mountRecorder struct{ kernel *axis.Kernel }

func (m mountRecorder) InheritMountTaint(ctx context.Context, step vessel.S1Step, rank vessel.EgressRank) (vessel.EgressRank, error) {
	if step.Egress != nil && (m.kernel.Profile() == axis.ProfileDemo || m.kernel.Profile() == axis.ProfilePrivateBench) {
		return 0, axis.ErrAccessDenied
	}
	high, err := m.kernel.AdmitMount(ctx, step.ID, step.RunID, step.LeaseID, step.SpaceID, step.GrantEpoch, axis.EgressRank(rank))
	return vessel.EgressRank(high), err
}

// issueToken binds a trusted dispatch scope to the policy's destination limit
// and the live grant epoch. Issuance has no HTTP route.
func (a *application) issueToken(ctx context.Context, provider string, scope vessel.TokenScope) (vessel.ScopedToken, error) {
	if err := a.control.acquire(ctx); err != nil {
		return vessel.ScopedToken{}, err
	}
	defer a.control.release()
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
		run, err := a.kernel.GetRun(ctx, scope.RunID)
		if err != nil || run.State != "running" || run.MatterID != scope.MatterID || vessel.EgressRank(run.TaintEgressRank) > scope.DestClearance {
			return axis.ErrAccessDenied
		}
		// A delayed worker dispatch must carry the current writer epoch after
		// takeover. Legacy unbound browser observations carry no worker tools.
		if scope.WriterEpoch == 0 && run.WriterEpoch > 1 && !scope.HumanSession {
			for tool := range scope.AllowedTools {
				if !strings.HasPrefix(tool, "cockpit.") && tool != "preview" {
					return axis.ErrAccessDenied
				}
			}
		}
		if scope.WriterEpoch != 0 && scope.WriterEpoch != run.WriterEpoch {
			return axis.ErrAccessDenied
		}
		if _, ok := scope.AllowedTools["preview"]; ok {
			scope.PreviewID = "p-" + strings.ToLower(rand.Text())
			scope.PreviewRank = vessel.EgressRank(run.TaintEgressRank)
		}
		token, err = a.tokens.Issue(scope)
		if err == nil && token.PreviewID != "" {
			a.previews.register(token)
		}
		return err
	})
	return token, err
}

func (a *application) search(ctx context.Context, scope vessel.TokenScope, raw json.RawMessage) (vessel.ToolResult, error) {
	started := time.Now()
	var args struct {
		Limit int    `json:"limit"`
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
	if args.Limit <= 0 {
		args.Limit = 8
	}
	records, err := a.user.QueryActive(ctx, strata.QueryFilter{SpaceIDs: []string{args.Space}, MaxEgressRank: int(cap), Query: args.Query, Limit: min(args.Limit, 15)})
	if err != nil {
		return vessel.ToolResult{}, err
	}
	// Probe for restricted matches only when there is no cleared answer.
	if j, live := ctx.Value(chatAttemptKey{}).(chatAttempt); len(records) == 0 && live && !j.externalGroup && j.grant.Actor == axis.AuthenticatedIdentity("owner", "human") && j.space == args.Space && j.run == scope.RunID {
		local, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: "owner", SpaceID: j.space, Role: "read_full"}, axis.T0LocalOnly)
		if err != nil {
			return vessel.ToolResult{}, err
		}
		if local.Allowed && local.GrantEpoch == scope.GrantEpoch {
			found, err := a.user.MatchesLocalOnly(ctx, j.space, args.Query)
			if err != nil {
				return vessel.ToolResult{}, err
			}
			if found {
				if j.evidence != nil {
					j.evidence.localOnly.Store(true)
				}
				err = a.kernel.QuarantineLiveChat(ctx, j.run, j.ID, j.lease, j.grant)

				if err != nil {
					return vessel.ToolResult{}, err
				}
				return vessel.ToolResult{}, errLocalChat
			}
		}
	}
	type hit struct {
		strata.VersionRef
		Text string `json:"text"`
	}
	var body bytes.Buffer
	body.WriteByte('[')
	// Account for JSON string escaping in the MCP text block and its envelope.
	remaining := 8*1024 - 128
	result := vessel.ToolResult{SpaceID: args.Space}
	refs := make([]strata.VersionRef, 0, len(records))
	for _, row := range records {
		e := row.Envelope
		ref := strata.VersionRef{SpaceID: e.SpaceID, EventID: e.EventID, SourceKey: e.Source.Key, Version: e.Source.Version}
		snippet := row.Text
		if utf8.RuneCountInString(snippet) > 400 {
			snippet = string([]rune(snippet)[:399]) + "…"
		}
		rawHit, err := json.Marshal(hit{ref, snippet})
		if err != nil {
			return vessel.ToolResult{}, err
		}
		quoted, err := json.Marshal(string(rawHit))
		if err != nil {
			return vessel.ToolResult{}, err
		}
		if len(quoted) > remaining {
			if len(refs) == 0 {
				return vessel.ToolResult{}, errors.New("search hit exceeds result budget")
			}
			break
		}
		remaining -= len(quoted)
		if len(refs) > 0 {
			body.WriteByte(',')
		}
		body.Write(rawHit)
		refs = append(refs, ref)
		result.EgressRank = max(result.EgressRank, vessel.EgressRank(row.Envelope.EgressRank))
	}
	body.WriteByte(']')
	if len(refs) > 0 {
		// Commit provenance and run taint before any result can reach a worker
		// or be used to generate a preview.
		if err := a.kernel.RecordRunInput(ctx, scope.RunID, args.Space, axis.EgressRank(result.EgressRank)); err != nil {
			return vessel.ToolResult{}, err
		}
	}

	result.WithActive = func(ctx context.Context, clearance int, send func() error) error {
		// MCP invokes this inside the Axis delivery fence. A later input
		// may have raised this run above the destination of the captured token.
		if err := a.checkToolRun(ctx, scope); err != nil {
			return err
		}
		return a.user.WithActiveVersions(ctx, refs, clearance, send)
	}
	if evidence, ok := ctx.Value(chatEvidenceKey{}).(*chatEvidence); ok {
		evidence.mu.Lock()
		evidence.refs = append(evidence.refs, refs...)
		evidence.mu.Unlock()
	}
	result.Text = body.String()
	if _, live := ctx.Value(chatAttemptKey{}).(chatAttempt); live {
		log.Printf("strata.search run=%q hits=%d max_hit_rank=%d bytes=%d elapsed=%s", scope.RunID, len(refs), result.EgressRank, body.Len(), time.Since(started))
	}
	return result, nil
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

func (a *application) mintOwnerSession(w http.ResponseWriter, r *http.Request) error {
	const name = "__Host-ayinos"
	const ttl = 8 * time.Hour
	setCookie := func(token string) {
		http.SetCookie(w, &http.Cookie{Name: name, Value: token, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(ttl.Seconds())})
	}
	return a.kernel.WithGrantEpoch(r.Context(), func(epoch int64) error {
		if cookie, err := r.Cookie(name); err == nil {
			err = a.tokens.WithScopeAtEpoch(r.Context(), cookie.Value, epoch, func(s vessel.TokenScope) error {
				if !s.OwnerCockpit() {
					return axis.ErrAccessDenied
				}
				return nil
			})
			if err == nil {
				setCookie(cookie.Value)
				return nil
			}
		}
		ids, err := a.kernel.CockpitSpaces(r.Context())
		if err != nil {
			return err
		}
		spaces := make(map[string]vessel.EgressRank)
		for _, space := range ids {
			rank, err := a.readCap(r.Context(), caller{subject: "owner"}, space)
			if err != nil {
				return err
			}
			if rank >= 0 {
				spaces[space] = vessel.EgressRank(rank)
			}
		}
		tools := make(map[string]struct{})
		for _, op := range strings.Fields("matters envoys tree blackboard approvals decide daily-digest rollback previews preview.decide summary nodes trace provenance run adopt attach handoff cancel events pty.read pty.write") {
			tools["cockpit."+op] = struct{}{}
		}
		tok, err := a.tokens.Issue(vessel.TokenScope{HumanSession: true, Subject: "owner", GrantEpoch: epoch, DestClearance: vessel.T0LocalOnly, AllowedSpaces: spaces, AllowedTools: tools, ExpiresAt: time.Now().Add(ttl)})
		if err != nil {
			return err
		}
		setCookie(tok.JTI)
		return nil
	})
}

func (a *application) authorize(r *http.Request, target web.TicketTarget) (web.TicketIdentity, error) {
	cookie, err := r.Cookie("__Host-ayinos")
	if err != nil {
		return web.TicketIdentity{}, err
	}
	var identity web.TicketIdentity
	err = a.withTicket(r.Context(), cookie.Value, target, func(id web.TicketIdentity) error {
		identity = id
		return nil
	})
	return identity, err
}

func (a *application) withTicket(ctx context.Context, session string, target web.TicketTarget, visit func(web.TicketIdentity) error) error {
	return a.visitTicket(ctx, session, target, false, visit)
}

func (a *application) visitTicket(ctx context.Context, session string, target web.TicketTarget, drain bool, visit func(web.TicketIdentity) error) error {
	return a.tokens.WithScope(ctx, session, func(s vessel.TokenScope) error {
		if _, ok := s.AllowedTools["cockpit."+target.Purpose]; !ok || !s.OwnerCockpit() && (s.RunID != target.RunID || s.MatterID != target.MatterID) {
			return axis.ErrAccessDenied
		}
		run, err := a.kernel.GetRun(ctx, target.RunID)
		observingWait := target.Endpoint == "stream" && (run.State == "waiting_gate" || run.State == "waiting_children")
		drainingChat := drain && s.OwnerCockpit() && target.Endpoint == "stream" && (run.State == "succeeded" || run.State == "failed")
		if err != nil || run.MatterID != target.MatterID || run.TaintEgressRank > axis.EgressRank(s.DestClearance) || (run.State != "running" && !observingWait && !drainingChat) {
			return axis.ErrAccessDenied
		}
		if s.OwnerCockpit() {
			m, err := a.kernel.GetMatter(ctx, run.MatterID)
			if err != nil {
				return err
			}
			if err := a.readMatter(ctx, caller{s.Subject, &s}, m); err != nil {
				return err
			}
		}
		if target.Endpoint == "stream" || s.OwnerCockpit() {
			if err := a.readInputs(ctx, caller{s.Subject, &s}, run.ID, run.TaintEgressRank); err != nil {
				return err
			}
		}
		id := web.TicketIdentity{ExpiresAt: s.ExpiresAt, Subject: s.Subject, WriterEpoch: run.WriterEpoch, GrantEpoch: s.GrantEpoch, Session: session}
		if target.Purpose == "pty.write" {
			id.WriterEpoch, id.LeaseID = s.WriterEpoch, s.LeaseID
			return a.kernel.WithRunWriter(ctx, s.RunID, s.StepID, s.Subject, s.LeaseID, s.WriterEpoch, func() error { return visit(id) })
		}
		return visit(id)
	})
}

func (a *application) AuthorizePTYInput(ctx context.Context, t web.PTYTicket, deliver func() error) error {
	if t.Endpoint != "pty" || t.Purpose != "pty.write" {
		return axis.ErrAccessDenied
	}
	return a.withTicket(ctx, t.Session, t.TicketTarget, func(id web.TicketIdentity) error {
		if id != t.TicketIdentity {
			return axis.ErrAccessDenied
		}
		return deliver()
	})
}

func (a *application) preview(r *http.Request, id string) (web.PreviewRun, error) {
	cookie, err := r.Cookie("__Host-ayinos-preview")
	if err != nil {
		return web.PreviewRun{}, err
	}
	var preview web.PreviewRun
	check := func(ctx context.Context, visit func(vessel.TokenScope) error) error {
		return a.tokens.WithScope(ctx, cookie.Value, func(s vessel.TokenScope) error {
			if _, ok := s.AllowedTools["preview"]; !ok || !filepath.IsLocal(s.RunID) || filepath.Base(s.RunID) != s.RunID || id != s.PreviewID {
				return axis.ErrAccessDenied
			}
			run, err := a.kernel.GetRun(ctx, s.RunID)
			if err != nil || run.State != "running" || run.MatterID != s.MatterID || vessel.EgressRank(run.TaintEgressRank) != s.PreviewRank || s.PreviewRank > s.DestClearance {
				return axis.ErrAccessDenied
			}
			if err := a.readInputs(ctx, caller{s.Subject, &s}, run.ID, run.TaintEgressRank); err != nil {
				return err
			}
			return a.previews.withRegistration(s.PreviewID, func() error { return visit(s) })
		})
	}
	err = check(r.Context(), func(s vessel.TokenScope) error {
		ctx, cancel := context.WithDeadline(r.Context(), s.ExpiresAt)
		preview.Context = ctx
		preview.Release = a.previews.track(s, cancel)
		preview.Private = s.PreviewRank > vessel.T2Shareable
		socket := filepath.Join(a.runDir, "previews", s.RunID+".sock")
		preview.Transport = &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: 5 * time.Second, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}
		preview.Deliver = func(send func() error) error { return check(ctx, func(vessel.TokenScope) error { return send() }) }
		return nil
	})
	return preview, err
}

type previewRequest struct {
	run    string
	rank   axis.EgressRank
	cancel context.CancelFunc
}
type previewRequests struct {
	mu             sync.Mutex
	registrations  map[string]vessel.ScopedToken
	registrationMu sync.RWMutex
	active         map[*previewRequest]bool
}

func (p *previewRequests) track(s vessel.TokenScope, cancel context.CancelFunc) func() {
	entry := &previewRequest{s.RunID, axis.EgressRank(s.PreviewRank), cancel}
	p.mu.Lock()
	if p.active == nil {
		p.active = make(map[*previewRequest]bool)
	}
	p.active[entry] = true
	p.mu.Unlock()
	return func() { p.mu.Lock(); defer p.mu.Unlock(); delete(p.active, entry); cancel() }
}

func (p *previewRequests) invalidate(run string, rank axis.EgressRank) {
	p.registrationMu.Lock()
	defer p.registrationMu.Unlock()
	for id, s := range p.registrations {
		if run == "" || (s.RunID == run && axis.EgressRank(s.PreviewRank) < rank) {
			delete(p.registrations, id)
		}
	}
	p.closeActive(run, rank)
}
func (p *previewRequests) closeActive(run string, rank axis.EgressRank) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for entry := range p.active {
		if run == "" || (entry.run == run && entry.rank < rank) {
			entry.cancel()
			delete(p.active, entry)
		}
	}
}

func (a *application) readInputs(ctx context.Context, c caller, run string, rank axis.EgressRank) error {
	spaces, err := a.kernel.RunInputSpaces(ctx, run)
	if err != nil {
		return err
	}
	if len(spaces) == 0 {
		return axis.ErrAccessDenied
	}
	for _, space := range spaces {
		cap, err := a.readCap(ctx, c, space)
		if err != nil {
			return err
		}
		if cap < rank {
			return axis.ErrAccessDenied
		}
	}
	return nil
}
