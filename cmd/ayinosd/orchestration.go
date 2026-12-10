package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"syscall"
	"time"

	"ayinos/axis"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

// A channel semaphore lets terminal event delivery abandon a queued CAS when
// the stream deadline expires. Other control requests share the same order.
type controlLock chan struct{}

func (l controlLock) acquire(ctx context.Context) error {
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (l controlLock) release() { <-l }

type unixPeerKey struct{}

func unixOwnerContext(ctx context.Context, c net.Conn) context.Context {
	var owner bool
	if u, ok := c.(*net.UnixConn); ok {
		raw, err := u.SyscallConn()
		if err == nil {
			err = raw.Control(func(fd uintptr) {
				cred, e := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
				owner = e == nil && cred.Uid == uint32(os.Geteuid())
			})
			if err != nil {
				owner = false
			}
		}
	}
	return context.WithValue(ctx, unixPeerKey{}, owner)
}

type caller struct {
	subject string
	scope   *vessel.TokenScope
}

func (a *application) operator(r *http.Request, op string) (caller, error) {
	if peer, ok := r.Context().Value(unixPeerKey{}).(bool); ok {
		if !peer || len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Sec-Fetch-Site")) != 0 || len(r.Header.Values("Cookie")) != 0 {
			return caller{}, axis.ErrAccessDenied
		}
		return caller{subject: "owner"}, nil
	}
	s, err := a.session(r, "__Host-ayinos", "cockpit."+op)
	if err != nil || (!s.HumanSession && op != "matters") {
		return caller{}, axis.ErrAccessDenied
	}
	return caller{s.Subject, &s}, nil
}
func (c caller) actor() axis.Identity { return axis.AuthenticatedIdentity(c.subject, "human") }
func (c caller) ceiling(m axis.Matter) (axis.EgressRank, error) {
	if c.scope == nil {
		return axis.T0LocalOnly, nil
	}
	cap, ok := c.scope.AllowedSpaces[m.SpaceID]
	if !ok {
		return 0, axis.ErrAccessDenied
	}
	return axis.EgressRank(min(cap, c.scope.DestClearance)), nil
}
func (a *application) writable(ctx context.Context, c caller, m axis.Matter) (context.Context, error) {
	cap, err := c.ceiling(m)
	if err != nil || cap < m.MaxEgressRank {
		return nil, axis.ErrAccessDenied
	}
	d, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: c.subject, SpaceID: m.SpaceID, Role: "write"}, m.MaxEgressRank)
	if err != nil {
		return nil, err
	}
	if !d.Allowed || c.scope != nil && c.scope.GrantEpoch != d.GrantEpoch {
		return nil, axis.ErrAccessDenied
	}
	return (axis.HumanGrant{Actor: c.actor(), SpaceID: m.SpaceID, Rank: m.MaxEgressRank, Epoch: d.GrantEpoch}).Context(ctx), nil
}

var badRequest = errors.New("invalid request")

func body(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return badRequest
	}
	return nil
}

func (a *application) orchestration(w http.ResponseWriter, r *http.Request) {
	op := filepath.Base(r.Pattern)
	if r.Pattern == "GET /api/v1/strata/provenance/{id}" {
		op = "provenance"
	}
	if r.Pattern == "POST /api/v1/runs/{id}/preview/decide" {
		op = "preview.decide"
	}
	if op == "runs" {
		op = "run"
	}
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	// Order control requests with token issuance. Do not hold a token visit
	// while advancing a writer epoch or draining that same token's deliveries.
	if op == "attach" || op == "handoff" || op == "cancel" {
		if err := a.control.acquire(r.Context()); err != nil {
			http.Error(w, "request canceled", http.StatusRequestTimeout)
			return
		}
		defer a.control.release()
	}
	c, err := a.operator(r, op)
	if err == nil && c.scope != nil {
		ctx, cancel := context.WithDeadline(r.Context(), c.scope.ExpiresAt)
		defer cancel()
		r = r.WithContext(ctx)
	}
	// Buffer bounded bodies before holding the delivery fence for mutations.
	if err == nil && extendedMutation(op) {
		var raw []byte
		raw, err = io.ReadAll(r.Body)
		if err != nil {
			err = badRequest
		} else {
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
	}
	var data any
	if err == nil && r.Method != http.MethodGet && !extendedMutation(op) {
		data, err = a.operation(r, c, op)
	}
	if err == nil && (r.Method == http.MethodGet || op == "handoff" || extendedMutation(op)) {
		err = a.deliverOrchestration(w, r, c, op, data)
		if err == nil {
			return
		}
	}
	if err != nil {
		code := http.StatusConflict
		switch {
		case errors.Is(err, badRequest):
			code = 400
		case errors.Is(err, axis.ErrAccessDenied):
			code = 403
		case errors.Is(err, sql.ErrNoRows):
			code = 404
		}
		msg := http.StatusText(code)
		if errors.Is(err, vessel.ErrUnknownAction) || (errors.Is(err, axis.ErrTransition) && strings.Contains(err.Error(), "reconcile unknown")) {
			msg = "reconcile outstanding external actions before takeover"
		}
		http.Error(w, msg, code)
		return
	}
	sendOrchestrationJSON(w, data)
}

func sendOrchestrationJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// Run the read projection (or reauthorize the previously assembled handoff)
// and flush the last byte while both the session and IAM fences are held.
func (a *application) deliverOrchestration(w http.ResponseWriter, r *http.Request, c caller, op string, data any) error {
	if op == "decide" {
		return a.decideWebApproval(w, r, c)
	}
	controller := http.NewResponseController(w)
	deliver := func(epoch int64) error {
		if r.Method == http.MethodGet || extendedMutation(op) {
			var e error
			data, e = a.operation(r, c, op)
			if e != nil {
				return e
			}
		} else {
			h := data.(handoffDelivery)
			if h.grantEpoch != epoch {
				return axis.ErrAccessDenied
			}
			spaces := []string{h.matter.SpaceID}
			if h.sourceSpace != "" && h.sourceSpace != h.matter.SpaceID {
				spaces = append(spaces, h.sourceSpace)
			}
			for _, space := range spaces {
				d, e := a.kernel.EvaluateSpaceACL(r.Context(), axis.GrantKey{PrincipalID: c.subject, SpaceID: space, Role: "read_full"}, h.matter.MaxEgressRank)
				if e != nil {
					return e
				}
				if !d.Allowed || d.GrantEpoch != epoch {
					return axis.ErrAccessDenied
				}
			}
		}
		deadline := time.Now().Add(time.Second)
		if d, ok := r.Context().Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		if !time.Now().Before(deadline) || r.Context().Err() != nil {
			return axis.ErrAccessDenied
		}
		if e := controller.SetWriteDeadline(deadline); e != nil {
			return e
		}
		flush := func() error {
			if extendedMutation(op) {
				w.WriteHeader(http.StatusNoContent)
			} else {
				sendOrchestrationJSON(w, data)
			}
			if e := controller.Flush(); e != nil {
				panic(http.ErrAbortHandler)
			}
			return nil
		}
		if projection, ok := data.(provenanceDelivery); ok {
			data = projection.body
			return a.user.WithActiveVersions(r.Context(), []strata.VersionRef{projection.ref}, projection.cap, flush)
		}
		return flush()
	}
	if c.scope == nil {
		return a.kernel.WithGrantEpoch(r.Context(), deliver)
	}
	cookie, err := r.Cookie("__Host-ayinos")
	if err != nil {
		return axis.ErrAccessDenied
	}
	visited := false
	err = a.tokens.WithScope(r.Context(), cookie.Value, func(live vessel.TokenScope) error {
		_, permitted := live.AllowedTools["cockpit."+op]
		if !permitted || (!live.HumanSession && op != "matters") || live.Subject != c.subject || live.GrantEpoch != c.scope.GrantEpoch {
			return axis.ErrAccessDenied
		}
		visited = true
		return deliver(live.GrantEpoch)
	})
	if !visited {
		return axis.ErrAccessDenied
	}
	return err
}

func (a *application) operation(r *http.Request, c caller, op string) (any, error) {
	ctx := r.Context()
	id := r.PathValue("id")
	switch op {
	case "approval-intents", "evaluate-ring2", "tree", "approvals", "decide", "daily-digest", "rollback", "previews", "preview.decide", "summary", "nodes", "trace", "provenance":
		return a.cockpitExtension(r, c, op)
	case "matters":
		if c.scope != nil && c.scope.OwnerCockpit() {
			return a.cockpitMatters(ctx, c)
		}
		if c.scope == nil {
			return nil, axis.ErrAccessDenied
		}
		run, err := a.kernel.GetRun(ctx, c.scope.RunID)
		if err != nil || run.MatterID != c.scope.MatterID {
			return nil, axis.ErrAccessDenied
		}
		if err := a.readInputs(ctx, c, run.ID, run.TaintEgressRank); err != nil {
			return nil, err
		}
		return map[string][]string{"matters": {run.MatterID}}, nil
	case "envoys":
		return a.registry, nil
	case "run", "adopt":
		return a.startMatter(r, c, op == "adopt")
	case "blackboard":
		if c.scope != nil && !c.scope.OwnerCockpit() && id != c.scope.MatterID {
			return nil, axis.ErrAccessDenied
		}
		m, err := a.kernel.GetMatter(ctx, id)
		if err != nil {
			return nil, err
		}
		cap, err := c.ceiling(m)
		if err != nil {
			return nil, err
		}
		entries, err := a.kernel.ListBlackboard(ctx, c.actor(), id, cap)
		return map[string]any{"entries": entries}, err
	}
	if c.scope != nil && !c.scope.OwnerCockpit() && id != c.scope.RunID {
		return nil, axis.ErrAccessDenied
	}
	run, err := a.kernel.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.scope != nil && !c.scope.OwnerCockpit() && run.MatterID != c.scope.MatterID {
		return nil, axis.ErrAccessDenied
	}
	m, err := a.kernel.GetMatter(ctx, run.MatterID)
	if err != nil {
		return nil, err
	}
	ctx, err = a.writable(ctx, c, m)
	if err != nil {
		return nil, err
	}
	switch op {
	case "cancel":
		var q struct {
			Reason string `json:"reason"`
		}
		if body(r, &q) != nil || q.Reason == "" {
			return nil, badRequest
		}
		result, err := a.kernel.CancelRunCascade(ctx, id, q.Reason)
		if err != nil {
			return nil, err
		}
		a.tokens.RevokeRuns(result.DescendantIDs)
		for _, rid := range result.DescendantIDs {
			a.previews.invalidate(rid, axis.T0LocalOnly+1)
		}
		// Cancellation is committed. Finish physical cleanup even if the client disconnects.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		for _, l := range result.ActiveLeases {
			err = errors.Join(err, a.stopLease(cleanup, l))
		}
		return map[string]any{"run_ids": result.RunIDs}, err
	case "attach", "handoff":
		// Pi has no resumable worktree or interactive handoff protocol.
		var snapshot struct{ Config axis.SingleAgentConfig }
		if err := json.Unmarshal(run.StateBlob, &snapshot); err != nil {
			return nil, err
		}
		if snapshot.Config.AdapterKind == "pi" {
			return nil, axis.ErrTransition
		}
		var q takeoverInput
		if body(r, &q) != nil || q.Summary == "" || q.Epoch < 1 {
			return nil, badRequest
		}
		if q.Epoch != run.WriterEpoch {
			return nil, axis.ErrTransition
		}
		req := axis.AttachRequest{Actor: c.actor(), RunID: id, LeaseID: q.Lease, Summary: q.Summary, RefID: "override-" + rand.Text(), ExpectedWriterEpoch: q.Epoch}
		lease, err := a.kernel.CheckpointLease(ctx, id, q.Lease)
		if err != nil && !(errors.Is(err, sql.ErrNoRows) && q.Lease == "" && op == "attach") {
			return nil, err
		}
		if op == "handoff" || lease.Kind == "subprocess" {
			return a.checkpoint(ctx, c, run, m, req, lease, op == "handoff")
		}
		if pending, err := a.kernel.HasUnknownAction(ctx, id); err != nil {
			return nil, err
		} else if pending {
			return nil, vessel.ErrUnknownAction
		}
		a.tokens.RevokeWorkers(id)
		req.LeaseID, req.StoppedLeaseID = "", lease.ID
		epoch, err := a.kernel.AttachHuman(ctx, req)
		if err != nil {
			return nil, err
		}
		a.previews.invalidate(id, axis.T0LocalOnly+1)
		return map[string]any{"writer_epoch": epoch, "ref_id": req.RefID}, nil
	default:
		return nil, badRequest
	}
}

func (a *application) stopLease(ctx context.Context, l axis.Lease) error {
	if h, ok := a.piSteps.Load(l.ID); ok {
		life := h.(piLifetime)
		life.cancel()
		select {
		case <-life.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if l.Kind == "subprocess" {
		if err := a.sandbox.RevokeAndTerminate(l.StepID); err != nil {
			return err
		}
	}
	if err := a.kernel.ReleaseLease(ctx, l.ID, "canceled"); err != nil {
		return err
	}
	if l.CgroupPath != nil {
		err := a.sandbox.RetireEmptyCgroup(*l.CgroupPath)
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

type takeoverInput struct {
	Epoch   int64  `json:"expected_writer_epoch"`
	Lease   string `json:"lease_id"`
	Summary string `json:"summary"`
}
type runRequest struct {
	ID       string           `json:"run_id"`
	MatterID string           `json:"matter_id"`
	Space    string           `json:"space_id"`
	Title    string           `json:"title"`
	Strategy string           `json:"strategy"`
	Plan     axis.RunPlan     `json:"plan"`
	Rank     *axis.EgressRank `json:"egress_rank"`
	Repo     string           `json:"repo_path"`
	Envoy    string           `json:"target_envoy"`
}

func (a *application) readRepository(ctx context.Context, c caller, repo string, rank axis.EgressRank) (axis.RepositoryBinding, error) {
	source, ok := a.kernel.RepositorySource(repo)
	if !ok || rank < source.MinEgressRank {
		return axis.RepositoryBinding{}, axis.ErrAccessDenied
	}
	if c.scope != nil {
		cap, ok := c.scope.AllowedSpaces[source.SourceSpaceID]
		if !ok || axis.EgressRank(min(cap, c.scope.DestClearance)) < rank {
			return axis.RepositoryBinding{}, axis.ErrAccessDenied
		}
	}
	d, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: c.subject, SpaceID: source.SourceSpaceID, Role: "read_full"}, rank)
	if err != nil {
		return axis.RepositoryBinding{}, err
	}
	if !d.Allowed || c.scope != nil && d.GrantEpoch != c.scope.GrantEpoch {
		return axis.RepositoryBinding{}, axis.ErrAccessDenied
	}
	return source, nil
}

func (a *application) startMatter(r *http.Request, c caller, adopt bool) (any, error) {
	var q runRequest
	if body(r, &q) != nil || q.Plan.Single.Repository != "" || (q.Strategy != "single_agent" && q.Strategy != "supervisor_dag") {
		return nil, badRequest
	}
	if q.ID == "" {
		q.ID = "run-" + rand.Text()
	}
	if !filepath.IsLocal(q.ID) || filepath.Base(q.ID) != q.ID || q.ID == "." || strings.ContainsRune(q.ID, 0) || len(q.ID) > 128 {
		return nil, badRequest
	}
	ctx := r.Context()
	create := adopt || q.MatterID == ""
	if q.MatterID == "" {
		q.MatterID = "matter-" + rand.Text()
	}
	if c.scope != nil && !c.scope.OwnerCockpit() && (q.MatterID != c.scope.MatterID && !adopt || adopt && q.MatterID == c.scope.MatterID) {
		return nil, axis.ErrAccessDenied
	}
	live := !adopt && a.providers.deepseekKey != "" && a.offlineHarness == "" && q.Strategy == "single_agent" && !q.Plan.Single.RequireGate && (q.Plan.Single.AdapterKind == "" || q.Plan.Single.AdapterKind == "in_process" || a.piBin != "" && q.Plan.Single.AdapterKind == "pi") && (q.Plan.Single.Model == "" || q.Plan.Single.Model == deepSeekRoute)
	rank := axis.T2Shareable
	if live {
		rank = axis.T0TrustedAPI
		q.Plan.Single.Model = deepSeekRoute
		q.Plan.Single.AdapterKind = a.chatAdapterKind()
		q.Plan.Single.ReadOnly = true
	}
	if adopt && a.kernel.Profile() != axis.ProfileDemo {
		rank = axis.T0LocalOnly
	}
	if q.Rank != nil {
		rank = *q.Rank
	}
	if rank < axis.T2Shareable || rank > axis.T0LocalOnly {
		return nil, badRequest
	}
	var m axis.Matter
	var err error
	if create {
		if q.Space == "" {
			q.Space = "owner:personal"
		}
		if q.Title == "" {
			q.Title = humanSnippet(q.Plan.Goal, 36)
		}
		if q.Title == "" {
			q.Title = untitledMatter
		}
		ceiling := axis.T0LocalOnly
		if live || q.Rank != nil || a.kernel.Profile() == axis.ProfileDemo {
			ceiling = rank
		}
		m = axis.Matter{ID: q.MatterID, Title: q.Title, Domain: "user.task", SpaceID: q.Space, MaxEgressRank: ceiling}
	} else {
		m, err = a.kernel.GetMatter(ctx, q.MatterID)
		if err != nil {
			return nil, err
		}
		if live && q.Rank == nil {
			rank = m.MaxEgressRank
		}
		if q.Space != "" && q.Space != m.SpaceID {
			return nil, badRequest
		}
	}
	ctx, err = a.writable(ctx, c, m)
	if err != nil {
		return nil, err
	}
	if rank > m.MaxEgressRank {
		return nil, badRequest
	}
	in := axis.StartRunInput{RunInput: axis.RunInput{ID: q.ID, MatterID: m.ID, Strategy: q.Strategy, TaintEgressRank: rank}, Plan: q.Plan}
	if err := a.rsi.EvaluateCanaries(ctx); err != nil {
		return nil, err
	}
	in.ContextBucket = m.SpaceID
	in.LiveChat = live
	if adopt {
		var known bool
		for _, e := range a.registry.Envoys {
			if e.Persona.ID == q.Envoy {
				known = true
				break
			}
		}
		if !known || !filepath.IsAbs(q.Repo) {
			return nil, badRequest
		}
		source, err := a.readRepository(ctx, c, q.Repo, rank)
		if err != nil {
			return nil, err
		}
		head, files, err := vessel.RegisteredWorktreeCheckpoint(ctx, q.Repo, source.GitDir)
		if err != nil {
			return nil, fmt.Errorf("%w: inventory: %v", badRequest, err)
		}
		baseline := axis.WorktreeBaseline{RepoPath: q.Repo, HeadSHA: head, TargetEnvoy: q.Envoy, Strategy: q.Strategy}
		for _, f := range files {
			if f.SHA256 == "" {
				baseline.DeletedPaths = append(baseline.DeletedPaths, f.Path)
			} else {
				baseline.DirtyFiles = append(baseline.DirtyFiles, axis.FileSnapshot{Path: f.Path, Hash: f.SHA256})
			}
		}
		err = a.kernel.AdoptWorktree(ctx, axis.AdoptRequest{Actor: c.actor(), Matter: m, Run: in, RefID: "delta-" + rand.Text(), Baseline: baseline})
		if err != nil {
			return nil, err
		}
	} else {
		if q.Repo != "" {
			return nil, badRequest
		}
		if q.Envoy != "" {
			selected, _, err := a.chatPersona(q.Envoy, "")
			if err != nil {
				return nil, badRequest
			}
			if !live && in.Plan.Single.Model == "" {
				in.Plan.Single.Model = selected.Persona.DefaultModelRoute
			}
		}
		if create {
			err = a.kernel.StartMatterRun(ctx, m, in)
		} else {
			err = a.kernel.StartOrchestratedRun(ctx, in)
		}
		if err != nil {
			return nil, err
		}
	}
	cmds, err := a.kernel.StrategyCommands(ctx, q.ID, 0)
	if err != nil {
		return nil, err
	}
	children := []string{}
	for _, cmd := range cmds {
		if cmd.Kind == "SpawnRun" {
			var child axis.SpawnRun
			if err := json.Unmarshal(cmd.Arguments, &child); err != nil {
				return nil, err
			}
			children = append(children, child.ID)
		}
	}
	a.stream.Publish(web.StreamEvent{MatterID: m.ID, RunID: q.ID, Type: "dag.node_state", State: "running"})
	result := map[string]any{"run_id": q.ID, "matter_id": m.ID, "writer_epoch": 1, "children": children}
	if live {
		step, lease, err := chatDispatch(cmds)
		if err != nil {
			return nil, err
		}
		grant, ok := axis.HumanGrantFrom(ctx)
		if !ok {
			return nil, axis.ErrAccessDenied
		}
		j := chatAttempt{DispatchStep: step, lease: lease, run: q.ID, matter: m.ID, space: m.SpaceID, envoy: q.Envoy, rank: min(rank, step.DestClearance), grant: grant}
		a.serving.Go(func() {
			if _, err := a.executeChat(a.lifetime, j, nil); err != nil {
				log.Printf("Cockpit live chat stopped run=%q: %v", j.run, err)
			}
		})
	}
	if a.offlineHarness != "" {
		// The run is already committed even if fixture execution fails. Return
		// its identity so callers can inspect it without replaying creation.
		if err := a.dispatchOffline(ctx, q.ID, m, cmds); err != nil {
			result["dispatch_error"] = "offline S1 dispatch failed"
		}
	}
	return result, nil
}

type handoffDelivery struct {
	sourceSpace string
	WriterEpoch int64              `json:"writer_epoch"`
	RefID       string             `json:"ref_id"`
	Files       []vessel.DirtyFile `json:"dirty_files"`
	ContextPack string             `json:"context_pack"`
	matter      axis.Matter
	grantEpoch  int64
}

type humanCheckpoint struct {
	kernel  *axis.Kernel
	request axis.AttachRequest
}

func (h humanCheckpoint) AdvanceWriterEpoch(ctx context.Context, id string, expected int64) (int64, error) {
	if h.request.RunID != id || h.request.ExpectedWriterEpoch != expected {
		return 0, axis.ErrTransition
	}
	return h.kernel.AttachHuman(ctx, h.request)
}

func (a *application) checkpoint(ctx context.Context, c caller, run axis.RunSnapshot, m axis.Matter, req axis.AttachRequest, l axis.Lease, sensitive bool) (any, error) {
	repo, err := a.kernel.WorktreeForRun(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	sourceSpace, gitDir := "", ""
	if repo != "" {
		source, err := a.readRepository(ctx, c, repo, m.MaxEgressRank)
		if err != nil {
			return nil, err
		}
		sourceSpace, gitDir = source.SourceSpaceID, source.GitDir
	} else {
		repo, err = a.instanceWorktree(run.ID)
		if err != nil {
			return nil, err
		}
	}
	pack, err := a.packs.Assemble(ctx, axis.ContextPackRequest{RunID: run.ID, StepID: l.StepID, SpaceACL: map[string]axis.EgressRank{m.SpaceID: m.MaxEgressRank}, MaxEgressRank: m.MaxEgressRank, RuneBudget: 8192})
	if err != nil {
		return nil, err
	}
	// The pack is for the local human. Confirm their full read grant before
	// returning a worktree inventory or any of the run's context.
	d, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: c.subject, SpaceID: m.SpaceID, Role: "read_full"}, m.MaxEgressRank)
	if err != nil {
		return nil, err
	}
	if !d.Allowed {
		return nil, axis.ErrAccessDenied
	}
	req.StoppedLeaseID, req.LeaseID = l.ID, ""
	old := vessel.DispatchEnvelope{RunID: run.ID, MatterID: m.ID, SpaceID: m.SpaceID, StepID: l.StepID, LeaseID: l.ID, WriterEpoch: req.ExpectedWriterEpoch, GrantEpoch: pack.GrantEpoch, WorktreePath: repo, GitDir: gitDir}
	coord, err := vessel.NewRunHandoffCoordinator(old, a.tokens, a.kernel, humanCheckpoint{a.kernel, req}, func(ctx context.Context) error {
		if err := a.sandbox.RevokeAndTerminate(l.StepID); err != nil {
			return err
		}
		if l.Kind != "subprocess" {
			return nil
		}
		// Admission may have raced our first lease snapshot. The tombstone now
		// prevents launch. Check the durable stage again before accepting absence.
		current, err := a.kernel.CheckpointLease(ctx, run.ID, l.ID)
		if err != nil {
			return err
		}
		if current.CgroupPath == nil || *current.CgroupPath != a.sandbox.LeaseCgroupPath(l.StepID, l.ID) {
			return axis.ErrTransition
		}
		if current.PreCgroup {
			if _, err := os.Lstat(*current.CgroupPath); errors.Is(err, os.ErrNotExist) {
				return nil
			}
		}
		return a.sandbox.ReconcileStaleCgroup(ctx, *current.CgroupPath)
	})
	if err != nil {
		return nil, err
	}
	if pending, err := a.kernel.HasUnknownAction(ctx, run.ID); err != nil {
		return nil, err
	} else if pending {
		return nil, vessel.ErrUnknownAction
	}
	if err = coord.Begin(ctx); err != nil {
		return nil, err
	}
	files, err := coord.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	epoch, err := coord.CommitHuman(ctx)
	if err != nil {
		return nil, err
	}
	if l.CgroupPath != nil {
		if err := a.sandbox.RetireEmptyCgroup(*l.CgroupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	a.previews.invalidate(run.ID, axis.T0LocalOnly+1)
	if !sensitive {
		return map[string]any{"writer_epoch": epoch, "ref_id": req.RefID}, nil
	}
	return handoffDelivery{WriterEpoch: epoch, RefID: req.RefID, Files: files, ContextPack: pack.Text, matter: m, grantEpoch: pack.GrantEpoch, sourceSpace: sourceSpace}, nil
}

var worktreeComponent = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func (a *application) instanceWorktree(id string) (string, error) {
	name := id
	if !worktreeComponent.MatchString(name) || strings.HasPrefix(name, "hash-") {
		name = "hash-" + axis.ArtifactDigest(id)
	}
	return filepath.Abs(filepath.Join(a.runDir, "..", "worktrees", name))
}

// Consume only host-enabled offline S1 commands. S0 commands remain with the
// model coordinator. Sandbox admission checks the run's full-read mount grant.
func (a *application) dispatchOffline(ctx context.Context, run string, m axis.Matter, cmds []axis.CommittedCommand) error {
	for len(cmds) > 0 {
		for _, cmd := range cmds {
			switch cmd.Kind {
			case "SpawnRun":
				var child axis.SpawnRun
				if err := json.Unmarshal(cmd.Arguments, &child); err != nil {
					return err
				}
				next, err := a.kernel.StrategyCommands(ctx, child.ID, 0)
				if err != nil {
					return err
				}
				if err := a.dispatchOffline(ctx, child.ID, m, next); err != nil {
					return err
				}
			case "DispatchStep":
				var step axis.DispatchStep
				if err := json.Unmarshal(cmd.Arguments, &step); err != nil {
					return err
				}
				if step.AdapterKind == "in_process" {
					continue
				}
				tree, err := a.kernel.WorktreeForRun(ctx, run)
				if err != nil {
					return err
				}
				space, floor := m.SpaceID, axis.T0LocalOnly
				if tree != "" {
					b, ok := a.kernel.RepositorySource(tree)
					if !ok {
						return axis.ErrAccessDenied
					}
					space, floor = b.SourceSpaceID, b.MinEgressRank
				} else {
					tree, err = a.instanceWorktree(run)
					if err != nil {
						return err
					}
				}
				if floor > step.DestClearance {
					return axis.ErrAccessDenied
				}
				grant, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: "run:" + run, SpaceID: space, Role: "read_full"}, floor)
				if err != nil {
					return err
				}
				if !grant.Allowed {
					return axis.ErrAccessDenied
				}
				state, err := a.kernel.GetRun(ctx, run)
				if err != nil {
					return err
				}
				rank := vessel.EgressRank(floor)
				env := vessel.DispatchEnvelope{RunID: run, MatterID: m.ID, SpaceID: space, WriterEpoch: state.WriterEpoch, GrantEpoch: grant.GrantEpoch, WorktreePath: tree, MountMaxEgressRank: &rank}
				if err := a.runS1Dispatch(ctx, cmd, env, vessel.SubprocessHarnessRunner{CommandOverride: []string{a.offlineHarness}}); err != nil {
					return err
				}
			}
		}
		var err error
		cmds, err = a.kernel.StrategyCommands(ctx, run, cmds[len(cmds)-1].Checkpoint)
		if err != nil {
			return err
		}
	}

	return nil
}

// runS1Dispatch consumes an already committed command. The trusted host supplies
// the runner and mount/route capabilities. Strategy arguments select the harness.
func (a *application) runS1Dispatch(ctx context.Context, cmd axis.CommittedCommand, env vessel.DispatchEnvelope, runner vessel.SubprocessHarnessRunner) error {
	var step axis.DispatchStep
	if cmd.Kind != "DispatchStep" || cmd.LeaseID == "" {
		return axis.ErrTransition
	}
	if err := json.Unmarshal(cmd.Arguments, &step); err != nil {
		return err
	}
	env.StepID, env.LeaseID, env.ModelRoute, env.AdapterKind = step.ID, cmd.LeaseID, step.Model, step.AdapterKind
	matter, err := a.kernel.GetMatter(ctx, env.MatterID)
	if err != nil {
		return err
	}
	pack, err := a.packs.Assemble(ctx, axis.ContextPackRequest{RunID: env.RunID, StepID: env.StepID, MaxEgressRank: step.DestClearance, SpaceACL: map[string]axis.EgressRank{matter.SpaceID: step.DestClearance}, RuneBudget: 8192})
	if err != nil {
		return err
	}
	if pack.TaintEgressRank > step.DestClearance || pack.GrantEpoch != env.GrantEpoch {
		return axis.ErrAccessDenied
	}
	env.ContextPackText = pack.Text
	runner.Sandbox = a.sandbox
	started := a.kernel.DomainClock().Now()
	return runner.Run(ctx, env, vessel.EventStream{Write: func(ctx context.Context, e vessel.ExecutionEvent) error {
		switch e.Kind {
		case vessel.Progress:
			a.stream.Publish(web.StreamEvent{WriterEpoch: e.WriterEpoch, GrantEpoch: env.GrantEpoch, Type: "step.delta", MatterID: env.MatterID, RunID: e.RunID, StepID: e.StepID, Delta: e.DeltaText})
		case vessel.Started:
			if e.Process == nil {
				return axis.ErrTransition
			}
			return a.kernel.ActivateLease(ctx, e.LeaseID, &e.Process.PID, &e.Process.StartTicks)
		case vessel.Completed, vessel.Failed:
			if !e.ExitConfirmed {
				return axis.ErrTransition
			}
			kind := axis.StepCompleted
			if e.Kind == vessel.Failed {
				kind = axis.StepFailed
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
			}
			// Let an in-flight human checkpoint finish its CAS before processing
			// an exit caused by that checkpoint.
			if err := a.control.acquire(ctx); err != nil {
				return err
			}
			defer a.control.release()
			if err := a.kernel.SettleStrategyStep(ctx, e.RunID, e.StepID, e.LeaseID, e.WriterEpoch, kind); err != nil {
				return err
			}
			// Process exit alone cannot attest model cost or first-pass quality.
			// Record a confirmed failure even when metering is unavailable.
			var signalErr error
			if e.Kind == vessel.Failed {
				at := a.kernel.DomainClock().Now()
				data, err := json.Marshal(map[string]any{"crash_or_timeout": true, "latency_ms": float64(at.Sub(started)) / float64(time.Millisecond)})
				if err != nil {
					return err
				}
				signalErr = a.traces.RecordStepSignal(ctx, lens.StepSignal{SignalID: "exit-" + e.LeaseID, RunID: e.RunID, StepID: e.StepID, ContextBucket: matter.SpaceID, ModelRoute: step.Model, RecordedAt: at, ProxySignalsJSON: data})
			}
			a.stream.Publish(web.StreamEvent{WriterEpoch: e.WriterEpoch, GrantEpoch: env.GrantEpoch, Type: "dag.node_state", MatterID: env.MatterID, RunID: e.RunID, StepID: e.StepID, State: string(kind)})
			err := a.sandbox.RetireEmptyCgroup(a.sandbox.LeaseCgroupPath(e.StepID, e.LeaseID))
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			return errors.Join(err, signalErr)
		}
		return nil
	}})
}
