package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/api"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

const tok = "test-token-0123456789abcdef0123456789"

func start(t *testing.T) (string, *kernel.Host) {
	t.Helper()
	// Allocate TempDir before registering h.Close so LIFO t.Cleanup closes
	// the host and drains all session writers before TempDir RemoveAll runs.
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	var addr string
	gateway.Listening.Listen(h.Root(), func(a string) { addr = a })
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}},
		{prompt.Plugin, nil}, {tools.Plugin, nil}, {approval.Plugin, nil}, {approval.DesktopPlugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, nil}, {router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"mock/default"}}},
		{agentloop.Plugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": tok}},
		{api.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey).AddToken("mobile-token-xxxxxxxxxxxxxxxxxxxxxxxx", "mobile")
	return "http://" + addr, h
}

func do(t *testing.T, base, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, base+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestAuthValidateActivate(t *testing.T) {
	base, h := start(t)
	if code, _ := do(t, base, "", "GET", "/api/agents", nil); code != 401 {
		t.Fatal("unauthenticated must be rejected", code)
	}
	// unauthenticated requests do not reveal existence: same 401 for any path
	if code, _ := do(t, base, "wrong", "POST", "/api/agents/x/messages", map[string]string{"text": "hi"}); code != 401 {
		t.Fatal(code)
	}
	code, a := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai", "modelRefs": []string{"mock/default"}})
	if code != 200 || a["id"] != "kai" {
		t.Fatal(code, a)
	}
	if code, _ := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "X", "mode": "host"}); code != 400 {
		t.Fatal("host mode at creation must be rejected", code)
	}
	// validation failure must not enqueue (no activation)
	if code, _ := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": ""}); code != 400 {
		t.Fatal(code)
	}
	ag, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	ss, _ := ag.Session()
	for _, e := range ss.Events() {
		if e.Type == session.TypeInputQueued {
			t.Fatal("rejected call activated the agent")
		}
	}
	// mobile may send messages but not create agents or list plugins
	if code, _ := do(t, base, "mobile-token-xxxxxxxxxxxxxxxxxxxxxxxx", "POST", "/api/agents", map[string]any{"name": "Y"}); code != 403 {
		t.Fatal(code)
	}
	if code, _ := do(t, base, "mobile-token-xxxxxxxxxxxxxxxxxxxxxxxx", "GET", "/api/plugins", nil); code != 403 {
		t.Fatal(code)
	}
	if code, _ := do(t, base, tok, "GET", "/api/agents/missing", nil); code != 404 {
		t.Fatal(code)
	}
}

func TestMessageAndEventStream(t *testing.T) {
	base, _ := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	req, _ := http.NewRequest("GET", base+"/api/events?token="+tok, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	code, _ := do(t, base, "mobile-token-xxxxxxxxxxxxxxxxxxxxxxxx", "POST", "/api/agents/kai/messages", map[string]any{"text": "ping"})
	if code != 200 {
		t.Fatal(code)
	}
	sc := bufio.NewScanner(resp.Body)
	deadline := time.After(3 * time.Second)
	got := make(chan bool)
	go func() {
		for sc.Scan() {
			if strings.Contains(sc.Text(), "default: ping") {
				got <- true
				return
			}
		}
	}()
	select {
	case <-got:
	case <-deadline:
		t.Fatal("assistant reply not streamed")
	}
	code, out := do(t, base, tok, "GET", "/api/models", nil)
	if code != 200 || len(out["providers"].([]any)) != 1 {
		t.Fatal(code, out)
	}
	if _, ok := out["exhausted"]; ok {
		t.Fatal("model list still advertises local cooldowns")
	}
}

func TestApprovalIDWithSlashes(t *testing.T) {
	base, h := start(t)
	in := kernel.Use[*approval.Inbox](h.Root(), approval.InboxKey)
	svc := kernel.Use[*approval.Service](h.Root(), approval.ServiceKey)
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	ss, _ := st.Create(session.Meta{})
	done := make(chan approval.Decision, 1)
	go func() {
		done <- svc.Ask(context.Background(), ss, approval.Request{CallID: "acp/s_1/toolu_2", Session: ss.ID()})
	}()
	for len(in.Pending()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if code, out := do(t, base, tok, "POST", "/api/approvals/"+url.PathEscape("acp/s_1/toolu_2"), map[string]string{"outcome": "allowed-once"}); code != 200 {
		t.Fatal(code, out)
	}
	if d := <-done; d.Outcome != approval.OutcomeAllowedOnce {
		t.Fatal(d)
	}
}

func TestCreateChat(t *testing.T) {
	base, _ := start(t)
	code, out := do(t, base, tok, "POST", "/api/agents", map[string]any{"kind": "chat"})
	if code != 200 || out["kind"] != "chat" || out["name"] != "新对话" {
		t.Fatal(code, out)
	}
	if code, _ := do(t, base, tok, "POST", "/api/agents", map[string]any{"kind": "robot", "name": "x"}); code != 400 {
		t.Fatalf("unknown kind: %d", code)
	}
	if code, _ := do(t, base, tok, "POST", "/api/agents", map[string]any{}); code != 400 {
		t.Fatalf("agents still need a name: %d", code)
	}
}

// Clients cannot create subagents, and a folder an agent works in directly
// must be a real project folder.
func TestCreateGuards(t *testing.T) {
	base, _ := start(t)
	if code, _ := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "x", "ephemeral": true}); code != 400 {
		t.Fatalf("ephemeral via API: %d", code)
	}
	if code, _ := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "x", "parent": "kai"}); code != 400 {
		t.Fatalf("parent via API: %d", code)
	}
	home, _ := os.UserHomeDir()
	for _, dir := range []string{"/", "relative/dir", home, "/no/such/dir"} {
		if code, _ := do(t, base, tok, "POST", "/api/agents", map[string]any{"kind": "chat", "sharedWorkspace": dir}); code != 400 {
			t.Fatalf("project folder %q accepted: %d", dir, code)
		}
	}
	proj := t.TempDir()
	code, out := do(t, base, tok, "POST", "/api/agents", map[string]any{"kind": "chat", "sharedWorkspace": proj})
	real, _ := filepath.EvalSymlinks(proj)
	if code != 200 || out["workspace"] != real {
		t.Fatalf("project folder: %d %v", code, out)
	}
}

// An agent can be pointed at a project folder and back; its own files stay
// in its home.
func TestProjectDir(t *testing.T) {
	base, _ := start(t)
	code, out := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Dev"})
	if code != 200 {
		t.Fatal(code, out)
	}
	id := out["id"].(string)
	own := out["workspace"].(string)
	proj := t.TempDir()
	real, _ := filepath.EvalSymlinks(proj)
	code, out = do(t, base, tok, "PATCH", "/api/agents/"+id, map[string]any{"projectDir": proj})
	if code != 200 || out["workspace"] != real {
		t.Fatalf("set: %d %v", code, out)
	}
	if _, err := os.Stat(filepath.Join(real, "MEMORY.md")); err == nil {
		t.Fatal("agent files written into the project")
	}
	_, ev := do(t, base, tok, "GET", "/api/sessions/"+out["session"].(string)+"/events", nil)
	b, _ := json.Marshal(ev)
	if !strings.Contains(string(b), "Working directory changed") || !strings.Contains(string(b), real) {
		t.Fatal("the agent was not told its folder changed")
	}
	if code, _ := do(t, base, tok, "PATCH", "/api/agents/"+id, map[string]any{"projectDir": "/"}); code != 400 {
		t.Fatal("root accepted")
	}
	code, out = do(t, base, tok, "PATCH", "/api/agents/"+id, map[string]any{"projectDir": ""})
	if code != 200 || out["workspace"] != own {
		t.Fatalf("reset: %d %v", code, out)
	}
}

// Local drivers need no git plugin to use the selected project folder.
func TestLocalProjectWithoutWorktreeService(t *testing.T) {
	base, _ := start(t)
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	code, out := do(t, base, tok, "POST", "/api/agents", map[string]any{
		"name": "Dev", "localAgent": agent.LocalCodex, "sharedWorkspace": dir,
	})
	if code != 200 || out["workspace"] != real {
		t.Fatalf("create: %d %v", code, out)
	}
	path := "/api/agents/" + out["id"].(string)
	for _, driver := range []string{"", agent.LocalAntigravity} {
		code, out = do(t, base, tok, "PATCH", path, map[string]any{"localAgent": driver})
		if code != 200 || out["workspace"] != real {
			t.Fatalf("switch to %q: %d %v", driver, code, out)
		}
	}
	if code, _ := do(t, base, tok, "PATCH", path, map[string]any{"worktreeMode": agent.WorktreeIsolated}); code != 400 {
		t.Fatalf("explicit isolation without a git plugin: %d", code)
	}
}

// Regenerate and edit-and-resend: the model sees the resent message and
// not the superseded answer; the log keeps both.
func TestResend(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	sid := a.Spec().Session
	send := func(text string) {
		t.Helper()
		if code, out := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": text}); code != 200 {
			t.Fatal(code, out)
		}
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("not idle")
		}
	}
	userSeq := func(text string) int64 {
		ss, _ := st.Get(sid)
		var seq int64
		for _, e := range ss.Events() {
			var m session.UserMessage
			if e.Type == session.TypeUserMessage && e.Decode(&m) == nil && m.Text == text {
				seq = e.Seq
			}
		}
		return seq
	}
	view := func() []string {
		ss, _ := st.Get(sid)
		var out []string
		for _, m := range session.DeriveMessages(ss.Events(), "kai", nil) {
			out = append(out, string(m.Role)+":"+m.Text())
		}
		return out
	}
	send("one")
	send("two")

	// regenerate the last reply
	code, out := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": sid, "seq": userSeq("two")})
	if code != 200 || out["reason"] != "regenerate" {
		t.Fatal(code, out)
	}
	agentloop.WaitIdle(a, 5*time.Second)
	got := strings.Join(view(), "|")
	if got != "user:one|assistant:default: one|user:two|assistant:default: two" {
		t.Fatalf("after regenerate: %s", got)
	}
	ss, _ := st.Get(sid)
	replies := 0
	for _, e := range ss.Events() {
		if e.Type == session.TypeAssistantMessage {
			replies++
		}
	}
	if replies != 3 {
		t.Fatalf("log should keep the superseded reply: %d replies", replies)
	}

	// edit the first message: everything after it is superseded
	code, out = do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": sid, "seq": userSeq("one"), "text": "uno"})
	if code != 200 || out["reason"] != "edit" {
		t.Fatal(code, out)
	}
	agentloop.WaitIdle(a, 5*time.Second)
	if got := strings.Join(view(), "|"); got != "user:uno|assistant:default: uno" {
		t.Fatalf("after edit: %s", got)
	}

	// a message the model no longer sees cannot be resent
	if code, _ := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": sid, "seq": userSeq("two")}); code != 400 {
		t.Fatalf("superseded message resent: %d", code)
	}
	if code, _ := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": sid, "seq": userSeq("uno"), "text": "  "}); code != 400 {
		t.Fatalf("empty edit: %d", code)
	}
	// not while the agent is busy
	a.Pause()
	code, out = do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": sid, "seq": userSeq("uno")})
	if msg, _ := out["error"].(map[string]any)["message"].(string); code != 409 || !strings.Contains(msg, "paused") {
		t.Fatalf("paused: %d %v (waiting for idle never helps a paused agent)", code, out)
	}
	a.Resume()
	// not in channels
	ch, _ := st.Create(session.Meta{Kind: "channel", Agents: []string{"kai"}})
	m := ch.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "hi", To: "kai"})
	if code, _ := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": ch.ID(), "seq": m.Seq}); code != 400 {
		t.Fatalf("channel: %d", code)
	}
}

// A turn that failed without a reply can be retried from its message.
func TestRetryFailedTurn(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	ad, _ := llms.Get("mock")
	m := ad.(*mock.Adapter)
	fail := true
	m.Script = func(req llm.Request) (llm.Response, error) {
		if fail {
			return llm.Response{}, errors.New("upstream 500")
		}
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok now")}, nil
	}
	if code, out := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": "summarise"}); code != 200 {
		t.Fatal(code, out)
	}
	agentloop.WaitIdle(a, 5*time.Second)
	ss, _ := a.Session()
	var seq int64
	failed := false
	for _, e := range ss.Events() {
		var um session.UserMessage
		if e.Type == session.TypeUserMessage && e.Decode(&um) == nil && um.Text == "summarise" {
			seq = e.Seq
		}
		if e.Type == "turn/end" && strings.Contains(string(e.Data), `"failed"`) {
			failed = true
		}
	}
	if seq == 0 || !failed {
		t.Fatalf("setup: seq %d failed %v", seq, failed)
	}
	fail = false
	if code, out := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": ss.ID(), "seq": seq}); code != 200 {
		t.Fatal(code, out)
	}
	agentloop.WaitIdle(a, 5*time.Second)
	msgs := session.DeriveMessages(ss.Events(), "kai", nil)
	n := 0
	for _, x := range msgs {
		if x.Role == llm.RoleUser && strings.Contains(x.Text(), "summarise") {
			n++
		}
	}
	if n != 1 || msgs[len(msgs)-1].Text() != "ok now" {
		t.Fatalf("model sees %d copies; last %q", n, msgs[len(msgs)-1].Text())
	}
}

// Where an agent lives is the server's to decide: a client cannot point a
// new agent's own folder anywhere (it would read and write that folder).
func TestCreateIgnoresHome(t *testing.T) {
	base, _ := start(t)
	elsewhere := t.TempDir()
	code, out := do(t, base, tok, "POST", "/api/agents", map[string]any{"kind": "chat", "home": elsewhere})
	if code != 200 {
		t.Fatalf("create: %d %v", code, out)
	}
	real, _ := filepath.EvalSymlinks(elsewhere)
	if ws, _ := out["workspace"].(string); ws == elsewhere || ws == real || !strings.Contains(ws, "workspaces") {
		t.Fatalf("home taken from the client: %v", out["workspace"])
	}
}

// The agent keeps a model its provider has since dropped (magpie took a
// provider's models away): picking another model moves the pick to the
// front and sends the rest back, and the dropped one must not refuse it.
func TestPickWithADroppedFallback(t *testing.T) {
	base, h := start(t)
	code, a := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai", "modelRefs": []string{"mock/default"}})
	if code != 200 {
		t.Fatal(code, a)
	}
	id := a["id"].(string)
	ag, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get(id)
	gone := llm.ModelRef{Provider: "mock", Model: "gone"}
	if err := ag.Update(func(s *agent.Spec) { s.Models = []llm.ModelRef{gone, {Provider: "mock", Model: "default"}} }); err != nil {
		t.Fatal(err)
	}
	// the composer's pick: the chosen model first, then the agent's others
	code, out := do(t, base, tok, "PATCH", "/api/agents/"+id, map[string]any{"modelRefs": []string{"mock/default", "mock/gone"}})
	if code != 200 {
		t.Fatalf("pick refused by the dropped fallback: %d %v", code, out)
	}
	// adding a model the provider does not list is still refused
	code, out = do(t, base, tok, "PATCH", "/api/agents/"+id, map[string]any{"modelRefs": []string{"mock/typo", "mock/default"}})
	if code != 400 {
		t.Fatalf("a new unknown model was accepted: %d %v", code, out)
	}
}

// The conversation fell over to its second model and stays there; the
// person re-picks the model that is already first: that is a choice, the
// conversation goes back to it.
func TestRepickTheFirstModelEndsTheFallback(t *testing.T) {
	base, h := start(t)
	reg := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	ad, _ := reg.Get("mock")
	ad.(interface{ AddModel(llm.ModelInfo) }).AddModel(llm.ModelInfo{ID: "second", Provider: "mock", Name: "second", Enabled: true})
	code, a := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai", "modelRefs": []string{"mock/default", "mock/second"}})
	if code != 200 {
		t.Fatal(code, a)
	}
	id := a["id"].(string)
	ag, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get(id)
	ss, _ := ag.Session()
	first, second := llm.ModelRef{Provider: "mock", Model: "default"}, llm.ModelRef{Provider: "mock", Model: "second"}
	ss.MustAppend(session.TypeModelSwitched, id, session.ModelSwitchData{From: first, To: second, Reason: "quota_exhausted"})
	rt, _ := kernel.Lookup[*router.Router](h.Root(), agentloop.RouterKey)
	rt.Failover(context.Background(), ag, first, &llm.Error{Kind: llm.ErrQuotaExhausted, Message: "spent"})
	if x, stuck := rt.Stuck(ag, ss.ID()); !stuck || x != second {
		t.Fatalf("not stuck on the fallback: %v %v", x, stuck)
	}
	code, out := do(t, base, tok, "PATCH", "/api/agents/"+id, map[string]any{"modelRefs": []string{"mock/default", "mock/second"}, "session": ss.ID()})
	if code != 200 {
		t.Fatal(code, out)
	}
	if _, stuck := rt.Stuck(ag, ss.ID()); stuck {
		t.Fatal("re-picking the first model did not end the fallback")
	}
	if got, _ := rt.SelectFor(ag, agent.Input{Session: ss.ID()}); got != first {
		t.Fatalf("next turn uses %v, want %v", got, first)
	}
	// a plain reorder that changes nothing adds no choice to the conversation
	n := len(ss.Events())
	do(t, base, tok, "PATCH", "/api/agents/"+id, map[string]any{"modelRefs": []string{"mock/default", "mock/second"}, "session": ss.ID()})
	if len(ss.Events()) != n {
		t.Fatal("an unchanged pick wrote an event")
	}
}

func TestDesktopOnlyApproval(t *testing.T) {
	base, h := start(t)
	svc := kernel.Use[*approval.Service](h.Root(), approval.ServiceKey)
	ss, _ := kernel.Use[*session.Store](h.Root(), session.ServiceKey).Create(session.Meta{})
	const mobile = "mobile-token-xxxxxxxxxxxxxxxxxxxxxxxx"
	asked := make(chan struct{}, 1)
	approval.Asked.Listen(h.Root(), func(approval.Request) { asked <- struct{}{} })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan approval.Decision, 1)
	go func() { done <- svc.Ask(ctx, ss, approval.Request{CallID: "private", DesktopOnly: true}) }()
	select {
	case <-asked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if code, out := do(t, base, mobile, "GET", "/api/approvals", nil); code != 200 || len(out["pending"].([]any)) != 0 {
		t.Fatal(code, out)
	}
	if code, out := do(t, base, mobile, "GET", "/api/sessions/"+ss.ID()+"/events", nil); code != 200 || strings.Contains(fmt.Sprint(out), "private") {
		t.Fatal(code, out)
	}
	if code, _ := do(t, base, tok, "POST", "/api/approvals/private", map[string]string{"asked": "2025-01-01T00:00:00Z", "outcome": "allowed-once"}); code != 404 {
		t.Fatal(code)
	}
	for _, outcome := range []string{"allowed-once", "rejected"} {
		if code, _ := do(t, base, mobile, "POST", "/api/approvals/private", map[string]string{"outcome": outcome}); code != 404 {
			t.Fatal(code)
		}
	}
	if code, _ := do(t, base, tok, "POST", "/api/approvals/private", map[string]string{"outcome": "rejected"}); code != 200 {
		t.Fatal(code)
	}
	if d := <-done; d.Outcome != approval.OutcomeRejected {
		t.Fatal(d)
	}
}

func TestCompactAtPatch(t *testing.T) {
	base, _ := start(t)
	code, a := do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Ada"})
	if code != 200 {
		t.Fatal(code, a)
	}
	path := "/api/agents/" + a["id"].(string)
	for _, pct := range []int{65, -1, 49, 96, 101, 0} {
		code, out := do(t, base, tok, "PATCH", path, map[string]any{"compactAt": pct})
		if pct != 65 && pct != 0 {
			if code != 400 {
				t.Fatalf("accepted invalid compactAt %d: %d %v", pct, code, out)
			}
			continue
		}
		if code != 200 {
			t.Fatal(code, out)
		}
		_, got := do(t, base, tok, "GET", path, nil)
		n, _ := got["compactAt"].(float64)
		if n != float64(pct) {
			t.Fatalf("expected %d, got %v", pct, got)
		}
	}
}

// A regenerated answer is for the same person as the first one: the resent
// message stays bound to their personal audience, as a sent or an edited
// message is. Unbound, the second answer loses the person's private notes.
func TestRegenerateKeepsThePersonalAudience(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	sid := a.Spec().Session
	code, sent := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": "one"})
	if code != 200 || sent["personal"] == nil || sent["personal"] == "" {
		t.Fatal(code, sent)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("not idle")
	}
	ss, _ := kernel.Use[*session.Store](h.Root(), session.ServiceKey).Get(sid)
	e, _ := ss.Last(session.TypeUserMessage)
	code, out := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": sid, "seq": e.Seq})
	if code != 200 {
		t.Fatal(code, out)
	}
	agentloop.WaitIdle(a, 5*time.Second)
	in := out["inputs"].([]any)[0].(map[string]any)
	if in["personal"] != sent["personal"] {
		t.Fatalf("regenerated input personal = %v, sent with %v", in["personal"], sent["personal"])
	}
}

// intruder is an `access` service that lets everything through and, when
// the resend handler asks who the caller is (after its idle check), runs
// hook: the place a message sent at the same moment lands.
type intruder struct{ hook func() }

func (intruder) Agent(string, *agent.Agent) bool { return true }
func (intruder) Session(string, string) bool     { return true }
func (x intruder) ChatOwner(string) string {
	if x.hook != nil {
		x.hook()
	}
	return ""
}

// A message that arrives while a resend is being set up is not swallowed
// by the rewind: the model still sees it afterwards.
func TestResendDoesNotHideAMessageSentMeanwhile(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	sid := a.Spec().Session
	ss, _ := st.Get(sid)
	if code, out := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": "one"}); code != 200 {
		t.Fatal(code, out)
	}
	agentloop.WaitIdle(a, 5*time.Second)
	one, _ := ss.Last(session.TypeUserMessage)

	var once sync.Once
	if err := h.Root().Provide("access", intruder{hook: func() {
		once.Do(func() {
			if _, err := a.Enqueue(agent.Input{Text: "meanwhile"}); err != nil {
				t.Error(err)
			}
			// time for its turn to run, if anything lets it
			deadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(deadline) {
				if e, ok := ss.Last(session.TypeTurnEnd); ok && e.Seq > one.Seq+4 {
					var m session.UserMessage
					if u, _ := ss.Last(session.TypeUserMessage); u.Decode(&m) == nil && m.Text == "meanwhile" {
						return
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}}); err != nil {
		t.Fatal(err)
	}
	code, out := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": sid, "seq": one.Seq})
	if code != 200 && code != 409 {
		t.Fatal(code, out)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("not idle")
	}
	var view []string
	for _, m := range session.DeriveMessages(ss.Events(), "kai", nil) {
		view = append(view, string(m.Role)+":"+m.Text())
	}
	if got := strings.Join(view, "|"); !strings.Contains(got, "user:meanwhile") {
		t.Fatalf("resend (%d) hid the message sent meanwhile; the model sees: %s", code, got)
	}
}

// Deleting a branch ends the work in it: the turn running there stops and
// the messages still waiting for it are withdrawn. Nobody can read or stop
// a deleted conversation, so work left there would only hold the agent up.
func TestClearDirectConversation(t *testing.T) {
	base, h := start(t)
	reg := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	for _, spec := range []agent.Spec{
		{Name: "Pilot", Primary: true, Owner: "owner"},
		{Name: "Kai", Role: "engineer", Folder: "team"},
		{Name: "Chat", Kind: agent.KindChat},
	} {
		t.Run(spec.Name, func(t *testing.T) {
			a, err := reg.Create(spec)
			if err != nil {
				t.Fatal(err)
			}
			old, _ := a.Session()
			old.MustAppend(session.TypeUserMessage, a.ID(), session.UserMessage{Text: "old context"})
			branch, err := reg.Sessions().Fork(old, 0, session.Meta{})
			if err != nil {
				t.Fatal(err)
			}
			home := a.Workspace()
			if err := os.WriteFile(filepath.Join(home, "MEMORY.md"), []byte("keep memory"), 0600); err != nil {
				t.Fatal(err)
			}
			path := "/api/agents/" + a.ID() + "/clear-session"
			body := map[string]string{"session": old.ID()}
			if code, _ := do(t, base, tok, "POST", path, map[string]string{"session": branch.ID()}); code != 404 {
				t.Fatalf("targeted a branch: %d", code)
			}
			code, result := do(t, base, tok, "POST", path, body)
			if code != 200 {
				t.Fatal(code, result)
			}
			next, _ := a.Session()
			if next.ID() == old.ID() || result["id"] != next.ID() || next.LastSeq() != 1 || !old.Meta().Deleted || old.Meta().ReplacedBy != next.ID() {
				t.Fatal("expected one fresh conversation", result, old.Meta())
			}
			if a.Spec().Primary != spec.Primary || a.Spec().Role != spec.Role || a.Spec().Folder != spec.Folder || a.Workspace() != home || a.Memory() != "keep memory" {
				t.Fatal("changing the conversation changed the assistant")
			}
			if branch.Meta().Parent != next.ID() || branch.Meta().Deleted {
				t.Fatal("lost independent branch", branch.Meta())
			}
			if code, _ := do(t, base, tok, "POST", path, body); code != 404 || a.Spec().Session != next.ID() {
				t.Fatal("stale confirmation cleared another conversation")
			}
			if code, _ := do(t, base, tok, "GET", "/api/sessions/"+old.ID()+"/events", nil); code != 404 {
				t.Fatal("old conversation still readable")
			}
			if _, err := a.Enqueue(agent.Input{Session: old.ID(), Text: "stale"}); err == nil {
				t.Fatal("queued work in cleared conversation")
			}
			if in, err := a.Enqueue(agent.Input{Text: "new context"}); err != nil || in.Session != next.ID() || !agentloop.WaitIdle(a, 3*time.Second) {
				t.Fatal("could not continue chatting", in.Session, err)
			}
		})
	}
}

func TestClearConversationBusyAndRollback(t *testing.T) {
	base, h := start(t)
	a, err := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Create(agent.Spec{Name: "Busy"})
	if err != nil {
		t.Fatal(err)
	}
	old, _ := a.Session()
	path := "/api/agents/" + a.ID() + "/clear-session"
	body := map[string]string{"session": old.ID()}
	_, err = a.EnqueueWithReceipt(agent.Input{Text: "work"}, func() {
		// The durable input hasn't reached the in-memory queue yet.
		if code, res := do(t, base, tok, "POST", path, body); code != 409 || !strings.Contains(fmt.Sprint(res), "conversation_busy") {
			t.Fatal(code, res)
		}
	})
	if err != nil || !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal(err)
	}
	old.SetFailAppend(errors.New("disk full"))
	defer old.SetFailAppend(nil)
	if _, err := a.ClearConversation(old.ID()); err == nil || old.Meta().Deleted || a.Spec().Session != old.ID() {
		t.Fatal("failed clear must keep the original conversation active")
	}
}

func TestDeleteSessionStopsItsWork(t *testing.T) {
	for _, kind := range []string{"fork", "im"} {
		t.Run(kind, func(t *testing.T) { testDeleteSessionStopsItsWork(t, kind) })
	}
}

func testDeleteSessionStopsItsWork(t *testing.T, kind string) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	if code, out := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": "one"}); code != 200 {
		t.Fatal(code, out)
	}
	agentloop.WaitIdle(a, 5*time.Second)
	var sid string
	if kind == "im" {
		ss, err := st.Create(session.Meta{Kind: "im", Agents: []string{a.ID()}, Team: a.Spec().TeamID()})
		if err != nil {
			t.Fatal(err)
		}
		sid = ss.ID()
		if code, _ := do(t, base, "mobile-token-xxxxxxxxxxxxxxxxxxxxxxxx", "DELETE", "/api/sessions/"+sid, nil); code != 403 || ss.Meta().Deleted {
			t.Fatalf("mobile deletion of IM history: %d", code)
		}
		if code, _ := do(t, base, tok, "DELETE", "/api/sessions/"+a.Spec().Session, nil); code != 400 {
			t.Fatalf("main conversation deletion: %d", code)
		}
	} else {
		code, out := do(t, base, tok, "POST", "/api/sessions/"+a.Spec().Session+"/fork", map[string]any{})
		if code != 200 {
			t.Fatal(code, out)
		}
		sid = out["meta"].(map[string]any)["id"].(string)
	}
	ad, _ := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("mock")
	ad.(*mock.Adapter).SetDelay(30 * time.Second)
	for _, text := range []string{"slow", "waiting"} {
		if code, out := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"session": sid, "text": text, "queue": true}); code != 200 {
			t.Fatal(code, out)
		}
	}
	if code, out := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": "elsewhere", "queue": true}); code != 200 {
		t.Fatal(code, out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for a.CurrentInput() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cur := a.CurrentInput()
	if code, out := do(t, base, tok, "DELETE", "/api/sessions/"+sid, nil); code != 200 {
		t.Fatal(code, out)
	}
	ss, _ := st.Get(sid)
	if code, _ := do(t, base, tok, "GET", "/api/sessions/"+sid+"/events", nil); code != 404 || !ss.Meta().Deleted {
		t.Fatalf("deleted session events: %d", code)
	}
	var te agentloop.TurnEnd
	deadline = time.Now().Add(2 * time.Second)
	for te.InputID != cur && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		if e, ok := ss.Last(session.TypeTurnEnd); ok {
			_ = e.Decode(&te)
		}
	}
	if te.InputID != cur || te.Status != "cancelled" {
		t.Fatalf("the turn in the deleted session kept running (last turn end %+v)", te)
	}
	for _, in := range a.Queue() {
		if in.Session == sid {
			t.Fatalf("a message still waits for the deleted session: %+v", in)
		}
	}
	// work for other conversations is left alone
	ad.(*mock.Adapter).SetDelay(0)
	agentloop.WaitIdle(a, 5*time.Second)
	main, _ := a.Session()
	var m session.UserMessage
	if u, _ := main.Last(session.TypeUserMessage); u.Decode(&m) != nil || m.Text != "elsewhere" {
		t.Fatalf("the message for the other conversation was lost: %+v", m)
	}
}

func TestRegenerateEditAndRecheckEvidence(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	ss, _ := a.Session()
	send := func(route string, body any) (session.UserMessage, session.Event) {
		t.Helper()
		code, result := do(t, base, tok, "POST", "/api/agents/kai/"+route, body)
		if code != 200 || !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal(code, result)
		}
		ev, _ := ss.Last(session.TypeUserMessage)
		var msg session.UserMessage
		if err := ev.Decode(&msg); err != nil {
			t.Fatal(err)
		}
		return msg, ev
	}
	msg, ev := send("messages", map[string]any{"text": "make report", "reply": map[string]any{"seq": 1, "text": "original"}, "acceptanceCriteria": []string{"test:go test ./..."}, "deliverables": []string{"file:report.md"}})
	for _, edit := range []bool{false, true} {
		body := map[string]any{"seq": ev.Seq, "session": ss.ID()}
		if edit {
			body["text"] = "make the full report"
		}
		prev := msg.InputID
		msg, ev = send("resend", body)
		if msg.InputID == prev || !msg.ChecksKnown || msg.Reply == nil || msg.Reply.Text != "original" || len(msg.AcceptanceCriteria) != 1 || len(msg.Deliverables) != 1 {
			t.Fatalf("lost user requirements or identity: %+v", msg)
		}
	}
	end, _ := ss.Last(session.TypeTurnEnd)
	var te agentloop.TurnEnd
	if end.Decode(&te) != nil || te.Status != "blocked" || te.Verification == nil || !te.Verification.CanRecheck || len(te.Verification.Missing) != 2 {
		t.Fatalf("expected original checks: %+v", te)
	}
	before, _ := ss.Last(session.TypeRewind)
	req := map[string]any{"session": ss.ID(), "seq": end.Seq, "recheck": true}
	msg, _ = send("resend", req)
	after, _ := ss.Last(session.TypeRewind)
	if !msg.Recheck || msg.Text == "make the full report" || len(msg.AcceptanceCriteria) != 1 || len(msg.Deliverables) != 1 || after.Seq != before.Seq {
		t.Fatalf("follow-up repeated the turn: %+v", msg)
	}
	if code, _ := do(t, base, tok, "POST", "/api/agents/kai/resend", req); code != 409 {
		t.Fatal("stale retry was accepted", code)
	}
}

func TestLegacyRegeneratePreservesRestrictionsAndProtectsDeliveries(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	ss, _ := a.Session()
	ss.MustAppend(session.TypeInputQueued, a.ID(), agent.Input{ID: "legacy", Session: ss.ID(), Agent: a.ID(), Mode: agent.ModeReadOnly, AcceptanceCriteria: []string{"file:legacy.md"}, InternalDelegation: true, OwnerConfirmed: true})
	user := ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "legacy", To: a.ID(), InputID: "legacy"})
	replay := func(seq int64) int {
		t.Helper()
		code, _ := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"session": ss.ID(), "seq": seq})
		if !agentloop.WaitIdle(a, 5*time.Second) {
			t.Fatal("timeout")
		}
		return code
	}
	if code := replay(user.Seq); code != 200 {
		t.Fatal(code)
	}
	q, _ := ss.Last(session.TypeInputQueued)
	var in agent.Input
	if q.Decode(&in) != nil || in.Mode != agent.ModeReadOnly || in.InternalDelegation || len(in.AcceptanceCriteria) != 1 {
		t.Fatal(in)
	}
	latest, _ := ss.Last(session.TypeUserMessage)
	ss.MustAppend(session.TypeToolResult, a.ID(), session.ToolResultData{Category: tools.CategoryPublish})
	if code := replay(latest.Seq); code != 409 {
		t.Fatal("delivery was replayed", code)
	}
	if code, _ := do(t, base, tok, "POST", "/api/agents/kai/messages", map[string]any{"text": "hi", "deliverables": []string{"file:../escape"}}); code != 400 {
		t.Fatal("invalid artifact accepted", code)
	}
}

func TestRecheckCannotReuseOutdatedTest(t *testing.T) {
	base, h := start(t)
	do(t, base, tok, "POST", "/api/agents", map[string]any{"name": "Kai"})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Get("kai")
	ss, _ := a.Session()
	ad, _ := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("mock")
	ad.(*mock.Adapter).Script = func(llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "done")}, nil
	}
	ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: "original"})
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{InputID: "original", To: a.ID(), Text: "run tests", ChecksKnown: true, AcceptanceCriteria: []string{"test:go test", "answer:done"}})
	ss.MustAppend(session.TypeToolCall, a.ID(), session.ToolCallData{Call: llm.ToolCall{ID: "run", Name: "bash", Args: json.RawMessage(`{"command":"go test"}`)}})
	ss.MustAppend(session.TypeToolResult, a.ID(), session.ToolResultData{ToolResult: llm.ToolResult{CallID: "run", Name: "bash"}, TestVersion: "earlier-revision"})
	v := &agentloop.Verification{CanRecheck: true, RecheckScope: a.VerificationScope(ss.ID()), Retryable: true, Missing: []string{"answer:done"}}
	end := ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{InputID: "original", Status: "blocked", Verification: v})
	code, result := do(t, base, tok, "POST", "/api/agents/kai/resend", map[string]any{"seq": end.Seq, "session": ss.ID(), "recheck": true})
	if code != 200 || !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal(code, result)
	}
	queued, _ := ss.Last(session.TypeInputQueued)
	var in agent.Input
	if queued.Decode(&in) != nil || len(in.RecheckAllowed) != 1 || in.RecheckAllowed[0] != "answer:done" || len(in.AcceptanceCriteria) != 2 {
		t.Fatalf("missing checks did not limit the requested actions: %+v", in)
	}
	latest, _ := ss.Last(session.TypeTurnEnd)
	var te agentloop.TurnEnd
	if latest.Decode(&te) != nil || te.Status != "blocked" || te.Verification == nil {
		t.Fatal(te)
	}
	got := te.Verification
	if got.Passed || got.Retryable || got.CanRecheck || len(got.Stale) != 1 || got.Stale[0] != "test:go test" || len(got.Missing) != 1 {
		t.Fatalf("stale evidence was lost or reused: %+v", got)
	}
}

func TestQuestionBoundToCurrentRequest(t *testing.T) {
	base, h := start(t)
	svc := kernel.Use[*approval.Service](h.Root(), approval.ServiceKey)
	ss, _ := kernel.Use[*session.Store](h.Root(), session.ServiceKey).Create(session.Meta{})
	ch := make(chan approval.Request, 1)
	approval.Asked.Listen(h.Root(), func(r approval.Request) { ch <- r })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan approval.Decision, 1)
	go func() {
		done <- svc.Ask(ctx, ss, approval.Request{CallID: "ask", Session: ss.ID(), Category: "question", Elicit: &approval.Elicitation{Mode: "question", Questions: []approval.Question{{ID: "channel"}}}})
	}()
	var req approval.Request
	select {
	case req = <-ch:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, tc := range []struct {
		asked        time.Time
		revision, id string
		want         int
	}{
		{time.Time{}, "", "channel", 404}, {req.Asked.Add(-time.Second), "", "channel", 404}, {req.Asked, "prior@1", "channel", 404}, {req.Asked, "", "old", 409}, {req.Asked, "", "channel", 200},
	} {
		code, out := do(t, base, tok, "POST", "/api/approvals/ask", map[string]any{"asked": tc.asked, "workRevision": tc.revision, "outcome": "allowed-once", "values": map[string]any{"answers": map[string]any{tc.id: map[string]any{"selected": []string{"team"}}}}})
		if code != tc.want {
			t.Fatal(tc, code, out)
		}
	}
	if (<-done).Outcome != approval.OutcomeAllowedOnce {
		t.Fatal("missing answer")
	}
}
