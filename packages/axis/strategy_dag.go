package axis

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type DAGNode struct {
	ID          string             `json:"id"`
	Goal        string             `json:"goal"`
	DependsOn   []string           `json:"depends_on"`
	ContextRefs []string           `json:"context_refs"`
	Scopes      []string           `json:"scopes"`
	Worker      SingleAgentConfig  `json:"worker"`
	Escalation  *RouteCandidate    `json:"escalation"`
	Budget      *BudgetReservation `json:"budget"`
}
type DAGConfig struct {
	Nodes    []DAGNode `json:"nodes"`
	JoinMode string    `json:"join_mode"`
	Quorum   int       `json:"quorum"`
}
type SupervisorDAGStrategy struct {
	Config DAGConfig
	Rank   EgressRank
}

func (s SupervisorDAGStrategy) withPlan(p RunPlan, rank EgressRank) OrchestrationStrategy {
	s.Rank = rank
	if p.DAG.Nodes != nil {
		s.Config = p.DAG
	}
	return s
}
func (SupervisorDAGStrategy) Name() string { return "supervisor_dag" }

type nodeProgress struct {
	Spec    DAGNode `json:"spec"`
	Attempt int     `json:"attempt"`
	Child   string  `json:"child"`
	Status  string  `json:"status"`
}
type dagState struct {
	TaintEgressRank EgressRank     `json:"taint_egress_rank"`
	RunID           string         `json:"run_id"`
	JoinID          string         `json:"join_id"`
	Outcome         string         `json:"outcome"`
	Blocked         string         `json:"blocked"`
	JoinMode        string         `json:"join_mode"`
	Quorum          int            `json:"quorum"`
	Wave            int            `json:"wave"`
	Nodes           []nodeProgress `json:"nodes"`
}

// Kahn's algorithm starts from sorted IDs so validation and dispatch order
// are independent of the declaration order.
func validateDAG(nodes []DAGNode) error {
	if len(nodes) == 0 {
		return ErrTransition
	}
	indegree := map[string]int{}
	out := map[string][]string{}
	for _, n := range nodes {
		if _, ok := indegree[n.ID]; ok || n.ID == "" {
			return fmt.Errorf("empty or duplicate DAG node %q", n.ID)
		}
		indegree[n.ID] = len(n.DependsOn)
	}
	var ready []string
	for _, n := range nodes {
		seen := map[string]bool{}
		for _, dep := range n.DependsOn {
			if _, ok := indegree[dep]; !ok || seen[dep] {
				return fmt.Errorf("invalid dependency %q of %q", dep, n.ID)
			}
			seen[dep] = true
			out[dep] = append(out[dep], n.ID)
		}
		if indegree[n.ID] == 0 {
			ready = append(ready, n.ID)
		}
	}
	for i := 0; i < len(ready); i++ {
		for _, next := range out[ready[i]] {
			indegree[next]--
			if indegree[next] == 0 {
				ready = append(ready, next)
			}
		}
	}
	if len(ready) != len(nodes) {
		return fmt.Errorf("%w: cyclic DAG", ErrTransition)
	}
	return nil
}
func (s SupervisorDAGStrategy) Init(_ StrategyReadView, r RunInput) (json.RawMessage, []Command, error) {
	nodes := slices.Clone(s.Config.Nodes)
	slices.SortFunc(nodes, func(a, b DAGNode) int { return strings.Compare(a.ID, b.ID) })
	if err := validateDAG(nodes); err != nil {
		return nil, nil, err
	}
	mode := s.Config.JoinMode
	if mode == "" {
		mode = "any"
	}
	if _, err := joinThreshold(mode, s.Config.Quorum, len(nodes)); err != nil {
		return nil, nil, err
	}
	state := dagState{RunID: r.ID, TaintEgressRank: r.TaintEgressRank, JoinMode: mode, Quorum: s.Config.Quorum}
	for _, n := range nodes {
		state.Nodes = append(state.Nodes, nodeProgress{Spec: n, Status: "pending"})
	}
	return s.schedule(&state)
}
func (s SupervisorDAGStrategy) OnEvent(_ StrategyReadView, blob json.RawMessage, e StrategyEvent) (json.RawMessage, []Command, error) {
	var d dagState
	if err := json.Unmarshal(blob, &d); err != nil {
		return nil, nil, err
	}
	d.TaintEgressRank = max(d.TaintEgressRank, s.Rank)
	switch e.Kind {
	case HumanOverride:
		return checkpoint(d)
	case ChildCompleted, ChildFailed:
		for i := range d.Nodes {
			n := &d.Nodes[i]
			if n.Child == e.SourceID && n.Status == "running" {
				n.Status = "done"
				if e.Kind == ChildFailed {
					n.Status = "retry"
					var outcome ChildResult
					if len(e.Payload) > 0 {
						if err := json.Unmarshal(e.Payload, &outcome); err != nil {
							return nil, nil, err
						}
					}
					if outcome.Canceled || n.Attempt >= 3 {
						n.Status = "failed"
					}
				}
				return checkpoint(d)
			}
		}
		return nil, nil, ErrTransition
	case JoinResolved:
		if e.SourceID != d.JoinID {
			return nil, nil, ErrTransition
		}
		return s.schedule(&d)
	case GateDecided:
		var g GateDecision
		if err := json.Unmarshal(e.Payload, &g); err != nil {
			return nil, nil, err
		}
		for i := range d.Nodes {
			n := &d.Nodes[i]
			if n.Spec.ID == d.Blocked {
				d.Blocked = ""
				if !g.Approved || (n.Spec.Worker.DestClearance != nil && *n.Spec.Worker.DestClearance < d.TaintEgressRank) {
					n.Status = "failed"
				} else {
					// A human may authorize retry on the original route. Clearance still applies.
					n.Status = "retry_original"
				}
				return s.schedule(&d)
			}
		}
		return nil, nil, ErrTransition
	default:
		return nil, nil, ErrTransition
	}
}
func (s SupervisorDAGStrategy) schedule(d *dagState) (json.RawMessage, []Command, error) {
	done := map[string]bool{}
	failed := false
	for _, n := range d.Nodes {
		done[n.Spec.ID] = n.Status == "done"
		failed = failed || n.Status == "failed"
	}
	var cmds []Command
	var active []string
	blocked := ""
	for i := range d.Nodes {
		n := &d.Nodes[i]
		if n.Status == "running" {
			active = append(active, n.Child)
			continue
		}
		if failed || n.Status == "done" {
			continue
		}
		ready := true
		for _, dep := range n.Spec.DependsOn {
			ready = ready && done[dep]
		}
		if !ready {
			continue
		}
		c := n.Spec.Worker
		if n.Attempt == 2 && n.Status != "retry_original" {
			route := n.Spec.Escalation
			if route == nil || route.ModelID == "" || !route.Clearance.valid() || route.Clearance < d.TaintEgressRank {
				if blocked == "" {
					blocked = n.Spec.ID
				}
				continue
			}
			c.Model = route.ModelID
			c.DestClearance = &route.Clearance
		}
		if c.DestClearance != nil && *c.DestClearance < d.TaintEgressRank {
			// Check the selected route on every attempt, including newly ready nodes.
			if blocked == "" {
				blocked = n.Spec.ID
			}
			continue
		}
		if c.AdapterKind != "" && c.AdapterKind != "in_process" && !c.ReadOnly {
			c.RequireGate = true
		}
		n.Attempt++
		n.Child = fmt.Sprintf("%s/node/%s/%d", d.RunID, n.Spec.ID, n.Attempt)
		n.Status = "running"
		p := RunPlan{Goal: n.Spec.Goal, Scopes: n.Spec.Scopes, ContextRefs: slices.Clone(n.Spec.ContextRefs), Budget: n.Spec.Budget, Single: c}
		cmds = append(cmds, command("SpawnRun", SpawnRun{ID: n.Child, Strategy: "single_agent", Plan: p}))
		active = append(active, n.Child)
	}
	if len(active) > 0 {
		d.Wave++
		d.JoinID = fmt.Sprintf("%s/join/%d", d.RunID, d.Wave)
		cmds = append(cmds, command("JoinRuns", JoinRuns{ID: d.JoinID, Mode: d.JoinMode, Quorum: min(d.Quorum, len(active)), RunIDs: active}))
	} else if failed {
		d.Outcome = "failed"
	} else if blocked != "" {
		d.Blocked = blocked
		cmds = append(cmds, command("RequestGate", RequestGate{StepID: blocked, ID: d.RunID + "/escalation/" + blocked, Reason: "no escalation route clears current taint; retry original route?"}))
	} else {
		d.Outcome = "succeeded"
	}
	return checkpoint(d, cmds...)
}
