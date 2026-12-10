package main

import (
	"ayinos/feishu"
	"ayinos/vessel"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/web"
)

func TestRealPiEnvoy(t *testing.T) {
	bin := os.Getenv("AYINOS_TEST_PI")
	if bin == "" {
		bin = "/home/ayin/.local/bin/pi"
		if _, err := os.Stat(bin); errors.Is(err, os.ErrNotExist) {
			t.Skip("Pi binary unavailable")
		}
	}
	for _, restricted := range []bool{false, true} {
		t.Run(fmt.Sprintf("localOnly=%t", restricted), func(t *testing.T) {
			ctx := t.Context()
			cfg := testConfig(t, "eval", "--pi-bin", bin)
			tmp, err := os.MkdirTemp("", "pi-test-")
			requireOK(t, err)
			defer os.RemoveAll(tmp)
			t.Setenv("TMPDIR", tmp)
			repo := filepath.Join(t.TempDir(), "fixture-repo")
			requireOK(t, exec.Command("git", "init", "-q", repo).Run())
			requireOK(t, os.WriteFile(filepath.Join(repo, "fixture-harness"), []byte("#!/bin/sh\nset -eu\ntest \"$PWD\" = /work\ncat >/dev/null\necho approved > receipt\necho complete\n"), 0700))
			for _, args := range [][]string{{"add", "fixture-harness"}, {"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture"}} {
				requireOK(t, exec.Command("git", append([]string{"-C", repo}, args...)...).Run())
			}
			cfg.offlineHarness = "/work/fixture-harness"
			if _, ok := vessel.DiscoverDelegatedCgroupRoot(); !ok {
				cfg.sandboxOptions.AllowPGIDFallbackForTest = true
			}
			cfg.repositoryFile = filepath.Join(t.TempDir(), "repos.json")
			requireOK(t, os.WriteFile(cfg.repositoryFile, []byte(fmt.Sprintf(`{%q:{"git_dir":%q,"source_space_id":"owner:personal","min_egress_rank":1}}`, repo, filepath.Join(repo, ".git"))), 0600))
			var turns atomic.Int32
			var stepDir string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := turns.Add(1)
				if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fixture-upstream" {
					t.Error("upstream auth or route")
					w.WriteHeader(403)
					return
				}
				var payload struct {
					Messages []struct {
						Role    string
						Content json.RawMessage
					}
					Tools []struct{ Function struct{ Name string } }
				}
				requireOK(t, json.NewDecoder(r.Body).Decode(&payload))
				last := payload.Messages[len(payload.Messages)-1]
				w.Header().Set("Content-Type", "text/event-stream")
				write := func(delta map[string]any, finish string) {
					fmt.Fprintf(w, "data: %s\n\n", mustPiJSON(t, map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}))
				}
				call := func(name, args string) {
					write(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call%d", n), "type": "function", "function": map[string]string{"name": name, "arguments": args}}}}, "tool_calls")
				}
				switch n {
				case 1:
					var names []string
					for _, tool := range payload.Tools {
						names = append(names, tool.Function.Name)
					}
					slices.Sort(names)
					if strings.Join(names, ",") != "axis_spawn_run,blackboard_read,blackboard_write,matters_list,ops_read_health,strata_search" {
						t.Errorf("tool set %v", names)
					}
					system := string(payload.Messages[0].Content)
					for _, needle := range []string{"Go 离线调试", "fixture-repo", "实际依赖", "当前时间"} {
						if !strings.Contains(system, needle) {
							t.Errorf("missing context %q", needle)
						}
					}
					dirs, e := filepath.Glob(filepath.Join(tmp, "ayin-pi-*"))
					requireOK(t, e)
					if len(dirs) != 1 {
						t.Fatal("missing private step directory")
					}
					stepDir = dirs[0]
					for _, file := range []string{"models.json", "ayinos-mcp-bridge.mjs", "skills/go-offline-debug/SKILL.md"} {
						data, e := os.ReadFile(filepath.Join(stepDir, file))
						requireOK(t, e)
						if strings.Contains(string(data), "fixture-upstream") {
							t.Error("credential reached Pi")
						}
					}
					data, e := os.ReadFile(filepath.Join(stepDir, "models.json"))
					requireOK(t, e)
					var models struct {
						Providers map[string]struct{ BaseURL, APIKey string }
					}
					requireOK(t, json.Unmarshal(data, &models))
					p := models.Providers["ayin-sentinel"]
					if p.APIKey == "" || p.APIKey == "fixture-upstream" {
						t.Error("missing scoped token")
					}
					unauth, e := http.Post(p.BaseURL+"/chat/completions", "application/json", strings.NewReader("{}"))
					requireOK(t, e)
					unauth.Body.Close()
					if unauth.StatusCode != 401 {
						t.Error("anonymous proxy request")
					}
					write(map[string]any{"content": "checking"}, "")
					call("ops_read_health", "{}")
				case 2:
					if last.Role != "tool" || !strings.Contains(string(last.Content), "vm_rss_kib") {
						t.Errorf("health result %q", last.Content)
					}
					call("blackboard_write", `{"kind":"artifact","summary":"fixture result"}`)
				case 3:
					if !strings.Contains(string(last.Content), "ref_id") {
						t.Errorf("note result %q", last.Content)
					}
					call("axis_spawn_run", `{"repository":"fixture-repo","task":"review fixture"}`)
				case 4:
					if !strings.Contains(string(last.Content), "waiting_gate") {
						t.Errorf("spawn result %q", last.Content)
					}
					call("strata_search", `{"space_id":"owner:personal","query":"restricted"}`)
				case 5:
					if restricted {
						t.Logf("tool output %s", last.Content)
						t.Error("local-only data crossed Sentinel")
					}
					if !strings.Contains(string(last.Content), "cleared-match") || strings.Contains(string(last.Content), "never-send") {
						t.Error("incorrect mixed-rank tool result")
					}
					write(map[string]any{"content": "done"}, "stop")
				default:
					t.Error("unexpected provider turn")
					w.WriteHeader(400)
					return
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()
			data, err := os.ReadFile(cfg.policy)
			requireOK(t, err)
			policy := strings.Replace(string(data), "endpoint: https://api.deepseek.com\n    tls_sni_pin: api.deepseek.com\n    max_egress_rank: 2\n    kind: official_compliant_direct", "endpoint: "+upstream.URL+"\n    max_egress_rank: 2\n    kind: local_loopback", 1)
			cfg.policy = filepath.Join(t.TempDir(), "policy.yaml")
			requireOK(t, os.WriteFile(cfg.policy, []byte(policy), 0600))
			a, err := start(cfg)
			requireOK(t, err)
			defer func() { requireOK(t, a.close()) }()
			a.providers = providerConfig{"fixture-upstream", "fixture-model"}
			rank := axis.T0TrustedAPI
			m := axis.Matter{ID: "pi-matter", Title: "fixture", SpaceID: "owner:personal", MaxEgressRank: rank, Domain: "user.task"}
			checked, err := a.writable(ctx, caller{subject: "owner"}, m)
			requireOK(t, err)
			in := axis.StartRunInput{LiveChat: true, RunInput: axis.RunInput{ID: "pi-chat", MatterID: m.ID, Strategy: "single_agent", TaintEgressRank: rank}, Plan: axis.RunPlan{Goal: "inspect fixture", Single: axis.SingleAgentConfig{AdapterKind: "pi", Model: deepSeekRoute, ReadOnly: true, DestClearance: &rank}}}
			requireOK(t, a.kernel.StartMatterRun(checked, m, in))
			{
				e := fixtureEvent(8, 3)
				e.SpaceID = m.SpaceID
				requireOK(t, fixtureWriter(t, a).PutV2(ctx, e, "restricted never-send"))
			}
			if !restricted {
				e := fixtureEvent(9, 2)
				e.SpaceID = m.SpaceID
				requireOK(t, fixtureWriter(t, a).PutV2(ctx, e, "restricted cleared-match"))
			}
			cmds, err := a.kernel.StrategyCommands(ctx, in.ID, 0)
			requireOK(t, err)
			step, lease, err := chatDispatch(cmds)
			requireOK(t, err)
			g, _ := axis.HumanGrantFrom(checked)
			j := chatAttempt{DispatchStep: step, lease: lease, matter: m.ID, space: m.SpaceID, rank: rank, grant: g, run: in.ID, envoy: "architect"}
			events, unsub := a.stream.Subscribe(web.TicketTarget{MatterID: m.ID, RunID: j.run})
			defer unsub()
			var card atomic.Value
			finalized := make(chan struct{}, 1)
			if !restricted {
				api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case strings.Contains(r.URL.Path, "tenant_access_token"):
						fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture","expire":7200}`)
					case r.URL.Path == "/open-apis/cardkit/v1/cards":
						fmt.Fprint(w, `{"code":0,"data":{"card_id":"child-entity"}}`)
					case r.URL.Path == "/open-apis/im/v1/messages/in/reply":
						fmt.Fprint(w, `{"code":0,"data":{"message_id":"child-reply"}}`)
					case r.URL.Path == "/open-apis/cardkit/v1/cards/child-entity" && r.Method == "PUT":
						b, e := io.ReadAll(r.Body)
						requireOK(t, e)
						card.Store(string(b))
						if strings.Contains(string(b), "succeeded") {
							select {
							case finalized <- struct{}{}:
							default:
							}
						}
						fmt.Fprint(w, `{"code":0}`)
					default:
						t.Errorf("unexpected CardKit request %s %s", r.Method, r.URL.Path)
						w.WriteHeader(404)
					}
				}))
				t.Cleanup(api.Close)
				inbox, e := feishu.OpenDefault(filepath.Join(t.TempDir(), "inbox.db"))
				requireOK(t, e)
				t.Cleanup(func() { requireOK(t, inbox.Close()) })
				config := feishu.Config{AppID: "app", TenantKey: "tenant", ChatID: "chat", AppSecret: "fixture", OwnerOpenID: "owner-id", SurfaceMode: "owner", BaseURL: api.URL, AllowLoopbackInsecure: true}
				bridge, e := feishu.NewBridge(config, inbox)
				requireOK(t, e)
				a.feishu = &liveFeishu{app: a, config: config, inbox: inbox, bridge: bridge}
				j.inbound = &feishu.InboundMessage{Tenant: "tenant", App: "app", ChatID: "chat", SpaceID: j.space, MessageID: "in", ThreadKey: "thread", SenderOpenID: "owner-id"}
			}
			var streamed strings.Builder
			reply, err := a.executeChat(ctx, j, func(d string) { streamed.WriteString(d) })
			if restricted {
				if !errors.Is(err, errLocalChat) || turns.Load() != 4 {
					t.Fatalf("quarantine err=%v turns=%d", err, turns.Load())
				}
			} else {
				requireOK(t, err)
				if reply != "checkingdone" {
					t.Fatal(reply)
				}
			}
			if !strings.Contains(streamed.String(), "checking") || !strings.Contains(streamed.String(), "ops_read_health") {
				t.Fatal("missing stream", streamed.String())
			}
			if _, e := os.Stat(stepDir); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("step directory survived")
			}
			var pending, delta, failed bool
			for len(events) > 0 {
				event := <-events
				failed = failed || event.Type == "dag.node_state" && event.StepID == j.ID && event.State == "failed"
				pending = pending || event.Type == "approval.pending"
				delta = delta || event.Type == "step.delta" && event.Delta == "checking"
			}
			if failed != restricted {
				t.Fatal("unexpected failed event", failed)
			}
			if !pending || !delta {
				t.Fatalf("cockpit pending=%t delta=%t", pending, delta)
			}
			approvals, err := a.kernel.PendingGateApprovals(ctx, "")
			requireOK(t, err)
			if len(approvals) != 1 {
				t.Fatalf("approvals %d", len(approvals))
			}
			item := approvals[0]
			child, err := a.kernel.GetRun(ctx, item.Run)
			requireOK(t, err)
			if child.ParentRunID != in.ID || child.State != "waiting_gate" {
				t.Fatal(child.State)
			}
			parent, err := a.kernel.GetRun(ctx, in.ID)
			requireOK(t, err)
			if parent.State != "waiting_children" || restricted && parent.TaintEgressRank != 3 {
				t.Fatal(parent.State, parent.TaintEgressRank)
			}
			if !restricted {
				body, _ := card.Load().(string)
				for _, v := range []string{item.ID, item.Digest, "批准", "驳回"} {
					if !strings.Contains(body, v) {
						t.Fatal("missing bound CardKit approval")
					}
				}
				tree, e := a.instanceWorktree(item.Run)
				requireOK(t, e)
				if _, e = os.Stat(tree); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("S1 started before approval")
				}
				requireOK(t, a.feishu.approve(ctx, feishu.ApprovalAction{Level: feishu.LevelL2, Tenant: "tenant", App: "app", MessageID: "child-reply", Actor: "owner-id", ApprovalID: item.ID, ActionDigest: item.Digest, Kind: feishu.ActionApprove, EventID: "click"}))
				until := time.Now().Add(8 * time.Second)
				for time.Now().Before(until) {
					parent, e = a.kernel.GetRun(ctx, in.ID)
					requireOK(t, e)
					if parent.State == "succeeded" || parent.State == "failed" {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if parent.State != "succeeded" {
					t.Fatal("approved parent", parent.State)
				}
				select {
				case <-finalized:
				case <-time.After(3 * time.Second):
					t.Fatal("missing completed child card")
				}
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(3 * time.Second):
					t.Fatal("missing terminal parent event")
				case event := <-events:
					for event.Type != "dag.node_state" || event.State != "succeeded" {
						select {
						case event = <-events:
						case <-time.After(3 * time.Second):
							t.Fatal("missing terminal parent event")
						}
					}
				}
				receipt, e := os.ReadFile(filepath.Join(tree, "receipt"))
				requireOK(t, e)
				if string(receipt) != "approved\n" {
					t.Fatal("missing S1 receipt")
				}
				return
			}
			requireOK(t, a.kernel.DecideGateApproval(ctx, axis.GateApprovalDecision{ID: item.ID, Digest: item.Digest, Decision: "reject", Actor: g.Actor, DeliveryID: "test-reject"}, func(_ string, _ int64, apply func() error) error { return apply() }))
			parent, err = a.kernel.GetRun(ctx, in.ID)
			requireOK(t, err)
			if parent.State != "failed" {
				t.Fatal("unsettled join", parent.State)
			}
		})
	}
}
func mustPiJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	requireOK(t, err)
	return string(b)
}
