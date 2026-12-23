package router_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestClassify(t *testing.T) {
	cases := map[string]agent.Input{
		router.TaskRoutine:   {Text: "check", Tag: "routine:x:y"},
		router.TaskSummarize: {Text: "请帮我总结这篇文章"},
		router.TaskCode:      {Text: "Refactor the parser and write a test"},
		router.TaskDefault:   {Text: "hello"},
	}
	for want, in := range cases {
		if got := router.Classify(in); got != want {
			t.Errorf("%q: got %q want %q", in.Text, got, want)
		}
	}
}

func TestTaskRoutingFallsBackWhenUnusable(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"claude-code", "ollama"}}},
		{router.Plugin, map[string]any{"routes": []map[string]string{{"task": "summarize", "model": "ollama/default"}}}},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default"}}},
		{agentloop.Plugin, nil},
	} {
		h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
	}
	r := h.Root()
	a, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Iris"})
	ss, _ := a.Session()
	model := func() string {
		e, _ := ss.Last(session.TypeAssistantMessage)
		var m session.AssistantMessage
		e.Decode(&m)
		return m.Model.Provider
	}
	a.Enqueue(agent.Input{Text: "summarize this page"})
	agentloop.WaitIdle(a, 2*time.Second)
	if model() != "ollama" {
		t.Fatalf("summaries should go local, got %s", model())
	}
	a.Enqueue(agent.Input{Text: "hello"})
	agentloop.WaitIdle(a, 2*time.Second)
	if model() != "claude-code" {
		t.Fatalf("default order, got %s", model())
	}
	ol, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("ollama")
	ol.(*mock.Adapter).SetExhausted(true)
	a.Enqueue(agent.Input{Text: "summarize again"}) // ollama fails → falls back to the agent's order
	agentloop.WaitIdle(a, 2*time.Second)
	if model() != "claude-code" {
		t.Fatalf("fallback, got %s", model())
	}
}

// Media tasks only route to models of their kind, chat tasks never to
// image / video models, and an agent's order skips media ids.
func TestRoutesFollowModelKind(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	h.Load(session.Plugin, kernel.LoadOptions{})
	h.Load(prompt.Plugin, kernel.LoadOptions{})
	h.Load(tools.Plugin, kernel.LoadOptions{})
	h.Load(llm.Plugin, kernel.LoadOptions{})
	h.Load(mock.Plugin, kernel.LoadOptions{Config: map[string]any{"ids": []string{"gw"}}})
	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	gw, _ := llms.Get("gw")
	gw.(*mock.Adapter).AddModel(llm.ModelInfo{ID: "painter", Kind: llm.KindImage, Enabled: true})
	gw.(*mock.Adapter).AddModel(llm.ModelInfo{ID: "gpt-image-2", Enabled: true}) // kind from the id
	rt := router.New(h.Root(), llms, nil)
	rt.SetRoutes([]router.Route{
		{Task: router.TaskSummarize, Model: "gw/painter"}, // wrong kind: skipped
		{Task: router.TaskSummarize, Model: "gw/default"},
		{Task: router.TaskImage, Model: "gw/default"}, // a chat model cannot draw
		{Task: router.TaskImage, Model: "gw/painter"},
		{Task: router.TaskVideo, Model: "gw/gpt-image-2"},
	})
	if ref, ok := rt.RouteFor(router.TaskSummarize); !ok || ref.Model != "default" {
		t.Fatalf("summarize → %v %v", ref, ok)
	}
	if ref, ok := rt.RouteFor(router.TaskImage); !ok || ref.Model != "painter" {
		t.Fatalf("image → %v %v", ref, ok)
	}
	if ref, ok := rt.RouteFor(router.TaskVideo); ok {
		t.Fatalf("an image model must not serve video: %v", ref)
	}
	h.Load(agent.Plugin, kernel.LoadOptions{Config: map[string]any{"root": t.TempDir()}})
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Create(agent.Spec{Name: "Ana",
		Models: []llm.ModelRef{{Provider: "gw", Model: "gpt-image-2"}, {Provider: "gw", Model: "default"}}})
	if ref, _ := rt.Select(a); ref.Model != "default" {
		t.Fatalf("chat order picked %v", ref)
	}
}

func TestClassifierIsConservative(t *testing.T) {
	for _, txt := range []string{"Implement the summary view", "在摘要页加一个按钮", "the log cleanup job failed"} {
		if got := router.Classify(agent.Input{Text: txt}); got == router.TaskSummarize {
			t.Errorf("%q must not route as a summary", txt)
		}
	}
	for _, txt := range []string{"Summarize this page", "请帮我总结这篇文章", "总结一下会议记录"} {
		if got := router.Classify(agent.Input{Text: txt}); got != router.TaskSummarize {
			t.Errorf("%q: got %q", txt, got)
		}
	}
}

func TestLocalOnlyAgentNeverRoutedToCloud(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"ollama", "cloud"}}},
		{router.Plugin, map[string]any{"routes": []map[string]string{{"task": "summarize", "model": "cloud/default"}}}},
		{agent.Plugin, map[string]any{"root": t.TempDir()}},
		{agentloop.Plugin, nil},
	} {
		h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
	}
	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	ol, _ := llms.Get("ollama")
	ol.(*mock.Adapter).SetKind("local")
	a, _ := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey).Create(agent.Spec{Name: "Private", Models: []llm.ModelRef{{Provider: "ollama", Model: "default"}}})
	a.Enqueue(agent.Input{Text: "Summarize this confidential page"})
	agentloop.WaitIdle(a, 2*time.Second)
	cl, _ := llms.Get("cloud")
	if n := len(cl.(*mock.Adapter).Requests()); n != 0 {
		t.Fatalf("local-only agent's content was sent to a cloud model (%d requests)", n)
	}
}

type offSwitch map[string]bool

func (s offSwitch) Off(provider, model string) bool { return s[provider+"/"+model] }

// A model switched off in Settings › Models is never chosen automatically:
// the agent's order skips it.
func TestSwitchedOffModelSkipped(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"claude-code", "ollama"}}},
		{router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default", "ollama/default"}}},
		{agentloop.Plugin, nil},
	} {
		h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
	}
	r := h.Root()
	kernel.Use[*llm.Registry](r, llm.ServiceKey).SetSwitches(r, offSwitch{"claude-code/default": true})
	a, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Iris"})
	ss, _ := a.Session()
	a.Enqueue(agent.Input{Text: "hello"})
	agentloop.WaitIdle(a, 2*time.Second)
	e, _ := ss.Last(session.TypeAssistantMessage)
	var m session.AssistantMessage
	e.Decode(&m)
	if m.Model.Provider != "ollama" {
		t.Fatalf("switched-off model chosen: %s", m.Model.Provider)
	}
}

func TestFailoverDoesNotBlockFreshSelections(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"first", "spare"}}},
		{router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": t.TempDir(), "defaultModels": []string{"first/default", "spare/default"}}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	r := h.Root()
	rt := kernel.Use[*router.Router](r, agentloop.RouterKey)
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)
	a, _ := agents.Create(agent.Spec{Name: "Kai"})
	b, _ := agents.Create(agent.Spec{Name: "Iris"})
	first, spare := a.Spec().Models[0], a.Spec().Models[1]
	rt.SetRoutes([]router.Route{{Task: router.TaskSummarize, Model: first.String()}})
	for _, cause := range []*llm.Error{
		{Kind: llm.ErrQuotaExhausted, ResetsAt: time.Now().Add(time.Hour)},
		{Kind: llm.ErrRateLimited, RetryAfter: time.Minute},
		{Kind: llm.ErrModelUnavailable}, {Kind: llm.ErrUnavailable},
		{Kind: llm.ErrAuth}, {Kind: llm.ErrModelNotFound},
	} {
		if !llm.ShouldFailover(cause) {
			t.Fatalf("%s should allow failover", cause.Kind)
		}
		if got, ok := rt.Failover(t.Context(), a, first, cause); !ok || got != spare {
			t.Fatalf("%s: fallback = %v, want %v", cause.Kind, got, spare)
		}
		for _, ag := range []*agent.Agent{a, b} {
			if got, ok := rt.Select(ag); !ok || got != first {
				t.Errorf("%s: %s lost its preferred model, got %v", cause.Kind, ag.ID(), got)
			}
		}
		if got, ok := rt.RouteFor(router.TaskSummarize); !ok || got != first {
			t.Errorf("%s: task route unavailable, got %v", cause.Kind, got)
		}
	}
}

// An automatic switch belongs to the conversation, not to other tasks.
func TestFallbackStaysInItsConversation(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"claude-code", "ollama"}}},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default", "ollama/default"}}},
	} {
		h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
	}
	r := h.Root()
	rt := router.New(r, kernel.Use[*llm.Registry](r, llm.ServiceKey), nil)
	router.QuotaExhausted.Listen(r, func(_ context.Context, e router.Exhausted) (llm.ModelRef, bool) {
		return llm.ModelRef{Provider: "ollama", Model: "default"}, true
	})
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)
	a, _ := agents.Create(agent.Spec{Name: "Iris"})
	first := llm.ModelRef{Provider: "claude-code", Model: "default"}
	spare := llm.ModelRef{Provider: "ollama", Model: "default"}
	cause := &llm.Error{Kind: llm.ErrQuotaExhausted, Provider: "claude-code", Message: "quota", ResetsAt: time.Now().Add(time.Hour)}
	if next, ok := rt.Failover(context.Background(), a, first, cause); !ok || next != spare {
		t.Fatalf("failover %v %v", next, ok)
	}
	ss, _ := a.Session()
	ss.Append(session.TypeModelSwitched, a.ID(), session.ModelSwitchData{From: first, To: spare, Reason: "quota_exhausted"})

	in := agent.Input{Session: ss.ID(), Text: "and the next part"}
	if sel, _ := rt.SelectFor(a, in); sel != spare {
		t.Fatalf("the conversation switched back mid-task: %v", sel)
	}
	// a new conversation starts on the preferred model
	other, _ := agents.Sessions().Create(session.Meta{Kind: "agent", Agents: []string{a.ID()}})
	if sel, _ := rt.SelectFor(a, agent.Input{Session: other.ID(), Text: "new task"}); sel != first {
		t.Fatalf("a new conversation: %v", sel)
	}
	// a routine run is a task of its own
	if sel, _ := rt.SelectFor(a, agent.Input{Session: ss.ID(), Text: "check", Tag: "routine:r1:k"}); sel != first {
		t.Fatalf("a routine run: %v", sel)
	}
	// compacting the history (the cache is rebuilt) lets it go back
	ss.Append(session.TypeCompaction, a.ID(), session.CompactionData{Summary: "s", UptoSeq: 1})
	if sel, _ := rt.SelectFor(a, in); sel != first {
		t.Fatalf("after compaction: %v", sel)
	}
	// so does a model the person picks
	ss.Append(session.TypeModelSwitched, a.ID(), session.ModelSwitchData{From: first, To: spare, Reason: "quota_exhausted"})
	ss.Append(session.TypeModelChosen, a.ID(), session.ModelSwitchData{From: spare, To: first, Reason: "chosen"})
	if sel, _ := rt.SelectFor(a, in); sel != first {
		t.Fatalf("after the person chose: %v", sel)
	}
	// a disabled spare is not kept
	ss.Append(session.TypeModelSwitched, a.ID(), session.ModelSwitchData{From: first, To: spare, Reason: "quota_exhausted"})
	kernel.Use[*llm.Registry](r, llm.ServiceKey).SetSwitches(r, offSwitch{spare.String(): true})
	if sel, _ := rt.SelectFor(a, in); sel != first {
		t.Fatalf("a disabled spare was kept: %v", sel)
	}
}

// Routes set in 路由与切换 outlive a restart and win over the defaults the
// profile ships (an empty list included); without a state dir nothing is
// written.
func TestSavedRoutesOutliveRestart(t *testing.T) {
	dir := t.TempDir()
	defaults := []map[string]string{{"task": "title", "model": "ollama/default"}}
	start := func(state string) (*router.Router, func()) {
		h := kernel.NewHost(nil)
		cfg := map[string]any{"routes": defaults}
		if state != "" {
			cfg["stateDir"] = state
		}
		for _, x := range []struct {
			s   kernel.Spec
			cfg map[string]any
		}{
			{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"claude-code", "ollama"}}},
			{router.Plugin, cfg},
		} {
			h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
		}
		r, _ := kernel.Lookup[agentloop.Router](h.Root(), agentloop.RouterKey)
		return r.(*router.Router), h.Close
	}
	tasks := func(rt *router.Router) string {
		var out []string
		for _, x := range rt.Routes() {
			out = append(out, x.Task+"="+x.Model)
		}
		return strings.Join(out, ",")
	}

	r1, stop := start(dir)
	if got := tasks(r1); got != "title=ollama/default" {
		t.Fatalf("defaults before anything is saved: %s", got)
	}
	if err := r1.SaveRoutes([]router.Route{{Task: "code", Model: "claude-code/default"}}); err != nil {
		t.Fatal(err)
	}
	stop()
	r2, stop := start(dir)
	if got := tasks(r2); got != "code=claude-code/default" {
		t.Fatalf("after restart: %s", got)
	}
	// cleared on purpose stays cleared (the defaults do not come back)
	if err := r2.SaveRoutes(nil); err != nil {
		t.Fatal(err)
	}
	stop()
	r3, stop := start(dir)
	if got := tasks(r3); got != "" {
		t.Fatalf("cleared routes came back: %s", got)
	}
	stop()

	// no state dir: in memory only, the defaults again next time
	r4, stop := start("")
	_ = r4.SaveRoutes([]router.Route{{Task: "code", Model: "claude-code/default"}})
	stop()
	r5, stop := start("")
	if got := tasks(r5); got != "title=ollama/default" {
		t.Fatalf("without a state dir: %s", got)
	}
	stop()
}

// A rule's reasoning level reaches the model when the rule is used.
func TestRouteEffort(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{llm.Plugin, nil}, {mock.Plugin, map[string]any{"ids": []string{"claude-code", "ollama"}}},
		{router.Plugin, map[string]any{"routes": []map[string]string{{"task": "code", "model": "ollama/default@high"}}}},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default"}}},
		{agentloop.Plugin, nil},
	} {
		h.Load(x.s, kernel.LoadOptions{Config: x.cfg})
	}
	r := h.Root()
	a, _ := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Iris"})

	a.Enqueue(agent.Input{Text: "implement the login page"})
	agentloop.WaitIdle(a, 2*time.Second)
	ol, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("ollama")
	reqs := ol.(*mock.Adapter).Requests()
	if len(reqs) == 0 || reqs[len(reqs)-1].Effort != "high" {
		t.Fatalf("the rule's reasoning level was not used: %+v", reqs)
	}
}
