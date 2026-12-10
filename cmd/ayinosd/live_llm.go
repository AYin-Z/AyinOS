package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"slices"

	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"ayinos/axis"
	"ayinos/cmd/internal/registry"
	"ayinos/feishu"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

const deepSeekRoute = "deepseek-official"

type providerConfig struct{ deepseekKey, deepseekModel string }

func LoadProvidersEnv(path string) (providerConfig, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return providerConfig{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return providerConfig{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return providerConfig{}, errors.New("providers require a 0600 regular file")
	}
	var cfg providerConfig
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, v, ok := strings.Cut(line, "=")
		if !ok {
			return providerConfig{}, errors.New("invalid provider assignment")
		}
		switch strings.TrimSpace(key) {
		case "DEEPSEEK_API_KEY":
			cfg.deepseekKey = strings.TrimSpace(v)
		case "DEEPSEEK_MODEL":
			cfg.deepseekModel = strings.TrimSpace(v)
		}
	}
	if err := scan.Err(); err != nil {
		return providerConfig{}, err
	}
	if cfg.deepseekKey == "" {
		return providerConfig{}, errors.New("missing DeepSeek credential")
	}
	if cfg.deepseekModel == "" {
		cfg.deepseekModel = "deepseek-chat"
	}
	return cfg, nil
}

func (a *application) chatPersona(id, prompt string) (registry.Envoy, string, error) {
	prompt = strings.TrimSpace(prompt)
	if id == "" {
		id = "secretary"
	}
	for _, pair := range [][2]string{{"@架构师", "architect"}, {"@architect", "architect"}, {"@项目经理", "project-manager"}, {"@pm", "project-manager"}, {"@老师", "teacher"}, {"@teacher", "teacher"}, {"@秘书", "secretary"}, {"@secretary", "secretary"}} {
		if rest, ok := strings.CutPrefix(prompt, pair[0]); ok {
			r, _ := utf8.DecodeRuneInString(rest)
			if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') {
				continue
			}
			id = pair[1]
			prompt = strings.TrimSpace(strings.TrimLeft(rest, " :：,，"))
			break
		}
	}
	for _, e := range a.registry.Envoys {
		if e.Persona.ID == id {
			return e, prompt, nil
		}
	}
	return registry.Envoy{}, "", badRequest
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type chatAttempt struct {
	inbound       *feishu.InboundMessage
	externalGroup bool
	evidence      *chatEvidence
	axis.DispatchStep
	lease, run, matter, space, envoy string
	rank                             axis.EgressRank
	grant                            axis.HumanGrant
}
type chatAttemptKey struct{}

func chatDispatch(cmds []axis.CommittedCommand) (axis.DispatchStep, string, error) {
	for _, cmd := range cmds {
		if cmd.Kind == "DispatchStep" {
			var step axis.DispatchStep
			err := json.Unmarshal(cmd.Arguments, &step)
			return step, cmd.LeaseID, err
		}
	}
	return axis.DispatchStep{}, "", axis.ErrTransition
}

func (a *application) runEnvoyChat(ctx context.Context, matterID, runID, stepID, spaceID string, rank axis.EgressRank, envoyID, prompt string, onDelta func(string)) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	p, prompt, err := a.chatPersona(envoyID, prompt)
	if err != nil {
		return "", 0, err
	}
	if p.IAM.Rank == nil || rank > axis.EgressRank(*p.IAM.Rank) {
		return "", 0, axis.ErrAccessDenied
	}
	j, ok := ctx.Value(chatAttemptKey{}).(chatAttempt)
	if !ok || j.ID != stepID || j.Model != deepSeekRoute || j.AdapterKind != a.chatAdapterKind() || rank > j.DestClearance || j.run != runID || j.matter != matterID || j.space != spaceID {
		return "", 0, axis.ErrAccessDenied
	}
	inScope := slices.ContainsFunc(p.IAM.Spaces, func(pattern string) bool { ok, _ := path.Match(pattern, spaceID); return ok })
	if j.externalGroup && (rank != axis.T2Shareable || !strings.HasPrefix(spaceID, "external:")) || !j.externalGroup && !inScope {
		return "", 0, axis.ErrAccessDenied
	}
	board, err := a.kernel.RecentChatHistory(ctx, runID, stepID, matterID, spaceID, rank)
	if err != nil {
		return "", 0, err
	}
	messages := []any{chatMessage{"system", p.Persona.RolePrompt + "\n" + p.Persona.ResponseStyle}}
	for _, b := range board {
		role := "assistant"
		if b.HumanAuthored() {
			role = "user"
		}
		messages = append(messages, chatMessage{role, b.Summary})
	}
	messages = append(messages, chatMessage{"user", prompt})
	defs := a.readTools()
	if a.piBin != "" {
		defs = a.envoyTools()
	}
	allowed := map[string]struct{}{}
	names := map[string]string{}
	schemas := []any{}
	for _, name := range p.IAM.Tools {
		def, ok := defs[name]
		if !ok || j.externalGroup && name != "strata.search" || name == "ops.read.health" && (spaceID != "owner:personal" || j.grant.Actor != axis.AuthenticatedIdentity("owner", "human")) {
			continue
		}
		if (name == "axis.spawn_run" || name == "blackboard.write") && (j.externalGroup || j.grant.Actor != axis.AuthenticatedIdentity("owner", "human")) {
			continue
		}
		wire := strings.ReplaceAll(name, ".", "_")
		allowed[name] = struct{}{}
		names[wire] = name
		schemas = append(schemas, map[string]any{"type": "function", "function": map[string]any{"name": wire, "description": def.Description, "parameters": def.InputSchema}})
	}
	deadline, _ := ctx.Deadline()
	token, err := a.issueToken(ctx, deepSeekRoute, vessel.TokenScope{Subject: "run:" + runID, MatterID: matterID, RunID: runID, StepID: stepID, LeaseID: j.lease, WriterEpoch: 1, GrantEpoch: j.grant.Epoch, DestClearance: vessel.EgressRank(rank), AllowedSpaces: map[string]vessel.EgressRank{spaceID: vessel.EgressRank(rank)}, AllowedTools: allowed, ExpiresAt: deadline})
	if err != nil {
		return "", 0, err
	}
	defer a.tokens.Revoke(token.JTI)
	if j.evidence == nil {
		j.evidence = &chatEvidence{}
	}
	j.evidence.token = token.JTI
	ctx = context.WithValue(ctx, chatEvidenceKey{}, j.evidence)
	if a.piBin != "" {
		return a.runPiEnvoy(ctx, j, p, messages, token, onDelta)
	}
	return a.runLiveDeepSeek(ctx, runID, rank, messages, schemas, names, token, onDelta)
}
func (a *application) runLiveDeepSeek(ctx context.Context, runID string, rank axis.EgressRank, messages, schemas []any, names map[string]string, token vessel.ScopedToken, onDelta func(string)) (string, int, error) {
	var accumulated strings.Builder
	total := 0
	for turn := 0; turn < 6; turn++ {
		payload := map[string]any{"model": a.providers.deepseekModel, "stream": true, "messages": messages}
		if len(schemas) > 0 {
			payload["tools"] = schemas
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return "", total, err
		}
		result, err := a.deepSeekTurn(ctx, runID, rank, data, onDelta)
		tokens := result.tokens
		if tokens == 0 && err == nil {
			tokens = (len(data) + len(result.content) + 3) / 4
		}
		total += tokens
		if err != nil {
			return "", total, err
		}
		accumulated.WriteString(result.content)
		if result.finish == "stop" {
			return accumulated.String(), total, nil
		}
		if turn == 5 {
			break
		}
		messages = append(messages, map[string]any{"role": "assistant", "content": result.content, "tool_calls": result.calls})
		for _, call := range result.calls {
			name, ok := names[call.Function.Name]
			if !ok {
				return "", total, errors.New("DeepSeek requested an unavailable tool")
			}
			out, err := a.mcp.Invoke(ctx, token, name, json.RawMessage(call.Function.Arguments))
			if err != nil && !errors.Is(err, errLocalChat) {
				return "", total, err
			}
			content := "Tool result withheld"
			if err == nil {
				content = out.Text
				if len(content) > 4096 {
					content = strings.ToValidUTF8(content[:4093], "") + "…"
				}
			}
			messages = append(messages, map[string]string{"role": "tool", "tool_call_id": call.ID, "content": content})
			if errors.Is(err, errLocalChat) {
				break
			}
		}
	}
	return "", total, errors.New("DeepSeek reached the six-turn limit")
}

var errLocalChat = errors.New(feishu.ClearanceNotice)

type chatEvidenceKey struct{}
type chatEvidence struct {
	localOnly atomic.Bool
	mu        sync.Mutex
	token     string
	refs      []strata.VersionRef
}

func (e *chatEvidence) deliver(ctx context.Context, a *application, cap vessel.EgressRank, send func() error) error {
	e.mu.Lock()
	refs := slices.Clone(e.refs)
	e.mu.Unlock()
	if len(refs) == 0 {
		return send()
	}
	return a.user.WithActiveVersions(ctx, refs, int(cap), send)
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type deepSeekResult struct {
	content, finish string
	calls           []toolCall
	tokens          int
}

func (a *application) deepSeekTurn(ctx context.Context, runID string, rank axis.EgressRank, data []byte, onDelta func(string)) (deepSeekResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.deepseek.com/v1/chat/completions", bytes.NewReader(data))
	if err != nil {
		return deepSeekResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+a.providers.deepseekKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := a.sentinel.Client(runID, "deepseek-official", vessel.EgressRank(rank)).Do(req)
	if err != nil {
		return deepSeekResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return deepSeekResult{}, fmt.Errorf("DeepSeek HTTP %d", resp.StatusCode)
	}
	return readDeepSeekStream(resp.Body, onDelta)
}
func readDeepSeekStream(body io.Reader, onDelta func(string)) (deepSeekResult, error) {
	var out deepSeekResult
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 4096), 1<<20)
	var reply strings.Builder
	size := 0
	for scan.Scan() {
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			out.content = reply.String()
			if out.finish == "" && reply.Len() > 0 && len(out.calls) == 0 {
				out.finish = "stop"
			}
			switch out.finish {
			case "stop":
				if len(out.calls) == 0 && reply.Len() > 0 {
					return out, nil
				}
			case "tool_calls":
				if len(out.calls) > 0 {
					ids := map[string]bool{}
					for _, c := range out.calls {
						if c.ID == "" || ids[c.ID] || c.Function.Name == "" || !json.Valid([]byte(c.Function.Arguments)) {
							return out, errors.New("invalid tool call")
						}
						ids[c.ID] = true
					}
					return out, nil
				}
			}
			return out, errors.New("incomplete DeepSeek turn")
		}
		size += len(data)
		if size > 4<<20 {
			return out, errors.New("DeepSeek response exceeded limit")
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string
					Calls   []struct {
						Index int
						toolCall
					} `json:"tool_calls"`
				}
				Finish string `json:"finish_reason"`
			}
			Usage struct {
				Total int `json:"total_tokens"`
			}
			Error json.RawMessage
		}
		if json.Unmarshal([]byte(data), &chunk) != nil || len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return out, errors.New("invalid DeepSeek stream")
		}
		if chunk.Usage.Total > 0 {
			out.tokens = chunk.Usage.Total
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		c := chunk.Choices[0]
		if out.finish != "" {
			return out, errors.New("unexpected data after finish")
		}
		for _, part := range c.Delta.Calls {
			if part.Index < 0 || part.Index >= 16 {
				return out, errors.New("invalid tool call index")
			}
			for len(out.calls) <= part.Index {
				out.calls = append(out.calls, toolCall{Type: "function"})
			}
			call := &out.calls[part.Index]
			call.ID += part.ID
			call.Function.Name += part.Function.Name
			call.Function.Arguments += part.Function.Arguments
		}
		reply.WriteString(c.Delta.Content)
		if onDelta != nil && c.Delta.Content != "" {
			onDelta(c.Delta.Content)
		}
		out.finish = c.Finish
	}
	if err := scan.Err(); err != nil {
		return out, err
	}
	return out, io.ErrUnexpectedEOF
}

func chatSummary(s string) string {
	r := []rune(s)
	if len(r) > 800 {
		return string(r[:799]) + "…"
	}
	return s
}

func (a *application) executeChat(ctx context.Context, j chatAttempt, cardDelta func(string)) (string, error) {
	start := time.Now()
	if j.AdapterKind == "pi" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		h := piLifetime{cancel: cancel, done: make(chan struct{})}
		if _, loaded := a.piSteps.LoadOrStore(j.lease, h); loaded {
			return "", axis.ErrTransition
		}
		defer a.piSteps.Delete(j.lease)
		defer close(h.done)
	}
	if err := a.kernel.ActivateLease(ctx, j.lease, nil, nil); err != nil {
		a.failUnstartedChat(ctx, j, start)
		return "", err
	}
	if j.evidence == nil {
		j.evidence = &chatEvidence{}
	}
	ctx = context.WithValue(ctx, chatAttemptKey{}, j)
	event := web.StreamEvent{WriterEpoch: 1, GrantEpoch: j.grant.Epoch, Type: "step.delta", RunID: j.run, MatterID: j.matter, StepID: j.ID}
	reply, tokens, err := a.runEnvoyChat(ctx, j.matter, j.run, j.ID, j.space, j.rank, j.envoy, j.Goal, func(delta string) {
		event.WithActive = func(ctx context.Context, send func() error) error {
			return j.evidence.deliver(ctx, a, vessel.EgressRank(j.rank), send)
		}
		event.Delta = delta
		a.stream.Publish(event)
		if cardDelta != nil {
			cardDelta(delta)
		}
	})
	end, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	state := "succeeded"
	if err == nil {
		summary := chatSummary(reply)
		// Source versions can be withdrawn later. Keep an independent receipt
		// in durable history instead of replaying text derived from Strata.
		if len(j.evidence.refs) > 0 {
			summary = "本轮已查询 Strata；后续对话需重新检索。"
		}
		err = a.kernel.CompleteChatStep(j.grant.Context(end), j.run, j.ID, j.lease, 1, j.matter, j.rank, chatSummary(j.Goal), summary)
	}
	if err != nil {
		if errors.Is(err, errLocalChat) {
			event.WithActive = nil
			event.Delta = errLocalChat.Error()
			a.stream.Publish(event)
		}
		state = "failed"
		if e := a.kernel.SettleStrategyStep(end, j.run, j.ID, j.lease, 1, axis.StepFailed); e != nil && !(errors.Is(e, axis.ErrTransition) && errors.Is(err, errLocalChat)) {
			err = errors.Join(err, e)
		}
	}
	a.publishChatOutcome(end, j, start, tokens, state)
	return reply, err
}

func (a *application) failUnstartedChat(ctx context.Context, j chatAttempt, start time.Time) {
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := a.kernel.FailUnstartedChat(end, j.run, j.ID, j.lease, 1)
	if err == nil {
		a.publishChatOutcome(end, j, start, 0, "failed")
	} else if !errors.Is(err, axis.ErrTransition) {
		log.Print("failed to reconcile unstarted chat lease")
	}
}

func (a *application) publishChatOutcome(ctx context.Context, j chatAttempt, start time.Time, tokens int, state string) {
	signals, _ := json.Marshal(map[string]any{"first_pass": state == "succeeded", "error": state == "failed", "latency_ms": time.Since(start).Milliseconds(), "token_estimate": tokens})
	if e := a.traces.RecordStepSignal(ctx, lens.StepSignal{SignalID: "chat-" + j.lease, RunID: j.run, StepID: j.ID, ContextBucket: j.space, ModelRoute: deepSeekRoute, ProxySignalsJSON: signals, RecordedAt: a.kernel.DomainClock().Now()}); e != nil {
		log.Print("failed to record live chat telemetry")
	}
	if j.AdapterKind == "pi" && state != "failed" {
		snapshot, err := a.kernel.GetRun(ctx, j.run)
		if err != nil {
			return
		}
		state = snapshot.State
	}
	a.stream.Publish(web.StreamEvent{WriterEpoch: 1, GrantEpoch: j.grant.Epoch, Type: "dag.node_state", RunID: j.run, MatterID: j.matter, StepID: j.ID, State: state})
}
