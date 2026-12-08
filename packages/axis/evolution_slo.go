package axis

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// One completed canary run. Every wire field is required, including false and
// zero values, so absent telemetry cannot silently make a guardrail pass.
type SLOSample struct {
	RunID                      string    `json:"run_id"`
	FirstPass                  bool      `json:"first_pass"`
	LatencyMs                  float64   `json:"latency_ms"`
	TokenCost                  float64   `json:"token_cost"`
	SecurityOrRedactionFailure bool      `json:"security_or_redaction_failure"`
	CrashOrTimeout             bool      `json:"crash_or_timeout"`
	HumanRework                bool      `json:"human_rework"`
	ObservedAt                 time.Time `json:"observed_at"`
}

type DefaultSLOEvaluator struct{}

var _ SLOEvaluator = DefaultSLOEvaluator{}

// JSON's usual last-key-wins and null-to-zero rules are inappropriate for
// frozen exam criteria and observations. Require the exact field spelling.
func objectFields(raw []byte, required, optional string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("expected JSON object")
	}
	allowed := strings.Fields(required + " " + optional)
	fields := make(map[string]json.RawMessage, len(allowed))
	for d.More() {
		tok, err = d.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok || !slices.Contains(allowed, key) || fields[key] != nil {
			return nil, fmt.Errorf("unexpected or repeated field %q", key)
		}
		var v json.RawMessage
		if err = d.Decode(&v); err != nil {
			return nil, err
		}
		if string(v) == "null" {
			return nil, fmt.Errorf("null %s", key)
		}
		fields[key] = v
	}
	if _, err = d.Token(); err != nil {
		return nil, err
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON")
	}
	for _, key := range strings.Fields(required) {
		if fields[key] == nil {
			return nil, fmt.Errorf("missing %s", key)
		}
	}
	return fields, nil
}

func decodeContract(raw []byte, c *EvolutionContract) error {
	fields, err := objectFields(raw, "evolution_id ring space_id trigger_evidence hypothesis baseline_window baseline_metrics target_slo guardrail_slos observation_window_hours canary_ratio rollback_target_rev frozen_at", "hypothesis_hash")
	if err != nil {
		return err
	}
	if _, err = objectFields(fields["baseline_metrics"], "first_pass_rate median_latency_ms avg_token_cost", ""); err != nil {
		return err
	}
	if _, err = objectFields(fields["target_slo"], "metric op threshold min_sample_size", ""); err != nil {
		return err
	}
	var guards []json.RawMessage
	if err = json.Unmarshal(fields["guardrail_slos"], &guards); err != nil {
		return err
	}
	for _, g := range guards {
		if _, err = objectFields(g, "metric op threshold", "min_sample_size"); err != nil {
			return err
		}
	}
	if err = json.Unmarshal(raw, c); err != nil {
		return err
	}
	return c.Validate()
}

func (s SLOCondition) satisfied(actual float64) bool {
	switch s.Op {
	case ">=":
		return actual >= s.Threshold
	case "<=":
		return actual <= s.Threshold
	case "==":
		return actual == s.Threshold
	case ">":
		return actual > s.Threshold
	case "<":
		return actual < s.Threshold
	}
	return false
}

func (DefaultSLOEvaluator) Evaluate(clock DomainClock, raw json.RawMessage, events []StrategyEvent) (SLOVerdict, error) {
	var c EvolutionContract
	if err := decodeContract(raw, &c); err != nil {
		return "", err
	}
	if clock == nil || c.Ring != Ring2Declarative {
		return "", errors.New("Ring-2 evaluation requires a domain clock")
	}
	now := clock.Now()
	end := c.FrozenAt.Add(time.Duration(c.ObservationWindowHours) * time.Hour)
	seen := map[string]bool{}
	var samples []SLOSample
	for _, e := range events {
		if e.Kind != "slo.sample" {
			continue
		}
		if _, err := objectFields(e.Payload, "run_id first_pass latency_ms token_cost security_or_redaction_failure crash_or_timeout human_rework observed_at", ""); err != nil {
			return "", err
		}
		var s SLOSample
		if err := json.Unmarshal(e.Payload, &s); err != nil {
			return "", err
		}
		if strings.TrimSpace(s.RunID) == "" || s.ObservedAt.Before(c.FrozenAt) || s.ObservedAt.After(now) || !finite(s.LatencyMs) || s.LatencyMs < 0 || !finite(s.TokenCost) || s.TokenCost < 0 {
			return "", errors.New("invalid canary observation")
		}
		if s.ObservedAt.After(end) {
			continue
		}
		if seen[s.RunID] {
			return "", fmt.Errorf("repeated canary run %q", s.RunID)
		}
		seen[s.RunID] = true
		samples = append(samples, s)
	}
	metrics := ObservedMetrics(samples)
	if c.BaselineMetrics.AvgTokenCost > 0 {
		metrics["avg_token_cost_ratio_vs_baseline"] = metrics["avg_token_cost"] / c.BaselineMetrics.AvgTokenCost
	}
	for _, g := range c.GuardrailSLOs {
		if !finite(metrics[g.Metric]) {
			return "", errors.New("non-finite derived guardrail metric")
		}
		if len(samples) > 0 && !g.satisfied(metrics[g.Metric]) {
			return SLORolledBack, nil
		}
	}
	if now.Before(end) {
		return "", ErrObservationWindowOpen
	}
	if len(samples) < c.TargetSLO.MinSampleSize {
		return SLOInconclusive, nil
	}
	if !finite(metrics[c.TargetSLO.Metric]) {
		return "", errors.New("non-finite derived target metric")
	}
	if c.TargetSLO.satisfied(metrics[c.TargetSLO.Metric]) {
		return SLOPromoted, nil
	}
	return SLORolledBack, nil
}

func ObservedMetrics(samples []SLOSample) map[string]float64 {
	// Fix reduction order for bit-identical replay of reordered events.
	samples = slices.Clone(samples)
	slices.SortFunc(samples, func(a, b SLOSample) int { return strings.Compare(a.RunID, b.RunID) })
	metrics := map[string]float64{}
	latency := make([]float64, 0, len(samples))
	for i, s := range samples {
		if s.FirstPass {
			metrics["first_pass_rate"]++
		}
		if s.CrashOrTimeout {
			metrics["crash_or_timeout_rate"]++
		}
		if s.HumanRework {
			metrics["human_rework_rate"]++
		}
		if s.SecurityOrRedactionFailure {
			metrics["security_or_redaction_failures"]++
		}
		metrics["avg_token_cost"] += (s.TokenCost - metrics["avg_token_cost"]) / float64(i+1)
		latency = append(latency, s.LatencyMs)
	}
	n := len(samples)
	if n > 0 {
		for _, m := range []string{"first_pass_rate", "crash_or_timeout_rate", "human_rework_rate"} {
			metrics[m] /= float64(n)
		}
		slices.Sort(latency)
		low, high := latency[(n-1)/2], latency[n/2]
		metrics["median_latency_ms"] = low + (high-low)/2
	}
	return metrics
}
