package lens

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

const lastEvolutionTimestamp = "9999-12-31T23:59:59.999999999Z"

type RouteHealth struct {
	ModelRoute, Reason          string
	Tripped                     bool
	FailureRate                 float64
	SampleCount, SecurityVetoes int
	CooldownUntil               time.Time
}

// Proxy observations may contain additional adapter-specific fields. Inspect
// explicit outcome fields only; free-form trace detail is never a failure flag.
type proxyObservation struct {
	FirstPass  bool                             `json:"first_pass"`
	LatencyMs  *float64                         `json:"latency_ms"`
	TokenCost  *float64                         `json:"token_cost"`
	TokenUsage *struct{ Input, Output float64 } `json:"token_usage"`
}

func proxyFailed(raw []byte) (bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return false, err
	}
	for _, key := range []string{"crash_or_timeout", "crash", "timeout", "rate_limited", "error"} {
		v := fields[key]
		switch string(v) {
		case "", "false", "null", "0", `""`:
			continue
		case "true", "1":
			return true, nil
		}
		var detail string
		if err := json.Unmarshal(v, &detail); err != nil {
			return true, nil // A structured or unrecognized failure detail trips conservatively.
		}
		if detail != "" && detail != "false" {
			return true, nil
		}
	}
	for _, key := range []string{"status", "outcome", "error_kind"} {
		switch string(fields[key]) {
		case `"crash"`, `"timeout"`, `"rate_limited"`, `"error"`:
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) CheckRouteHealth(ctx context.Context, modelRoute string, now time.Time, window time.Duration, errorRateThreshold float64, minSamples int) (RouteHealth, error) {
	if modelRoute == "" || !validEvolutionTime(now) || window <= 0 || math.IsNaN(errorRateThreshold) || errorRateThreshold < 0 || errorRateThreshold > 1 || minSamples < 1 {
		return RouteHealth{}, errors.New("invalid route health query")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RouteHealth{}, err
	}
	defer tx.Rollback()
	h := RouteHealth{ModelRoute: modelRoute}
	var trippedAt, until, reason string
	err = tx.QueryRowContext(ctx, "SELECT tripped_at,cooldown_until,reason FROM route_breakers WHERE model_route=?", modelRoute).Scan(&trippedAt, &until, &reason)
	switch {
	case err == nil:
		deadline, err := time.Parse(evolutionTimestamp, until)
		if err != nil {
			return h, err
		}
		if now.Before(deadline) {
			h.Tripped, h.CooldownUntil, h.Reason = true, deadline, reason
			return h, nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return h, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT security_veto OR coalesce(json_extract(proxy_signals_json,'$.security_or_redaction_failure')=1,0),proxy_signals_json FROM step_signals WHERE model_route=? AND step_signal_id IS NULL AND recorded_at>? AND recorded_at BETWEEN ? AND ?`, modelRoute, trippedAt, now.Add(-window).UTC().Format(evolutionTimestamp), now.UTC().Format(evolutionTimestamp))
	if err != nil {
		return RouteHealth{}, err
	}
	defer rows.Close()
	failures := 0
	for rows.Next() {
		var veto bool
		var proxy []byte
		if err := rows.Scan(&veto, &proxy); err != nil {
			return RouteHealth{}, err
		}
		h.SampleCount++
		if veto {
			h.SecurityVetoes++
		}
		failed, err := proxyFailed(proxy)
		if err != nil {
			return RouteHealth{}, err
		}
		if failed {
			failures++
		}
	}
	if err := rows.Err(); err != nil {
		return RouteHealth{}, err
	}
	if h.SampleCount != 0 {
		h.FailureRate = float64(failures) / float64(h.SampleCount)
	}
	switch {
	case h.SecurityVetoes > 0:
		h.Reason = "security_veto"
	case h.SampleCount >= minSamples && h.FailureRate >= errorRateThreshold:
		h.Reason = "failure_rate"
	}
	if h.Reason != "" {
		h.Tripped = true
		h.CooldownUntil = now.Add(5 * time.Minute)
		_, err = tx.ExecContext(ctx, `INSERT INTO route_breakers VALUES(?,?,?,?)
          ON CONFLICT(model_route) DO UPDATE SET tripped_at=excluded.tripped_at,cooldown_until=excluded.cooldown_until,reason=excluded.reason`,
			modelRoute, now.UTC().Format(evolutionTimestamp), h.CooldownUntil.UTC().Format(evolutionTimestamp), h.Reason)
		if err != nil {
			return h, err
		}
		return h, tx.Commit()
	}
	return h, nil
}

type EvidenceCluster struct {
	ContextBucket, ModelRoute                                        string
	SampleCount, SecurityVetoes                                      int
	FirstPassRate, AvgLatencyMs, AvgTokenCost, ReworkRate, PainScore float64
	EvidenceSignalIDs, RunIDs                                        []string
}

type evidenceGroup struct {
	EvidenceCluster
	passes, failures, reworked, latencies, costs int
	runs                                         map[string]bool
}

func (g *evidenceGroup) addProxy(id, run string, veto bool, raw []byte) error {
	var p proxyObservation
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	failed, err := proxyFailed(raw)
	if err != nil {
		return err
	}
	if failed {
		g.failures++
	}
	if p.FirstPass {
		g.passes++
	}
	if veto {
		g.SecurityVetoes++
	}
	if p.TokenCost == nil && p.TokenUsage != nil {
		if p.TokenUsage.Input < 0 || p.TokenUsage.Output < 0 {
			return errors.New("negative proxy token usage")
		}
		total := p.TokenUsage.Input + p.TokenUsage.Output
		p.TokenCost = &total
	}
	if p.LatencyMs != nil {
		if *p.LatencyMs < 0 {
			return errors.New("negative proxy latency")
		}
		g.latencies++
		g.AvgLatencyMs += (*p.LatencyMs - g.AvgLatencyMs) / float64(g.latencies)
	}
	if p.TokenCost != nil {
		if *p.TokenCost < 0 || math.IsInf(*p.TokenCost, 0) {
			return errors.New("invalid proxy token cost")
		}
		g.costs++
		g.AvgTokenCost += (*p.TokenCost - g.AvgTokenCost) / float64(g.costs)
	}
	if !g.runs[run] {
		g.runs[run] = true
		g.RunIDs = append(g.RunIDs, run)
	}
	g.EvidenceSignalIDs = append(g.EvidenceSignalIDs, id)
	g.SampleCount++
	return nil
}

// MineEvidence counts each originating step once, even if it received several
// corrections. Pain is the sum of miss, failure and rework rates plus twice
// the security veto rate. Rates are per proxy observation.
func (s *Store) MineEvidence(ctx context.Context, since time.Time, limit int) ([]EvidenceCluster, error) {
	return s.mineEvidence(ctx, since, time.Time{}, limit)
}

func (s *Store) mineEvidence(ctx context.Context, since, until time.Time, limit int) ([]EvidenceCluster, error) {
	if limit < 1 || (!since.IsZero() && !validEvolutionTime(since)) {
		return nil, errors.New("invalid evidence query")
	}
	cutoff := lastEvolutionTimestamp
	if !until.IsZero() {
		cutoff = until.UTC().Format(evolutionTimestamp)
	}
	// Shift only the whole seconds of the fixed-width UTC timestamp, keeping
	// the exact fractional part at the inclusive 24-hour boundary.
	rows, err := s.db.QueryContext(ctx, `SELECT p.context_bucket,p.model_route,p.signal_id,p.run_id,p.security_veto,p.proxy_signals_json,r.signal_id
 FROM step_signals p LEFT JOIN step_signals r ON r.step_signal_id=p.signal_id AND r.rework_delay_sec<=86400
 AND r.recorded_at BETWEEN p.recorded_at AND (strftime('%Y-%m-%dT%H:%M:%S',substr(p.recorded_at,1,19),'+1 day')||substr(p.recorded_at,20))
 AND r.recorded_at<=?
 WHERE p.step_signal_id IS NULL AND p.recorded_at BETWEEN ? AND ?
 ORDER BY p.context_bucket,p.model_route,p.signal_id,r.signal_id`, cutoff, since.UTC().Format(evolutionTimestamp), cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []EvidenceCluster
	var group *evidenceGroup
	var lastID string
	finish := func() {
		if group == nil {
			return
		}
		n := float64(group.SampleCount)
		group.FirstPassRate = float64(group.passes) / n
		group.ReworkRate = float64(group.reworked) / n
		group.PainScore = 1 - group.FirstPassRate + group.ReworkRate + float64(group.failures+2*group.SecurityVetoes)/n
		result = append(result, group.EvidenceCluster)
	}
	for rows.Next() {
		var bucket, route, id, run string
		var veto bool
		var raw []byte
		var rework sql.NullString
		if err := rows.Scan(&bucket, &route, &id, &run, &veto, &raw, &rework); err != nil {
			return nil, err
		}
		if group == nil || group.ContextBucket != bucket || group.ModelRoute != route {
			finish()
			group = &evidenceGroup{EvidenceCluster: EvidenceCluster{ContextBucket: bucket, ModelRoute: route}, runs: map[string]bool{}}
		}
		if id != lastID {
			if err := group.addProxy(id, run, veto, raw); err != nil {
				return nil, err
			}
			if rework.Valid {
				group.reworked++
			}
			lastID = id
		}
		if rework.Valid {
			group.EvidenceSignalIDs = append(group.EvidenceSignalIDs, rework.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	finish()
	slices.SortStableFunc(result, func(a, b EvidenceCluster) int {
		if a.PainScore > b.PainScore {
			return -1
		}
		if a.PainScore < b.PainScore {
			return 1
		}
		if cmp := strings.Compare(a.ContextBucket, b.ContextBucket); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ModelRoute, b.ModelRoute)
	})
	return result[:min(limit, len(result))], nil
}
