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
	StepID                     string    `json:"step_id,omitempty"`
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
	if err := decodeContractFields(raw, c); err != nil {
		return err
	}
	return c.Validate()
}

// DecodeEvolutionProposal validates original wire fields before Go can
// substitute zero values. Axis stamps and validates the complete contract.
func DecodeEvolutionProposal(raw json.RawMessage) (EvolutionContract, error) {
	var c EvolutionContract
	err := decodeContractFields(raw, &c)
	if err == nil && !c.FrozenAt.IsZero() {
		err = errors.New("freeze timestamp belongs to Axis")
	}
	return c, err
}

func decodeContractFields(raw []byte, c *EvolutionContract) error {
	fields, err := objectFields(raw, "evolution_id ring space_id trigger_evidence hypothesis baseline_window baseline_metrics target_slo guardrail_slos observation_window_hours canary_ratio rollback_target_rev", "hypothesis_hash frozen_at")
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
	return json.Unmarshal(raw, c)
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
	seen := map[[2]string]bool{}
	var samples []SLOSample
	for _, e := range events {
		if e.Kind != "slo.sample" {
			continue
		}
		if _, err := objectFields(e.Payload, "run_id first_pass latency_ms token_cost security_or_redaction_failure crash_or_timeout human_rework observed_at", "step_id"); err != nil {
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
		key := [2]string{s.RunID, s.StepID}
		if seen[key] {
			return "", fmt.Errorf("repeated canary run %q", s.RunID)
		}
		seen[key] = true
		samples = append(samples, s)
	}
	metrics := contractMetrics(c, samples)
	breached, err := guardrailBreach(c, metrics, len(samples))
	if err != nil {
		return "", err
	}
	if breached {
		return SLORolledBack, nil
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
	slices.SortFunc(samples, func(a, b SLOSample) int {
		if a.RunID != b.RunID {
			return strings.Compare(a.RunID, b.RunID)
		}
		return strings.Compare(a.StepID, b.StepID)
	})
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

// DecodeCanaryProxy checks key presence on the original Lens payload. Identity,
// timestamp, security veto and delayed rework come from the surrounding ledger.
func DecodeCanaryProxy(raw json.RawMessage) (SLOSample, error) {
	var s SLOSample
	_, err := objectFields(raw, "first_pass latency_ms token_cost crash_or_timeout", "security_or_redaction_failure")
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if !finite(s.LatencyMs) || !finite(s.TokenCost) || s.TokenCost < 0 || s.LatencyMs < 0 {
		return s, errors.New("invalid measured latency or cost")
	}
	return s, nil
}

func contractMetrics(c EvolutionContract, samples []SLOSample) map[string]float64 {
	metrics := ObservedMetrics(samples)
	if c.BaselineMetrics.AvgTokenCost > 0 {
		metrics["avg_token_cost_ratio_vs_baseline"] = metrics["avg_token_cost"] / c.BaselineMetrics.AvgTokenCost
	}
	return metrics
}

// CheckCanaryGuardrails uses the same frozen conditions as final evaluation
// at each durable signal boundary during crash replay.
func CheckCanaryGuardrails(c EvolutionContract, samples []SLOSample) (bool, error) {
	return guardrailBreach(c, contractMetrics(c, samples), len(samples))
}
func guardrailBreach(c EvolutionContract, metrics map[string]float64, count int) (bool, error) {
	for _, g := range c.GuardrailSLOs {
		if !finite(metrics[g.Metric]) {
			return false, errors.New("non-finite derived guardrail metric")
		}
		if count > 0 && !g.satisfied(metrics[g.Metric]) {
			return true, nil
		}
	}
	return false, nil
}
