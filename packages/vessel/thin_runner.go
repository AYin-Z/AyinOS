package vessel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// AuthorizeDestination preflights the exact route. Sentinel.Client repeats
// authorization under the live rank fence at the actual transport boundary.
func (s *Sentinel) AuthorizeDestination(provider, target string, rank EgressRank) error {
	if s.profile == "demo" {
		if provider != "cassette" || target != "http://cassette/replay" {
			return errDestination
		}
		return s.checkRank(rank, provider)
	}
	return s.authorizeDestination(provider, target, rank)
}

type ModelDestination struct{ ProviderID, ModelRoute, TargetURL string }
type ModelMessage struct {
	Role, Text, ToolName, ToolCallID string
	Tool                             *ToolRequest
}
type ModelRequest struct {
	Destination  ModelDestination
	Messages     []ModelMessage
	AllowedTools []string
	// Networked clients must use this transport for every request.
	HTTP *http.Client
}
type ToolRequest struct {
	ID        string          `json:"-"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}
type ModelTurn struct {
	Tool *ToolRequest
	// Continue requests another turn even when no tool was requested.
	Continue bool
}

// ModelClient runs synchronously, serializes chunk callbacks, and honors ctx
// cancellation. Returning means all callbacks and transport use have stopped.
type ModelClient interface {
	Stream(context.Context, ModelRequest, func(string) error) (ModelTurn, error)
}

type InProcessThinRunner struct {
	Client   ModelClient
	Sentinel *Sentinel
	Gateway  *MCPGateway
	// Host-classified read capabilities, intersected with both dispatch and token.
	ReadOnlyTools []string
	// SelectRoute is called at each turn boundary (turn numbers start at 1).
	SelectRoute func(ctx context.Context, turn int, current ModelDestination) (ModelDestination, error)
}

func (r InProcessThinRunner) Run(parent context.Context, env DispatchEnvelope, events EventStream) (err error) {
	env, err = env.normalized()
	if err != nil {
		return err
	}
	if env.AdapterKind != "in_process" || r.Client == nil || r.Sentinel == nil || r.Gateway == nil {
		return errors.New("incomplete S0 dispatch")
	}
	if err := r.Gateway.tokens.WithScope(parent, env.ScopedToken, env.checkScope); err != nil {
		return err
	}
	ctx, w := watchActivity(parent, env.ActivityIdleTimeout)
	defer w.close()
	defer func() {
		r.Gateway.tokens.Revoke(env.ScopedToken)
		err = events.finish(ctx, env, errors.Join(context.Cause(ctx), err), false)
	}()
	route := ModelDestination{env.ProviderID, env.ModelRoute, env.TargetURL}
	messages := []ModelMessage{{Role: "user", Text: env.ContextPackText}}
	floor := T2Shareable
	if env.MountMaxEgressRank != nil {
		floor = *env.MountMaxEgressRank
	}
	for turn := 1; ; turn++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.SelectRoute != nil {
			route, err = r.SelectRoute(ctx, turn, route)
			if err != nil {
				return err
			}
		}
		if err := r.Sentinel.ValidateHotSwap(ctx, env.RunID, route.ProviderID); err != nil {
			return err
		}
		if err := r.Sentinel.AuthorizeDestination(route.ProviderID, route.TargetURL, floor); err != nil {
			return err
		}
		var tools []string
		err = r.Gateway.tokens.WithScope(ctx, env.ScopedToken, func(scope TokenScope) error {
			if err := env.checkScope(scope); err != nil {
				return err
			}
			if floor > scope.DestClearance {
				return errUnauthorized
			}
			for _, name := range env.AllowedTools {
				if _, ok := scope.AllowedTools[name]; ok && slices.Contains(r.ReadOnlyTools, name) {
					tools = append(tools, name)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if turn == 1 {
			if err := events.emit(ctx, env, ExecutionEvent{Kind: Started}); err != nil {
				return err
			}
		}
		if turn-1 == env.SoftTurnLimit {
			if err := events.emit(ctx, env, ExecutionEvent{Kind: GateRequested, Reason: "soft_turn_limit", Turn: turn}); err != nil {
				return err
			}
		}
		client := r.Sentinel.Client(env.RunID, route.ProviderID, floor)
		client.Timeout = 0 // The activity watchdog owns the stream lifetime.
		req := ModelRequest{route, slices.Clone(messages), slices.Clone(tools), client}
		var reply strings.Builder
		var emitErr error
		out, err := r.Client.Stream(ctx, req, func(chunk string) error {
			if emitErr != nil {
				return emitErr
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			w.touch()
			reply.WriteString(chunk)
			emitErr = events.emit(ctx, env, ExecutionEvent{Kind: Progress, DeltaText: chunk, Turn: turn})
			return emitErr
		})
		if err = errors.Join(err, emitErr, context.Cause(ctx)); err != nil {
			return err
		}
		w.touch()
		messages = append(messages, ModelMessage{Role: "assistant", Text: reply.String(), Tool: out.Tool})
		if out.Tool == nil {
			if !out.Continue {
				return nil
			}
			continue
		}
		call := *out.Tool
		if !slices.Contains(tools, call.Name) {
			return errors.New("tool outside S0 read capabilities")
		}
		if err := events.emit(ctx, env, ExecutionEvent{Kind: ToolCall, ToolName: call.Name, Turn: turn}); err != nil {
			return err
		}
		clearance, err := r.Sentinel.DestinationClearance(route.ProviderID)
		if err != nil {
			return err
		}
		toolCtx, cancel := context.WithTimeout(ctx, env.ToolCallTimeout)
		result, err := r.Gateway.readForTurn(toolCtx, env.ScopedToken, call, clearance)
		cancel()
		if err != nil {
			return err
		}
		w.touch()
		floor = max(floor, result.EgressRank)
		messages = append(messages, ModelMessage{Role: "tool", Text: result.Text, ToolName: call.Name, ToolCallID: call.ID})
	}
}

// readForTurn uses the same MCP dispatch and source-version/delivery fences
// as the HTTP endpoint, without serializing a tool result onto a socket.
func (g *MCPGateway) readForTurn(ctx context.Context, jti string, call ToolRequest, clearance EgressRank) (ToolResult, error) {
	params, err := json.Marshal(call)
	if err != nil {
		return ToolResult{}, err
	}
	var scope TokenScope
	err = g.tokens.WithScope(ctx, jti, func(s TokenScope) error { scope = s; return nil })
	if err != nil {
		return ToolResult{}, err
	}
	toolCtx, cancel := context.WithDeadline(ctx, scope.ExpiresAt)
	defer cancel()
	var matched, result ToolResult
	_, rpcErr := g.dispatch(toolCtx, scope, rpcRequest{Method: "tools/call", Params: params}, &matched)
	if err := toolCtx.Err(); err != nil {
		return result, err
	}
	if rpcErr != nil {
		return result, errors.New(rpcErr.Message)
	}
	err = g.tokens.WithScope(toolCtx, jti, func(live TokenScope) error {
		cap, ok := live.AllowedSpaces[matched.SpaceID]
		cap = min(cap, live.DestClearance, clearance)
		if !ok || matched.EgressRank > cap {
			return errUnauthorized
		}
		deliver := func() error {
			if err := toolCtx.Err(); err != nil {
				return err
			}
			result = matched
			return nil
		}
		if matched.WithActive != nil {
			return matched.WithActive(toolCtx, int(cap), deliver)
		}
		return deliver()
	})
	return result, err
}

func (r InProcessThinRunner) Start(ctx context.Context, env DispatchEnvelope, events EventStream) *RunnerHandle {
	return startRunner(ctx, func(ctx context.Context) error { return r.Run(ctx, env, events) })
}
