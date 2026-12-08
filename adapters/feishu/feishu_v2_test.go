package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testInbox(t *testing.T, limit int) (*Inbox, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "inbox.db")
	i, err := Open(path, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := i.Close(); err != nil {
			t.Error(err)
		}
	})
	return i, path
}

func messageJSON(kind, thread, root, rootAlias, chat, app, id string) []byte {
	return []byte(fmt.Sprintf(`{"schema":"2.0","header":{
		"tenant_key":"tenant-a","app_id":%q,"event_id":%q,"event_type":"im.message.receive_v1"
	},"event":{
		"sender":{"sender_type":%q,"sender_id":{"open_id":"human"}},
		"message":{"message_id":%q,"chat_id":%q,"thread_id":%q,"root_id":%q,"root_message_id":%q,
			"message_type":"text","content":"{\"text\":\"hello\"}"}
	}}`, app, "delivery-"+id, kind, id, chat, thread, root, rootAlias))
}

func TestCanonicalThreadAndBotSuppression(t *testing.T) {
	for _, tc := range []struct {
		thread, root, alias, want string
	}{
		{"thread", "root", "normalized-root", "thread"},
		{"", "root", "", "root"},
		{"", "", "normalized-root", "normalized-root"},
		{"", "", "", "reply"},
	} {
		raw := messageJSON("user", tc.thread, tc.root, tc.alias, "chat-a", "app-a", "reply")
		addr, err := ParseMessageThread(raw)
		if err != nil || addr != (ThreadAddress{"tenant-a", "chat-a", tc.want}) {
			t.Fatalf("thread address = %+v, %v, want %s", addr, err, tc.want)
		}
	}
	if _, err := ParseMessageThread(messageJSON("user", "", "root", "", "", "app-a", "reply")); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("unscoped root: %v", err)
	}
	ctx := context.Background()
	i, err := OpenProject(filepath.Join(t.TempDir(), "inbox.db"), 1, GroupBinding{
		App: "app-a", Tenant: "tenant-a", Chat: "chat-a", Space: "external:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer i.Close()
	for _, kind := range []string{"", "app", "bot"} {
		raw := messageJSON(kind, "thread", "root", "", "chat-a", "app-a", "same-message")
		if _, err := ParseMessageThread(raw); !errors.Is(err, ErrIgnored) {
			t.Fatalf("%s routed: %v", kind, err)
		}
		if _, err := i.Receive(ctx, raw, time.Now()); !errors.Is(err, ErrIgnored) {
			t.Fatalf("%s ingested: %v", kind, err)
		}
	}
	var rows int
	if err := i.db.QueryRow("SELECT (SELECT count(*) FROM deliveries_seen)+(SELECT count(*) FROM messages)").Scan(&rows); err != nil || rows != 0 {
		t.Fatal("suppressed sender reached inbox ledger", rows, err)
	}
	// Sharing the same message and delivery IDs proves suppression precedes
	// both the dedup tables and the existing monthly reservation.
	raw := messageJSON("user", "thread", "root", "", "chat-a", "app-a", "same-message")
	ack, err := i.Receive(ctx, raw, time.Now())
	if err != nil || !ack.ReplyReserved {
		t.Fatalf("human message = %+v, %v", ack, err)
	}
}

func reactionJSON(tenant, operator, emoji string) []byte {
	return []byte(fmt.Sprintf(`{"schema":"2.0","header":{
		"tenant_key":%q,"app_id":"app-a","event_id":"reaction-delivery","event_type":"im.message.reaction.created_v1"
	},"event":{
		"message_id":"reply","operator_type":%q,"user_id":{"open_id":"human"},"reaction_type":{"emoji_type":%q}
	}}`, tenant, operator, emoji))
}

func TestReactionDedupPersistsAndIsTenantScoped(t *testing.T) {
	i, path := testInbox(t, DefaultMonthlyLimit)
	ctx := context.Background()
	thread := ThreadAddress{"tenant-a", "chat-a", "thread-from-sent-receipt"}
	if err := i.TrackReactionTarget(ctx, "app-a", "reply", thread); err != nil {
		t.Fatal(err)
	}
	if f, err := i.ReceiveReaction(ctx, reactionJSON("tenant-a", "app", "THUMBSDOWN")); err != nil || f != nil {
		t.Fatalf("bot feedback = %+v, %v", f, err)
	}
	if f, err := i.ReceiveReaction(ctx, reactionJSON("tenant-a", "user", "THUMBSUP")); err != nil || f != nil {
		t.Fatalf("other emoji feedback = %+v, %v", f, err)
	}
	raw := reactionJSON("tenant-a", "user", "THUMBSDOWN")
	f, err := i.ReceiveReaction(ctx, raw)
	if err != nil || f == nil || f.Thread != thread || f.Signal != "rework" ||
		!f.PromptCorrection || f.Actor != "human" || f.MessageID != "reply" {
		t.Fatalf("negative feedback = %+v, %v", f, err)
	}
	reopened, err := Open(path, DefaultMonthlyLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if f, err := reopened.ReceiveReaction(ctx, raw); err != nil || f != nil {
		t.Fatalf("redelivered feedback = %+v, %v", f, err)
	}
	thread.Tenant = "tenant-b"
	other := reactionJSON("tenant-b", "user", "THUMBSDOWN")
	if _, err := reopened.ReceiveReaction(ctx, other); !errors.Is(err, ErrScope) {
		t.Fatalf("untracked reaction: %v", err)
	}
	if err := reopened.TrackReactionTarget(ctx, "app-a", "reply", thread); err != nil {
		t.Fatal(err)
	}
	if f, err := reopened.ReceiveReaction(ctx, other); err != nil || f == nil || f.Thread != thread {
		t.Fatalf("other tenant feedback = %+v, %v", f, err)
	}
}

func bindTestAction(t *testing.T, i *Inbox, kind ActionKind) CardAction {
	t.Helper()
	b := ActionBinding{
		Tenant: "tenant-a", App: "app-a", Chat: "chat-a", MessageID: "reply", Actor: "human",
		ApprovalID: "approval-a", ActionDigest: strings.Repeat("a", 64), Kind: kind, Level: kind.callbackLevel(),
	}
	action, err := i.BindCardAction(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	return action
}

func decodeCard(t *testing.T, u CardUpdate) card {
	t.Helper()
	if len(u.JSON) > MaxCardPayload || len(u.StatusOnlyJSON) > MaxCardPayload {
		t.Fatalf("oversized %s (%d bytes, status %d)", u.Operation, len(u.JSON), len(u.StatusOnlyJSON))
	}
	payload := u.JSON
	var data cardData
	var r cardRequest
	var c card
	if u.Operation == CardCreate {
		if err := json.Unmarshal(payload, &data); err != nil || data.Type != "card_json" {
			t.Fatalf("invalid create request: %v", err)
		}
	} else {
		if err := json.Unmarshal(payload, &r); err != nil || r.Sequence != u.Sequence || r.Sequence <= 0 {
			t.Fatalf("invalid mutation request: %v", err)
		}
		if u.Operation == CardDisableStreaming {
			if err := json.Unmarshal([]byte(r.Settings), &c); err != nil || !strings.Contains(r.Settings, `"streaming_mode":false`) {
				t.Fatalf("invalid disable settings %q: %v", r.Settings, err)
			}
			return c
		}
		if r.Card == nil || r.Card.Type != "card_json" {
			t.Fatal("replace is missing card data")
		}
		data = *r.Card
	}
	if err := json.Unmarshal([]byte(data.Data), &c); err != nil || c.Schema != "2.0" || len(c.Body.Elements) == 0 {
		t.Fatalf("invalid CardKit card: %v", err)
	}
	return c
}

func TestCardKitCoalescesLimitsAndClosesBeforeButtons(t *testing.T) {
	i, _ := testInbox(t, DefaultMonthlyLimit)
	approve := bindTestAction(t, i, ActionApprove)
	events := make(chan CardEvent, 51)
	delta := strings.Repeat("界\n\\\"", 80)
	for range 50 {
		events <- CardEvent{Delta: delta}
	}

	var calls []CardUpdate
	publish := func(_ context.Context, u CardUpdate) error {
		calls = append(calls, u)
		if u.Operation == CardReplace && len(calls) == 2 {
			events <- CardEvent{Final: &CardFinal{Body: strings.Repeat(delta, 50), Actions: []CardAction{approve}}}
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	err := i.RunCard(ctx, CardOptions{Tenant: "tenant-a", App: "app-a", Chat: "chat-a"}, events, publish)
	if err != nil || len(calls) != 4 || time.Since(start) < 250*time.Millisecond {
		t.Fatalf("card calls = %d, elapsed %s, err = %v", len(calls), time.Since(start), err)
	}
	want := []CardOperation{CardCreate, CardReplace, CardDisableStreaming, CardReplace}
	for j, call := range calls {
		c := decodeCard(t, call)
		if call.Operation != want[j] || call.Sequence != j || c.Config.Streaming != (j < 2) {
			t.Fatalf("call %d = %s seq %d streaming %t", j, call.Operation, call.Sequence, c.Config.Streaming)
		}
		if j < 3 && strings.Contains(string(call.JSON), "action_token") {
			t.Fatalf("call %d exposed a live action", j)
		}
		if j == 1 || j == 3 {
			if len(c.Body.Elements[0].Text.Content) < 5000 || c.Body.Elements[1].Text == nil ||
				!strings.Contains(c.Body.Elements[1].Text.Content, "黑板") {
				t.Fatalf("call %d missing truncated body and blackboard link", j)
			}
		}
	}
	last := decodeCard(t, calls[3]).Body.Elements
	if len(last) != 3 || last[2].Tag != "button" || last[2].Behaviors[0].Value != approve.value {
		t.Fatalf("L2 button missing")
	}
	safeUpdate := calls[3]
	safeUpdate.JSON = safeUpdate.StatusOnlyJSON
	safe := decodeCard(t, safeUpdate)
	if len(safe.Body.Elements) != 1 || safe.Body.Elements[0].Text.Content != "状态已更新" {
		t.Fatal("status-only projection exposes content")
	}
}

func TestCardKitQuotaSharesLegacyReservations(t *testing.T) {
	i, _ := testInbox(t, 10)
	ctx := context.Background()
	for n := range 8 {
		raw := messageJSON("", "", "", "", "", "", fmt.Sprintf("message-%d", n))
		ack, err := i.Receive(ctx, raw, time.Now())
		if err != nil || !ack.ReplyReserved {
			t.Fatalf("legacy reservation = %+v, %v", ack, err)
		}
	}
	events := make(chan CardEvent, 1)
	events <- CardEvent{Final: &CardFinal{Body: "full body", Summary: "compact summary"}}
	close(events)
	var calls []CardUpdate
	publish := func(_ context.Context, u CardUpdate) error {
		calls = append(calls, u)
		return nil
	}
	o := CardOptions{Tenant: "tenant-a", App: "app-a", Chat: "chat-a"}
	if err := i.RunCard(ctx, o, events, publish); err != nil || len(calls) != 2 {
		t.Fatalf("compact calls = %d, %v", len(calls), err)
	}
	for _, call := range calls {
		if decodeCard(t, call).Config.Streaming {
			t.Fatal("compact card enabled streaming")
		}
	}
	if c := decodeCard(t, calls[1]); c.Body.Elements[0].Text.Content != "compact summary" {
		t.Fatal("compact summary missing")
	}
	o.App = "second-app"
	if err := i.RunCard(ctx, o, events, publish); !errors.Is(err, ErrCardQuota) || len(calls) != 2 {
		t.Fatalf("second app got a separate quota: %v", err)
	}
	ack, err := i.Receive(ctx, messageJSON("", "", "", "", "", "", "next"), time.Now())
	if err != nil || ack.ReplyReserved {
		t.Fatalf("legacy Receive exceeded shared quota: %+v, %v", ack, err)
	}
}

func TestCardKitTimeoutAndDisableFailure(t *testing.T) {
	o := CardOptions{Tenant: "tenant-a", App: "app-a", Chat: "chat-a"}
	ctx := context.Background()
	t.Run("idle timeout", func(t *testing.T) {
		i, _ := testInbox(t, DefaultMonthlyLimit)
		var calls []CardUpdate
		err := i.runCard(ctx, o, make(chan CardEvent), func(_ context.Context, u CardUpdate) error {
			calls = append(calls, u)
			return nil
		}, cardWindow, 30*time.Millisecond)
		if !errors.Is(err, ErrStreamTimeout) || len(calls) != 3 ||
			calls[1].Operation != CardDisableStreaming || decodeCard(t, calls[2]).Config.Streaming {
			t.Fatalf("timeout returned %v and %d calls", err, len(calls))
		}
	})
	t.Run("uncertain disable", func(t *testing.T) {
		i, _ := testInbox(t, DefaultMonthlyLimit)
		action := bindTestAction(t, i, ActionUndo)
		events := make(chan CardEvent, 1)
		events <- CardEvent{Final: &CardFinal{Actions: []CardAction{action}}}
		failed := errors.New("transport disconnected")
		var calls []CardUpdate
		err := i.RunCard(ctx, o, events, func(_ context.Context, u CardUpdate) error {
			calls = append(calls, u)
			if u.Operation == CardDisableStreaming {
				return failed
			}
			return nil
		})
		if !errors.Is(err, failed) || len(calls) != 2 || calls[1].Operation != CardDisableStreaming {
			t.Fatalf("uncertain disable returned %v and %d calls", err, len(calls))
		}
	})
}

func callbackJSON(t *testing.T, eventType, id, actor string, action actionValue) []byte {
	t.Helper()
	value, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(fmt.Sprintf(`{"schema":"2.0","header":{
		"app_id":"app-a","tenant_key":"tenant-a","event_id":%q,"event_type":%q
	},"event":{
		"operator":{"tenant_key":"tenant-a","open_id":%q},
		"context":{"open_message_id":"reply","open_chat_id":"chat-a"},
		"action":{"tag":"button","value":%s}
	}}`, id, eventType, actor, value))
}

func TestCallbackDedupAndBinding(t *testing.T) {
	ctx := context.Background()
	i, path := testInbox(t, DefaultMonthlyLimit)
	approve := bindTestAction(t, i, ActionApprove)
	reject := bindTestAction(t, i, ActionReject)
	if _, intent, err := i.HandleCardCallback(ctx, callbackJSON(t, legacyCallbackType, "click", "human", approve.value)); !errors.Is(err, ErrLegacyCallback) || intent != nil {
		t.Fatalf("legacy callback = %+v, %v", intent, err)
	}
	bad := approve.value
	bad.ActionDigest = strings.Repeat("b", 64)
	for _, raw := range [][]byte{
		callbackJSON(t, callbackType, "click", "human", bad),
		callbackJSON(t, callbackType, "click", "other-person", approve.value),
	} {
		if _, intent, err := i.HandleCardCallback(ctx, raw); !errors.Is(err, ErrScope) || intent != nil {
			t.Fatalf("bad binding = %+v, %v", intent, err)
		}
	}
	raw := callbackJSON(t, callbackType, "click", "human", approve.value)
	type response struct {
		ack     CallbackACK
		intent  *ActionIntent
		err     error
		elapsed time.Duration
	}
	var wg sync.WaitGroup
	responses := make(chan response, 8)
	for range cap(responses) {
		wg.Go(func() {
			start := time.Now()
			ack, intent, err := i.HandleCardCallback(ctx, raw)
			responses <- response{ack, intent, err, time.Since(start)}
		})
	}
	wg.Wait()
	close(responses)
	count := 0
	for res := range responses {
		if res.err != nil || res.elapsed >= 500*time.Millisecond || res.ack.Toast.Content == "" {
			t.Fatalf("callback ack = %+v, %v, elapsed %s", res.ack, res.err, res.elapsed)
		}
		if res.intent != nil {
			count++
			if res.intent.ActionBinding != approve.binding || res.intent.EventID != "click" {
				t.Fatal("wrong accepted intent")
			}
		}
	}
	if count != 1 {
		t.Fatalf("got %d approval intents", count)
	}
	reopened, err := Open(path, DefaultMonthlyLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, intent, err := reopened.HandleCardCallback(ctx, callbackJSON(t, callbackType, "second-click", "human", approve.value)); err != nil || intent != nil {
		t.Fatalf("token replay = %+v, %v", intent, err)
	}
	if _, intent, err := reopened.HandleCardCallback(ctx, callbackJSON(t, callbackType, "second-click", "human", reject.value)); !errors.Is(err, ErrConflict) || intent != nil {
		t.Fatalf("event id collision = %+v, %v", intent, err)
	}
	intent, err := reopened.LookupActionIntent(ctx, "tenant-a", "second-click")
	if err != nil || intent.EventID != "click" || intent.ActionBinding != approve.binding {
		t.Fatalf("persisted intent = %+v, %v", intent, err)
	}
}

func TestCallbackLockDoesNotWaitForLegacyTimeout(t *testing.T) {
	i, _ := testInbox(t, DefaultMonthlyLimit)
	ctx := context.Background()
	action := bindTestAction(t, i, ActionHandoff)
	tx, err := i.db.BeginTx(ctx, nil) // The legacy writer can hold this for seconds.
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	raw := callbackJSON(t, callbackType, "handoff-click", "human", action.value)
	start := time.Now()
	_, intent, err := i.HandleCardCallback(ctx, raw)
	if err == nil || intent != nil || time.Since(start) >= 500*time.Millisecond {
		t.Fatalf("locked callback = %+v, %v, elapsed %s", intent, err, time.Since(start))
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	ack, intent, err := i.HandleCardCallback(ctx, raw)
	if err != nil || ack.Toast.Type != "success" || intent == nil || intent.Kind != ActionHandoff {
		t.Fatalf("retry after lock = %+v, %+v, %v", ack, intent, err)
	}
}

func TestRing0CardHasOnlySummaryAndForgeLink(t *testing.T) {
	i, _ := testInbox(t, DefaultMonthlyLimit)
	ctx := context.Background()
	approve := bindTestAction(t, i, ActionApprove)
	forge := "https://forge.example.invalid"
	o := CardOptions{Tenant: "tenant-a", App: "app-a", Chat: "chat-a", Ring0: true, ForgeOrigin: forge}
	final := CardFinal{Body: "private details", Summary: "controlled summary", ForgeURL: forge + "/review/candidate"}
	events := make(chan CardEvent, 1)
	// Each following delta waits for a publisher acknowledgement from a different flush window.
	frames := make(chan CardUpdate, 8)
	go func() {
		for n := 0; n < 3; n++ {
			select {
			case <-frames:
			case <-t.Context().Done():
				return
			}
			events <- CardEvent{Delta: "raw-private-delta"}
		}
		select {
		case <-frames:
		case <-t.Context().Done():
			return
		}
		events <- CardEvent{Final: &final}
	}()
	var result CardUpdate
	count := 0
	if err := i.runCard(ctx, o, events, func(_ context.Context, update CardUpdate) error {
		count++
		if strings.Contains(string(update.JSON)+string(update.StatusOnlyJSON), "private") {
			return errors.New("raw card frame")
		}
		frames <- update
		result = update
		return nil
	}, time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Fatal("missing refresh frame", count)
	}
	c := decodeCard(t, result)
	e := c.Body.Elements
	if c.Config.Streaming || len(e) != 2 || e[0].Text.Content != final.Summary ||
		!strings.Contains(e[1].Content, final.ForgeURL) || len(e[1].Behaviors) != 0 ||
		strings.Contains(string(result.JSON), "private details") || strings.Contains(string(result.JSON), "action_token") {
		t.Fatal("Ring-0 projection contains more than the read-only summary and Forge link")
	}
	final.Actions = []CardAction{approve}
	events <- CardEvent{Final: &final}
	if err := i.RunCard(ctx, o, events, func(_ context.Context, _ CardUpdate) error { return nil }); !errors.Is(err, ErrScope) {
		t.Fatalf("Ring-0 accepted inline action: %v", err)
	}
	ring0 := approve.binding
	ring0.Level = LevelRing0
	if _, err := i.BindCardAction(ctx, ring0); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("Ring-0 callback binding: %v", err)
	}
}

func TestRegistryProfilesAndSkillFrontmatter(t *testing.T) {
	// The repository gate already requires Python and PyYAML. Use the same
	// YAML implementation without adding a Go module dependency.
	const check = `
from pathlib import Path
import yaml

root = Path("../../registry")
roles = {"secretary", "project-manager", "architect", "teacher"}
skills = {"go-offline-debug", "external-prod-deploy", "gb-etl-normalizer", "lazy-memory-harvest"}
paths = {path.parent.name: path for path in root.glob("skills/*/SKILL.md")}
assert paths.keys() == skills
frontmatter = {}
for skill, path in paths.items():
    lines = path.read_text(encoding="utf-8").splitlines()
    assert lines[0] == "---", path
    end = lines.index("---", 1)
    front = yaml.safe_load("\n".join(lines[1:end]))
    assert front.keys() == {"id", "lifecycle", "required_mcp_tools", "triggers", "egress_floor"}, path
    assert front["id"] == skill and front["lifecycle"] == "active", path
    assert type(front["egress_floor"]) is int and 0 <= front["egress_floor"] <= 3, path
    assert isinstance(front["triggers"], list) and all(front["triggers"]), path
    assert front["triggers"] and any(line.strip() for line in lines[end + 1:]), path
    assert isinstance(front["required_mcp_tools"], list), path
    frontmatter[skill] = front

iam = yaml.safe_load((root / "iam/envoys.yaml").read_text(encoding="utf-8"))
assert iam.keys() == {"ring_classification", "envoys"}
assert iam["ring_classification"] == "ring0_human_only"
assert iam["envoys"].keys() == roles
profiles = {p.stem: p for p in root.glob("envoys/*.yaml")}
assert profiles.keys() == roles
for role, path in profiles.items():
    persona = yaml.safe_load(path.read_text(encoding="utf-8"))
    fields = {"id", "display_name", "role_prompt", "default_model_route", "preferred_skills", "response_style"}
    assert persona.keys() == fields and persona["id"] == role, path
    for key in fields - {"preferred_skills"}:
        assert isinstance(persona[key], str) and persona[key].strip(), (path, key)
    assert isinstance(persona["preferred_skills"], list) and persona["preferred_skills"], path
    assert set(persona["preferred_skills"]) <= skills, path
    projection = iam["envoys"][role]
    assert projection.keys() == {"iam_projection"}, role
    policy = projection["iam_projection"]
    assert policy.keys() == {"surface_cap", "default_spaces", "max_egress_rank", "allowed_mcp_tools"}, role
    assert policy["surface_cap"] == "T0_TRUSTED_API", role
    assert set(policy["default_spaces"]) == {"owner:personal", "project:*", "research:*"}, role
    assert type(policy["max_egress_rank"]) is int and 0 <= policy["max_egress_rank"] <= 2, role
    assert isinstance(policy["allowed_mcp_tools"], list), role
    for skill in persona["preferred_skills"]:
        assert set(frontmatter[skill]["required_mcp_tools"]) <= set(policy["allowed_mcp_tools"]), (role, skill)
`
	cmd := exec.Command("python3", "-c", check)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("registry checks: %v\n%s", err, out)
	}
}
