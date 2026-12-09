package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/vessel"
	"ayinos/web"
)

type sandboxModelTokenKey struct{}

func splitCommand(s string) (string, string) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

func (a *application) registeredRepo(name string) (string, error) {
	if len(a.repositories) == 0 {
		return "", errors.New("未登记代码仓库。请先配置 --adopt-repositories。")
	}
	if _, ok := a.kernel.RepositorySource(name); ok {
		return name, nil
	}
	if name != "" && filepath.Base(name) == name {
		match := ""
		for path := range a.repositories {
			if filepath.Base(path) == name {
				if match != "" {
					return "", errors.New("仓库别名不唯一，请使用登记的完整路径。")
				}
				match = path
			}
		}
		if match != "" {
			return match, nil
		}
	}
	return "", errors.New("仓库未登记。请使用已登记的完整路径或唯一仓库名。")
}
func (f *liveFeishu) commandNotice(ctx context.Context, msg feishu.InboundMessage, body string) error {
	if !msg.ReplyReserved {
		return feishu.ErrCardQuota
	}
	session, err := f.bridge.NewCardPublisher(ctx, msg, func(context.Context) (bool, error) { return true, nil })
	if err != nil {
		return err
	}
	events := make(chan feishu.CardEvent, 1)
	events <- feishu.CardEvent{Final: &feishu.CardFinal{Body: body, Summary: body}}
	close(events)
	return f.inbox.RunCard(ctx, feishu.CardOptions{App: msg.App, Tenant: msg.Tenant, Chat: msg.ChatID}, events, session.Publish)
}
func (f *liveFeishu) codexCommand(ctx context.Context, msg feishu.InboundMessage, args string) error {
	if f.config.SurfaceMode != "owner" || f.subject(msg.SenderOpenID) != "owner" {
		return f.commandNotice(ctx, msg, "/codex 仅限主人会话使用。")
	}
	name, task := splitCommand(args)
	if name == "" || task == "" || len(task) > 8192 {
		return f.commandNotice(ctx, msg, "用法：/codex <已登记仓库> <任务，最多 8192 字节>")
	}
	if !msg.ReplyReserved {
		return feishu.ErrCardQuota
	}
	a := f.app
	repo, err := a.registeredRepo(name)
	if err != nil {
		return f.commandNotice(ctx, msg, err.Error())
	}
	run := surfaceID("run", msg.Tenant, msg.App, msg.ChatID, msg.MessageID)
	src, _ := a.kernel.RepositorySource(repo)
	c := caller{subject: "owner"}
	if _, err := a.readRepository(ctx, c, repo, src.MinEgressRank); err != nil {
		return err
	}
	rank := max(src.MinEgressRank, axis.T1OwnerCloud)
	// A command has its own Matter so its repository ceiling cannot change
	// the security floor of ordinary conversation in the same thread.
	m := axis.Matter{ID: surfaceID("matter", run), Title: "/codex " + filepath.Base(repo), Domain: "user.task", SpaceID: msg.SpaceID, MaxEgressRank: rank}
	checked, err := a.writable(ctx, c, m)
	if err != nil {
		return err
	}
	acl, err := a.kernel.EvaluateSpaceACL(ctx, axis.GrantKey{PrincipalID: "owner", SpaceID: m.SpaceID, Role: "read_full"}, rank)
	if err != nil || !acl.Allowed {
		return axis.ErrAccessDenied
	}
	snapshot, err := a.kernel.GetRun(ctx, run)
	if errors.Is(err, sql.ErrNoRows) {
		in := axis.StartRunInput{RunInput: axis.RunInput{ID: run, MatterID: m.ID, Strategy: "single_agent", TaintEgressRank: axis.T1OwnerCloud, ContextBucket: m.SpaceID}, Plan: axis.RunPlan{Goal: task, Single: axis.SingleAgentConfig{AdapterKind: "codex", Model: "local-gpu", RequireGate: true, Repository: repo, DestClearance: &rank}}}
		if err = a.kernel.StartMatterRun(checked, m, in); err != nil {
			return err
		}
		snapshot, err = a.kernel.GetRun(ctx, run)
	}
	if err != nil {
		return err
	}
	if snapshot.MatterID != m.ID {
		return feishu.ErrConflict
	}
	if snapshot.State != "waiting_gate" {
		return nil
	}
	cmds, err := a.kernel.StrategyCommands(ctx, run, 0)
	if err != nil {
		return err
	}
	if len(cmds) != 1 || cmds[0].Kind != "RequestGate" {
		return axis.ErrTransition
	}
	var gate axis.RequestGate
	if err = json.Unmarshal(cmds[0].Arguments, &gate); err != nil {
		return err
	}
	digest := axis.CodexActionDigest(repo, task, gate.StepID, snapshot.WriterEpoch)
	items, err := a.kernel.PendingGateApprovals(ctx, run)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		err = a.requestApproval(ctx, axis.GateApproval{ID: surfaceID("codex", run), Run: run, Level: "L2", Title: task, Path: repo, Host: "S1", Rollback: axis.CodexRollback, StepID: gate.StepID, ExpectedWriterEpoch: snapshot.WriterEpoch, Digest: digest})
		if err != nil {
			return err
		}
	} else if len(items) != 1 || items[0].Digest != digest {
		return feishu.ErrConflict
	}
	claimed, err := f.inbox.ReplyClaimed(ctx, msg)
	if err != nil {
		return err
	}
	if claimed {
		var card attachedCard
		if err := card.scan(a.cockpitDB.QueryRowContext(ctx, selectAttachedCard+" WHERE tenant=? AND app=? AND run=?", msg.Tenant, msg.App, run)); err != nil {
			return err
		}
		_, err = f.reconcileCard(ctx, &card)
		return err
	}
	if err := f.runCard(ctx, msg, run, gate.StepID, c, m, axis.T1OwnerCloud, acl.GrantEpoch, nil, make(chan struct{}), nil); err != nil {
		return err
	}
	return f.finishCommand(ctx, run)
}

// Only consume the checkpoint committed by this successful L2 transition.
// Replayed Feishu callbacks and concurrent Cockpit decisions cannot redispatch it.
func (a *application) launchApproved(ctx context.Context, run axis.RunSnapshot, m axis.Matter, epoch int64, item axis.GateApproval) {
	defer a.publishParent(ctx, run)
	post, err := a.kernel.StrategyCommands(ctx, run.ID, run.CheckpointSeq)
	if err != nil {
		log.Print("could not read approved checkpoint")
		return
	}
	for _, cmd := range post {
		if cmd.Checkpoint != run.CheckpointSeq+1 || cmd.Kind != "DispatchStep" {
			continue
		}
		var step axis.DispatchStep
		if json.Unmarshal(cmd.Arguments, &step) != nil || step.AdapterKind == "in_process" || step.ID != item.StepID {
			continue
		}
		err := a.approvedStep(ctx, run, m, epoch, item, cmd, step)
		if err != nil {
			end, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if e := a.failApprovedAttempt(end, run.ID, step.ID, cmd.LeaseID, item.ExpectedWriterEpoch); e != nil {
				log.Print("approved step awaits lease reconciliation")
			} else if terminal, e := a.kernel.GetRun(end, run.ID); e == nil && terminal.State == "failed" {
				a.stream.Publish(web.StreamEvent{Type: "dag.node_state", RunID: run.ID, MatterID: m.ID, StepID: step.ID, State: axis.StepFailed, WriterEpoch: item.ExpectedWriterEpoch, GrantEpoch: epoch})
			}
			stop()
			log.Printf("approved step %s stopped: %T", step.ID, err)
		}
	}
	if a.feishu != nil {
		if err := a.feishu.finishCommand(ctx, run.ID); err != nil {
			log.Print("Feishu completion card awaits reconciliation")
		}
	}
}

func (a *application) approvedStep(ctx context.Context, run axis.RunSnapshot, m axis.Matter, epoch int64, item axis.GateApproval, cmd axis.CommittedCommand, step axis.DispatchStep) error {
	var state struct{ Plan axis.RunPlan }
	if err := json.Unmarshal(run.StateBlob, &state); err != nil {
		return err
	}
	tree, err := a.instanceWorktree(run.ID)
	if err != nil {
		return err
	}
	space, floor := m.SpaceID, m.MaxEgressRank
	if repo := state.Plan.Single.Repository; repo != "" {
		if step.ID != item.StepID || item.Path != repo || item.Digest != axis.CodexActionDigest(repo, step.Goal, step.ID, item.ExpectedWriterEpoch) {
			return axis.ErrAccessDenied
		}
		src, ok := a.kernel.RepositorySource(repo)
		if !ok || src.MinEgressRank > step.DestClearance {
			return axis.ErrAccessDenied
		}
		space, floor = src.SourceSpaceID, src.MinEgressRank
		cloneCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		err = a.kernel.WithGrantEpoch(cloneCtx, func(live int64) error {
			if live != epoch {
				return axis.ErrAccessDenied
			}
			if _, err := a.readRepository(ctx, caller{subject: "owner"}, repo, floor); err != nil {
				return err
			}
			return vessel.CloneRegisteredWorktree(cloneCtx, repo, src.GitDir, tree)
		})
	} else {
		err = os.Mkdir(tree, 0700)
	}
	if err != nil {
		return err
	}
	rank := vessel.EgressRank(floor)
	env := vessel.DispatchEnvelope{RunID: run.ID, MatterID: m.ID, SpaceID: space, WriterEpoch: item.ExpectedWriterEpoch, GrantEpoch: epoch, WorktreePath: tree, MountMaxEgressRank: &rank}
	runner := vessel.SubprocessHarnessRunner{}
	if a.offlineHarness != "" {
		runner.CommandOverride = []string{a.offlineHarness}
	} else {
		if step.AdapterKind != "codex" || step.Model != "local-gpu" || a.localModelEndpoint == "" {
			return axis.ErrAccessDenied
		}
		token, err := a.issueToken(ctx, step.Model, vessel.TokenScope{Subject: "run:" + run.ID, MatterID: m.ID, RunID: run.ID, StepID: step.ID, LeaseID: cmd.LeaseID, WriterEpoch: env.WriterEpoch, GrantEpoch: epoch, DestClearance: vessel.EgressRank(step.DestClearance), AllowedSpaces: map[string]vessel.EgressRank{space: rank}, ExpiresAt: time.Now().Add(30 * time.Minute)})
		if err != nil {
			return err
		}
		defer a.tokens.Revoke(token.JTI)
		env.ScopedToken = token.JTI
		runner.MCP = a.mcp
		runner.ModelProxy = func(vessel.DispatchEnvelope) (http.Handler, error) {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer "+token.JTI {
					http.Error(w, "denied", 403)
					return
				}
				modelCtx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
				defer cancel()
				payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
				if err != nil {
					http.Error(w, "invalid request", 400)
					return
				}
				modelCtx = context.WithValue(modelCtx, sandboxModelTokenKey{}, token.JTI)
				req, err := http.NewRequestWithContext(modelCtx, http.MethodPost, a.localModelEndpoint+"/v1/responses", bytes.NewReader(payload))
				if err != nil {
					http.Error(w, "request failed", 400)
					return
				}
				req.Header.Set("Content-Type", "application/json")
				resp, err := a.sentinel.Client(run.ID, step.Model, rank).Do(req)
				if err != nil {
					http.Error(w, "route unavailable", 502)
					return
				}
				defer resp.Body.Close()
				w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
				w.WriteHeader(resp.StatusCode)
				if _, err := io.Copy(w, resp.Body); err != nil {
					log.Print("local model response interrupted")
				}
			}), nil
		}
	}
	return a.runS1Dispatch(ctx, cmd, env, runner)
}

func (f *liveFeishu) finishCommand(ctx context.Context, run string) error {
	var card attachedCard
	err := card.scan(f.app.cockpitDB.QueryRowContext(ctx, selectAttachedCard+" WHERE tenant=? AND app=? AND run=? AND message IS NOT NULL AND command_stage=1 AND state='finalized' AND pending_op IS NULL", f.config.TenantKey, f.config.AppID, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.reconcileCard(ctx, &card)
	return err
}

// Setup can fail on either side of cgroup preparation. Once preparation
// is journaled, require physical teardown before releasing the attempt.
func (a *application) failApprovedAttempt(ctx context.Context, run, step, lease string, epoch int64) error {
	l, err := a.kernel.CheckpointLease(ctx, run, lease)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if l.PreCgroup {
		return a.kernel.FailBeforeSpawn(ctx, run, step, lease, epoch)
	}
	path := a.sandbox.LeaseCgroupPath(step, lease)
	if l.CgroupPath == nil || *l.CgroupPath != path {
		return axis.ErrTransition
	}
	if err := a.sandbox.ReconcileStaleCgroup(ctx, path); err != nil {
		return err
	}
	if err := a.kernel.SettleStrategyStep(ctx, run, step, lease, epoch, axis.StepFailed); err != nil {
		return err
	}
	return a.sandbox.RetireEmptyCgroup(path)
}

func (a *application) publishParent(ctx context.Context, child axis.RunSnapshot) {
	if child.ParentRunID == "" {
		return
	}
	parent, err := a.kernel.GetRun(ctx, child.ParentRunID)
	if err != nil {
		log.Print("could not read parent checkpoint")
		return
	}
	a.stream.Publish(web.StreamEvent{Type: "dag.node_state", RunID: parent.ID, MatterID: parent.MatterID, State: parent.State, WriterEpoch: parent.WriterEpoch})
}
