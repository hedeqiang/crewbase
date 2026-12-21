package suggest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"run the tests again":             "run the tests again",
		"\"Ship it\"\nand more":           "Ship it",
		"User: deploy to staging":         "deploy to staging",
		"用户：好的，继续":                        "好的，继续",
		"「再跑一遍测试」":                        "再跑一遍测试",
		"NONE":                            "",
		"none.":                           "",
		"I'll run the tests now":          "",
		"Let me check the logs":           "",
		"好的，我来处理":                         "",
		"  ":                              "",
		strings.Repeat("word ", MaxRunes): "",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSystemNamesLanguage(t *testing.T) {
	if !strings.HasSuffix(systemFor("帮我修一下"), "Write it in Chinese.") {
		t.Fatal("Chinese")
	}
	if !strings.HasSuffix(systemFor("fix the build"), "Write it in English.") {
		t.Fatal("English")
	}
	if !strings.HasSuffix(systemFor("корректировать"), "language of the user's messages.") {
		t.Fatal("other")
	}
}

type settings struct{ on atomic.Bool }

func (s *settings) PromptSuggestionsOn() bool { return s.on.Load() }

type env struct {
	h          *kernel.Host
	base       string // the gateway, for GET …/suggestions
	agents     *agent.Registry
	big, cheap *mock.Adapter
	s          *Service
}

func newEnv(t *testing.T, routes bool) *env {
	t.Helper()
	settle = 0
	t.Cleanup(func() { settle = settleDefault })
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	var addr string
	gateway.Listening.Listen(h.Root(), func(a string) { addr = a })
	var rt map[string]any
	if routes {
		rt = map[string]any{"routes": []map[string]string{{"task": "title", "model": "cheap/default"}}}
	}
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"big", "cheap"}}},
		{router.Plugin, rt},
		{agent.Plugin, map[string]any{"root": t.TempDir(), "defaultModels": []string{"big/default"}}},
		{agentloop.Plugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": testToken}},
		{Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	big, _ := llms.Get("big")
	cheap, _ := llms.Get("cheap")
	return &env{h: h, base: "http://" + addr, agents: kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey),
		big: big.(*mock.Adapter), cheap: cheap.(*mock.Adapter), s: kernel.Use[*Service](h.Root(), ServiceKey)}
}

const testToken = "test-token-suggest-xxxxxxxxxxxxxxxx"

// fetch reads GET /api/sessions/{id}/suggestions as the web app does.
func (e *env) fetch(t *testing.T, sid string) []Suggestion {
	t.Helper()
	req, _ := http.NewRequest("GET", e.base+"/api/sessions/"+sid+"/suggestions", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Items []Suggestion }
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil || out.Items == nil {
		t.Fatalf("GET suggestions: %d", resp.StatusCode)
	}
	return out.Items
}

// wait returns the session's suggestions once there are some (or after d).
func (e *env) wait(sid string, d time.Duration) []Suggestion {
	deadline := time.Now().Add(d)
	for {
		if got := e.s.Get(sid); len(got) > 0 || !time.Now().Before(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSeparateSuggestionRoute(t *testing.T) {
	e := newEnv(t, false)
	rt := kernel.Use[agentloop.Router](e.h.Root(), agentloop.RouterKey).(*router.Router)
	title := router.Route{Task: router.TaskTitle, Model: "big/default"}
	rt.SetRoutes([]router.Route{title})
	if ref, ok := rt.RouteFor(router.TaskSuggest); !ok || ref.String() != title.Model {
		t.Fatalf("existing installation lost its title fallback: %v %v", ref, ok)
	}
	rt.SetRoutes([]router.Route{title, {Task: router.TaskSuggest, Model: "offline/default"}})
	if ref, ok := rt.RouteFor(router.TaskSuggest); ok {
		t.Fatalf("unavailable explicit choice sent a suggestion to %s", ref.String())
	}
	dedicated := router.Route{Task: router.TaskSuggest, Model: "cheap/default"}
	rt.SetRoutes([]router.Route{title, dedicated})
	if ref, ok := rt.RouteFor(router.TaskTitle); !ok || ref.String() != title.Model {
		t.Fatal("changing suggestions altered titles")
	}
	for _, routes := range [][]router.Route{{title, dedicated}, {dedicated}} {
		rt.SetRoutes(routes)
		e.cheap.Script = func(req llm.Request) (llm.Response, error) {
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "use the morning slot")}, nil
		}
		a, err := e.agents.Create(agent.Spec{Name: fmt.Sprintf("Kai%d", len(routes))})
		if err != nil {
			t.Fatal(err)
		}
		a.Enqueue(agent.Input{Text: "choose a time"})
		agentloop.WaitIdle(a, 2*time.Second)
		ss, _ := a.Session()
		if got := e.wait(ss.ID(), 2*time.Second); len(got) != 1 || got[0].Text != "use the morning slot" {
			t.Fatalf("dedicated prediction route failed with %d rules: %+v", len(routes), got)
		}
	}
}

func TestSuggestsAfterCompletedTurn(t *testing.T) {
	e := newEnv(t, true)
	var asked atomic.Value
	e.cheap.Script = func(req llm.Request) (llm.Response, error) {
		asked.Store(req)
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "「把改动提交了」\n多余的一行")}, nil
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
	a.Enqueue(agent.Input{Text: "帮我改一下定价页"})
	agentloop.WaitIdle(a, 2*time.Second)
	ss, _ := a.Session()
	got := e.wait(ss.ID(), 2*time.Second)
	if len(got) != 1 || got[0].Text != "把改动提交了" || got[0].Agent != a.ID() || got[0].Thread != 0 {
		t.Fatalf("suggestions %+v", got)
	}
	if last, _ := ss.Last(session.TypeAssistantMessage); got[0].Seq != last.Seq {
		t.Fatalf("seq %d, answer %d", got[0].Seq, last.Seq)
	}
	if api := e.fetch(t, ss.ID()); len(api) != 1 || api[0] != got[0] {
		t.Fatalf("API %+v", api)
	}
	req := asked.Load().(llm.Request)
	if req.Model != "default" || req.MaxTokens == 0 || !strings.Contains(req.System, "Chinese") {
		t.Fatalf("request %+v", req)
	}
	body := req.Messages[0].Text()
	if !strings.Contains(body, "User: 帮我改一下定价页") || !strings.Contains(body, "Assistant: default: 帮我改一下定价页") {
		t.Fatalf("transcript %q", body)
	}
	if n := len(e.big.Requests()); n != 1 {
		t.Fatalf("the main model must not write suggestions (%d requests)", n)
	}

	// the next turn drops it, and its own answer gets a new one
	a.Enqueue(agent.Input{Text: "再看看首页"})
	agentloop.WaitIdle(a, 2*time.Second)
	got = e.wait(ss.ID(), 2*time.Second)
	if len(got) != 1 || got[0].Seq != last(ss).Seq {
		t.Fatalf("after the second turn %+v (answer %d)", got, last(ss).Seq)
	}
	if prev := e.cheap.Requests(); len(prev) != 2 || !strings.Contains(prev[1].Messages[0].Text(), "User: 帮我改一下定价页\n\nUser: 再看看首页") {
		t.Fatalf("earlier messages missing from %q", prev[len(prev)-1].Messages[0].Text())
	}

	// a new message in the conversation drops it at once
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "等一下"})
	if got := e.fetch(t, ss.ID()); len(got) != 0 {
		t.Fatalf("kept after a new message: %+v", got)
	}
}

func last(ss *session.Session) session.Event {
	ev, _ := ss.Last(session.TypeAssistantMessage)
	return ev
}

func TestNoSuggestion(t *testing.T) {
	cases := map[string]func(e *env) agent.Input{
		"failed turn": func(e *env) agent.Input {
			e.big.Script = func(llm.Request) (llm.Response, error) { return llm.Response{}, errors.New("boom") }
			return agent.Input{Text: "hi"}
		},
		"empty answer": func(e *env) agent.Input {
			e.big.Script = func(llm.Request) (llm.Response, error) {
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "  ")}, nil
			}
			return agent.Input{Text: "hi"}
		},
		"routine":   func(*env) agent.Input { return agent.Input{Text: "check", Tag: "routine:r1"} },
		"heartbeat": func(*env) agent.Input { return agent.Input{Text: "tick", From: "heartbeat"} },
		"model says none": func(e *env) agent.Input {
			e.cheap.Script = func(llm.Request) (llm.Response, error) {
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "NONE")}, nil
			}
			return agent.Input{Text: "thanks, that's all"}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			in := setup(e)
			a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
			a.Enqueue(in)
			agentloop.WaitIdle(a, 2*time.Second)
			ss, _ := a.Session()
			if got := e.wait(ss.ID(), 200*time.Millisecond); len(got) != 0 {
				t.Fatalf("suggested %+v", got)
			}
			if name != "model says none" && len(e.cheap.Requests()) != 0 {
				t.Fatalf("cheap model asked %d times", len(e.cheap.Requests()))
			}
		})
	}
}

func TestNoCheapRouteNoSuggestion(t *testing.T) {
	e := newEnv(t, false)
	a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
	a.Enqueue(agent.Input{Text: "hi"})
	agentloop.WaitIdle(a, 2*time.Second)
	ss, _ := a.Session()
	if got := e.wait(ss.ID(), 200*time.Millisecond); len(got) != 0 {
		t.Fatalf("suggested without a cheap route: %+v", got)
	}
	if n := len(e.big.Requests()); n != 1 {
		t.Fatalf("the main model wrote a suggestion (%d requests)", n)
	}
}

func TestTurnedOff(t *testing.T) {
	e := newEnv(t, true)
	e.cheap.Script = func(llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "go on")}, nil
	}
	st := &settings{}
	if err := e.h.Root().Provide(SettingsKey, Settings(st)); err != nil {
		t.Fatal(err)
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
	a.Enqueue(agent.Input{Text: "hi"})
	agentloop.WaitIdle(a, 2*time.Second)
	ss, _ := a.Session()
	if got := e.wait(ss.ID(), 200*time.Millisecond); len(got) != 0 || len(e.cheap.Requests()) != 0 {
		t.Fatalf("off, yet suggested %+v (%d requests)", got, len(e.cheap.Requests()))
	}
	// turned back on: the next turn gets one, and turning it off hides it
	st.on.Store(true)
	a.Enqueue(agent.Input{Text: "and then?"})
	agentloop.WaitIdle(a, 2*time.Second)
	if got := e.wait(ss.ID(), 2*time.Second); len(got) != 1 {
		t.Fatalf("on again: %+v", got)
	}
	st.on.Store(false)
	if got := e.s.Get(ss.ID()); len(got) != 0 {
		t.Fatalf("shown while off: %+v", got)
	}
}

// Each channel topic keeps its own suggestion; a message in one topic
// leaves another's alone.
func TestTopicsKeepTheirOwn(t *testing.T) {
	e := newEnv(t, true)
	e.cheap.Script = func(req llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "next")}, nil
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
	ss, _ := a.Session()
	a.Enqueue(agent.Input{Session: ss.ID(), Text: "topic one", Thread: 7})
	agentloop.WaitIdle(a, 2*time.Second)
	a.Enqueue(agent.Input{Session: ss.ID(), Text: "topic two", Thread: 9})
	agentloop.WaitIdle(a, 2*time.Second)
	deadline := time.Now().Add(2 * time.Second)
	for len(e.s.Get(ss.ID())) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := e.s.Get(ss.ID()); len(got) != 2 {
		t.Fatalf("one per topic: %+v", got)
	}
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "more", Thread: 7})
	got := e.s.Get(ss.ID())
	if len(got) != 1 || got[0].Thread != 9 {
		t.Fatalf("a message in topic 7 must drop only its own: %+v", got)
	}
}

func TestChannelSuggestionHistory(t *testing.T) {
	st, err := session.NewStore(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := st.Create(session.Meta{Kind: "channel"})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "main"})
	root, _ := ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "@Kai topic", Topic: true})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "[handover] task", Thread: root.Seq, InputID: "in1"})
	ss.Append(session.TypeUserMessage, "", session.UserMessage{Text: "more", Thread: root.Seq})
	if got := strings.Join(earlierMessages(ss, 0, "new", 3), "|"); got != "main" {
		t.Fatal(got)
	}
	if got := strings.Join(earlierMessages(ss, root.Seq, "new", 3), "|"); got != "@Kai topic|more" {
		t.Fatal(got)
	}
}

func TestTopicPredictionUsesJoinedCorrectionLast(t *testing.T) {
	e := newEnv(t, true)
	e.cheap.Script = func(req llm.Request) (llm.Response, error) {
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "next")}, nil
	}
	a, _ := e.agents.Create(agent.Spec{Name: "Kai"})
	ss, err := e.agents.Sessions().Create(session.Meta{Kind: "channel", Agents: []string{a.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	a.Pause()
	var root int64
	for _, text := range []string{"original", "correction"} {
		ev, err := ss.Append(session.TypeUserMessage, "", session.UserMessage{Topic: root == 0, Thread: root, Text: text, To: a.ID(), Inputs: map[string]string{a.ID(): text}})
		if err != nil {
			t.Fatal(err)
		}
		if root == 0 {
			root = ev.Seq
		}
		if _, err := a.Enqueue(agent.Input{Session: ss.ID(), Thread: root, ID: text, Logged: true, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	a.Resume()
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("still running")
	}
	if got := e.wait(ss.ID(), 3*time.Second); len(got) != 1 || got[0].Thread != root {
		t.Fatal(got)
	}
	if requests := e.cheap.Requests(); len(requests) != 1 || !strings.Contains(requests[0].Messages[0].Text(), "User: original\n\nUser: correction\n\nAssistant:") {
		t.Fatal(requests)
	}
}

func TestActivityCancelsOnlyUnobservedSuggestions(t *testing.T) {
	s := &Service{running: map[place]context.CancelFunc{}, views: map[client]presence{}}
	p := place{"sess", 8}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.running[p] = cancel
	a, b := client{p, "first", "a"}, client{p, "second", "b"}
	s.activity(a, true, 1)
	s.activity(b, true, 2)
	s.activity(a, false, 2)
	s.activity(b, false, 1)
	if ctx.Err() != nil {
		t.Fatal("cancelled a prediction visible to another client")
	}
	s.activity(b, false, 3)
	if ctx.Err() == nil || s.readyLocked(p) || !s.readyLocked(place{"sess", 9}) {
		t.Fatal("visibility did not stay within the topic")
	}
}

func TestHiddenAndExpiredViewsDoNotRestartSuggestions(t *testing.T) {
	p := place{"long", 0}
	k := client{p, "screen", "closed"}
	s := &Service{views: map[client]presence{k: {true, 1, time.Now().Add(-2 * activeLease)}}}
	if s.readyLocked(p) {
		t.Fatal("an abandoned page kept the prediction active")
	}
	s.views[k] = presence{false, 2, time.Now().Add(-time.Hour)}
	if s.readyLocked(p) {
		t.Fatal("hidden view expired into legacy opt-in")
	}
	s.activity(k, true, 3)
	if !s.readyLocked(p) {
		t.Fatal("heartbeat did not renew visibility")
	}
}
