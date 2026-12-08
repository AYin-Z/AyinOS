package axis

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type EvolutionRing string

const (
	Ring2Declarative EvolutionRing = "ring2_declarative"
	Ring1Adapter     EvolutionRing = "ring1_adapter"
	Ring0Kernel      EvolutionRing = "ring0_kernel"
)

type EvolutionBaselineMetrics struct {
	FirstPassRate   float64 `json:"first_pass_rate"`
	MedianLatencyMs float64 `json:"median_latency_ms"`
	AvgTokenCost    float64 `json:"avg_token_cost"`
}
type SLOCondition struct {
	Metric        string  `json:"metric"`
	Op            string  `json:"op"`
	Threshold     float64 `json:"threshold"`
	MinSampleSize int     `json:"min_sample_size,omitempty"`
}
type EvolutionContract struct {
	EvolutionID            string                   `json:"evolution_id"`
	Ring                   EvolutionRing            `json:"ring"`
	SpaceID                string                   `json:"space_id"`
	TriggerEvidence        []string                 `json:"trigger_evidence"`
	Hypothesis             string                   `json:"hypothesis"`
	HypothesisHash         string                   `json:"hypothesis_hash"`
	BaselineWindow         string                   `json:"baseline_window"`
	BaselineMetrics        EvolutionBaselineMetrics `json:"baseline_metrics"`
	TargetSLO              SLOCondition             `json:"target_slo"`
	GuardrailSLOs          []SLOCondition           `json:"guardrail_slos"`
	ObservationWindowHours int                      `json:"observation_window_hours"`
	CanaryRatio            float64                  `json:"canary_ratio"`
	RollbackTargetRev      string                   `json:"rollback_target_rev"`
	FrozenAt               time.Time                `json:"frozen_at"`
}

var evolutionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,63}$`)
var ErrEvolutionFrozen = errors.New("evolution contract already frozen")
var ErrObservationWindowOpen = errors.New("observation window still open")

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func (s SLOCondition) validate(b EvolutionBaselineMetrics) error {
	switch s.Metric {
	case "first_pass_rate", "median_latency_ms", "avg_token_cost", "security_or_redaction_failures", "crash_or_timeout_rate", "human_rework_rate":
	case "avg_token_cost_ratio_vs_baseline":
		if b.AvgTokenCost <= 0 {
			return errors.New("cost ratio requires a positive baseline")
		}
	default:
		return fmt.Errorf("unknown SLO metric %q", s.Metric)
	}
	switch s.Op {
	case ">=", "<=", "==", ">", "<":
	default:
		return fmt.Errorf("unknown SLO operator %q", s.Op)
	}
	if !finite(s.Threshold) || s.MinSampleSize < 0 {
		return errors.New("invalid SLO threshold or sample minimum")
	}
	return nil
}

// Validate fills an absent hypothesis hash. Space IDs remain case-sensitive;
// hypothesis text is case-folded to lowercase with single spaces between words.
func (c *EvolutionContract) Validate() error {
	switch c.Ring {
	case Ring2Declarative, Ring1Adapter, Ring0Kernel:
	default:
		return errors.New("unknown evolution ring")
	}
	if !evolutionIDPattern.MatchString(c.EvolutionID) || strings.TrimSpace(c.SpaceID) == "" || strings.Contains(c.SpaceID, "|") || c.SpaceID != strings.TrimSpace(c.SpaceID) ||
		strings.TrimSpace(c.Hypothesis) == "" || strings.TrimSpace(c.RollbackTargetRev) == "" || strings.TrimSpace(c.BaselineWindow) == "" || c.FrozenAt.IsZero() ||
		len(c.TriggerEvidence) == 0 || len(c.GuardrailSLOs) == 0 {
		return errors.New("missing or invalid evolution contract identity, evidence, guardrails or version")
	}
	for _, ref := range c.TriggerEvidence {
		if strings.TrimSpace(ref) == "" {
			return errors.New("empty trigger evidence")
		}
	}
	b := c.BaselineMetrics
	if !finite(b.FirstPassRate) || b.FirstPassRate < 0 || b.FirstPassRate > 1 || !finite(b.MedianLatencyMs) || b.MedianLatencyMs < 0 || !finite(b.AvgTokenCost) || b.AvgTokenCost < 0 {
		return errors.New("invalid baseline metrics")
	}
	if c.ObservationWindowHours <= 0 || int64(c.ObservationWindowHours) > math.MaxInt64/int64(time.Hour) || !finite(c.CanaryRatio) || c.CanaryRatio <= 0 || c.CanaryRatio > 1 {
		return errors.New("invalid canary ratio or observation window")
	}
	if c.TargetSLO.MinSampleSize < 1 {
		return errors.New("target requires a positive sample minimum")
	}
	if err := c.TargetSLO.validate(b); err != nil {
		return err
	}
	for _, g := range c.GuardrailSLOs {
		if err := g.validate(b); err != nil {
			return err
		}
	}
	normalized := strings.ToLower(strings.Join(strings.Fields(c.Hypothesis), " "))
	digest := sha256.Sum256([]byte(string(c.Ring) + "|" + c.SpaceID + "|" + normalized))
	hash := hex.EncodeToString(digest[:])
	if c.HypothesisHash != "" && c.HypothesisHash != hash {
		return errors.New("hypothesis hash mismatch")
	}
	c.HypothesisHash = hash
	return nil
}

// Older v3 ledgers have a narrower producer CHECK. Rebuild in the same
// transaction, preserving ref IDs and the separate blackboard_sequence ledger.
func migrateEvolution(tx *sql.Tx) error {
	var present bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('matters') WHERE name='evolution_json')").Scan(&present); err != nil {
		return err
	}
	if !present {
		if _, err := tx.Exec(`ALTER TABLE matters ADD COLUMN evolution_json TEXT CHECK(evolution_json IS NULL OR json_valid(evolution_json));
   ALTER TABLE v2_runs ADD COLUMN route_floor INTEGER NOT NULL DEFAULT 0 CHECK(typeof(route_floor)='integer' AND route_floor BETWEEN 0 AND 3);
   ALTER TABLE v2_runs ADD COLUMN context_bucket TEXT NOT NULL DEFAULT '';
   PRAGMA defer_foreign_keys=ON;
   CREATE TEMP TABLE previous_entries AS SELECT * FROM blackboard_entries;
   DROP TABLE blackboard_entries;` + blackboardSchema + `
   INSERT INTO blackboard_entries(ref_id,matter_id,producer_run_id,kind,space_id,egress_rank,summary,content_uri,content_sha256,supersedes_ref,created_at) SELECT ref_id,matter_id,producer_run_id,kind,space_id,egress_rank,summary,content_uri,content_sha256,supersedes_ref,created_at FROM previous_entries;
   DROP TABLE previous_entries;`); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS canary_cohorts(
 evolution_id TEXT NOT NULL, matter_id TEXT NOT NULL REFERENCES matters(id), space_id TEXT NOT NULL,
 run_id TEXT NOT NULL REFERENCES v2_runs(id), step_id TEXT NOT NULL REFERENCES steps(id) DEFERRABLE INITIALLY DEFERRED,
 model_route TEXT NOT NULL CHECK(model_route!=''), treatment_arm TEXT NOT NULL CHECK(treatment_arm IN ('canary','control')),
 assigned_at TEXT NOT NULL, PRIMARY KEY(evolution_id,run_id,step_id), UNIQUE(step_id));
 CREATE TRIGGER IF NOT EXISTS immutable_cohort_update BEFORE UPDATE ON canary_cohorts BEGIN SELECT RAISE(ABORT,'immutable cohort'); END;
 CREATE TRIGGER IF NOT EXISTS immutable_cohort_delete BEFORE DELETE ON canary_cohorts BEGIN SELECT RAISE(ABORT,'immutable cohort'); END;
 CREATE UNIQUE INDEX IF NOT EXISTS evolution_ids ON matters(json_extract(evolution_json,'$.evolution_id')) WHERE evolution_json IS NOT NULL;
 CREATE TRIGGER IF NOT EXISTS immutable_evolution_contract BEFORE UPDATE OF evolution_json ON matters
 WHEN OLD.evolution_json IS NOT NULL BEGIN SELECT RAISE(ABORT,'evolution contract frozen'); END;
 CREATE TRIGGER IF NOT EXISTS evolution_run_requires_contract BEFORE INSERT ON v2_runs
 WHEN EXISTS(SELECT 1 FROM matters WHERE id=NEW.matter_id AND domain='system.evolution' AND evolution_json IS NULL)
 BEGIN SELECT RAISE(ABORT,'evolution contract required before run'); END;
 CREATE TRIGGER IF NOT EXISTS immutable_evolution_log_update BEFORE UPDATE ON blackboard_entries
 WHEN OLD.kind='evolution_log' BEGIN SELECT RAISE(ABORT,'immutable evolution log'); END;
 CREATE TRIGGER IF NOT EXISTS immutable_evolution_log_delete BEFORE DELETE ON blackboard_entries
 WHEN OLD.kind='evolution_log' BEGIN SELECT RAISE(ABORT,'immutable evolution log'); END;`)
	return err
}

func (k *Kernel) FreezeEvolutionContract(ctx context.Context, matterID string, c EvolutionContract) (EvolutionContract, error) {
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var domain, space string
		var frozen bool
		if err := tx.QueryRowContext(ctx, "SELECT domain,space_id,evolution_json IS NOT NULL FROM matters WHERE id=?", matterID).Scan(&domain, &space, &frozen); err != nil {
			return err
		}
		if domain != "system.evolution" || space != c.SpaceID {
			return ErrAccessDenied
		}
		if frozen {
			return ErrEvolutionFrozen
		}
		if c.Ring != Ring2Declarative {
			return errors.New("only Ring-2 contracts may enter the pilot")
		}
		if !c.FrozenAt.IsZero() {
			return errors.New("freeze timestamp belongs to Axis")
		}
		c.FrozenAt = k.clock.Now().UTC()
		if err := c.Validate(); err != nil {
			return err
		}
		raw, err := json.Marshal(c)
		if err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, "UPDATE matters SET evolution_json=?,updated_at=? WHERE id=? AND evolution_json IS NULL", string(raw), k.timestamp(), matterID))
	})
	if err != nil {
		return EvolutionContract{}, err
	}
	return c, nil
}

func (k *Kernel) GetEvolutionContract(ctx context.Context, matterID string) (EvolutionContract, error) {
	var c EvolutionContract
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRowContext(ctx, "SELECT evolution_json FROM matters WHERE id=? AND evolution_json IS NOT NULL", matterID).Scan(&raw); err != nil {
			return err
		}
		return decodeContract([]byte(raw), &c)
	})
	if err != nil {
		return EvolutionContract{}, err
	}
	return c, nil
}

func (k *Kernel) ListEvolutionMatters(ctx context.Context, spaceID string) ([]Matter, error) {
	var result []Matter
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,title,domain,asset_domain,space_id,budget_limit_microusd,token_limit,max_egress_rank FROM matters
 WHERE domain='system.evolution' AND space_id=? ORDER BY id`, spaceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m Matter
			if err = rows.Scan(&m.ID, &m.Title, &m.Domain, &m.AssetDomain, &m.SpaceID, &m.BudgetLimitMicrousd, &m.TokenLimit, &m.MaxEgressRank); err != nil {
				return err
			}
			result = append(result, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (k *Kernel) RecordEvolutionOutcome(ctx context.Context, matterID string, verdict SLOVerdict, summary, artifactURI, artifactSHA256 string) (BlackboardEntry, error) {
	switch verdict {
	case SLOPromoted, SLORolledBack, SLOInconclusive:
	default:
		return BlackboardEntry{}, ErrTransition
	}
	if strings.TrimSpace(summary) == "" || !utf8.ValidString(summary) || strings.ContainsRune(summary, 0) || utf8.RuneCountInString(summary) > 800 || (artifactURI == "") != (artifactSHA256 == "") || artifactSHA256 != "" && !validDigest(artifactSHA256) {
		return BlackboardEntry{}, ErrTransition
	}
	b := BlackboardEntry{MatterID: matterID, Kind: "evolution_log", EvolutionVerdict: verdict, Summary: summary, ContentURI: artifactURI, ContentSHA256: artifactSHA256}
	err := k.submit(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT space_id,max_egress_rank FROM matters WHERE id=? AND domain='system.evolution' AND evolution_json IS NOT NULL`, matterID).Scan(&b.SpaceID, &b.EgressRank); err != nil {
			return err
		}
		// Replaying a committed controller journal entry must not append a second verdict.
		if artifactURI != "" {
			err := tx.QueryRowContext(ctx, "SELECT ref_id FROM blackboard_entries WHERE matter_id=? AND kind='evolution_log' AND evolution_verdict=? AND content_uri=? AND content_sha256=? AND summary=?", matterID, verdict, artifactURI, artifactSHA256, summary).Scan(&b.RefID)
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		key, err := id()
		if err != nil {
			return err
		}
		b.RefID = key
		_, err = tx.ExecContext(ctx, `INSERT INTO blackboard_entries(ref_id,matter_id,kind,space_id,egress_rank,summary,content_uri,content_sha256,created_at,evolution_verdict)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, key, matterID, b.Kind, b.SpaceID, b.EgressRank, summary, artifactURI, artifactSHA256, k.timestamp(), verdict)

		return err
	})
	if err != nil {
		return BlackboardEntry{}, err
	}
	return b, nil
}

func (k *Kernel) EvolutionMatter(ctx context.Context, evolution string) (Matter, error) {
	var id string
	err := k.submit(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM matters WHERE json_extract(evolution_json,'$.evolution_id')=?`, evolution).Scan(&id)
	})
	if err != nil {
		return Matter{}, err
	}
	return k.GetMatter(ctx, id)
}

// Cohort rows are part of the authoritative DispatchStep transaction.
type CanaryCohort struct {
	Settled                                                                 bool
	StepOutcome                                                             string // Empty until the matching strategy event is committed.
	EvolutionID, MatterID, SpaceID, RunID, StepID, ModelRoute, TreatmentArm string
	AssignedAt                                                              time.Time
}

func recordCohort(ctx context.Context, tx *sql.Tx, evolutionID, arm, matterID, space, runID, stepID, model string, at time.Time) error {
	if evolutionID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO canary_cohorts(evolution_id,matter_id,space_id,run_id,step_id,model_route,treatment_arm,assigned_at)
 VALUES(?,?,?,?,?,?,?,?)`, evolutionID, matterID, space, runID, stepID, model, arm, at.UTC().Format(time.RFC3339Nano))
	return err
}

func (k *Kernel) CanaryCohorts(ctx context.Context, id string) ([]CanaryCohort, error) {
	var result []CanaryCohort
	err := k.submit(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT c.evolution_id,c.matter_id,c.space_id,c.run_id,c.step_id,c.model_route,c.treatment_arm,c.assigned_at,
 CASE WHEN s.status IN ('succeeded','failed') AND EXISTS(SELECT 1 FROM strategy_events e WHERE e.run=c.run_id AND e.source=c.step_id AND e.kind=CASE s.status WHEN 'succeeded' THEN 'step_completed' ELSE 'step_failed' END) THEN s.status ELSE '' END
 FROM canary_cohorts c JOIN steps s ON s.id=c.step_id AND s.run_id=c.run_id WHERE c.evolution_id=? ORDER BY c.run_id,c.step_id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c CanaryCohort
			var at string
			if err := rows.Scan(&c.EvolutionID, &c.MatterID, &c.SpaceID, &c.RunID, &c.StepID, &c.ModelRoute, &c.TreatmentArm, &at, &c.StepOutcome); err != nil {
				return err
			}
			c.Settled = c.StepOutcome != ""
			c.AssignedAt, err = time.Parse(time.RFC3339Nano, at)
			if err != nil {
				return err
			}
			result = append(result, c)
		}
		return rows.Err()
	})
	return result, err
}
