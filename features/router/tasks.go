package router

import (
	"context"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

// Task kinds used for routing by task type (M-5).
const (
	TaskRoutine   = "routine"
	TaskSummarize = "summarize" // web page summaries, log cleanup
	TaskCode      = "code"
	TaskLongDoc   = "long-doc"
	TaskTitle     = "title" // short session topics (cheap model)
	TaskBrief     = "brief" // an agent's instructions written from its name
	// Media tasks route to image / video models (features/media). They are
	// never picked by Classify: the generation tools ask for them.
	TaskImage   = "image"
	TaskVideo   = "video"
	TaskDefault = ""
)

// Tasks lists every routable task kind (the settings UI offers these).
var Tasks = []string{TaskTitle, TaskBrief, TaskRoutine, TaskSummarize, TaskCode, TaskLongDoc, TaskImage, TaskVideo}

// TaskKind is the model kind a task needs: image / video for the media
// tasks, chat for everything else.
func TaskKind(task string) string {
	switch task {
	case TaskImage:
		return llm.KindImage
	case TaskVideo:
		return llm.KindVideo
	}
	return llm.KindChat
}

// Route sends a task kind to a model. Routes only apply when the model is
// usable; otherwise the agent's normal order is used.
type Route struct {
	Task  string `json:"task"`
	Model string `json:"model"` // provider/model[@effort]
}

var (
	// Only an explicit request to summarise counts, at the start of the
	// message ("总结一下这篇…", "Summarize this page") — not a passing
	// mention ("implement the summary view").
	summarizeLead = []string{"summarize", "summarise", "tl;dr", "clean up this log", "clean up the log", "总结", "概括", "摘要一下", "帮我总结", "帮我概括", "清洗日志", "日志清洗"}
	codeLead      = []string{"implement", "refactor", "fix the bug", "write a test", "write tests", "实现", "重构", "修复", "写测试", "写单测"}
)

// lead is the word of words t starts with (allowing a short polite
// prefix: "please summarize", "请帮我总结").
func lead(t string, words []string) (string, bool) {
	t = strings.TrimSpace(strings.ToLower(t))
	for _, w := range words {
		if i := strings.Index(t, w); i >= 0 && i <= 12 {
			return w, true
		}
	}
	return "", false
}

// Classify guesses the task kind of an input. It is deliberately
// conservative: unclear inputs stay on the agent's own model order.
func Classify(in agent.Input) string {
	task, _ := classify(in)
	return task
}

// classify is Classify and the words that decided it ("" for a routine
// or a long document, decided by its tag or its length).
func classify(in agent.Input) (string, string) {
	if strings.HasPrefix(in.Tag, "routine:") {
		return TaskRoutine, ""
	}
	if len([]rune(in.Text)) > LongDocRunes {
		return TaskLongDoc, ""
	}
	if w, ok := lead(in.Text, summarizeLead); ok {
		return TaskSummarize, w
	}
	if w, ok := lead(in.Text, codeLead); ok {
		return TaskCode, w
	}
	return TaskDefault, ""
}

// LongDocRunes: a message longer than this is a long document.
const LongDocRunes = 60000

// Preview is where a message would go, worked out without sending it.
type Preview struct {
	Task  string `json:"task"`            // the task kind ("" = none)
	Match string `json:"match,omitempty"` // the words that decided it
	// Model is the model it would run on ("" = none usable), with its
	// reasoning level when the rule sets one.
	Model string `json:"model,omitempty"`
	// Via: "route" (a 按任务分流 rule), "agent" (the agent's own order:
	// no task, or no usable rule for it) or "none" (no usable model).
	Via string `json:"via"`
}

// Preview says where text, sent to a, would go now. A new conversation is
// assumed, so a model the agent fell over to elsewhere does not count.
func (r *Router) Preview(a *agent.Agent, text string) Preview {
	task, match := classify(agent.Input{Text: text})
	p := Preview{Task: task, Match: match, Via: "none"}
	if task != TaskDefault {
		if ref, ok := r.RouteForAgent(task, a); ok {
			p.Model, p.Via = ref.Full(), "route"
			return p
		}
	}
	if ref, ok := r.Select(a); ok {
		p.Model, p.Via = ref.Full(), "agent"
	}
	return p
}

// local reports whether ref is served on this machine.
func (r *Router) local(ref llm.ModelRef) bool {
	ad, ok := r.llms.Get(ref.Provider)
	return ok && ad.Kind() == "local"
}

// localOnly reports whether every model of the agent runs locally: such an
// agent's content must never be routed to a remote provider.
func (r *Router) localOnly(a *agent.Agent) bool {
	ms := a.Spec().Models
	if len(ms) == 0 {
		return false
	}
	for _, m := range ms {
		if !r.local(m) {
			return false
		}
	}
	return true
}

// allowed reports whether a route to ref may carry a's content.
func (r *Router) allowed(a *agent.Agent, ref llm.ModelRef) bool {
	if a == nil || !r.localOnly(a) {
		return true
	}
	return r.local(ref)
}

// SelectFor implements agentloop.InputSelector.
func (r *Router) SelectFor(a *agent.Agent, in agent.Input) (llm.ModelRef, bool) {
	task := Classify(in)
	ref, ok := llm.ModelRef{}, false
	if task != TaskDefault {
		ref, ok = r.RouteForAgent(task, a)
	}
	if !ok {
		ref, ok = r.Select(a)
	}
	if !ok {
		return ref, false
	}
	// a task that fell over to another model finishes on it: going back
	// mid-way would throw away the provider's prompt cache and change the
	// voice of the work. The preferred model is used again when a new task
	// starts (a new conversation, a routine run), when the person picks a
	// model, or after the history was compacted (the cache is rebuilt then)
	if x, stick := r.stuck(a, in); stick && x != ref && r.candidate(a, task, x) {
		return x, true
	}
	return ref, true
}

// stuck is the model in's conversation fell over to, while it still
// holds: the latest of the agent's switches, model choices and
// compactions there is a switch.
func (r *Router) stuck(a *agent.Agent, in agent.Input) (llm.ModelRef, bool) {
	if a == nil || r.c == nil || in.Session == "" || strings.HasPrefix(in.Tag, "routine:") {
		return llm.ModelRef{}, false // each routine run is a task of its own
	}
	return r.Stuck(a, in.Session)
}

// Stuck is the model the agent's conversation session fell over to and
// stays on until a model is picked (or the history compacted).
func (r *Router) Stuck(a *agent.Agent, sessionID string) (llm.ModelRef, bool) {
	if a == nil || r.c == nil || sessionID == "" {
		return llm.ModelRef{}, false
	}
	in := agent.Input{Session: sessionID}
	st, ok := kernel.Lookup[*session.Store](r.c, session.ServiceKey)
	if !ok {
		return llm.ModelRef{}, false
	}
	ss, err := st.Get(in.Session)
	if err != nil {
		return llm.ModelRef{}, false
	}
	evs := ss.Events()
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		switch {
		case e.Type == session.TypeCompaction && (e.Agent == a.ID() || e.Agent == ""):
			return llm.ModelRef{}, false
		case e.Agent != a.ID():
		case e.Type == session.TypeModelChosen:
			return llm.ModelRef{}, false
		case e.Type == session.TypeModelSwitched:
			var d session.ModelSwitchData
			if e.Decode(&d) != nil || d.To.Model == "" {
				return llm.ModelRef{}, false
			}
			return d.To, true
		}
	}
	return llm.ModelRef{}, false
}

// candidate: x may serve in's task for a now (it is one of the agent's
// models, or routed for the task, usable, allowed, of the right kind).
func (r *Router) candidate(a *agent.Agent, task string, x llm.ModelRef) bool {
	if !r.usable(x) || !r.allowed(a, x) {
		return false
	}
	if task != TaskDefault {
		r.mu.Lock()
		routes := append([]Route(nil), r.routes...)
		r.mu.Unlock()
		for _, rt := range routes {
			if rt.Task == task && rt.Model == x.String() {
				return r.kindOf(x) == TaskKind(task)
			}
		}
	}
	for _, m := range a.Spec().Models {
		if m == x {
			return chatID(x)
		}
	}
	return false
}

// RouteFor returns the first usable model routed for task.
func (r *Router) RouteFor(task string) (llm.ModelRef, bool) { return r.RouteForAgent(task, nil) }

// RouteForAgent is RouteFor restricted to models allowed to see a's
// content (a local-only agent only routes to local models).
func (r *Router) RouteForAgent(task string, a *agent.Agent) (llm.ModelRef, bool) {
	r.mu.Lock()
	routes := append([]Route(nil), r.routes...)
	r.mu.Unlock()
	for _, rt := range routes {
		if rt.Task != task {
			continue
		}
		if ref, err := llm.ParseRef(rt.Model); err == nil && r.usable(ref) && r.allowed(a, ref) && r.kindOf(ref) == TaskKind(task) {
			return ref, true
		}
	}
	return llm.ModelRef{}, false
}

// kindOf is the model's output kind (from its provider's listing, else
// its id), so a chat task never lands on an image model and back.
func (r *Router) kindOf(ref llm.ModelRef) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return r.llms.KindOf(ctx, ref)
}

// Allowed reports whether a's content may go to ref (a local-only agent
// only uses local models).
func (r *Router) Allowed(a *agent.Agent, ref llm.ModelRef) bool { return r.allowed(a, ref) }

// SetRoutes replaces the task routes (the defaults, at start).
func (r *Router) SetRoutes(routes []Route) {
	r.mu.Lock()
	r.routes = append([]Route(nil), routes...)
	r.mu.Unlock()
}

// SaveRoutes replaces the task routes with the person's and keeps them
// across restarts (when the router has a state dir).
func (r *Router) SaveRoutes(routes []Route) error {
	r.SetRoutes(routes)
	if r.routesPath == "" {
		return nil
	}
	return saveRoutes(r.routesPath, routes)
}

// Routes returns the task routes.
func (r *Router) Routes() []Route {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Route(nil), r.routes...)
}
