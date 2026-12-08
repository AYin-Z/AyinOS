package vessel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"time"
)

// DispatchEnvelope is issued by the trusted scheduler. Durations on the wire
// are nanoseconds. A nil mount classification retains S1's local-only default.
type DispatchEnvelope struct {
	StepID             string      `json:"step_id"`
	RunID              string      `json:"run_id"`
	MatterID           string      `json:"matter_id"`
	AdapterKind        string      `json:"adapter_kind"`
	ModelRoute         string      `json:"model_route"`
	ProviderID         string      `json:"provider_id"`
	TargetURL          string      `json:"target_url"`
	SpaceID            string      `json:"space_id"`
	MountMaxEgressRank *EgressRank `json:"mount_max_egress_rank,omitempty"`
	WorktreePath       string      `json:"worktree_path,omitempty"`
	// References are approved sibling directories under S1Sandbox's trusted root.
	ReadOnlyMounts      []string      `json:"read_only_mounts,omitempty"`
	AllowedTools        []string      `json:"allowed_tools,omitempty"`
	ContextPackText     string        `json:"context_pack_text"`
	ActivityIdleTimeout time.Duration `json:"activity_idle_timeout,omitempty"`
	ToolCallTimeout     time.Duration `json:"tool_call_timeout,omitempty"`
	SoftTurnLimit       int           `json:"soft_turn_limit,omitempty"`
	LeaseID             string        `json:"lease_id"`
	WriterEpoch         int64         `json:"writer_epoch"`
	GrantEpoch          int64         `json:"grant_epoch"`
	ScopedToken         string        `json:"-"`
}

func (e DispatchEnvelope) normalized() (DispatchEnvelope, error) {
	if e.StepID == "" || e.RunID == "" || e.MatterID == "" || e.LeaseID == "" || e.SpaceID == "" || e.WriterEpoch < 0 || e.GrantEpoch < 0 || e.ActivityIdleTimeout < 0 || e.ToolCallTimeout < 0 || e.SoftTurnLimit < 0 {
		return e, errors.New("invalid dispatch envelope")
	}
	if e.ActivityIdleTimeout == 0 {
		e.ActivityIdleTimeout = 120 * time.Second
	}
	if e.ToolCallTimeout == 0 {
		e.ToolCallTimeout = 60 * time.Second
	}
	if e.SoftTurnLimit == 0 {
		e.SoftTurnLimit = 15
	}
	e.ReadOnlyMounts = slices.Clone(e.ReadOnlyMounts)
	e.AllowedTools = slices.Clone(e.AllowedTools)
	if e.MountMaxEgressRank != nil {
		rank := *e.MountMaxEgressRank
		if !rank.valid() {
			return e, errDestination
		}
		e.MountMaxEgressRank = &rank
	}
	return e, nil
}

func (e DispatchEnvelope) checkScope(s TokenScope) error {
	if s.StepID != e.StepID || s.RunID != e.RunID || s.MatterID != e.MatterID || s.LeaseID != e.LeaseID ||
		s.WriterEpoch != e.WriterEpoch || s.GrantEpoch != e.GrantEpoch {
		return errUnauthorized
	}
	if _, ok := s.AllowedSpaces[e.SpaceID]; !ok {
		return errUnauthorized
	}
	return nil
}

type EventKind string

const (
	Started       EventKind = "started"
	Progress      EventKind = "progress"
	ToolCall      EventKind = "tool_call"
	ActionReceipt EventKind = "action_receipt"
	GateRequested EventKind = "gate_requested"
	Completed     EventKind = "completed"
	Failed        EventKind = "failed"
)

type ProcessIdentity struct{ PID, StartTicks int64 }

type ExecutionEvent struct {
	ExitConfirmed bool `json:"-"` // Host verified physical teardown for a terminal S1 event.
	// Host evidence, never parsed from a worker event.
	Process     *ProcessIdentity `json:"-"`
	Kind        EventKind        `json:"event_type"`
	StepID      string           `json:"step_id,omitempty"`
	RunID       string           `json:"run_id,omitempty"`
	LeaseID     string           `json:"lease_id,omitempty"`
	WriterEpoch int64            `json:"writer_epoch"`
	DeltaText   string           `json:"delta_text,omitempty"`
	ToolName    string           `json:"tool_name,omitempty"`
	ActionKey   string           `json:"action_key,omitempty"`
	Receipt     string           `json:"receipt,omitempty"`
	Reason      string           `json:"reason,omitempty"`
	Turn        int              `json:"turn,omitempty"`
}

func (e ExecutionEvent) validate() error {
	switch e.Kind {
	case Started, Progress, ToolCall, ActionReceipt, GateRequested, Completed, Failed:
	default:
		return errors.New("unknown execution event")
	}
	if e.DeltaText != "" && e.Kind != Progress {
		return errors.New("text outside progress event")
	}
	if (e.ToolName != "" && e.Kind != ToolCall) ||
		((e.ActionKey != "" || e.Receipt != "") && e.Kind != ActionReceipt && e.Kind != GateRequested) ||
		(e.Reason != "" && e.Kind != GateRequested && e.Kind != Failed) {
		return errors.New("payload outside event kind")
	}
	return nil
}

func ParseEvent(line []byte) (ExecutionEvent, error) {
	var e ExecutionEvent
	if err := json.Unmarshal(bytes.TrimSpace(line), &e); err != nil {
		return e, err
	}
	return e, e.validate()
}

// NDJSONSink serializes events already cleared for this destination.
func NDJSONSink(w io.Writer) func(context.Context, ExecutionEvent) error {
	return func(ctx context.Context, e ExecutionEvent) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.validate(); err != nil {
			return err
		}
		if _, ok := w.(*bytes.Buffer); ok {
			return json.NewEncoder(w).Encode(e)
		}
		dw, ok := w.(interface{ SetWriteDeadline(time.Time) error })
		if !ok {
			return errors.New("event writer requires write deadlines")
		}
		// Use one cancellation clock. An independent socket timer could
		// fire before the context records which deadline interrupted the run.
		if err := dw.SetWriteDeadline(time.Time{}); err != nil {
			return err
		}
		wake := make(chan error, 1)
		stop := context.AfterFunc(ctx, func() { wake <- dw.SetWriteDeadline(time.Now()) })
		err := json.NewEncoder(w).Encode(e)
		if !stop() {
			err = errors.Join(err, <-wake)
		}
		return errors.Join(context.Cause(ctx), ctx.Err(), err, dw.SetWriteDeadline(time.Time{}))
	}
}

type ProgressGate func(ctx context.Context, runID, spaceID, text string) (string, error)

type EventStream struct {
	// Missing policy withholds all text. Policy errors stop the step.
	Redact ProgressGate
	// Write must return when ctx is canceled and join all delivery work.
	Write func(context.Context, ExecutionEvent) error
	// WithWriter holds the scheduler's live writer fence through delivery.
	WithWriter func(ctx context.Context, runID string, epoch int64, deliver func() error) error
}

func (s EventStream) emit(ctx context.Context, env DispatchEnvelope, e ExecutionEvent) error {
	if err := e.validate(); err != nil {
		return err
	}
	if s.Write == nil {
		return errors.New("missing execution event sink")
	}
	e.StepID, e.RunID, e.LeaseID, e.WriterEpoch = env.StepID, env.RunID, env.LeaseID, env.WriterEpoch
	if e.Kind == Progress {
		raw := e.DeltaText
		e.DeltaText = ""
		if s.Redact != nil {
			cleared, err := s.Redact(ctx, env.RunID, env.SpaceID, raw)
			if err != nil {
				return err
			}
			e.DeltaText = cleared
		}
	}
	// Other activity (for example the model proxy) cannot extend a blocked write.
	if env.ActivityIdleTimeout > 0 {
		bounded, cancel := context.WithTimeoutCause(ctx, env.ActivityIdleTimeout, ErrActivityIdle)
		defer cancel()
		ctx = bounded
	}
	if s.WithWriter != nil {
		return s.WithWriter(ctx, env.RunID, env.WriterEpoch, func() error { return s.Write(ctx, e) })
	}
	return s.Write(ctx, e)
}

func (s EventStream) finish(ctx context.Context, env DispatchEnvelope, runErr error, exited bool) error {
	event := ExecutionEvent{Kind: Completed}
	if runErr != nil {
		event = ExecutionEvent{Kind: Failed, Reason: "step_failed"}
	}
	event.ExitConfirmed = exited
	// The runner may have just honored cancellation. The terminal delivery
	// still checks the live epoch before writing to the scheduler.
	ctx, cancel := context.WithTimeout(ctx, env.ToolCallTimeout)
	defer cancel()
	return errors.Join(runErr, s.emit(ctx, env, event))
}

var ErrActivityIdle = errors.New("step activity idle timeout")

// An expired timer can already be executing when a chunk arrives. Compare the
// monotonic deadline under the same lock before deciding that the run is idle.
type activityWatch struct {
	mu       sync.Mutex
	timer    *time.Timer
	deadline time.Time
	idle     time.Duration
	cancel   context.CancelCauseFunc
	closed   bool
}

func watchActivity(parent context.Context, idle time.Duration) (context.Context, *activityWatch) {
	ctx, cancel := context.WithCancelCause(parent)
	w := &activityWatch{idle: idle, cancel: cancel, deadline: time.Now().Add(idle)}
	w.mu.Lock()
	w.timer = time.AfterFunc(idle, w.expire)
	w.mu.Unlock()
	return ctx, w
}

func (w *activityWatch) expire() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if remaining := time.Until(w.deadline); remaining > 0 {
		w.timer.Reset(remaining)
		return
	}
	w.cancel(ErrActivityIdle)
}

func (w *activityWatch) touch() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.deadline = time.Now().Add(w.idle)
	}
}
func (w *activityWatch) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.timer.Stop()
	w.cancel(context.Canceled)
}

// RunnerHandle is tied to one dispatch. Wait joins the physical runner,
// including its terminal event and teardown. Cancel is safe to call repeatedly.
type RunnerHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func startRunner(parent context.Context, run func(context.Context) error) *RunnerHandle {
	ctx, cancel := context.WithCancel(parent)
	h := &RunnerHandle{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(h.done)
		defer cancel()
		h.err = run(ctx)
	}()
	return h
}

func (h *RunnerHandle) Cancel() { h.cancel() }
func (h *RunnerHandle) Wait(ctx context.Context) error {
	select {
	case <-h.done:
		return h.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
