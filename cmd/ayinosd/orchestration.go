package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ayinos/axis"
	"ayinos/vessel"
)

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
	if err != nil || !s.HumanSession {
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
	if op == "runs" {
		op = "run"
	}
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	// Order control requests with token issuance. Do not hold a token visit
	// while advancing a writer epoch or draining that same token's deliveries.
	if op == "attach" || op == "handoff" || op == "cancel" {
		a.control.Lock()
		defer a.control.Unlock()
	}
	c, err := a.operator(r, op)
	if err == nil && c.scope != nil {
		ctx, cancel := context.WithDeadline(r.Context(), c.scope.ExpiresAt)
		defer cancel()
		r = r.WithContext(ctx)
	}
	var data any
	send := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(v); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if err == nil && r.Method == http.MethodGet {
		// Hold live authority through the read and bounded response delivery.
		deliver := func() error {
			result, err := a.operation(r, c, op)
			if err != nil {
				return err
			}
			if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
				return err
			}
			send(result)
			return nil
		}
		if c.scope == nil {
			err = a.kernel.WithGrantEpoch(r.Context(), func(int64) error { return deliver() })
		} else {
			cookie, e := r.Cookie("__Host-ayinos")
			if e != nil {
				err = axis.ErrAccessDenied
			} else {
				visited := false
				err = a.tokens.WithScope(r.Context(), cookie.Value, func(vessel.TokenScope) error { visited = true; return deliver() })
				if !visited {
					err = axis.ErrAccessDenied
				}
			}
		}
		if err == nil {
			return
		}
	} else if err == nil {
		data, err = a.operation(r, c, op)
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
	send(data)
}

func (a *application) operation(r *http.Request, c caller, op string) (any, error) {
	ctx := r.Context()
	id := r.PathValue("id")
	switch op {
	case "envoys":
		return a.registry, nil
	case "run", "adopt":
		return a.startMatter(r, c, op == "adopt")
	case "blackboard":
		if c.scope != nil && id != c.scope.MatterID {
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
	if c.scope != nil && id != c.scope.RunID {
		return nil, axis.ErrAccessDenied
	}
	run, err := a.kernel.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.scope != nil && run.MatterID != c.scope.MatterID {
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
		var q takeoverInput
		if body(r, &q) != nil || q.Summary == "" || q.Epoch < 1 {
			return nil, badRequest
		}
		if q.Epoch != run.WriterEpoch {
			return nil, axis.ErrTransition
		}
		req := axis.AttachRequest{Actor: c.actor(), RunID: id, LeaseID: q.Lease, Summary: q.Summary, RefID: "override-" + rand.Text(), ExpectedWriterEpoch: q.Epoch}
		if op == "handoff" {
			return a.checkpoint(ctx, c, run, m, req)
		}
		epoch, err := a.kernel.AttachHuman(ctx, req)
		if err != nil {
			return nil, err
		}
		a.tokens.RevokeWorkers(id)
		a.previews.invalidate(id, axis.T0LocalOnly+1)
		return map[string]any{"writer_epoch": epoch, "ref_id": req.RefID}, nil
	default:
		return nil, badRequest
	}
}

func (a *application) stopLease(ctx context.Context, l axis.Lease) error {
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

func (a *application) startMatter(r *http.Request, c caller, adopt bool) (any, error) {
	var q runRequest
	if body(r, &q) != nil || (q.Strategy != "single_agent" && q.Strategy != "supervisor_dag") {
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
	if c.scope != nil && (q.MatterID != c.scope.MatterID && !adopt || adopt && q.MatterID == c.scope.MatterID) {
		return nil, axis.ErrAccessDenied
	}
	var m axis.Matter
	var err error
	if create {
		if q.Space == "" {
			q.Space = "owner:personal"
		}
		if q.Title == "" {
			q.Title = q.Plan.Goal
		}
		if q.Title == "" {
			q.Title = q.MatterID
		}
		m = axis.Matter{ID: q.MatterID, Title: q.Title, Domain: "user.task", SpaceID: q.Space, MaxEgressRank: axis.T0LocalOnly}
	} else {
		m, err = a.kernel.GetMatter(ctx, q.MatterID)
		if err != nil {
			return nil, err
		}
		if q.Space != "" && q.Space != m.SpaceID {
			return nil, badRequest
		}
	}
	ctx, err = a.writable(ctx, c, m)
	if err != nil {
		return nil, err
	}
	rank := axis.T2Shareable
	if adopt {
		rank = axis.T0LocalOnly
	}
	if q.Rank != nil {
		rank = *q.Rank
	}
	if rank < 0 || rank > m.MaxEgressRank {
		return nil, badRequest
	}
	in := axis.StartRunInput{RunInput: axis.RunInput{ID: q.ID, MatterID: m.ID, Strategy: q.Strategy, TaintEgressRank: rank}, Plan: q.Plan}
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
		head, files, err := vessel.WorktreeCheckpoint(ctx, q.Repo)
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
		if q.Repo != "" || q.Envoy != "" {
			return nil, badRequest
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
	return map[string]any{"run_id": q.ID, "matter_id": m.ID, "writer_epoch": 1, "children": children}, nil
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

func (a *application) checkpoint(ctx context.Context, c caller, run axis.RunSnapshot, m axis.Matter, req axis.AttachRequest) (any, error) {
	var l axis.Lease
	var err error
	l, err = a.kernel.CheckpointLease(ctx, run.ID, req.LeaseID)
	if err != nil {
		return nil, err
	}
	repo, err := a.kernel.WorktreeForRun(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	if repo == "" {
		if filepath.Base(run.ID) != run.ID || !filepath.IsLocal(run.ID) {
			return nil, axis.ErrTransition
		}
		repo, err = filepath.Abs(filepath.Join(a.runDir, "..", "worktrees", run.ID))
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
	old := vessel.DispatchEnvelope{RunID: run.ID, MatterID: m.ID, SpaceID: m.SpaceID, StepID: l.StepID, LeaseID: l.ID, WriterEpoch: req.ExpectedWriterEpoch, GrantEpoch: pack.GrantEpoch, WorktreePath: repo}
	coord, err := vessel.NewRunHandoffCoordinator(old, a.tokens, a.kernel, humanCheckpoint{a.kernel, req}, func(context.Context) error { return a.sandbox.RevokeAndTerminate(l.StepID) })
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
	return map[string]any{"writer_epoch": epoch, "ref_id": req.RefID, "dirty_files": files, "context_pack": pack.Text}, nil
}
