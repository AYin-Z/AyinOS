package vessel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"sort"
	"strings"
	"time"
)

type socketStepKey struct{}

const mcpVersion = "2025-06-18"

// ToolResult metadata comes from the trusted tool adapter, never its caller.
type ToolResult struct {
	Text, SpaceID string
	EgressRank    EgressRank
	// WithActive holds the source-version fence while deliver runs.
	WithActive func(context.Context, int, func() error) error
}

type MCPTool struct {
	Description string
	InputSchema json.RawMessage
	Call        func(context.Context, TokenScope, json.RawMessage) (ToolResult, error)
}

// MCPGateway implements the stateless, JSON-response variant of Streamable HTTP.
// Serve it on a loopback listener or on the step's mcp.sock with net/http.
type MCPGateway struct {
	tokens *TokenRegistry
	tools  map[string]MCPTool
}

func NewMCPGateway(tokens *TokenRegistry, tools map[string]MCPTool) (*MCPGateway, error) {
	if tokens == nil || tokens.epochs == nil {
		return nil, errUnauthorized
	}
	tools = maps.Clone(tools)
	for name, tool := range tools {
		if !identifier.MatchString(name) || tool.Call == nil {
			return nil, errors.New("invalid MCP tool")
		}
		if len(tool.InputSchema) == 0 {
			tool.InputSchema = json.RawMessage(`{"type":"object"}`)
		}
		var schema struct{ Type string }
		if json.Unmarshal(tool.InputSchema, &schema) != nil || schema.Type != "object" {
			return nil, errors.New("invalid tool schema")
		}
		tool.InputSchema = bytes.Clone(tool.InputSchema)
		tools[name] = tool
	}
	return &MCPGateway{tokens, tools}, nil
}

type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (g *MCPGateway) dispatch(ctx context.Context, scope TokenScope, req rpcRequest, matched *ToolResult) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": struct{}{}}, "serverInfo": map[string]string{"name": "ayin-vessel", "version": "0.2"}}, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		type description struct {
			Name        string          `json:"name"`
			Description string          `json:"description,omitempty"`
			InputSchema json.RawMessage `json:"inputSchema"`
		}
		list := []description{}
		for name := range scope.AllowedTools {
			if tool, ok := g.tools[name]; ok {
				list = append(list, description{name, tool.Description, tool.InputSchema})
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &params) != nil {
			return nil, &rpcError{-32602, "invalid tool parameters"}
		}
		out, err := g.call(ctx, scope, params.Name, params.Arguments)
		if err != nil {
			if errors.Is(err, errMCPParams) {
				return nil, &rpcError{-32602, "tool unavailable or invalid parameters"}
			}
			return nil, &rpcError{-32001, "tool result withheld"}
		}
		*matched = out
		return map[string]any{"content": []map[string]string{{"type": "text", "text": out.Text}}}, nil
	default:
		return nil, &rpcError{-32601, "method not found"}
	}
}

func (g *MCPGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// The gateway serves native clients. Browsers have no authorized origins.
	if r.Header.Get("Origin") != "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	scheme, jti, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var scope TokenScope
	if err := g.tokens.WithScope(r.Context(), jti, func(s TokenScope) error { scope = s; return nil }); err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if version := r.Header.Get("MCP-Protocol-Version"); version != "" && version != mcpVersion {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var matched ToolResult
	var req rpcRequest
	reply := rpcReply{Version: "2.0"}
	status := http.StatusOK
	switch {
	case !json.Valid(data):
		reply.Error = &rpcError{-32700, "parse error"}
	case json.Unmarshal(data, &req) != nil || req.Version != "2.0" || req.Method == "":
		reply.Error = &rpcError{-32600, "invalid request"}
	case req.ID == nil && strings.HasPrefix(req.Method, "notifications/"):
		status = http.StatusAccepted
	case len(req.ID) == 0 || (req.ID[0] != '"' && (req.ID[0] < '0' || req.ID[0] > '9') && req.ID[0] != '-'):
		reply.Error = &rpcError{-32600, "invalid request"}
	default:
		reply.ID = req.ID
		// Reading the body can block. Recheck immediately before invoking tools.
		if err := g.tokens.WithScope(r.Context(), jti, func(TokenScope) error { return nil }); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ctx, cancel := context.WithDeadline(r.Context(), scope.ExpiresAt)
		defer cancel()
		reply.Result, reply.Error = g.dispatch(ctx, scope, req, &matched)
	}
	body, err := json.Marshal(reply)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	// One buffered block. No result, raw tool error or partial JSON is sent
	// while the adapter runs. Keep a stalled client from pinning the IAM fence.
	started := false
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	err = g.tokens.WithScope(ctx, jti, func(live TokenScope) error {
		cap, ok := live.AllowedSpaces[matched.SpaceID]
		clearance := min(cap, live.DestClearance)
		if matched.SpaceID != "" && (!ok || matched.EgressRank > clearance) {
			return errUnauthorized
		}
		write := func() error {
			if ctx.Err() != nil || !time.Now().Before(live.ExpiresAt) {
				return errUnauthorized
			}
			rc := http.NewResponseController(w)
			deadline := time.Now().Add(100 * time.Millisecond)
			if live.ExpiresAt.Before(deadline) {
				deadline = live.ExpiresAt
			}
			if err := rc.SetWriteDeadline(deadline); err != nil {
				return err
			}
			w.Header().Set("Content-Type", "application/json")
			started = true
			w.WriteHeader(status)
			if status != http.StatusAccepted {
				if _, err := w.Write(body); err != nil {
					return err
				}
			}
			return rc.Flush()
		}
		if matched.WithActive != nil {
			return matched.WithActive(ctx, int(clearance), write)
		}
		return write()
	})
	if err != nil && !started {
		w.WriteHeader(http.StatusUnauthorized)
	}
}

// Invoke runs a buffered in-process call through the same allowlist, adapter,
// scope and active-version fences as a socket request.
func (g *MCPGateway) Invoke(ctx context.Context, token ScopedToken, name string, args json.RawMessage) (ToolResult, error) {
	var scope TokenScope
	if err := g.tokens.WithScope(ctx, token.JTI, func(s TokenScope) error { scope = s; return nil }); err != nil {
		return ToolResult{}, err
	}
	out, err := g.call(ctx, scope, name, args)
	if err != nil {
		return ToolResult{}, err
	}
	err = g.tokens.WithScope(ctx, token.JTI, func(s TokenScope) error {
		if out.WithActive != nil {
			return out.WithActive(ctx, int(min(s.DestClearance, s.AllowedSpaces[out.SpaceID])), func() error { return nil })
		}
		return nil
	})
	if err != nil {
		return ToolResult{}, err
	}
	return out, nil
}

var errMCPParams = errors.New("tool unavailable or invalid parameters")

func (g *MCPGateway) call(ctx context.Context, scope TokenScope, name string, args json.RawMessage) (ToolResult, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	tool, found := g.tools[name]
	if _, allowed := scope.AllowedTools[name]; !allowed || !found || args[0] != '{' || !json.Valid(args) {
		return ToolResult{}, errMCPParams
	}
	out, err := tool.Call(ctx, scope.clone(), args)
	if err != nil {
		return ToolResult{}, err
	}
	cap, allowed := scope.AllowedSpaces[out.SpaceID]
	if !allowed || !out.EgressRank.valid() || out.EgressRank > min(cap, scope.DestClearance) {
		return ToolResult{}, errUnauthorized
	}
	return out, nil
}
