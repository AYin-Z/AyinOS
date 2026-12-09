package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ayinos/axis"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

func (a *application) initCockpit(c config, policy *vessel.EgressPolicy) error {
	a.evolutionLogDir = c.evolutionLogDir
	if a.evolutionLogDir == "" {
		a.evolutionLogDir = filepath.Join(c.dir, "evolution-logs")
	}
	root, err := filepath.Abs(c.dir)
	if err != nil {
		return err
	}
	logs, err := filepath.Abs(a.evolutionLogDir)
	if err != nil {
		return err
	}
	if c.profile != axis.ProfileProd {
		rel, err := filepath.Rel(root, logs)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return errors.New("isolated profile requires audit storage inside its instance")
		}
	}
	a.evolutionLogDir = logs
	if err := os.MkdirAll(a.evolutionLogDir, 0700); err != nil {
		return err
	}
	if err := privateDirectory(a.evolutionLogDir); err != nil {
		return err
	}
	location := url.URL{Scheme: "file", Path: filepath.Join(root, "cockpit.db")}
	dsn := location.String() + "?_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)"
	if c.profile == axis.ProfilePrivateBench {
		dsn = ":memory:"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	a.cockpitDB = db
	a.closeStores = append(a.closeStores, db.Close)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS approvals(id TEXT PRIMARY KEY,run TEXT NOT NULL,level TEXT NOT NULL CHECK(level IN ('L1','L2')),digest TEXT NOT NULL,title TEXT NOT NULL,host TEXT NOT NULL,path TEXT NOT NULL,rollback TEXT NOT NULL,expires INTEGER NOT NULL,decision TEXT NOT NULL DEFAULT '',actor TEXT NOT NULL DEFAULT '');
 UPDATE approvals SET decision='stale_unbound' WHERE level='L2' AND decision='';
 CREATE TABLE IF NOT EXISTS pi_gate_origins(parent TEXT PRIMARY KEY,tenant TEXT NOT NULL,app TEXT NOT NULL,chat TEXT NOT NULL,inbound TEXT NOT NULL,thread TEXT NOT NULL,actor TEXT NOT NULL,space TEXT NOT NULL,rank INTEGER NOT NULL,epoch INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS card_runs(tenant TEXT,app TEXT,message TEXT,run TEXT NOT NULL,step TEXT NOT NULL,epoch INTEGER NOT NULL,PRIMARY KEY(tenant,app,message));
 CREATE TABLE IF NOT EXISTS pilot_active(space TEXT PRIMARY KEY, id TEXT NOT NULL UNIQUE, matter TEXT NOT NULL, contract BLOB NOT NULL, prior BLOB NOT NULL, candidate BLOB NOT NULL, diff TEXT NOT NULL, gate TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS canary_receipts(evolution_id TEXT NOT NULL,signal_id TEXT NOT NULL,breach TEXT NOT NULL,PRIMARY KEY(evolution_id,signal_id));
 CREATE TABLE IF NOT EXISTS canary_observations(evolution_id TEXT NOT NULL, run_id TEXT NOT NULL, step_id TEXT NOT NULL, sample BLOB NOT NULL, PRIMARY KEY(evolution_id,run_id,step_id));
 CREATE TABLE IF NOT EXISTS pilot_heads(space TEXT PRIMARY KEY,snapshot BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS pilot_outcomes(id TEXT,verdict TEXT,matter TEXT NOT NULL,space TEXT NOT NULL,before BLOB NOT NULL,after BLOB NOT NULL,audit BLOB NOT NULL,projected INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(id,verdict));`)
	if err != nil {
		return err
	}
	if err := migrateCardRuns(db); err != nil {
		return err
	}
	routes := policy.ProviderClearances()
	for id := range routes {
		if _, err := a.sentinel.DestinationClearance(id); err != nil {
			delete(routes, id)
		}
	}
	if c.profile == axis.ProfileDemo {
		routes["cassette"] = vessel.T2Shareable
	}
	if len(routes) > axis.MaxBucketModels {
		return errors.New("enabled routes exceed ten-percent exploration floor")
	}
	a.rsi = &rsiController{app: a, routes: routes}
	a.traces.ObserveSignals(a.rsi.EvaluateCanaries)
	return a.rsi.EvaluateCanaries(context.Background())
}

func privateDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if resolved != path || !ok || st.Uid != uint32(os.Geteuid()) || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("expected private evolution audit directory")
	}
	return nil
}

func (a *application) deliverEvent(ctx context.Context, t web.PTYTicket, send func() error) error {
	return a.visitTicket(ctx, t.Session, t.TicketTarget, true, func(now web.TicketIdentity) error {
		if now != t.TicketIdentity || t.Endpoint != "stream" {
			return axis.ErrAccessDenied
		}
		return a.kernel.WithWriterEpoch(ctx, t.RunID, t.WriterEpoch, send)
	})
}

func (p *previewRequests) register(s vessel.ScopedToken) {
	p.registrationMu.Lock()
	defer p.registrationMu.Unlock()
	if p.registrations == nil {
		p.registrations = map[string]vessel.ScopedToken{}
	}
	for id, item := range p.registrations {
		if !item.ExpiresAt.After(time.Now()) {
			delete(p.registrations, id)
		}
	}
	p.registrations[s.PreviewID] = s
}
func (p *previewRequests) withRegistration(id string, visit func() error) error {
	p.registrationMu.RLock()
	defer p.registrationMu.RUnlock()
	if _, ok := p.registrations[id]; !ok {
		return axis.ErrAccessDenied
	}
	return visit()
}

type approvalItem = axis.GateApproval

// Trusted action producers register the exact approved content digest. The
// Cockpit accepts decisions only and cannot mint or change an intent.
func (a *application) requestApproval(ctx context.Context, item approvalItem) error {
	raw, err := hex.DecodeString(item.Digest)
	if err != nil || len(raw) != 32 || item.ID == "" || item.Host == "" || item.Path == "" || item.Rollback == "" || item.Level != "L2" && item.Level != "L1" {
		return badRequest
	}
	now := time.Now()
	if item.Level == "L2" {
		now = a.kernel.DomainClock().Now()
	}
	if item.Expires.IsZero() {
		item.Expires = now.Add(30 * time.Minute)
	}
	if !item.Expires.After(now) {
		return badRequest
	}
	run, err := a.kernel.GetRun(ctx, item.Run)
	if err != nil {
		return err
	}
	if item.Level == "L2" {
		if item.StepID == "" || item.ExpectedWriterEpoch <= 0 {
			return badRequest
		}
		// Do not reuse an ID from the legacy unbound authority, including a
		// previously acknowledged card which may still be delivered.
		var exists bool
		if err := a.cockpitDB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM approvals WHERE id=?)", item.ID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return axis.ErrTransition
		}
		err = a.kernel.RegisterGateApproval(ctx, item)
	} else {
		_, err = a.cockpitDB.ExecContext(ctx, `INSERT INTO approvals(id,run,level,digest,title,host,path,rollback,expires) VALUES(?,?,?,?,?,?,?,?,?)`, item.ID, item.Run, item.Level, item.Digest, item.Title, item.Host, item.Path, item.Rollback, item.Expires.UnixMilli())
	}
	if err == nil {
		a.stream.Publish(web.StreamEvent{Type: "approval.pending", MatterID: run.MatterID, RunID: run.ID})
	}
	return err
}
func (a *application) pending(ctx context.Context, level string) ([]approvalItem, error) {
	if level == "L2" {
		return a.kernel.PendingGateApprovals(ctx, "")
	}
	rows, err := a.cockpitDB.QueryContext(ctx, `SELECT id,run,digest,level,title,host,path,rollback,expires FROM approvals WHERE level=? AND decision='' AND expires>? ORDER BY expires,id`, level, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []approvalItem
	for rows.Next() {
		var v approvalItem
		var ms int64
		if err := rows.Scan(&v.ID, &v.Run, &v.Digest, &v.Level, &v.Title, &v.Host, &v.Path, &v.Rollback, &ms); err != nil {
			return nil, err
		}
		v.Expires = time.UnixMilli(ms).UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *application) runMatter(ctx context.Context, id string) (axis.Matter, error) {
	run, err := a.kernel.GetRun(ctx, id)
	if err != nil {
		return axis.Matter{}, err
	}
	return a.kernel.GetMatter(ctx, run.MatterID)
}

func (a *application) readCap(ctx context.Context, c caller, space string) (axis.EgressRank, error) {
	ceiling, err := c.ceiling(axis.Matter{SpaceID: space})
	if err != nil {
		return -1, err
	}
	for rank := ceiling; rank >= 0; rank-- {
		d, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: c.subject, SpaceID: space, Role: "read_full"}, rank)
		if err != nil {
			return -1, err
		}
		if c.scope != nil && c.scope.GrantEpoch != d.GrantEpoch {
			return -1, axis.ErrAccessDenied
		}
		if d.Allowed {
			return rank, nil
		}
	}
	return -1, axis.ErrAccessDenied
}
func (a *application) readMatter(ctx context.Context, c caller, m axis.Matter) error {
	rank, err := a.readCap(ctx, c, m.SpaceID)
	if err != nil {
		return err
	}
	if rank < m.MaxEgressRank {
		return axis.ErrAccessDenied
	}
	return nil
}
func (a *application) decideApproval(ctx context.Context, c caller, id, digest, level, decision, space string) error {
	if level != "L1" || decision != "undo" {
		return axis.ErrAccessDenied
	}
	var runID string
	if err := a.cockpitDB.QueryRowContext(ctx, "SELECT run FROM approvals WHERE id=? AND digest=? AND level=?", id, digest, level).Scan(&runID); err != nil {
		return axis.ErrAccessDenied
	}
	run, err := a.kernel.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if err := a.readInputs(ctx, c, run.ID, run.TaintEgressRank); err != nil {
		return err
	}
	m, err := a.kernel.GetMatter(ctx, run.MatterID)
	if err != nil {
		return err
	}
	if space != "" && space != m.SpaceID {
		return axis.ErrAccessDenied
	}
	if _, err = a.writable(ctx, c, m); err != nil {
		return err
	}
	result, err := a.cockpitDB.ExecContext(ctx, `UPDATE approvals SET decision=?,actor=? WHERE id=? AND digest=? AND level=? AND expires>? AND decision=''`, decision, c.subject, id, digest, level, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var same bool
		err = a.cockpitDB.QueryRowContext(ctx, "SELECT decision=? AND actor=? AND expires>? FROM approvals WHERE id=?", decision, c.subject, time.Now().UnixMilli(), id).Scan(&same)
		if err != nil {
			return err
		}
		if !same {
			return axis.ErrTransition
		}
		return nil
	}
	a.stream.Publish(web.StreamEvent{Type: "approval.decided", MatterID: m.ID, RunID: runID, State: decision})
	return nil
}

// The kernel holds the exclusive delivery fence during the ACL checks and
// strategy transition. The token or card binding is verified at that epoch.
func (a *application) decideL2(ctx context.Context, c caller, d axis.GateApprovalDecision, authorize func(run string, epoch int64, visit func() error) error) error {
	d.Actor = c.actor()
	var applied *axis.RunSnapshot
	var matter axis.Matter
	var approval axis.GateApproval
	var grantEpoch int64
	err := a.kernel.DecideGateApproval(ctx, d, func(runID string, epoch int64, commit func() error) error {
		return authorize(runID, epoch, func() error {
			run, err := a.kernel.GetRun(ctx, runID)
			if err != nil {
				return err
			}
			if err := a.readInputs(ctx, c, run.ID, run.TaintEgressRank); err != nil {
				return err
			}
			m, err := a.kernel.GetMatter(ctx, run.MatterID)
			if err != nil {
				return err
			}
			if _, err := a.writable(ctx, c, m); err != nil {
				return err
			}
			if run.State == "waiting_gate" {
				pending, err := a.kernel.PendingGateApprovals(ctx, runID)
				if err != nil {
					return err
				}
				for _, item := range pending {
					if item.ID == d.ID {
						approval = item
						break
					}
				}
			}
			if err := commit(); err != nil {
				return err
			}
			if approval.ID != "" {
				applied = &run
				matter = m
				grantEpoch = epoch
			}
			a.stream.Publish(web.StreamEvent{Type: "approval.decided", MatterID: m.ID, RunID: run.ID, State: d.Decision})
			return nil
		})
	})
	if err == nil && applied != nil && d.Decision == "reject" {
		a.publishParent(ctx, *applied)
	}
	if err == nil && applied != nil && d.Decision == "approve" {
		a.serving.Go(func() { a.launchApproved(a.lifetime, *applied, matter, grantEpoch, approval) })
	}
	if err == nil && applied != nil && d.Decision == "reject" && strings.HasPrefix(approval.ID, "codex-") && a.feishu != nil {
		a.serving.Go(func() {
			if e := a.feishu.finishCommand(a.lifetime, applied.ID); e != nil {
				log.Print("Feishu rejection card awaits reconciliation")
			}
		})
	}
	return err
}

func (a *application) decideWebApproval(w http.ResponseWriter, r *http.Request, c caller) error {
	var q struct {
		ID       string `json:"approval_id"`
		Digest   string `json:"action_digest"`
		Decision string `json:"decision"`
	}
	if body(r, &q) != nil || q.ID != r.PathValue("id") {
		return badRequest
	}
	err := a.decideL2(r.Context(), c, axis.GateApprovalDecision{ID: q.ID, Digest: q.Digest, Decision: q.Decision}, func(_ string, epoch int64, apply func() error) error {
		if c.scope == nil {
			return apply()
		}
		cookie, err := r.Cookie("__Host-ayinos")
		if err != nil {
			return axis.ErrAccessDenied
		}
		checked := false
		err = a.tokens.WithScopeAtEpoch(r.Context(), cookie.Value, epoch, func(scope vessel.TokenScope) error {
			if _, ok := scope.AllowedTools["cockpit.decide"]; !ok || !scope.HumanSession || scope.Subject != c.subject {
				return axis.ErrAccessDenied
			}
			checked = true
			return apply()
		})
		if !checked {
			return axis.ErrAccessDenied
		}
		return err
	})
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

type provenanceDelivery struct {
	body map[string]any
	ref  strata.VersionRef
	cap  int
}

func extendedMutation(op string) bool {
	return op == "approval-intents" || op == "evaluate-ring2" || op == "decide" || op == "rollback" || op == "preview.decide"
}

// Called with both the live session and the grant epoch held through HTTP flush.
func (a *application) cockpitExtension(r *http.Request, c caller, op string) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	switch op {
	case "approval-intents", "evaluate-ring2":
		if a.kernel.Profile() == axis.ProfilePrivateBench && op == "evaluate-ring2" {
			return nil, axis.ErrAccessDenied
		}
		if c.scope != nil || c.subject != "owner" {
			return nil, axis.ErrAccessDenied
		}
		if op == "approval-intents" {
			var item approvalItem
			if body(r, &item) != nil {
				return nil, badRequest
			}
			item.Run = id
			m, err := a.runMatter(ctx, id)
			if err != nil {
				return nil, err
			}
			if _, err := a.writable(ctx, c, m); err != nil {
				return nil, err
			}
			return nil, a.requestApproval(ctx, item)
		}
		var q struct {
			Contract json.RawMessage `json:"contract"`
			Diff     string          `json:"diff_summary"`
			Gate     string          `json:"gate_summary"`
		}
		if body(r, &q) != nil {
			return nil, badRequest
		}
		m, err := a.kernel.GetMatter(ctx, id)
		if err != nil {
			return nil, err
		}
		if _, err := a.writable(ctx, c, m); err != nil {
			return nil, err
		}
		contract, err := axis.DecodeEvolutionProposal(q.Contract)
		if err != nil {
			return nil, badRequest
		}
		_, err = a.rsi.ProposeAndEvaluateRing2(ctx, id, contract, q.Diff, q.Gate)
		if errors.Is(err, axis.ErrObservationWindowOpen) {
			return nil, nil
		}
		return nil, err
	case "tree", "trace":
		var m axis.Matter
		var err error
		if op == "tree" {
			if c.scope != nil && !c.scope.OwnerCockpit() && id != c.scope.MatterID {
				return nil, axis.ErrAccessDenied
			}
			m, err = a.kernel.GetMatter(ctx, id)
		} else {
			if c.scope != nil && !c.scope.OwnerCockpit() && id != c.scope.RunID {
				return nil, axis.ErrAccessDenied
			}
			m, err = a.runMatter(ctx, id)
		}
		if err != nil {
			return nil, err
		}
		if err := a.readMatter(ctx, c, m); err != nil {
			return nil, err
		}
		if op == "trace" {
			run, err := a.kernel.GetRun(ctx, id)
			if err != nil {
				return nil, err
			}
			if err := a.readInputs(ctx, c, id, run.TaintEgressRank); err != nil {
				return nil, err
			}
			events, err := a.traces.RunTrace(ctx, id)
			return map[string]any{"events": events}, err
		}
		nodes, err := a.clearedNodes(ctx, c, m.ID, m.MaxEgressRank)
		if err != nil {
			return nil, err
		}
		board, err := a.kernel.ListBlackboard(ctx, c.actor(), m.ID, m.MaxEgressRank)
		if err != nil {
			return nil, err
		}
		messages := []map[string]string{}
		firstHuman := ""
		foundHuman := false
		runPrompts := map[string]string{}
		for _, b := range board {
			if !foundHuman && (b.Kind == "human_message" || b.Kind == "human_override") {
				firstHuman, foundHuman = b.Summary, true
			}
			if b.Kind == "human_message" && b.ProducerRunID != "" {
				if _, exists := runPrompts[b.ProducerRunID]; !exists {
					runPrompts[b.ProducerRunID] = b.Summary
				}
			}
		}
		envoys := map[string]string{}
		for run, prompt := range runPrompts {
			// Legacy Feishu runs use digest IDs and accept an Envoy mention
			// in the prompt. Web runs can also carry an explicit mention.
			persona, clean, err := a.chatPersona("", prompt)
			if err == nil && (feishuRunID.MatchString(run) || clean != strings.TrimSpace(prompt)) {
				envoys[run] = persona.Persona.DisplayName
			}
		}
		for _, b := range board {
			role := "assistant"
			if b.HumanAuthored() {
				role = "user"
			}
			messageID := b.RefID
			if b.Kind == "human_message" && b.RefID == "chat-user:"+b.ProducerRunID {
				messageID = "goal-" + b.ProducerRunID
			}
			if b.Kind == "assistant_message" {
				messageID = strings.TrimPrefix(b.RefID, "chat-assistant:")
			}
			message := map[string]string{"id": messageID, "role": role, "text": b.Summary, "run_id": b.ProducerRunID}
			if b.Kind == "assistant_message" && envoys[b.ProducerRunID] != "" {
				message["envoy"] = envoys[b.ProducerRunID]
			}
			messages = append(messages, message)
		}
		return map[string]any{"matter": summarizeMatter(m, firstHuman), "nodes": labelNodes(nodes, runPrompts, envoys), "messages": messages}, nil
	case "approvals":
		if state := r.URL.Query().Get("state"); state != "" && state != "pending" {
			return nil, badRequest
		}
		list, err := a.pending(ctx, "L2")
		if err != nil {
			return nil, err
		}
		out := []approvalItem{}
		for _, item := range list {
			m, err := a.runMatter(ctx, item.Run)
			if err != nil {
				return nil, err
			}
			err = a.readMatter(ctx, c, m)
			if errors.Is(err, axis.ErrAccessDenied) {
				continue
			}
			if err != nil {
				return nil, err
			}
			run, err := a.kernel.GetRun(ctx, item.Run)
			if err != nil {
				return nil, err
			}
			if err := a.readInputs(ctx, c, run.ID, run.TaintEgressRank); errors.Is(err, axis.ErrAccessDenied) {
				continue
			} else if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return map[string]any{"approvals": out}, nil
	case "rollback":
		if body(r, &struct{}{}) != nil {
			return nil, badRequest
		}
		m, err := a.rsi.matter(ctx, id)
		if err != nil {
			return nil, err
		}
		if _, err := a.writable(ctx, c, m); err != nil {
			return nil, err
		}
		return nil, a.rsi.RollbackEvolution(ctx, id, c.subject)
	case "previews", "preview.decide":
		return a.previewOperation(r, c, op)
	}
	spaces, err := a.readableSpaces(ctx, c)
	if err != nil {
		return nil, err
	}
	switch op {
	case "daily-digest":
		return a.dailyDigest(ctx, spaces, time.Now().UTC())
	case "summary":
		return a.lensSummary(ctx, c, spaces)
	case "provenance":
		return a.provenance(ctx, spaces, id)
	case "nodes":
		nodes := []map[string]any{}
		for _, s := range spaces {
			if s.id == "owner:personal" && s.rank == axis.T0LocalOnly {
				nodes = append(nodes, map[string]any{"id": "local", "name": "ayinosd", "state": "online", "last_seen_at": time.Now().UTC()})
			}
		}
		return map[string]any{"nodes": nodes}, nil
	}
	return nil, badRequest
}

type spaceClearance struct {
	id   string
	rank axis.EgressRank
}

func (a *application) readableSpaces(ctx context.Context, c caller) ([]spaceClearance, error) {
	var ids []string
	if c.scope == nil {
		var err error
		ids, err = a.kernel.CockpitSpaces(ctx)
		if err != nil {
			return nil, err
		}
	} else {
		for id := range c.scope.AllowedSpaces {
			ids = append(ids, id)
		}
		slices.Sort(ids)
	}
	var spaces []spaceClearance
	for _, id := range ids {
		rank, err := a.readCap(ctx, c, id)
		if errors.Is(err, axis.ErrAccessDenied) {
			continue
		}
		if err != nil {
			return nil, err
		}
		spaces = append(spaces, spaceClearance{id, rank})
	}
	return spaces, nil
}
func (a *application) provenance(ctx context.Context, spaces []spaceClearance, id string) (any, error) {
	var provenance *provenanceDelivery
	for _, s := range spaces {
		space, cap := s.id, s.rank
		rows, err := a.user.QueryActive(ctx, strata.QueryFilter{SpaceIDs: []string{space}, MaxEgressRank: int(cap), EventID: id, Limit: 1})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if provenance != nil {
				return nil, axis.ErrTransition
			}
			e := row.Envelope
			provenance = &provenanceDelivery{map[string]any{"id": id, "summary": row.Text, "source_refs": e.EvidenceIDs, "supersedes_ref": e.CorrectsVersion}, strata.VersionRef{SpaceID: space, EventID: id, SourceKey: e.Source.Key, Version: e.Source.Version}, int(cap)}
		}
	}
	if provenance == nil {
		return nil, sql.ErrNoRows
	}
	return *provenance, nil
}

func (a *application) dailyDigest(ctx context.Context, spaces []spaceClearance, now time.Time) (any, error) {
	digestSpaces := []map[string]any{}
	var forge []map[string]any
	for _, s := range spaces {
		space, cap := s.id, s.rank
		d, err := a.traces.BuildDailyDigest(ctx, space, now)
		if err != nil {
			return nil, err
		}
		contracts := []map[string]string{}
		for _, group := range []struct {
			state string
			items []lens.AuditDigestItem
		}{{"PROMOTED", d.Promoted}, {"ROLLED_BACK", d.RolledBack}, {"INCONCLUSIVE", d.Inconclusive}, {"PENDING_APPROVAL", d.Ring0Pending}} {
			for _, item := range group.items {
				if item.ForgeURL != "" {
					u, err := url.Parse(item.ForgeURL)
					if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" {
						continue
					}
					forge = append(forge, map[string]any{"cleared_summary": item.Summary, "approval_url": item.ForgeURL})
					continue
				}
				m, err := a.kernel.EvolutionMatter(ctx, item.EvolutionID)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return nil, err
				}
				if m.SpaceID != space || m.MaxEgressRank > cap {
					continue
				}
				contract := map[string]string{"id": item.EvolutionID, "title": item.Summary, "summary": item.VerdictReason, "state": strings.ToLower(group.state)}
				if group.state == "PROMOTED" {
					head, err := a.rsi.head(ctx, space)
					if err != nil {
						return nil, err
					}
					if head.Rev == item.EvolutionID {
						contract["rollback_rev"] = head.PreviousRev
					}
				}
				contracts = append(contracts, contract)
			}
		}
		digestSpaces = append(digestSpaces, map[string]any{"space_id": space, "summary": fmt.Sprintf("%d 个可见进化契约", len(contracts)), "contracts": contracts})
	}
	return map[string]any{"date": now.Format("2006-01-02"), "spaces": digestSpaces, "forge_board": forge}, nil
}

type matterSummary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	SpaceID string `json:"space_id"`
	State   string `json:"state"`
	Preview string `json:"preview"`
}

const untitledMatter = "未命名对话"

var (
	envoyPrefix = regexp.MustCompile(`(?i)^@(?:envoy|secretary|architect|project-manager|teacher|pm|秘书|架构师|项目经理|老师)(?:[ :：,，]+|$)`)
	feishuRunID = regexp.MustCompile(`^run-[a-f0-9]{64}$`)
)

func humanSnippet(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	text = strings.TrimSpace(envoyPrefix.ReplaceAllString(text, ""))
	for i := range text {
		if limit == 0 {
			return strings.TrimSpace(text[:i])
		}
		limit--
	}
	return text
}

func summarizeMatter(m axis.Matter, firstHuman string) matterSummary {
	title := strings.TrimSpace(m.Title)
	if title == "" || title == "Feishu thread" || title == m.ID {
		title = humanSnippet(firstHuman, 36)
	}
	if title == "" {
		title = untitledMatter
	}
	return matterSummary{ID: m.ID, Title: title, SpaceID: m.SpaceID, State: m.State, Preview: humanSnippet(firstHuman, 120)}
}

func (a *application) cockpitMatters(ctx context.Context, c caller) (any, error) {
	spaces, err := a.readableSpaces(ctx, c)
	if err != nil {
		return nil, err
	}
	result := struct {
		Matters []string         `json:"matters"`
		Items   *[]matterSummary `json:"items,omitempty"`
	}{Matters: []string{}}
	_, canReadTree := c.scope.AllowedTools["cockpit.tree"]
	items := []matterSummary{}
	if canReadTree {
		result.Items = &items
	}
	for _, s := range spaces {
		ids, err := a.kernel.SpaceMatters(ctx, s.id, s.rank)
		if err != nil {
			return nil, err
		}
		result.Matters = append(result.Matters, ids...)
		if !canReadTree {
			continue
		}
		for _, id := range ids {
			m, err := a.kernel.GetMatter(ctx, id)
			if err != nil {
				return nil, err
			}
			first, err := a.kernel.FirstHumanSummary(ctx, c.actor(), id, m.MaxEgressRank)
			if err != nil {
				return nil, err
			}
			items = append(items, summarizeMatter(m, first))
		}
	}
	return result, nil
}

type labeledRunNode struct {
	axis.RunNode
	Label string `json:"label"`
}

func labelNodes(nodes []axis.RunNode, prompts, envoys map[string]string) []labeledRunNode {
	out := make([]labeledRunNode, 0, len(nodes))
	steps := map[string]int{}
	for _, node := range nodes {
		label := "执行"
		if node.Kind == "step" {
			steps[node.RunID]++
			label = fmt.Sprintf("步骤 #%d", steps[node.RunID])
		} else if envoy := envoys[node.ID]; envoy != "" {
			label = "对话 · " + envoy
		} else if goal := humanSnippet(prompts[node.ID], 28); goal != "" {
			label = goal
		}
		out = append(out, labeledRunNode{RunNode: node, Label: label})
	}
	return out
}

func (a *application) clearedNodes(ctx context.Context, c caller, matter string, cap axis.EgressRank) ([]axis.RunNode, error) {
	nodes, err := a.kernel.MatterNodes(ctx, matter, cap)
	if err != nil {
		return nil, err
	}
	visible := make(map[string]bool)
	for _, n := range nodes {
		if n.Kind != "run" {
			continue
		}
		run, err := a.kernel.GetRun(ctx, n.ID)
		if err != nil {
			return nil, err
		}
		err = a.readInputs(ctx, c, run.ID, run.TaintEgressRank)
		if errors.Is(err, axis.ErrAccessDenied) {
			continue
		}
		if err != nil {
			return nil, err
		}
		visible[run.ID] = true
	}
	out := nodes[:0]
	for _, n := range nodes {
		if visible[n.RunID] {
			if !visible[n.ParentID] {
				n.ParentID = ""
			}
			out = append(out, n)
		}
	}
	return out, nil
}

func (a *application) lensSummary(ctx context.Context, c caller, spaces []spaceClearance) (any, error) {
	var runs, weights []map[string]any
	var tokens, cost, usedTokens, spent int64
	var resources map[string]uint64
	var visibleRuns []string
	for _, s := range spaces {
		space, cap := s.id, s.rank
		var err error
		if space == "owner:personal" && cap == axis.T0LocalOnly {
			resources, err = a.localResources()
			if err != nil {
				return nil, err
			}
		}
		head, err := a.rsi.head(ctx, space)
		if err != nil {
			return nil, err
		}
		if head.Rev != "baseline" {
			m, err := a.rsi.matter(ctx, head.Rev)
			if err != nil {
				return nil, err
			}
			if cap >= m.MaxEgressRank {
				for route, w := range head.Weights {
					weights = append(weights, map[string]any{"route": route, "weight": w})
				}
			}
		}
		ids, err := a.kernel.SpaceMatters(ctx, space, cap)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			m, err := a.kernel.GetMatter(ctx, id)
			if err != nil {
				return nil, err
			}
			usedTokens += m.TokensSpent
			spent += m.SpentMicrousd
			tokens += m.TokenLimit
			cost += m.BudgetLimitMicrousd
			ns, err := a.clearedNodes(ctx, c, id, cap)
			if err != nil {
				return nil, err
			}
			for _, n := range ns {
				if n.Kind == "run" {
					visibleRuns = append(visibleRuns, n.ID)
					runs = append(runs, map[string]any{"id": n.ID, "state": n.State})
				}
			}
		}
	}
	slo, err := a.traces.RunPassRates(ctx, visibleRuns, time.Now().Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	return map[string]any{"slo": slo, "resources": resources, "runs": runs, "bandit": weights, "budget": map[string]int64{"tokens_used": usedTokens, "cost_microusd": spent, "tokens_limit": tokens, "limit_microusd": cost}}, nil
}

func (a *application) previewOperation(r *http.Request, c caller, op string) (any, error) {
	ctx := r.Context()
	p := &a.previews
	p.registrationMu.Lock()
	defer p.registrationMu.Unlock()
	epoch := int64(-1)
	if c.scope != nil {
		epoch = c.scope.GrantEpoch
	}
	var decision string
	if op == "preview.decide" {
		var q struct {
			Decision string `json:"decision"`
		}
		if body(r, &q) != nil || q.Decision != "adopt" && q.Decision != "discard" {
			return nil, badRequest
		}
		decision = q.Decision
	}
	candidates := []map[string]string{}
	ids := []string{}
	for id, s := range p.registrations {
		if !a.tokens.Active(s.JTI) || !s.ExpiresAt.After(time.Now()) || epoch >= 0 && epoch != s.GrantEpoch || c.scope != nil && s.Subject != c.subject {
			continue
		}
		if decision != "" && r.PathValue("id") != s.RunID {
			continue
		}
		run, err := a.kernel.GetRun(ctx, s.RunID)
		if err != nil {
			return nil, err
		}
		if run.State != "running" || run.WriterEpoch != s.WriterEpoch && s.WriterEpoch != 0 || axis.EgressRank(s.PreviewRank) != run.TaintEgressRank {
			continue
		}
		m, err := a.kernel.GetMatter(ctx, s.MatterID)
		if err != nil {
			return nil, err
		}
		if err := a.readMatter(ctx, c, m); errors.Is(err, axis.ErrAccessDenied) {
			continue
		} else if err != nil {
			return nil, err
		}
		if err := a.readInputs(ctx, c, run.ID, run.TaintEgressRank); errors.Is(err, axis.ErrAccessDenied) {
			continue
		} else if err != nil {
			return nil, err
		}
		candidates = append(candidates, map[string]string{"run_id": s.RunID, "preview_id": id, "title": m.Title, "state": "active", "navigation_url": "https://" + id + ".preview." + a.previewDomain + "/"})
		ids = append(ids, id)
	}
	if decision == "" {
		slices.SortFunc(candidates, func(a, b map[string]string) int { return strings.Compare(a["preview_id"], b["preview_id"]) })
		seen := map[string]bool{}
		candidates = slices.DeleteFunc(candidates, func(row map[string]string) bool {
			id := row["run_id"]
			duplicate := seen[id]
			seen[id] = true
			return duplicate
		})
		return map[string]any{"candidates": candidates}, nil
	}
	if len(ids) == 0 {
		return nil, axis.ErrAccessDenied
	}
	slices.Sort(ids)
	s := p.registrations[ids[0]]
	m, err := a.kernel.GetMatter(ctx, s.MatterID)
	if err != nil {
		return nil, err
	}
	ctx, err = a.writable(ctx, c, m)
	if err != nil {
		return nil, err
	}
	if decision == "adopt" {
		if err := a.tokens.WithActivePreview(s.JTI, s.PreviewID, func() error {
			return a.kernel.AdoptPreview(ctx, c.actor(), s.RunID, ids[0], axis.EgressRank(s.PreviewRank))
		}); err != nil {
			return nil, err
		}
	}
	for id, reg := range p.registrations {
		if reg.RunID == s.RunID {
			delete(p.registrations, id)
		}
	}
	p.closeActive(s.RunID, axis.T0LocalOnly+1)
	return nil, nil
}

// The limits are the physical RAM and filesystem containing this instance.
// Show these host-wide measurements only to a full local owner-space reader.
func (a *application) localResources() (map[string]uint64, error) {
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return nil, fmt.Errorf("invalid process memory statistics")
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return nil, err
	}
	var memory syscall.Sysinfo_t
	if err := syscall.Sysinfo(&memory); err != nil {
		return nil, err
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(a.runDir, &disk); err != nil {
		return nil, err
	}
	return map[string]uint64{"rss_bytes": pages * uint64(os.Getpagesize()), "rss_limit_bytes": uint64(memory.Totalram) * uint64(memory.Unit), "disk_used_bytes": (disk.Blocks - disk.Bfree) * uint64(disk.Bsize), "disk_total_bytes": disk.Blocks * uint64(disk.Bsize)}, nil
}
