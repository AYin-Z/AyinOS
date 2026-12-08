package axis

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The ten-percent minimum exploration share bounds the size of a bucket.
const MaxBucketModels = 10

type BanditSample struct {
	ModelID, ContextBucket               string
	FirstPass, SecurityVeto, HumanRework bool
	LatencyMs, BaselineLatencyMs         float64
	TokenCost, BaselineTokenCost         float64
	ReworkDelay                          time.Duration
}

// Missing baselines contribute no efficiency credit. A measured zero cost
// against a positive baseline receives full credit.
func relativeEfficiency(actual, baseline float64) float64 {
	if baseline == 0 {
		return 0
	}
	if actual <= baseline {
		return 1
	}
	return baseline / actual
}

func ComputeStepReward(s BanditSample) float64 {
	if s.SecurityVeto {
		return 0
	}
	for _, x := range []float64{s.LatencyMs, s.BaselineLatencyMs, s.TokenCost, s.BaselineTokenCost} {
		if !finite(x) || x < 0 {
			return 0
		}
	}
	efficiency := (relativeEfficiency(s.LatencyMs, s.BaselineLatencyMs) + relativeEfficiency(s.TokenCost, s.BaselineTokenCost)) / 2
	reward := 0.25 * efficiency
	if s.FirstPass {
		reward += 0.55
	}
	if s.HumanRework && s.ReworkDelay >= 0 && s.ReworkDelay <= 24*time.Hour {
		reward -= 0.20
	}
	return min(1, max(0, reward))
}

type WeightSnapshot struct {
	Rev           string             `json:"rev"`
	PreviousRev   string             `json:"previous_rev"`
	ContextBucket string             `json:"context_bucket"`
	UpdatedAt     time.Time          `json:"updated_at"`
	Weights       map[string]float64 `json:"weights"`
	SampleCounts  map[string]int     `json:"sample_counts"`
}

// Return a new, independent snapshot. Retaining the previous snapshot lets
// the host atomically swap its policy pointer back without recomputation.
func RecomputeBucketWeights(prev WeightSnapshot, samples []BanditSample, enabledModels []string, now time.Time, nextRev string) (WeightSnapshot, error) {
	if len(enabledModels) == 0 || len(enabledModels) > MaxBucketModels || now.IsZero() || strings.TrimSpace(nextRev) == "" || nextRev == prev.Rev {
		return WeightSnapshot{}, errors.New("invalid weight revision")
	}
	models := slices.Clone(enabledModels)
	slices.Sort(models)
	out := WeightSnapshot{Rev: nextRev, PreviousRev: prev.Rev, ContextBucket: prev.ContextBucket, UpdatedAt: now.UTC(), Weights: map[string]float64{}, SampleCounts: map[string]int{}}
	rewards := make(map[string][]float64, len(models))
	for i, m := range models {
		if strings.TrimSpace(m) == "" || (i > 0 && models[i-1] == m) {
			return WeightSnapshot{}, errors.New("models must have unique non-empty IDs")
		}
		rewards[m] = nil
	}
	for _, s := range samples {
		if _, ok := rewards[s.ModelID]; !ok {
			continue
		} // A disabled route has no exploration share.
		if s.ContextBucket != "" {
			if out.ContextBucket == "" {
				out.ContextBucket = s.ContextBucket
			}
			if s.ContextBucket != out.ContextBucket {
				return WeightSnapshot{}, errors.New("mixed context buckets")
			}
		}
		rewards[s.ModelID] = append(rewards[s.ModelID], ComputeStepReward(s))
	}
	const floor = 0.10
	type bound struct{ target, low, high float64 }
	bounds := make([]bound, len(models))
	var sumLow, sumHigh float64
	for i, m := range models {
		old := prev.Weights[m]
		if len(prev.Weights) == 0 {
			old = 1 / float64(len(models))
		}
		if !finite(old) || old < 0 || old > 1 {
			return WeightSnapshot{}, errors.New("invalid prior weight")
		}
		target := old
		group := rewards[m]
		out.SampleCounts[m] = len(group)
		if len(group) > 0 {
			slices.Sort(group)
			var total float64
			for _, r := range group {
				total += r
			}
			target = 0.8*old + 0.2*total/float64(len(group))
		}
		b := bound{target, max(floor, old-0.15), min(1, old+0.15)}
		if b.low > b.high {
			return WeightSnapshot{}, errors.New("exploration floor exceeds single-step limit")
		}
		bounds[i] = b
		sumLow += b.low
		sumHigh += b.high
	}
	// Project the EMA scores onto the bounded simplex. A common offset preserves
	// score differences for unconstrained routes. Plain rescaling violates bounds.
	if sumLow > 1+1e-12 || sumHigh < 1-1e-12 {
		return WeightSnapshot{}, errors.New("enabled model set cannot satisfy floor and single-step limits")
	}
	lo, hi := -1.0, 1.0
	for range 60 {
		shift := (lo + hi) / 2
		var sum float64
		for _, b := range bounds {
			sum += min(b.high, max(b.low, b.target+shift))
		}
		if sum < 1 {
			lo = shift
		} else {
			hi = shift
		}
	}
	for i, m := range models {
		b := bounds[i]
		out.Weights[m] = min(b.high, max(b.low, b.target+(lo+hi)/2))
	}
	return out, nil
}

var ErrNoRouteCandidate = errors.New("no cleared healthy route candidate")

// Publish each router and its maps as one immutable routing configuration.
type ContextualBanditRouter struct {
	Buckets       map[string]WeightSnapshot
	TrippedModels map[string]time.Time
}

var _ RouterPolicy = ContextualBanditRouter{}

func (r ContextualBanditRouter) Select(view StrategyReadView, input RunInput, candidates []RouteCandidate) (RouteCandidate, error) {
	if !input.MaxEgressRank.valid() || !input.TaintEgressRank.valid() || view.Clock == nil {
		return RouteCandidate{}, ErrNoRouteCandidate
	}
	rank := max(input.MaxEgressRank, input.TaintEgressRank)
	for _, e := range view.Inputs {
		if !e.EgressRank.valid() {
			return RouteCandidate{}, ErrNoRouteCandidate
		}
		rank = max(rank, e.EgressRank)
	}
	now := view.Clock.Now()
	weights := r.Buckets[input.ContextBucket].Weights
	if len(weights) > MaxBucketModels || len(candidates) > MaxBucketModels {
		return RouteCandidate{}, ErrNoRouteCandidate
	}
	var eligible []RouteCandidate
	seen := map[string]bool{}
	for _, c := range candidates {
		if !c.Clearance.valid() || c.Clearance < rank {
			continue
		}
		if r.TrippedModels[c.ModelID].After(now) {
			continue
		}
		if c.ModelID == "" || seen[c.ModelID] || !finite(weights[c.ModelID]) {
			return RouteCandidate{}, ErrNoRouteCandidate
		}
		seen[c.ModelID] = true
		eligible = append(eligible, c)
	}
	if len(eligible) == 0 {
		return RouteCandidate{}, ErrNoRouteCandidate
	}
	slices.SortFunc(eligible, func(a, b RouteCandidate) int {
		if weights[a.ModelID] > weights[b.ModelID] {
			return -1
		}
		if weights[a.ModelID] < weights[b.ModelID] {
			return 1
		}
		return strings.Compare(a.ModelID, b.ModelID)
	})
	digest := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%q/%q", now.UnixNano(), view.CheckpointSeq, input.MatterID, input.ContextBucket)))
	draw := float64(binary.BigEndian.Uint64(digest[:8])>>11) / float64(uint64(1)<<53)
	if len(eligible) > 1 && draw < 0.15 {
		idx := binary.BigEndian.Uint64(digest[8:16]) % uint64(len(eligible)-1)
		return eligible[1+idx], nil
	}
	return eligible[0], nil
}
