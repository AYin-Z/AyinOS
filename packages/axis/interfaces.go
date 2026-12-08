package axis

import (
	"context"
	"encoding/json"
)

// StrategyReadView contains the immutable inputs to a single state transition.
type StrategyReadView struct {
	Clock         DomainClock
	CheckpointSeq int64
	Inputs        []BlackboardEntry
}

type StrategyEvent struct {
	Kind, SourceID string
	Payload        json.RawMessage
}

type Command struct {
	Kind      string
	Arguments json.RawMessage
}

type OrchestrationStrategy interface {
	Name() string
	Init(StrategyReadView, RunInput) (json.RawMessage, []Command, error)
	OnEvent(StrategyReadView, json.RawMessage, StrategyEvent) (json.RawMessage, []Command, error)
}

type AdapterCapabilities struct {
	InProcess, SupportsHandoff bool
}

type DispatchEnvelope struct {
	MatterID, RunID, StepID, LeaseID string
	WriterEpoch                      int64
	Goal                             string
	ContextRefs                      []string
	DestClearance                    EgressRank
}

type RunnerHandle interface {
	Wait(context.Context) error
	Cancel(context.Context) error
}

type HarnessAdapter interface {
	Kind() string
	Capabilities() AdapterCapabilities
	Start(context.Context, DispatchEnvelope) (RunnerHandle, error)
}

// MemoryQuery carries scope and ceilings from the server-side grant decision.
type MemoryQuery struct {
	PrincipalID, SpaceID, Query string
	MaxEgressRank               EgressRank
	Limit                       int
}

type MemoryRef struct {
	SpaceID, RefID, SHA256 string
	EgressRank             EgressRank
}

// MemoryBackend is the read port needed by Axis context assembly.
type MemoryBackend interface {
	Search(context.Context, MemoryQuery) ([]MemoryRef, error)
}

type RouteCandidate struct {
	ModelID   string
	Clearance EgressRank
}

type RouterPolicy interface {
	Select(StrategyReadView, RunInput, []RouteCandidate) (RouteCandidate, error)
}

type SLOVerdict string

const (
	SLOPromoted     SLOVerdict = "PROMOTED"
	SLORolledBack   SLOVerdict = "ROLLED_BACK"
	SLOInconclusive SLOVerdict = "INCONCLUSIVE"
)

type SLOEvaluator interface {
	Evaluate(DomainClock, json.RawMessage, []StrategyEvent) (SLOVerdict, error)
}

type HandoffPack struct {
	Inventory       Inventory
	ContextRefs     []string
	TaintEgressRank EgressRank
}

type HandoffPackBuilder interface {
	Build(context.Context, DispatchEnvelope, Inventory) (HandoffPack, error)
}

// RevocationFence runs synchronously inside the writer transaction. Return
// success only after affected attempts (including inherited grants) have been
// fenced and cleaned up. An error rolls back the grant and epoch. The hook
// must not reenter the kernel; keep uncertain external cleanup fenced.
type RevocationFence interface {
	BeforeRevoke(ctx context.Context, grant GrantKey, nextEpoch int64) error
}
