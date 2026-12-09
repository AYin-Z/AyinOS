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
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"ayinos/axis"
	"ayinos/cmd/internal/registry"
	"ayinos/lens"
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
	externalGroup bool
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

func (a *application) runLiveDeepSeek(ctx context.Context, matterID, runID, stepID, spaceID string, rank axis.EgressRank, envoyID, prompt string, onDelta func(string)) (string, int, error) {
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
	if !ok || j.ID != stepID || j.Model != deepSeekRoute || j.AdapterKind != "in_process" || rank > j.DestClearance || j.run != runID || j.matter != matterID || j.space != spaceID {
		return "", 0, axis.ErrAccessDenied
	}
	inScope := slices.ContainsFunc(p.IAM.Spaces, func(pattern string) bool { ok, _ := path.Match(pattern, spaceID); return ok })
	if !inScope && !(j.externalGroup && rank == axis.T2Shareable && strings.HasPrefix(spaceID, "external:")) {
		return "", 0, axis.ErrAccessDenied
	}
	board, err := a.kernel.RecentChatHistory(ctx, runID, stepID, matterID, spaceID, rank)
	if err != nil {
		return "", 0, err
	}
	messages := []chatMessage{{"system", p.Persona.RolePrompt + "\n" + p.Persona.ResponseStyle}}
	for _, b := range board {
		role := "assistant"
		if b.HumanAuthored() {
			role = "user"
		}
		messages = append(messages, chatMessage{role, b.Summary})
	}
	messages = append(messages, chatMessage{"user", prompt})
	data, err := json.Marshal(struct {
		Model    string        `json:"model"`
		Stream   bool          `json:"stream"`
		Messages []chatMessage `json:"messages"`
	}{a.providers.deepseekModel, true, messages})
	if err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.deepseek.com/v1/chat/completions", bytes.NewReader(data))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+a.providers.deepseekKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := a.sentinel.Client(runID, "deepseek-official", vessel.EgressRank(rank)).Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("DeepSeek HTTP %d", resp.StatusCode)
	}
	reply, tokens, err := readDeepSeekStream(resp.Body, onDelta)
	if tokens == 0 {
		chars := utf8.RuneCountInString(reply)
		for _, m := range messages {
			chars += utf8.RuneCountInString(m.Content)
		}
		tokens = (chars + 3) / 4
	}
	return reply, tokens, err
}

func readDeepSeekStream(body io.Reader, onDelta func(string)) (string, int, error) {
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 4096), 1<<20)
	var reply strings.Builder
	var tokens int
	for scan.Scan() {
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" && reply.Len() > 0 {
			return reply.String(), tokens, nil
		}
		var chunk struct {
			Choices []struct{ Delta struct{ Content string } }
			Usage   struct {
				TotalTokens int `json:"total_tokens"`
			}
			Error json.RawMessage
		}
		if json.Unmarshal([]byte(data), &chunk) != nil || len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return "", tokens, errors.New("invalid DeepSeek stream")
		}
		if chunk.Usage.TotalTokens > 0 {
			tokens = chunk.Usage.TotalTokens
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta.Content
		if reply.Len()+len(delta) > 4<<20 {
			return "", tokens, errors.New("DeepSeek reply exceeded limit")
		}
		reply.WriteString(delta)
		if delta != "" && onDelta != nil {
			onDelta(delta)
		}
	}
	if err := scan.Err(); err != nil {
		return "", tokens, err
	}
	return "", tokens, io.ErrUnexpectedEOF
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
	if err := a.kernel.ActivateLease(ctx, j.lease, nil, nil); err != nil {
		a.failUnstartedChat(ctx, j, start)
		return "", err
	}
	ctx = context.WithValue(ctx, chatAttemptKey{}, j)
	event := web.StreamEvent{WriterEpoch: 1, GrantEpoch: j.grant.Epoch, Type: "step.delta", RunID: j.run, MatterID: j.matter, StepID: j.ID}
	reply, tokens, err := a.runLiveDeepSeek(ctx, j.matter, j.run, j.ID, j.space, j.rank, j.envoy, j.Goal, func(delta string) {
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
		err = a.kernel.CompleteChatStep(j.grant.Context(end), j.run, j.ID, j.lease, 1, j.matter, j.rank, chatSummary(j.Goal), chatSummary(reply))
	}
	if err != nil {
		state = "failed"
		if e := a.kernel.SettleStrategyStep(end, j.run, j.ID, j.lease, 1, axis.StepFailed); e != nil {
			return "", errors.Join(err, e)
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
	a.stream.Publish(web.StreamEvent{WriterEpoch: 1, GrantEpoch: j.grant.Epoch, Type: "dag.node_state", RunID: j.run, MatterID: j.matter, StepID: j.ID, State: state})
}
