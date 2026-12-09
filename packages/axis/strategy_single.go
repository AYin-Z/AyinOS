package axis

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type SingleAgentConfig struct {
	Repository      string      `json:"repository,omitempty"`
	AdapterKind     string      `json:"adapter_kind"`
	Model           string      `json:"model"`
	DestClearance   *EgressRank `json:"dest_clearance"`
	SoftPromptTurns int         `json:"soft_prompt_turns"`
	ReadOnly        bool        `json:"read_only"`
	RequireGate     bool        `json:"require_gate"`
}
type SingleAgentStrategy struct {
	Config SingleAgentConfig
	Plan   RunPlan
}

func (s SingleAgentStrategy) withPlan(p RunPlan, _ EgressRank) OrchestrationStrategy {
	s.Plan = p
	if p.Single != (SingleAgentConfig{}) {
		s.Config = p.Single
	}
	return s
}
func (SingleAgentStrategy) Name() string { return "single_agent" }

type singleState struct {
	RunID                string            `json:"run_id"`
	StepID               string            `json:"step_id"`
	Child                string            `json:"child"`
	Outcome              string            `json:"outcome"`
	Turn                 int               `json:"turn"`
	ChatFailed           bool              `json:"chat_failed,omitempty"`
	AwaitingVerification bool              `json:"awaiting_verification"`
	Config               SingleAgentConfig `json:"config"`
	Plan                 RunPlan           `json:"plan"`
}

// Built-in command payloads contain only JSON-native scalar and slice fields.
func command(kind string, args any) Command {
	b, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return Command{Kind: kind, Arguments: b}
}
func checkpoint(state any, cmds ...Command) (json.RawMessage, []Command, error) {
	blob, err := json.Marshal(state)
	return blob, cmds, err
}
func (s SingleAgentStrategy) Init(_ StrategyReadView, r RunInput) (json.RawMessage, []Command, error) {
	c := s.Config
	if c.SoftPromptTurns == 0 {
		c.SoftPromptTurns = 15
	}
	if c.SoftPromptTurns < 1 {
		return nil, nil, ErrTransition
	}
	if c.AdapterKind == "" {
		c.AdapterKind = "in_process"
	}
	if c.AdapterKind == "in_process" {
		c.ReadOnly = true
	}
	if c.DestClearance == nil {
		rank := r.TaintEgressRank
		c.DestClearance = &rank
	}
	state := singleState{RunID: r.ID, Config: c, Plan: s.Plan}
	if c.RequireGate && c.AdapterKind != "in_process" {
		state.StepID = strategyStepID(r.ID, 1)
		return checkpoint(state, command("RequestGate", RequestGate{StepID: state.StepID, ID: state.StepID + "/authorize", Reason: "subprocess L2 approval"}))
	}
	return state.dispatch()
}

var safeStepID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func strategyStepID(run string, turn int) string {
	id := fmt.Sprintf("%s-turn-%d", run, turn)
	// Domain-separate encoded IDs from readable root-run IDs.
	if safeStepID.MatchString(id) && !strings.HasPrefix(run, "hash-") {
		return id
	}
	return fmt.Sprintf("hash-%s-turn-%d", ArtifactDigest(run), turn)
}

func (s *singleState) dispatch() (json.RawMessage, []Command, error) {
	s.Turn++
	s.StepID = strategyStepID(s.RunID, s.Turn)
	return checkpoint(s, command("DispatchStep", DispatchStep{ID: s.StepID, Goal: s.Plan.Goal, AdapterKind: s.Config.AdapterKind, Model: s.Config.Model, DestClearance: *s.Config.DestClearance, ReadOnly: s.Config.ReadOnly, ContextRefs: s.Plan.ContextRefs}))
}
func (SingleAgentStrategy) OnEvent(_ StrategyReadView, blob json.RawMessage, e StrategyEvent) (json.RawMessage, []Command, error) {
	var s singleState
	if err := json.Unmarshal(blob, &s); err != nil {
		return nil, nil, err
	}
	switch e.Kind {
	case HumanOverride:
		return checkpoint(s)
	case envoySpawn:
		if s.Config.AdapterKind != "pi" || s.Child != "" || s.StepID != e.SourceID {
			return nil, nil, ErrTransition
		}
		var child SpawnRun
		if err := json.Unmarshal(e.Payload, &child); err != nil {
			return nil, nil, err
		}
		s.Child = child.ID
		return checkpoint(s, command("SpawnRun", child))
	case JoinResolved:
		if s.Config.AdapterKind != "pi" || s.Child == "" || e.SourceID != s.StepID+"/children" {
			return nil, nil, ErrTransition
		}
		var joined JoinResult
		if err := json.Unmarshal(e.Payload, &joined); err != nil {
			return nil, nil, err
		}
		s.Outcome = "failed"
		if joined.Met && !s.ChatFailed {
			s.Outcome = "succeeded"
		}
	case ChildCompleted, ChildFailed:
		if s.Child == "" || s.Child != e.SourceID {
			return nil, nil, ErrTransition
		}
		if s.Config.AdapterKind == "pi" {
			return checkpoint(s)
		}
		s.Outcome = "succeeded"
		if e.Kind == ChildFailed {
			s.Outcome = "failed"
		}
	case StepFailed, StepCompleted:
		if s.Config.AdapterKind == "pi" && s.StepID == e.SourceID && s.Child != "" {
			s.ChatFailed = e.Kind == StepFailed
			return checkpoint(s, command("JoinRuns", JoinRuns{ID: s.StepID + "/children", Mode: "all", RunIDs: []string{s.Child}}))
		}
		if s.StepID != e.SourceID || s.Child != "" {
			return nil, nil, ErrTransition
		}
		if e.Kind == StepFailed {
			s.Outcome = "failed"
			break
		}
		var result StepResult
		if len(e.Payload) > 0 {
			if err := json.Unmarshal(e.Payload, &result); err != nil {
				return nil, nil, err
			}
		}
		if result.NeedsWrite && s.Config.ReadOnly {
			s.Child = s.RunID + "/worker"
			p := s.Plan
			p.Single = s.Config
			p.Single.AdapterKind = "codex"
			p.Single.ReadOnly = false
			p.Single.RequireGate = true
			return checkpoint(s, command("SpawnRun", SpawnRun{ID: s.Child, Strategy: "single_agent", Plan: p}))
		}
		if result.Continue {
			if s.Turn%s.Config.SoftPromptTurns == 0 {
				return checkpoint(s, command("RequestGate", RequestGate{StepID: s.StepID, ID: s.StepID + "/continue", Reason: "soft turn threshold: continue or stop"}))
			}
			return s.dispatch()
		}
		if s.Config.RequireGate {
			s.AwaitingVerification = true
			return checkpoint(s, command("RequestGate", RequestGate{StepID: s.StepID, ID: s.StepID + "/verify", Reason: "deterministic_gate"}))
		}
		s.Outcome = "succeeded"
	case GateDecided:
		var d GateDecision
		if err := json.Unmarshal(e.Payload, &d); err != nil {
			return nil, nil, err
		}
		if s.Turn == 0 && s.Config.RequireGate && s.Config.AdapterKind != "in_process" {
			if !d.Approved {
				s.Outcome = "canceled"
				return checkpoint(s)
			}
			s.Config.RequireGate = false
			return s.dispatch()
		}
		if d.Approved {
			if s.AwaitingVerification {
				s.AwaitingVerification = false
				s.Outcome = "succeeded"
				break
			}
			return s.dispatch()
		}
		s.Outcome = "failed"
	default:
		return nil, nil, ErrTransition
	}
	return checkpoint(s)
}
