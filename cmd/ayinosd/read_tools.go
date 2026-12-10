package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"ayinos/axis"
	"ayinos/vessel"
	"ayinos/web"
)

func (a *application) readTools() map[string]vessel.MCPTool {
	empty := json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	return map[string]vessel.MCPTool{
		"strata.search":   {Description: "Search active records in the current space", InputSchema: json.RawMessage(`{"type":"object","properties":{"space_id":{"type":"string"},"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"default":8,"maximum":15}},"required":["space_id"],"additionalProperties":false}`), Call: a.search},
		"matters.list":    {Description: "List visible matters in the current space", InputSchema: empty, Call: a.listToolMatters},
		"blackboard.read": {Description: "Read recent cleared matter summaries", InputSchema: json.RawMessage(`{"type":"object","properties":{"matter_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":100}},"required":["matter_id"],"additionalProperties":false}`), Call: a.readToolBoard},
		"ops.read.health": {Description: "Read daemon resource and Lens counts", InputSchema: empty, Call: a.readToolHealth},
	}
}

func toolArgs(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
func (a *application) toolSpace(ctx context.Context, s vessel.TokenScope) (axis.Matter, axis.EgressRank, error) {
	m, err := a.kernel.GetMatter(ctx, s.MatterID)
	if err != nil {
		return m, 0, err
	}
	cap, err := a.readCap(ctx, caller{s.Subject, &s}, m.SpaceID)
	return m, cap, err
}
func (a *application) toolJSON(ctx context.Context, s vessel.TokenScope, space string, rank axis.EgressRank, v any) (vessel.ToolResult, error) {
	raw, err := json.Marshal(v)
	if err == nil {
		err = a.kernel.RecordRunInput(ctx, s.RunID, space, rank)
	}
	return vessel.ToolResult{SpaceID: space, EgressRank: vessel.EgressRank(rank), Text: string(raw), WithActive: func(ctx context.Context, _ int, send func() error) error {
		if err := a.checkToolRun(ctx, s); err != nil {
			return err
		}
		return send()
	}}, err
}
func (a *application) listToolMatters(ctx context.Context, s vessel.TokenScope, args json.RawMessage) (vessel.ToolResult, error) {
	if err := toolArgs(args, &struct{}{}); err != nil {
		return vessel.ToolResult{}, err
	}
	m, cap, err := a.toolSpace(ctx, s)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	ids, err := a.kernel.SpaceMatters(ctx, m.SpaceID, cap)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	items := []map[string]string{}
	rank := axis.T2Shareable
	for _, id := range ids {
		v, err := a.kernel.GetMatter(ctx, id)
		if err != nil {
			return vessel.ToolResult{}, err
		}
		rank = max(rank, v.MaxEgressRank)
		items = append(items, map[string]string{"id": id, "space_id": v.SpaceID, "title": v.Title, "state": v.State})
	}
	return a.toolJSON(ctx, s, m.SpaceID, rank, items)
}
func (a *application) readToolBoard(ctx context.Context, s vessel.TokenScope, args json.RawMessage) (vessel.ToolResult, error) {
	q := struct {
		Matter string `json:"matter_id"`
		Limit  int    `json:"limit"`
	}{Limit: 20}
	if err := toolArgs(args, &q); err != nil || q.Matter == "" || q.Limit < 1 || q.Limit > 100 {
		return vessel.ToolResult{}, badRequest
	}
	m, cap, err := a.toolSpace(ctx, s)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	target, err := a.kernel.GetMatter(ctx, q.Matter)
	if err != nil || target.SpaceID != m.SpaceID || target.MaxEgressRank > cap {
		return vessel.ToolResult{}, axis.ErrAccessDenied
	}
	entries, err := a.kernel.ListBlackboard(ctx, axis.AuthenticatedIdentity(s.Subject, "agent"), target.ID, cap)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	items := []map[string]any{}
	for _, v := range entries[max(0, len(entries)-q.Limit):] {
		items = append(items, map[string]any{"ref_id": v.RefID, "kind": v.Kind, "summary": v.Summary, "egress_rank": v.EgressRank})
	}
	return a.toolJSON(ctx, s, m.SpaceID, target.MaxEgressRank, items)
}
func (a *application) readToolHealth(ctx context.Context, s vessel.TokenScope, args json.RawMessage) (vessel.ToolResult, error) {
	if err := toolArgs(args, &struct{}{}); err != nil {
		return vessel.ToolResult{}, err
	}
	m, cap, err := a.toolSpace(ctx, s)
	if err != nil || m.SpaceID != "owner:personal" || cap < axis.T1OwnerCloud {
		return vessel.ToolResult{}, axis.ErrAccessDenied
	}
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return vessel.ToolResult{}, err
	}
	var rss uint64
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			if _, err := fmt.Sscanf(line, "VmRSS: %d kB", &rss); err != nil {
				return vessel.ToolResult{}, err
			}
			break
		}
	}
	if rss == 0 {
		return vessel.ToolResult{}, errors.New("missing VmRSS")
	}
	dir := filepath.Dir(a.runDir)
	dbs := map[string]map[string]int64{}
	for _, name := range []string{"axis.db", "strata-user.db", "strata-system.db", "lens.db"} {
		sizes := map[string]int64{}
		for field, suffix := range map[string]string{"db_bytes": "", "wal_bytes": "-wal"} {
			info, err := os.Stat(filepath.Join(dir, name+suffix))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return vessel.ToolResult{}, err
			}
			sizes[field] = 0
			if err == nil {
				sizes[field] = info.Size()
			}
		}
		dbs[name] = sizes
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return vessel.ToolResult{}, err
	}
	paths := map[string]string{"data_dir": dir}
	for _, line := range strings.Split(string(mounts), "\n") {
		f := strings.Fields(line)
		if len(f) > 5 && f[4] == "/srv/vol1" {
			paths["/srv/vol1"] = f[4]
			break
		}
	}
	disks := map[string]uint64{}
	for k, p := range paths {
		var st syscall.Statfs_t
		if err := syscall.Statfs(p, &st); err != nil {
			return vessel.ToolResult{}, err
		}
		disks[k] = st.Bavail * uint64(st.Bsize) >> 30
	}
	l, err := a.traces.Summary(ctx, a.kernel.DomainClock().Now())
	if err != nil {
		return vessel.ToolResult{}, err
	}
	return a.toolJSON(ctx, s, m.SpaceID, axis.T1OwnerCloud, map[string]any{"status": "ok", "vm_rss_kib": rss, "wal_dbs": dbs, "disk_free_gib": disks, "lens_summary": map[string]int{"total_traces": l.TotalTraces, "recent_signals_24h": l.RecentSignals24h, "active_lessons": l.ActiveLessons, "cooling_down_lessons": l.CoolingDownLessons, "audits_promoted": l.AuditsPromoted, "audits_rolled_back": l.AuditsRolledBack}})
}

func (a *application) checkToolRun(ctx context.Context, s vessel.TokenScope) error {
	run, err := a.kernel.GetRun(ctx, s.RunID)
	if err != nil {
		return err
	}
	if run.MatterID != s.MatterID || run.State != "running" || run.TaintEgressRank > axis.EgressRank(s.DestClearance) || s.WriterEpoch != 0 && run.WriterEpoch != s.WriterEpoch {
		return axis.ErrAccessDenied
	}
	return nil
}

func (a *application) envoyTools() map[string]vessel.MCPTool {
	tools := a.readTools()
	tools["blackboard.write"] = vessel.MCPTool{Description: "Write a summary or artifact note to the current matter", InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["summary","artifact"]},"summary":{"type":"string","maxLength":800}},"required":["kind","summary"],"additionalProperties":false}`), Call: a.writePiNote}
	tools["axis.spawn_run"] = vessel.MCPTool{Description: "Request one L2-gated S1 Codex task for this chat step in a registered repository", InputSchema: json.RawMessage(`{"type":"object","properties":{"repository":{"type":"string"},"task":{"type":"string"}},"required":["repository","task"],"additionalProperties":false}`), Call: a.spawnPiRun}
	return tools
}

func piToolAttempt(ctx context.Context, s vessel.TokenScope, text string) (chatAttempt, axis.PiChatAttempt, error) {
	j, ok := ctx.Value(chatAttemptKey{}).(chatAttempt)
	q := axis.PiChatAttempt{Run: s.RunID, Step: s.StepID, Lease: s.LeaseID, Matter: s.MatterID, Rank: axis.EgressRank(s.DestClearance)}
	if !ok || j.AdapterKind != "pi" || j.externalGroup || j.grant.Actor != axis.AuthenticatedIdentity("owner", "human") || j.grant.Epoch != s.GrantEpoch || j.ID != s.StepID || j.run != s.RunID || j.matter != s.MatterID || j.lease != s.LeaseID || s.Subject != "run:"+j.run || s.WriterEpoch != 1 {
		return j, q, axis.ErrAccessDenied
	}
	// Durable notes and task descriptions cannot replay retractable Strata text.
	j.evidence.mu.Lock()
	defer j.evidence.mu.Unlock()
	if len(j.evidence.refs) > 0 && !strings.Contains(j.Goal, text) {
		return j, q, axis.ErrAccessDenied
	}
	return j, q, nil
}
func (a *application) writePiNote(ctx context.Context, s vessel.TokenScope, args json.RawMessage) (vessel.ToolResult, error) {
	var in struct{ Kind, Summary string }
	if err := toolArgs(args, &in); err != nil {
		return vessel.ToolResult{}, err
	}
	j, q, err := piToolAttempt(ctx, s, in.Summary)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	ref := surfaceID("pi-note", s.StepID, in.Kind, in.Summary)
	err = a.kernel.WritePiNote(j.grant.Context(ctx), q, in.Kind, in.Summary, ref)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	return a.toolJSON(ctx, s, j.space, q.Rank, map[string]string{"ref_id": ref})
}
func (a *application) spawnPiRun(ctx context.Context, s vessel.TokenScope, args json.RawMessage) (vessel.ToolResult, error) {
	var in struct{ Repository, Task string }
	if err := toolArgs(args, &in); err != nil {
		return vessel.ToolResult{}, err
	}
	j, q, err := piToolAttempt(ctx, s, in.Task)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	repo, err := a.registeredRepo(in.Repository)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	if msg := j.inbound; msg != nil {
		if a.feishu == nil || a.feishu.subject(msg.SenderOpenID) != "owner" {
			return vessel.ToolResult{}, axis.ErrAccessDenied
		}
		_, err = a.cockpitDB.ExecContext(ctx, `INSERT INTO pi_gate_origins VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(parent) DO NOTHING`, j.run, msg.Tenant, msg.App, msg.ChatID, msg.MessageID, msg.ThreadKey, msg.SenderOpenID, j.space, j.rank, j.grant.Epoch)
		if err != nil {
			return vessel.ToolResult{}, err
		}
	}
	item, err := a.kernel.SpawnPiChild(j.grant.Context(ctx), q, repo, in.Task)
	if err != nil {
		return vessel.ToolResult{}, err
	}
	a.stream.Publish(web.StreamEvent{Type: "approval.pending", MatterID: j.matter, RunID: item.Run})
	a.stream.Publish(web.StreamEvent{Type: "approval.pending", MatterID: j.matter, RunID: j.run})
	if j.inbound != nil {
		if a.feishu == nil {
			return vessel.ToolResult{}, axis.ErrAccessDenied
		}
		if err = a.feishu.notifyPiChild(ctx, *j.inbound, j, item); err != nil {
			return vessel.ToolResult{}, err
		}
	}
	return a.toolJSON(ctx, s, j.space, q.Rank, map[string]string{"run_id": item.Run, "state": "waiting_gate", "approval_id": item.ID})
}
