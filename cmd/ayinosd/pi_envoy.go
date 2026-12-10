package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ayinos/axis"
	"ayinos/cmd/internal/registry"
	"ayinos/vessel"
)

// Pi 0.73 loads explicit extensions even with discovery disabled. Tool schemas
// and names come from the live scoped gateway, never from user prompt text.
const piBridge = `export default async function(pi) {
  let id = 0;
  async function rpc(method, params, signal) {
    const response = await fetch(process.env.AYINOS_STEP_MCP_URL, {
      method: "POST", signal,
      headers: {"Content-Type":"application/json", Authorization:"Bearer " + process.env.AYINOS_STEP_TOKEN},
      body: JSON.stringify({jsonrpc:"2.0", id:++id, method, params})
    });
    if (!response.ok) throw new Error("Step gateway denied request");
    const reply = await response.json();
    if (reply.error) throw new Error("Step tool result withheld");
    return reply.result;
  }
  for (const tool of (await rpc("tools/list", {})).tools) {
    pi.registerTool({
      name: tool.name.replaceAll(".", "_"), label: tool.name,
      description: tool.description, parameters: tool.inputSchema,
      execute: async (_id, args, signal) => {
        const result = await rpc("tools/call", {name:tool.name, arguments:args}, signal);
        return {content:result.content, details:{}};
      }
    });
  }
}`

type piLifetime struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (a *application) chatAdapterKind() string {
	if a.piBin != "" {
		return "pi"
	}
	return "in_process"
}

func (a *application) runPiEnvoy(parent context.Context, j chatAttempt, envoy registry.Envoy, messages []any, token vessel.ScopedToken, onDelta func(string)) (reply string, tokens int, err error) {
	defer func() {
		if err != nil {
			log.Printf("Pi step failed run=%q step=%q: %v", j.run, j.ID, err)
		}
	}()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	select {
	case a.piSlots <- struct{}{}:
		defer func() { <-a.piSlots }()
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
	dir, err := os.MkdirTemp("", "ayin-pi-")
	if err != nil {
		return "", 0, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", 0, err
	}
	base := &url.URL{Scheme: "http", Host: listener.Addr().String()}
	var denied atomic.Bool
	var turns atomic.Int32
	wireNames := make(map[string]bool, len(token.AllowedTools))
	for name := range token.AllowedTools {
		wireNames[strings.ReplaceAll(name, ".", "_")] = true
	}
	var requests sync.Mutex
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Origin") != "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token.JTI)) != 1 {
			w.WriteHeader(401)
			return
		}
		requests.Lock()
		defer requests.Unlock()
		switch r.URL.RequestURI() {
		case "/mcp":
			a.mcp.ServeHTTP(w, r)
		case "/v1/chat/completions":
			reject := func(status int, cause error) {
				log.Printf("Pi chat/completions run=%q HTTP %d: %v", j.run, status, cause)
				w.WriteHeader(status)
			}
			if turns.Add(1) > 6 {
				if j.evidence.localOnly.Load() {
					denied.Store(true)
					reject(403, errLocalChat)
					return
				}
				reject(429, errors.New("turn limit reached"))
				return
			}
			body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
			if e != nil {
				reject(413, e)
				return
			}
			var envelope struct {
				Tools []struct {
					Type     string
					Function struct{ Name string }
				}
				Model  string
				Stream bool
			}
			if e := json.Unmarshal(body, &envelope); e != nil {
				reject(400, e)
				return
			}
			if envelope.Model != a.providers.deepseekModel || !envelope.Stream {
				reject(400, errors.New("invalid model or streaming mode"))
				return
			}
			// Reject startup with a missing bridge or an unexpected native tool.
			names := make(map[string]bool, len(envelope.Tools))
			for _, tool := range envelope.Tools {
				name := tool.Function.Name
				if !wireNames[name] || names[name] || tool.Type != "function" {
					reject(403, errors.New("unexpected tool declaration"))
					return
				}
				names[name] = true
			}
			if len(names) != len(token.AllowedTools) {
				reject(403, errors.New("incomplete tool list"))
				return
			}
			req, e := http.NewRequestWithContext(r.Context(), "POST", a.deepSeekEndpoint+"/v1/chat/completions", bytes.NewReader(body))
			if e != nil {
				reject(500, e)
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set("Authorization", "Bearer "+a.providers.deepseekKey)
			client := a.sentinel.Client(j.run, "deepseek-official", vessel.EgressRank(j.rank))
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			resp, e := client.Do(req)
			if e != nil {
				log.Printf("Pi chat/completions run=%q: %v", j.run, e)
				if errors.Is(e, errLocalChat) {
					denied.Store(true)
				}
				w.WriteHeader(403)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				log.Printf("Pi chat/completions run=%q upstream HTTP %d", j.run, resp.StatusCode)
				http.Error(w, "upstream unavailable", 502)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			writer := http.NewResponseController(w)
			buf := make([]byte, 16384)
			for {
				n, e := resp.Body.Read(buf)
				if n > 0 {
					if _, we := w.Write(buf[:n]); we != nil {
						log.Printf("Pi stream write run=%q: %v", j.run, we)
						return
					}
					if e := writer.Flush(); e != nil {
						log.Printf("Pi stream flush run=%q: %v", j.run, e)
						return
					}
				}
				if e != nil {
					if !errors.Is(e, io.EOF) {
						log.Printf("Pi upstream stream run=%q: %v", j.run, e)
					}
					return
				}
			}
		default:
			w.WriteHeader(404)
		}
	})
	serve := func(l net.Listener, h http.Handler) func() {
		srv := &http.Server{Handler: h, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 0, MaxHeaderBytes: 16 << 10}
		done := make(chan struct{})
		var serveErr error
		go func() { defer close(done); serveErr = srv.Serve(l) }()
		return func() {
			cancel()
			end, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			if e := srv.Shutdown(end); e != nil {
				err = errors.Join(err, e, srv.Close())
			}
			<-done
			if !errors.Is(serveErr, http.ErrServerClosed) {
				err = errors.Join(err, serveErr)
			}
		}
	}
	defer serve(listener, handler)()
	// A fixed reverse proxy is the only socket mounted into Pi's private network.
	sock, e := net.Listen("unix", filepath.Join(dir, "step.sock"))
	if e != nil {
		return "", 0, e
	}
	relay := httputil.NewSingleHostReverseProxy(base)
	transport := &http.Transport{DisableKeepAlives: true}
	relay.Transport = transport
	relay.FlushInterval = -1
	defer serve(sock, relay)()
	write := func(name, body string) error { return os.WriteFile(filepath.Join(dir, name), []byte(body), 0600) }
	provider := map[string]any{
		"api": "openai-completions", "apiKey": token.JTI, "baseUrl": base.String() + "/v1",
		"compat": map[string]any{
			"maxTokensField": "max_tokens", "supportsStrictMode": false, "supportsStore": false,
			"requiresReasoningContentOnAssistantMessages": true, "thinkingFormat": "deepseek",
			"supportsDeveloperRole": false, "supportsReasoningEffort": false,
		},
		"models": []map[string]string{{"id": a.providers.deepseekModel}},
	}
	models, e := json.Marshal(map[string]any{"providers": map[string]any{"ayin-sentinel": provider}})
	if e != nil {
		return "", 0, e
	}
	if e = write("models.json", string(models)); e != nil {
		return "", 0, e
	}
	if e = write("ayinos-mcp-bridge.mjs", piBridge); e != nil {
		return "", 0, e
	}
	if e = write("settings.json", `{"retry":{"enabled":false},"compaction":{"enabled":false}}`); e != nil {
		return "", 0, e
	}
	var system strings.Builder
	fmt.Fprintf(&system, "%s\n%s\n当前时间 %s\n", envoy.Persona.RolePrompt, envoy.Persona.ResponseStyle, time.Now().Local().Format(time.RFC3339))
	if _, ok := token.AllowedTools["strata.search"]; ok {
		fmt.Fprintf(&system, "当前空间 %s。涉及用户身份或过往信息时，先用 strata_search 在当前空间检索，再依据返回的记录简要回答。\n", j.space)
	}
	if _, ok := token.AllowedTools["axis.spawn_run"]; ok {
		var names []string
		for path, src := range a.repositories {
			if src.SourceSpaceID == j.space && src.MinEgressRank <= j.rank {
				names = append(names, filepath.Base(path))
			}
		}
		slices.Sort(names)
		fmt.Fprintf(&system, "登记仓库 %s\n", strings.Join(names, ", "))
	}
	if e = os.Mkdir(filepath.Join(dir, "skills"), 0700); e != nil {
		return "", 0, e
	}
	for _, id := range envoy.Persona.PreferredSkills {
		s := a.registry.Skills[id]
		if s.Lifecycle != "active" || s.Floor == nil || *s.Floor > int(token.DestClearance) {
			continue
		}
		if e = os.Mkdir(filepath.Join(dir, "skills", id), 0700); e != nil {
			return "", 0, e
		}
		// Pi requires name and description. Supply the cleared body directly too:
		// this Envoy deliberately has no filesystem read tool.
		body := fmt.Sprintf("---\nname: %s\ndescription: %s\n%s", id, strings.Join(s.Triggers, ", "), strings.TrimPrefix(s.Source, "---\n"))
		if e = write(filepath.Join("skills", id, "SKILL.md"), body); e != nil {
			return "", 0, e
		}
		fmt.Fprintf(&system, "\n[%s]\n%s\n", id, s.Body)
	}
	if e = write("system.md", system.String()); e != nil {
		return "", 0, e
	}
	transcript, e := json.Marshal(messages[1:])
	if e != nil {
		return "", 0, e
	}
	runner := vessel.PiHarnessAdapter{Binary: a.piBin, Result: func(text string, n int) { reply, tokens = text, n },
		Step: vessel.PiStep{Directory: dir, Endpoint: base.String(), Token: token.JTI, Model: a.providers.deepseekModel, OnDelta: onDelta, OnTool: func(name string) {
			if wireNames[name] && onDelta != nil {
				onDelta("\n[工具 " + name + "]\n")
			}
		}}}
	handle, e := runner.Start(ctx, axis.DispatchEnvelope{MatterID: j.matter, RunID: j.run, StepID: j.ID, LeaseID: j.lease, WriterEpoch: 1, DestClearance: j.rank, Goal: "对话记录（最后一条是当前请求）\n" + string(transcript)})
	if e != nil {
		return "", 0, e
	}
	// Wait for namespace exit on every path, including cancellation.
	err = handle.Wait(context.WithoutCancel(ctx))
	if denied.Load() || j.evidence.localOnly.Load() {
		return "", tokens, errLocalChat
	}
	return
}
