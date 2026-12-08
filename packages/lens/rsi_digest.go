package lens

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	AuditRing2                 = "ring2_declarative"
	AuditRing1                 = "ring1_adapter"
	AuditRing0                 = "ring0_kernel"
	AuditPending LessonVerdict = "PENDING_APPROVAL"
)

type EvolutionAudit struct {
	EvolutionID, MatterID, SpaceID, Ring                       string
	Verdict                                                    LessonVerdict
	Hypothesis, HypothesisHash                                 string
	TriggerEvidence                                            []string
	DiffSummary, RollbackTargetRev, GateSummary, VerdictReason string
	BaselineJSON, ObservedJSON, TargetJSON                     json.RawMessage
	AuditPath, RollbackCommand                                 string
	// Trusted audit publisher supplies an already-cleared summary and a link
	// from its configured independent Forge origin for Ring-0.
	ClearedSummary, ForgeURL string
	CreatedAt                time.Time
}

var safeEvolutionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,63}$`)

func (a EvolutionAudit) Validate() error {
	if !safeEvolutionID.MatchString(a.EvolutionID) || strings.TrimSpace(a.MatterID) == "" || strings.TrimSpace(a.SpaceID) == "" || !validEvolutionTime(a.CreatedAt) {
		return errors.New("invalid audit identity or timestamp")
	}
	if a.Ring == AuditRing0 {
		u, err := url.Parse(a.ForgeURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(a.ForgeURL, "<>\\ \t\r\n") || strings.TrimSpace(a.ClearedSummary) == "" {
			return errors.New("Ring-0 requires a cleared summary and independent HTTPS Forge link")
		}
		switch a.Verdict {
		case AuditPending, LessonPromoted, LessonRolledBack, LessonInconclusive:
		default:
			return errors.New("invalid independent Forge verdict")
		}
		return nil
	}
	if a.Ring != AuditRing1 && a.Ring != AuditRing2 {
		return errors.New("invalid audit ring")
	}
	switch a.Verdict {
	case LessonPromoted, LessonRolledBack, LessonInconclusive:
	default:
		return errors.New("invalid audit verdict")
	}
	for _, v := range []string{a.Hypothesis, a.HypothesisHash, a.RollbackTargetRev, a.GateSummary, a.DiffSummary, a.VerdictReason, a.RollbackCommand} {
		if strings.TrimSpace(v) == "" {
			return errors.New("missing audit evidence, rationale or rollback details")
		}
	}
	if len(a.TriggerEvidence) == 0 {
		return errors.New("audit requires trace evidence")
	}
	for _, v := range a.TriggerEvidence {
		if strings.TrimSpace(v) == "" {
			return errors.New("empty audit evidence")
		}
	}
	_, err := a.metricColumns()
	return err
}

const auditColumns = `evolution_id,matter_id,space_id,ring,verdict,hypothesis,hypothesis_hash,diff_summary,rollback_target_rev,gate_summary,
 baseline_json,observed_json,target_json,audit_path,forge_url,created_at,evidence_json,verdict_reason,rollback_command,cleared_summary`

// ClaimPilotID binds the global audit ID before Axis freezes a Ring-2 contract.
// A retry for the same matter can resume after an interrupted freeze. An existing
// audit published through any other surface owns its ID permanently.
func (s *Store) ClaimPilotID(ctx context.Context, id, matter, space string, freeze func() error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var claimed string
	err = tx.QueryRowContext(ctx, `INSERT INTO pilot_audit_claims(evolution_id,matter_id,space_id)
		SELECT ?1,?2,?3 WHERE NOT EXISTS(SELECT 1 FROM evolution_audits WHERE evolution_id=?1)
		  OR EXISTS(SELECT 1 FROM pilot_audit_claims WHERE evolution_id=?1 AND matter_id=?2 AND space_id=?3)
		ON CONFLICT(evolution_id) DO UPDATE SET matter_id=excluded.matter_id
		WHERE pilot_audit_claims.matter_id=excluded.matter_id AND pilot_audit_claims.space_id=excluded.space_id
		RETURNING evolution_id`, id, matter, space).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("evolution ID is already assigned")
	}
	if err != nil {
		return err
	}
	// Release this claim if the authoritative kernel rejects the binding.
	if freeze != nil {
		if err := freeze(); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) RecordEvolutionAudit(ctx context.Context, a EvolutionAudit) error {
	return s.recordEvolutionAudit(ctx, a, false)
}

func (s *Store) recordEvolutionAudit(ctx context.Context, a EvolutionAudit, pilot bool) error {
	if err := a.Validate(); err != nil {
		return err
	}
	if a.Ring == AuditRing0 {
		// Store only the public projection of an independent approval request.
		a = EvolutionAudit{EvolutionID: a.EvolutionID, MatterID: a.MatterID, SpaceID: a.SpaceID, Ring: a.Ring, Verdict: a.Verdict, CreatedAt: a.CreatedAt,
			AuditPath: a.AuditPath, ClearedSummary: a.ClearedSummary, ForgeURL: a.ForgeURL, BaselineJSON: json.RawMessage("{}"), ObservedJSON: json.RawMessage("{}"), TargetJSON: json.RawMessage("{}")}
	}
	evidence, err := json.Marshal(a.TriggerEvidence)
	if err != nil {
		return err
	}
	// A trusted terminal Forge receipt resolves the matching pending request.
	// Keep all terminal audit records immutable, including on stale delivery.
	result, err := s.db.ExecContext(ctx, `INSERT INTO evolution_audits(`+auditColumns+`) SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?
	WHERE NOT EXISTS(SELECT 1 FROM pilot_audit_claims WHERE evolution_id=?1)
	   OR (?21 AND EXISTS(SELECT 1 FROM pilot_audit_claims WHERE evolution_id=?1 AND matter_id=?2 AND space_id=?3))
	ON CONFLICT(evolution_id) DO UPDATE SET verdict=excluded.verdict,cleared_summary=excluded.cleared_summary,
	forge_url=excluded.forge_url,created_at=excluded.created_at,audit_path=coalesce(nullif(excluded.audit_path,''),evolution_audits.audit_path)
	WHERE evolution_audits.ring='ring0_kernel' AND excluded.ring=evolution_audits.ring
	AND evolution_audits.verdict='PENDING_APPROVAL' AND excluded.verdict!='PENDING_APPROVAL'
	AND evolution_audits.matter_id=excluded.matter_id AND evolution_audits.space_id=excluded.space_id
	AND evolution_audits.created_at<=excluded.created_at`,
		a.EvolutionID, a.MatterID, a.SpaceID, a.Ring, a.Verdict, a.Hypothesis, a.HypothesisHash, a.DiffSummary, a.RollbackTargetRev, a.GateSummary, string(a.BaselineJSON), string(a.ObservedJSON), string(a.TargetJSON),
		a.AuditPath, a.ForgeURL, a.CreatedAt.UTC().Format(evolutionTimestamp), string(evidence), a.VerdictReason, a.RollbackCommand, a.ClearedSummary, pilot)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return errors.New("conflicting evolution audit")
	}
	return err
}

func (s *Store) ListEvolutionAudits(ctx context.Context, spaceID string, limit int) ([]EvolutionAudit, error) {
	if limit <= 0 {
		return nil, errors.New("positive audit limit required")
	}
	return s.queryAudits(ctx, spaceID, "", lastEvolutionTimestamp, limit)
}

func (s *Store) queryAudits(ctx context.Context, space, start, end string, limit int) ([]EvolutionAudit, error) {
	if strings.TrimSpace(space) == "" {
		return nil, errors.New("space required")
	}
	// Use the time of the latest receipt for the digest while keeping both audit records.
	rows, err := s.db.QueryContext(ctx, `SELECT a.evolution_id,a.matter_id,a.space_id,a.ring,
 CASE WHEN r.evolution_id IS NULL THEN a.verdict ELSE 'ROLLED_BACK' END,
 a.hypothesis,a.hypothesis_hash,a.diff_summary,a.rollback_target_rev,a.gate_summary,a.baseline_json,a.observed_json,a.target_json,
 coalesce(r.audit_path,a.audit_path),a.forge_url,coalesce(r.created_at,a.created_at),a.evidence_json,
 coalesce(r.verdict_reason,a.verdict_reason),a.rollback_command,a.cleared_summary
 FROM evolution_audits a LEFT JOIN pilot_rollbacks r USING(evolution_id)
 WHERE a.space_id=? AND coalesce(r.created_at,a.created_at) BETWEEN ? AND ?
 ORDER BY coalesce(r.created_at,a.created_at) DESC,a.evolution_id LIMIT ?`, space, start, end, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var audits []EvolutionAudit
	for rows.Next() {
		var a EvolutionAudit
		var at, evidence string
		var baseline, observed, target []byte
		if err := rows.Scan(&a.EvolutionID, &a.MatterID, &a.SpaceID, &a.Ring, &a.Verdict, &a.Hypothesis, &a.HypothesisHash, &a.DiffSummary, &a.RollbackTargetRev, &a.GateSummary,
			&baseline, &observed, &target, &a.AuditPath, &a.ForgeURL, &at, &evidence, &a.VerdictReason, &a.RollbackCommand, &a.ClearedSummary); err != nil {
			return nil, err
		}
		a.BaselineJSON = baseline
		a.ObservedJSON = observed
		a.TargetJSON = target
		if a.CreatedAt, err = time.Parse(evolutionTimestamp, at); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(evidence), &a.TriggerEvidence); err != nil {
			return nil, err
		}
		audits = append(audits, a)
	}
	return audits, rows.Err()
}

func (s *Store) ListLessons(ctx context.Context, limit int) ([]EvolutionLesson, error) {
	if limit < 1 {
		return nil, errors.New("positive lesson limit required")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT lesson_id,hypothesis_hash,ring,verdict,summary,cooldown_until,created_at FROM evolution_lessons ORDER BY created_at DESC,lesson_id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lessons []EvolutionLesson
	for rows.Next() {
		var l EvolutionLesson
		var until sql.NullString
		var at string
		if err := rows.Scan(&l.LessonID, &l.HypothesisHash, &l.Ring, &l.Verdict, &l.Summary, &until, &at); err != nil {
			return nil, err
		}
		if l.CreatedAt, err = time.Parse(evolutionTimestamp, at); err != nil {
			return nil, err
		}
		if until.Valid {
			if l.CooldownUntil, err = time.Parse(evolutionTimestamp, until.String); err != nil {
				return nil, err
			}
		}
		lessons = append(lessons, l)
	}
	return lessons, rows.Err()
}

// Keep free text literal, including pipes in Markdown table cells.
func markdownText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("\\", "\\\\", "|", "\\|", "*", "\\*", "_", "\\_", "`", "\\`", "[", "\\[", "]", "\\]").Replace(html.EscapeString(s))
}

func (a EvolutionAudit) metricColumns() ([]map[string]json.RawMessage, error) {
	// Accept either a metric-to-value target map or the frozen target condition.
	columns := make([]map[string]json.RawMessage, 3)
	for i, raw := range []json.RawMessage{a.BaselineJSON, a.ObservedJSON, a.TargetJSON} {
		if err := json.Unmarshal(raw, &columns[i]); err != nil {
			return nil, err
		}
		if columns[i] == nil {
			return nil, errors.New("audit metrics must be JSON objects")
		}
		if i == 2 && columns[i]["metric"] != nil {
			var target struct {
				Metric, Op string
				Threshold  *float64
				Minimum    int `json:"min_sample_size"`
			}
			if err := json.Unmarshal(raw, &target); err != nil || target.Metric == "" || target.Threshold == nil || !slices.Contains([]string{">=", "<=", "==", ">", "<"}, target.Op) || target.Minimum < 0 {
				return nil, errors.New("invalid audit target condition")
			}
			value := fmt.Sprintf("%s %g", target.Op, *target.Threshold)
			if target.Minimum > 0 {
				value += fmt.Sprintf(" (n ≥ %d)", target.Minimum)
			}
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			columns[i] = map[string]json.RawMessage{target.Metric: encoded}
		}
	}
	return columns, nil
}

func metricTable(a EvolutionAudit) (string, error) {
	columns, err := a.metricColumns()
	if err != nil {
		return "", err
	}
	keys := map[string]bool{}
	for _, column := range columns {
		for key := range column {
			keys[key] = true
		}
	}
	var names []string
	for k := range keys {
		names = append(names, k)
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString("| 指标 | 考前基线 | 灰度实测 | 目标 SLO |\n|---|---:|---:|---:|\n")
	for _, name := range names {
		fmt.Fprintf(&b, "| %s ", markdownText(name))
		for _, c := range columns {
			v := "—"
			if raw, ok := c[name]; ok {
				var str string
				if json.Unmarshal(raw, &str) == nil {
					v = str
				} else {
					var compact bytes.Buffer
					if err := json.Compact(&compact, raw); err != nil {
						return "", err
					}
					v = compact.String()
				}
			}
			fmt.Fprintf(&b, "| %s ", markdownText(v))
		}
		b.WriteString("|\n")
	}
	return b.String(), nil
}

var auditHeadings = [6]string{"触发痛点与 Trace 证据", "环级、变更摘要与版本锚点", "确定性门禁回执与正交审计结论", "考前基线 vs 灰度实测 vs 目标 SLO 量化对照表", "系统自主裁决结论与判定依据", "一键回滚或人工审批入口"}

func renderAudit(a EvolutionAudit) (string, error) {
	var sections [6]string
	if a.Ring == AuditRing0 {
		sections[0] = markdownText(a.ClearedSummary)
		sections[5] = "[在独立 Forge 查看审批](<" + a.ForgeURL + ">)"
	} else {
		refs := make([]string, len(a.TriggerEvidence))
		for i, ref := range a.TriggerEvidence {
			refs[i] = "- " + markdownText(ref)
		}
		sections[0] = markdownText(a.Hypothesis) + "\n\n" + strings.Join(refs, "\n")
		sections[1] = markdownText(a.Ring) + " · " + markdownText(a.DiffSummary) + "\n\n回滚版本 " + markdownText(a.RollbackTargetRev)
		sections[2] = markdownText(a.GateSummary)
		table, err := metricTable(a)
		if err != nil {
			return "", err
		}
		sections[3] = table
		sections[4] = string(a.Verdict) + " · " + markdownText(a.VerdictReason)
		sections[5] = "回滚至 " + markdownText(a.RollbackTargetRev) + "\n\n    " + strings.ReplaceAll(strings.TrimSpace(a.RollbackCommand), "\n", "\n    ")
	}
	var b strings.Builder
	if a.Ring == AuditRing0 {
		b.WriteString("# Ring-0 审批\n")
	} else {
		fmt.Fprintf(&b, "# %s\n", a.EvolutionID)
	}
	for i, h := range auditHeadings {
		fmt.Fprintf(&b, "\n## %d. %s\n\n%s\n", i+1, h, sections[i])
	}
	return b.String(), nil
}

func WriteEvolutionAuditMarkdown(dir string, a EvolutionAudit) (string, error) {
	if err := a.Validate(); err != nil {
		return "", err
	}
	body, err := renderAudit(a)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, a.EvolutionID+".md")
	f, err := os.CreateTemp(dir, ".evolution-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(body)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err = errors.Join(writeErr, f.Close()); err != nil {
		return "", err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	d, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	return path, errors.Join(d.Sync(), d.Close())
}

// AuditDigestItem contains only the text delivered to the space. For Ring-0
// the trusted publisher's cleared text and Forge URL are the entire payload.
type AuditDigestItem struct {
	EvolutionID   string `json:"evolution_id,omitempty"`
	Summary       string `json:"summary"`
	VerdictReason string `json:"verdict_reason,omitempty"`
	ForgeURL      string `json:"forge_url,omitempty"`
}

func (item AuditDigestItem) markdown() string {
	if item.ForgeURL != "" {
		return markdownText(item.Summary) + " · [独立 Forge](<" + item.ForgeURL + ">)"
	}
	return item.EvolutionID + " · " + markdownText(item.Summary) + " · " + markdownText(item.VerdictReason)
}

type DailyDigest struct {
	SpaceID, Date, Markdown            string
	Promoted, RolledBack, Inconclusive []AuditDigestItem
	Ring0Pending                       []AuditDigestItem
}

func (s *Store) BuildDailyDigest(ctx context.Context, spaceID string, day time.Time) (DailyDigest, error) {
	if !validEvolutionTime(day) {
		return DailyDigest{}, errors.New("invalid digest date")
	}
	start := day.UTC().Truncate(24 * time.Hour)
	// Full UTC day, including the final nanosecond; avoid a pagination ceiling.
	audits, err := s.queryAudits(ctx, spaceID, start.Format(evolutionTimestamp), start.AddDate(0, 0, 1).Add(-time.Nanosecond).Format(evolutionTimestamp), -1)
	if err != nil {
		return DailyDigest{}, err
	}
	d := DailyDigest{SpaceID: spaceID, Date: start.Format("2006-01-02")}
	for _, a := range audits {
		item := AuditDigestItem{EvolutionID: a.EvolutionID, Summary: a.Hypothesis, VerdictReason: a.VerdictReason}
		if a.Ring == AuditRing0 {
			item = AuditDigestItem{Summary: a.ClearedSummary, ForgeURL: a.ForgeURL}
		}
		switch a.Verdict {
		case LessonPromoted:
			d.Promoted = append(d.Promoted, item)
		case LessonRolledBack:
			d.RolledBack = append(d.RolledBack, item)
		case LessonInconclusive:
			d.Inconclusive = append(d.Inconclusive, item)
		case AuditPending:
			d.Ring0Pending = append(d.Ring0Pending, item)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 进化审计日报 · %s · %s\n", markdownText(spaceID), d.Date)
	for _, g := range []struct {
		heading string
		items   []AuditDigestItem
	}{{"已晋级", d.Promoted}, {"回滚告警", d.RolledBack}, {"样本不足", d.Inconclusive}, {"Ring-0 待审批", d.Ring0Pending}} {
		fmt.Fprintf(&b, "\n## %s (%d)\n\n", g.heading, len(g.items))
		for _, a := range g.items {
			fmt.Fprintf(&b, "- %s\n", a.markdown())
		}
	}
	d.Markdown = b.String()
	return d, nil
}

type LensSummary struct {
	TotalTraces, RecentSignals24h, ActiveLessons, CoolingDownLessons, AuditsPromoted, AuditsRolledBack int
	RouteBuckets                                                                                       []EvidenceCluster
}

// ActiveLessons counts current lessons outside cooldown. Signals include both
// raw proxy and delayed feedback rows; the route buckets count observations.
func (s *Store) Summary(ctx context.Context, now time.Time) (LensSummary, error) {
	if !validEvolutionTime(now) {
		return LensSummary{}, errors.New("invalid summary time")
	}
	var out LensSummary
	since := now.Add(-24 * time.Hour)
	at := now.UTC().Format(evolutionTimestamp)
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM traces),
 (SELECT count(*) FROM step_signals WHERE recorded_at BETWEEN ?1 AND ?2),
 (SELECT count(*) FROM evolution_lessons WHERE created_at<=?2 AND (cooldown_until IS NULL OR cooldown_until<=?2)),
 (SELECT count(*) FROM evolution_lessons WHERE created_at<=?2 AND cooldown_until>?2),
 (SELECT count(*) FROM evolution_audits WHERE created_at<=?2 AND verdict='PROMOTED' AND evolution_id NOT IN (SELECT evolution_id FROM pilot_rollbacks WHERE created_at<=?2)),
 (SELECT count(*) FROM evolution_audits WHERE created_at<=?2 AND verdict='ROLLED_BACK')+(SELECT count(*) FROM pilot_rollbacks WHERE created_at<=?2)`, since.UTC().Format(evolutionTimestamp), at).
		Scan(&out.TotalTraces, &out.RecentSignals24h, &out.ActiveLessons, &out.CoolingDownLessons, &out.AuditsPromoted, &out.AuditsRolledBack)
	if err != nil {
		return LensSummary{}, err
	}
	out.RouteBuckets, err = s.mineEvidence(ctx, since, now, 10)
	return out, err
}

// A human rollback is a later receipt for an already promoted pilot. The
// original Markdown and the controller's immutable promotion journal survive.
func (s *Store) ProjectPilotAudit(ctx context.Context, a EvolutionAudit) error {
	if a.Ring != AuditRing2 {
		return errors.New("expected Ring-2 audit")
	}
	if err := a.Validate(); err != nil {
		return err
	}
	var previous LessonVerdict
	var matter, space, hash, path string
	err := s.db.QueryRowContext(ctx, "SELECT verdict,matter_id,space_id,hypothesis_hash,audit_path FROM evolution_audits WHERE evolution_id=? AND ring=?", a.EvolutionID, a.Ring).Scan(&previous, &matter, &space, &hash, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return s.recordEvolutionAudit(ctx, a, true)
	}
	if err != nil {
		return err
	}
	if a.MatterID != matter || a.SpaceID != space || a.HypothesisHash != hash {
		return errors.New("pilot audit identity conflict")
	}
	if previous == a.Verdict && path == a.AuditPath {
		return nil
	}
	if previous != LessonPromoted || a.Verdict != LessonRolledBack {
		return errors.New("conflicting pilot outcome")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO pilot_rollbacks(evolution_id,verdict_reason,audit_path,created_at) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, a.EvolutionID, a.VerdictReason, a.AuditPath, a.CreatedAt.UTC().Format(evolutionTimestamp))
	if err != nil {
		return err
	}
	var matches bool
	err = s.db.QueryRowContext(ctx, "SELECT verdict_reason=? AND audit_path=? AND created_at=? FROM pilot_rollbacks WHERE evolution_id=?", a.VerdictReason, a.AuditPath, a.CreatedAt.UTC().Format(evolutionTimestamp), a.EvolutionID).Scan(&matches)
	if err == nil && !matches {
		return errors.New("conflicting rollback receipt")
	}
	return err
}
