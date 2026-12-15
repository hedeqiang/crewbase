// Package subagent provides the built-in providers of the `subagent`
// capability and the `delegate` model tool (PRD A-6):
//
//   - "local": the task runs in a fresh session, either by a named existing
//     agent or by an ephemeral child agent ("<parent>-sub-<n>", the
//     parent's model order, a run mode no wider than the parent's) that is
//     deleted afterwards.
//   - "fork": the child session is forked from the parent session at the
//     latest turn boundary, so the child starts with the parent's context.
//
// Ephemeral children are agent.Spec{Ephemeral: true, Parent: <parent>}:
// never persisted, their workspace removed on delete, and swept by the
// agent registry at startup after a crash.
//
// A child is always a separate agent scope, so it never inherits the
// parent's agent-scoped (private) tools. Lineage is data: the child
// session's Meta.Parent points at the parent session and the parent
// session records subagent/spawned and subagent/finished events. The
// `delegate` tool derives the delegation depth from that lineage.
package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/capabilities/vcs"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// SessionKind is the session kind of child sessions.
const SessionKind = "subagent"

// lifecycleMu serializes agent Create/Delete issued by this package:
// concurrent creation/deletion of agents is not safe in the current agent
// loop (its driver map is unsynchronized; see the package report).
var lifecycleMu sync.Mutex

// ---------------------------------------------------------------- waiter

// waiter matches TurnEnded events to tagged inputs.
type waiter struct {
	mu      sync.Mutex
	ends    map[string]chan agentloop.TurnEndEvent
	running map[string]bool
}

func newWaiter(c *kernel.Context) *waiter {
	w := &waiter{ends: map[string]chan agentloop.TurnEndEvent{}, running: map[string]bool{}}
	agentloop.TurnStarted.Listen(c, func(e agentloop.TurnStartEvent) {
		w.mu.Lock()
		if _, ok := w.ends[e.Input.Tag]; ok {
			w.running[e.Input.Tag] = true
		}
		w.mu.Unlock()
	})
	agentloop.TurnEnded.Listen(c, func(e agentloop.TurnEndEvent) {
		w.mu.Lock()
		ch, ok := w.ends[e.Input.Tag]
		delete(w.running, e.Input.Tag)
		w.mu.Unlock()
		if ok {
			select {
			case ch <- e:
			default:
			}
		}
	})
	return w
}

func (w *waiter) expect(tag string) <-chan agentloop.TurnEndEvent {
	ch := make(chan agentloop.TurnEndEvent, 1)
	w.mu.Lock()
	w.ends[tag] = ch
	w.mu.Unlock()
	return ch
}

func (w *waiter) done(tag string) {
	w.mu.Lock()
	delete(w.ends, tag)
	delete(w.running, tag)
	w.mu.Unlock()
}

func (w *waiter) isRunning(tag string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.running[tag]
}

// ---------------------------------------------------------------- runner

// runner implements both built-in providers.
type runner struct {
	c      *kernel.Context
	agents *agent.Registry
	w      *waiter
	seq    sync.Mutex
	n      map[string]int
}

type provider struct {
	name string
	r    *runner
	fork bool
}

func (p *provider) Name() string { return p.name }

func (p *provider) Spawn(ctx context.Context, req subagent.Request) (subagent.Result, error) {
	return p.r.spawn(ctx, p.name, p.fork, req)
}

func (r *runner) sessions() *session.Store { return r.agents.Sessions() }

// createEphemeral creates the ephemeral agent "<parent>-sub-<n>" with the
// parent's model order.
func (r *runner) createEphemeral(parent *agent.Agent, mode string, fork bool, req subagent.Request) (*agent.Agent, error) {
	base := "sub"
	spec := agent.Spec{Ephemeral: true, Role: "sub-agent"}
	if parent != nil {
		ps := parent.Spec()
		base = ps.ID + "-sub"
		spec.Parent = ps.ID
		spec.Models = ps.Models
		spec.Folder = ps.Folder
		spec.Team = ps.Team
		// a blank chat's child is a blank chat too (no tools, as its parent)
		spec.Kind = ps.Kind
		spec.Owner = ps.Owner
		if l, ok := ps.ConnectorList(); ok {
			spec.Connectors = &l // a sub-agent may use no more connectors than its parent
		}
		mode = agent.Stricter(parent.Mode(), mode)
	}
	if mode == "" || mode == agent.ModeHost {
		mode = agent.ModeSandbox // children never start in host mode
	}
	spec.Mode = mode
	if fork {
		spec.Instructions = "You are a forked sub-agent. The transcript above is the parent's history — inherited reference, not your situation. You are NOT a continuation of the parent agent. Execute ONE directive, then stop.\n" +
			"Hard rules:\n" +
			"- Do NOT spawn sub-agents with delegate; you ARE the fork, execute directly.\n" +
			"- One shot: stay in scope, verify findings against actual tool output, report once concisely with observed results and file paths (lead with any failure or blocker), and stop.\n"
	} else {
		spec.Instructions = "You are a sub-agent executing a delegated task. Complete the task fully — do not gold-plate, and do not leave it half-done. " +
			"Prefer editing existing files over creating new ones, do not create unsolicited documentation files, and do not re-delegate your entire assignment to another single sub-agent. " +
			"Verify your findings against actual tool output and reply directly with a concise factual report covering what was done, file paths, and key findings (lead with any failure or blocker).\n"
	}
	if req.Instructions != "" {
		spec.Instructions = req.Instructions
	}
	if len(req.Models) > 0 {
		spec.Models = req.Models
	}
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	for range 1000 {
		r.seq.Lock()
		r.n[base]++
		id := fmt.Sprintf("%s-%d", base, r.n[base])
		r.seq.Unlock()
		if _, exists := r.agents.Get(id); exists {
			continue
		}
		spec.ID, spec.Name = id, id
		a, err := r.agents.Create(spec)
		if err != nil && strings.Contains(err.Error(), "exists") {
			continue
		}
		return a, err
	}
	return nil, errors.New("no free sub-agent id")
}

func (r *runner) deleteAgent(id string) {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	_ = r.agents.Delete(id)
}

// latestTurnBoundary returns the seq of the parent session's last turn/end.
func latestTurnBoundary(ss *session.Session) int64 {
	if e, ok := ss.Last(session.TypeTurnEnd); ok {
		return e.Seq
	}
	return 0
}

func (r *runner) spawn(ctx context.Context, provName string, fork bool, req subagent.Request) (out subagent.Result, outErr error) {
	// released is what became of the sub-agent's worktree (told to the parent)
	var released, worktree, branch string
	var finished *subagent.FinishedData
	var pss *session.Session
	defer func() {
		if released != "" && outErr == nil {
			out.Output = strings.TrimSpace(out.Output + "\n\n" + released)
			if finished != nil {
				finished.Receipt.Worktree, finished.Receipt.Branch = worktree, branch
			}
		}
		if finished != nil {
			if _, err := pss.Append(subagent.TypeFinished, req.Parent, *finished); err != nil {
				r.c.Log().Error("record delegated result", "session", pss.ID(), "err", err)
				outErr = fmt.Errorf("child finished but its receipt could not be saved: %w", err)
			}
		}
	}()
	var parent *agent.Agent
	if req.Parent != "" {
		a, ok := r.agents.Get(req.Parent)
		if !ok {
			return subagent.Result{}, fmt.Errorf("parent agent %s not found", req.Parent)
		}
		parent = a
	}
	if req.ParentSession != "" {
		ss, err := r.sessions().Get(req.ParentSession)
		if err != nil {
			return subagent.Result{}, fmt.Errorf("parent session: %w", err)
		}
		pss = ss
	}
	if fork && pss == nil {
		return subagent.Result{}, errors.New("fork needs a parent session")
	}
	var boardRoot string
	if req.TaskID != "" {
		board, ok := kernel.Lookup[interface {
			DelegationRoot(string, string, string, string) (string, error)
		}](r.c, "taskboard")
		if !ok || pss == nil || parent == nil {
			return subagent.Result{}, errors.New("task_id requires a conversation with a task board")
		}
		root, err := board.DelegationRoot(pss.ID(), req.TaskID, parent.ID(), req.Agent)
		if err != nil {
			return subagent.Result{}, fmt.Errorf("task_id: %w", err)
		}
		boardRoot = root
	}
	if req.Revision != nil {
		if parent == nil || pss == nil || req.Revision.Scope == "" || req.Revision.Scope != revisionScope(r.agents, parent, pss, req.Agent) {
			return subagent.Result{}, errors.New("delegation participants or workspace changed")
		}
	}
	brief := req.Task
	mode := req.Mode
	if parent != nil {
		mode = agent.Stricter(parent.Mode(), mode)
	}

	if req.Revision != nil && req.Revision.Previous != "" {
		mode = agent.Stricter(mode, agent.Stricter(req.Revision.Mode, agent.ModeSandbox))
	}
	// Pick the child agent.
	var child *agent.Agent
	ephemeral := req.Agent == ""
	if ephemeral {
		a, err := r.createEphemeral(parent, mode, fork, req)
		if err != nil {
			return subagent.Result{}, fmt.Errorf("create sub-agent: %w", err)
		}
		child = a
		defer r.deleteAgent(a.ID())
		// where it works: a worktree of its own when the parent's folder
		// is a repository (the git feature), else its own folder
		if parent != nil {
			al, ok := vcs.AllocateWorkspace.Run(r.c, ctx, vcs.AllocateRequest{
				Parent: parent.ID(), ParentSession: req.ParentSession, Child: a.ID(), Workspace: parent.Workspace(),
				Mode: a.Mode(), Task: req.Task, Worktree: req.Worktree,
			})
			switch {
			case ok && al.Dir != "":
				worktree, branch = al.Worktree, al.Branch
				if al.ReadOnly {
					mode = agent.ModeReadOnly // an untrusted worktree: read only
				}
				if err := a.Update(func(s *agent.Spec) {
					s.SharedWorkspace = al.Dir
					if al.ReadOnly {
						s.Mode = agent.ModeReadOnly
					}
				}); err != nil {
					return subagent.Result{}, fmt.Errorf("sub-agent workspace: %w", err)
				}
				if al.Note != "" {
					req.Task = al.Note + "\n\n" + req.Task
				}
				if al.Release != nil {
					defer func() {
						if note := al.Release(context.WithoutCancel(ctx)); note != "" {
							released = note
						}
					}()
				}
			case req.Worktree != "":
				return subagent.Result{}, fmt.Errorf("worktree %s is not available", req.Worktree)
			}
		}
	} else {
		a, ok := r.agents.Get(req.Agent)
		if !ok || a.IsChat() || a.Spec().Primary {
			return subagent.Result{}, fmt.Errorf("unknown agent %q", req.Agent)
		}
		// Only the owner coordinator may bridge teams. Never fork a
		// private conversation or pass a model-controlled grant.
		allowed := false
		if parent != nil && parent.Spec().Primary && !fork && pss != nil && req.Coordinated {
			if grants, ok := kernel.Lookup[interface{ Allows(string, string) bool }](r.c, "primary"); ok {
				allowed = grants.Allows(pss.ID(), a.ID())
			}
			if !allowed {
				return subagent.Result{}, errors.New("coordination permission changed")
			}
		}
		if parent != nil && (a.Spec().Ephemeral || (!allowed && a.Spec().TeamID() != parent.Spec().TeamID())) {
			return subagent.Result{}, errors.New("delegate requires a permanent teammate")
		}
		if req.Revision != nil && req.Revision.Previous != "" && a.Paused() {
			return subagent.Result{}, errors.New("resume the assigned agent before requesting a revision")
		}
		if req.Agent == req.Parent {
			return subagent.Result{}, errors.New("an agent cannot delegate to itself")
		}
		if pss != nil && slicesContains(Ancestors(r.sessions(), pss), req.Agent) {
			return subagent.Result{}, fmt.Errorf("agent %s is already waiting in this delegation chain", req.Agent)
		}
		child = a
	}

	// Create the child session, with lineage.
	title := "Sub-agent: " + subagent.Truncate(firstLine(req.Task), 60)
	meta := session.Meta{Kind: SessionKind, Title: title, Agents: []string{child.ID()}, Folder: child.Spec().Folder}
	if parent != nil {
		meta.SourceTeams = []string{parent.Spec().TeamID()}
	}
	var css *session.Session
	var err error
	if fork {
		css, err = r.sessions().Fork(pss, latestTurnBoundary(pss), meta)
	} else {
		meta.Parent = req.ParentSession
		if pss != nil {
			meta.SourceTeams = append(meta.SourceTeams, pss.Meta().SourceTeams...)
		}
		css, err = r.sessions().Create(meta)
	}
	if err != nil {
		return subagent.Result{}, fmt.Errorf("child session: %w", err)
	}
	if pss != nil {
		if req.Revision != nil {
			binding := *req.Revision
			binding.Mode = agent.Stricter(agent.ModeSandbox, agent.Stricter(mode, child.Mode()))
			req.Revision = &binding
		}
		if _, err := pss.Append(subagent.TypeSpawned, req.Parent, subagent.SpawnedData{
			Revision: req.Revision,
			CallID:   req.CallID, TaskID: req.TaskID, BoardRoot: boardRoot,
			Provider: provName, Parent: req.Parent, ParentSession: pss.ID(), Child: child.ID(), ChildSession: css.ID(),
			Ephemeral: ephemeral, Depth: req.Depth, Task: subagent.Truncate(brief, 500),
		}); err != nil {
			return subagent.Result{}, fmt.Errorf("record lineage: %w", err)
		}
	}

	after := css.LastSeq()
	if req.OnFinish != nil {
		defer req.OnFinish(css.ID())
	}
	if req.OnStart != nil {
		req.OnStart(child.ID(), css.ID())
	}
	// Keep prior answers and reviewer feedback out of task titles and workspace metadata.
	if req.RevisionContextText != "" {
		req.Task += "\n\n" + req.RevisionContextText
	}
	res := r.run(ctx, child, css, req, mode)
	res.Child, res.ChildSession = child.ID(), css.ID()
	if pss != nil {
		receipt := r.receipt(css, after, child.ID())
		receipt.AnswerSeq = res.AnswerSeq
		receipt.Handoff = res.Handoff
		finished = &subagent.FinishedData{Receipt: receipt,
			Child: child.ID(), ChildSession: css.ID(), StopReason: res.StopReason, Diagnostic: subagent.Truncate(res.Diagnostic, 500),
		}
	}
	return res, nil
}

func (r *runner) receipt(ss *session.Session, after int64, child string) *subagent.Receipt {
	totals := &subagent.Receipt{}
	prices, _ := kernel.Lookup[interface {
		Cost(llm.ModelRef, llm.Usage) (float64, bool)
	}](r.c, "usage")
	for e := range ss.Backward() {
		if e.Seq <= after {
			break
		}
		if e.Agent != child {
			continue
		}
		switch e.Type {
		case session.TypeToolCall:
			totals.ToolCalls++
		case session.TypeAssistantMessage:
			var am session.AssistantMessage
			if e.Decode(&am) != nil {
				totals.Unpriced++
				continue
			}
			totals.Calls++
			tokens := am.Usage.InputTokens + am.Usage.OutputTokens
			totals.Tokens += tokens
			totals.Estimated = totals.Estimated || am.Usage.Estimated
			if prices != nil && tokens > 0 {
				if usd, ok := prices.Cost(am.Model, am.Usage); ok {
					totals.USD += usd
					continue
				}
			}
			totals.Unpriced++
		}
	}
	return totals
}

// run enqueues the task for child in css and waits for the turn.
func (r *runner) run(ctx context.Context, child *agent.Agent, css *session.Session, req subagent.Request, mode string) subagent.Result {
	tag := "subagent:" + css.ID()
	ch := r.w.expect(tag)
	defer r.w.done(tag)
	from := req.Parent
	if from == "" {
		from = "delegator"
	}
	in, err := child.Enqueue(agent.Input{Session: css.ID(), Text: req.Task, AcceptanceCriteria: req.AcceptanceCriteria, Deliverables: req.Deliverables, From: from, Mode: mode, Tag: tag})
	if err != nil {
		return subagent.Result{StopReason: subagent.StopFailed, Diagnostic: "enqueue: " + err.Error()}
	}
	select {
	case e := <-ch:
		out, stop, answerSeq := turnAnswer(css, e.Agent, in.ID)
		if out == "" {
			out = e.Text
		}
		res := subagent.Result{Output: out, StopReason: subagent.StopFailed, Diagnostic: e.Error}
		if len(req.AcceptanceCriteria)+len(req.Deliverables) > 0 || e.Verification != nil {
			h := &subagent.Handoff{AcceptanceCriteria: req.AcceptanceCriteria, Deliverables: req.Deliverables, Outcome: e.Status}
			if v := e.Verification; v != nil {
				h.Evidence = v.Evidence
				h.RemainingIssues = v.Missing
			} else if e.Status != "completed" {
				h.RemainingIssues = []string{e.Status}
			}
			res.Handoff = h
		}
		switch {
		case e.Status == "cancelled":
			res.StopReason, res.Diagnostic = subagent.StopCancelled, "child turn cancelled"
		case stop == "max_tokens":
			res.Diagnostic = "child answer truncated at the model output limit"
		case e.Status == "completed" && strings.TrimSpace(out) != "":
			res.StopReason, res.AnswerSeq = subagent.StopCompleted, answerSeq
		case e.Status == "completed" || e.Status == "incomplete":
			res.Diagnostic = "child returned no answer"
		}
		return res
	case <-ctx.Done():
		// Propagate cancellation to the child's turn (only this input's:
		// a named child may be busy with other work later).
		if !child.Cancel(in.ID) && child.StopInput(in.ID) { // queued: removed; claimed or running: stopped
			select {
			case <-ch:
			case <-time.After(5 * time.Second):
			}
		}
		return subagent.Result{StopReason: subagent.StopCancelled, Diagnostic: "parent cancelled"}
	}
}

// TurnOutput returns the final assistant text agentID produced for input
// inputID in ss (robust when several agents share the session).
func TurnOutput(ss *session.Session, agentID, inputID string) string {
	text, _, _ := turnAnswer(ss, agentID, inputID)
	return text
}

func turnAnswer(ss *session.Session, agentID, inputID string) (text, stop string, seq int64) {
	in := false
	for e := range ss.All() {
		if e.Agent != agentID {
			continue
		}
		switch e.Type {
		case session.TypeTurnStart:
			var ts agentloop.TurnStart
			if e.Decode(&ts) == nil {
				in = ts.Input == inputID
			}
		case session.TypeAssistantMessage:
			if !in {
				continue
			}
			var m session.AssistantMessage
			if e.Decode(&m) == nil {
				text, stop, seq = m.Message.Text(), m.Stop, e.Seq
			}
		case session.TypeTurnEnd:
			if in {
				return text, stop, seq
			}
		}
	}
	return text, stop, seq
}

// lineage returns the spawn record that created ss (from its parent session).
func lineage(store *session.Store, ss *session.Session) (subagent.SpawnedData, *session.Session, bool) {
	pid := ss.Meta().Parent
	if pid == "" {
		return subagent.SpawnedData{}, nil, false
	}
	pss, err := store.Get(pid)
	if err != nil {
		return subagent.SpawnedData{}, nil, false
	}
	evs := pss.View() // read-only
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type != subagent.TypeSpawned {
			continue
		}
		var d subagent.SpawnedData
		if evs[i].Decode(&d) == nil && d.ChildSession == ss.ID() {
			return d, pss, true
		}
	}
	return subagent.SpawnedData{}, nil, false
}

// Depth returns the delegation depth of ss (0 for a top-level session),
// derived from recorded subagent/spawned events.
func Depth(store *session.Store, ss *session.Session) int {
	if ss == nil {
		return 0
	}
	d, _, ok := lineage(store, ss)
	if !ok {
		return 0
	}
	return d.Depth
}

// Ancestors returns the agents waiting above ss in the delegation chain.
func Ancestors(store *session.Store, ss *session.Session) []string {
	var out []string
	for cur, guard := ss, 0; cur != nil && guard < 64; guard++ {
		d, pss, ok := lineage(store, cur)
		if !ok {
			break
		}
		if d.Parent != "" {
			out = append(out, d.Parent)
		}
		cur = pss
	}
	return out
}

func slicesContains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ---------------------------------------------------------------- plugins

// runnerKey is an internal service shared by the provider plugins.
const runnerKey = "subagent.runner"

// RunnerPlugin owns the turn waiter and ephemeral-agent bookkeeping used by
// the local and fork providers. Ephemeral leftovers of a crash are
// swept by the agent registry itself.
var RunnerPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/subagent-runner",
	Inject:      []string{agent.ServiceKey},
	Optional:    []string{llm.ServiceKey},
	Description: "Runs delegated tasks as agent turns (shared by subagent-local and subagent-fork).",
	Apply: func(c *kernel.Context) error {
		r := &runner{c: c, agents: kernel.Use[*agent.Registry](c, agent.ServiceKey), n: map[string]int{}}
		r.w = newWaiter(c)
		return c.Provide(runnerKey, r)
	},
})

// LocalPlugin registers the "local" provider.
var LocalPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/subagent-local",
	Inject:      []string{subagent.ServiceKey, runnerKey},
	Description: "Sub-agent provider: run a task in a fresh local session (named agent or ephemeral child).",
	Apply: func(c *kernel.Context) error {
		r := kernel.Use[*runner](c, runnerKey)
		return kernel.Use[*subagent.Service](c, subagent.ServiceKey).Register(c, &provider{name: "local", r: r})
	},
})

// ForkPlugin registers the "fork" provider.
var ForkPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/subagent-fork",
	Inject:      []string{subagent.ServiceKey, runnerKey},
	Description: "Sub-agent provider: fork the parent session at the latest turn boundary.",
	Apply: func(c *kernel.Context) error {
		r := kernel.Use[*runner](c, runnerKey)
		return kernel.Use[*subagent.Service](c, subagent.ServiceKey).Register(c, &provider{name: "fork", r: r, fork: true})
	},
})

// DelegateArgs are the `delegate` tool arguments.
type DelegateArgs struct {
	AcceptanceCriteria []string `json:"acceptance_criteria,omitempty"`
	Deliverables       []string `json:"deliverables,omitempty"`
	TaskID             string   `json:"task_id,omitempty"`
	Task               string   `json:"task"`
	Agent              string   `json:"agent,omitempty"`
	Mode               string   `json:"mode,omitempty"`
	Provider           string   `json:"provider,omitempty"`
	Background         bool     `json:"background,omitempty"`
	Worktree           string   `json:"worktree,omitempty"`
}

// formatResult renders a sub-agent's result for the model.
func formatResult(res subagent.Result, err error) tools.Result {
	if err != nil {
		return tools.Result{Content: "delegation failed: " + err.Error(), IsError: true, Data: res}
	}
	suffix := ""
	if res.Handoff != nil {
		data, _ := json.Marshal(res.Handoff)
		suffix = "\n[handoff] " + string(data)
	}
	if res.StopReason != subagent.StopCompleted {
		msg := "sub-agent " + res.StopReason
		if res.Diagnostic != "" {
			msg += ": " + res.Diagnostic
		}
		if res.Output != "" {
			msg += "\npartial output:\n" + res.Output
		}
		return tools.Result{Content: msg + suffix, IsError: true, Data: res}
	}
	return tools.Result{Content: res.Output + suffix, Data: res}
}

func checkSchema(description string) map[string]any {
	return map[string]any{"type": "array", "description": description, "maxItems": 16, "items": map[string]any{"type": "string", "maxLength": 256}}
}

// DelegatePlugin registers the global `delegate` model tool.
var DelegatePlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/delegate",
	Inject:      []string{subagent.ServiceKey, tools.ServiceKey, agent.ServiceKey},
	Description: "The `delegate` tool: hand a task to a sub-agent and wait for its result.",
	Apply: func(c *kernel.Context) error {
		svc := kernel.Use[*subagent.Service](c, subagent.ServiceKey)
		agents := kernel.Use[*agent.Registry](c, agent.ServiceKey)
		bg := &background{c: c, svc: svc, agents: agents, running: map[string]context.CancelFunc{}}
		agent.Deleted.Listen(c, bg.cancelFor)
		if pa, ok := kernel.Lookup[*prompt.Assembler](c, prompt.ServiceKey); ok {
			pa.Register(c, &prompt.Fragment{Name: "team", Order: 15, Render: func(id string) string { return Team(agents, id) }})
		}
		kernel.Use[*tools.Registry](c, tools.ServiceKey).Register(c, &tools.Tool{
			Name: "delegate",
			Description: "Delegate a genuinely independent, sizeable, or naturally parallel task to a sub-agent (or a teammate via agent = their id) and receive its result. " +
				"Do small, bounded work (a few reads, one search, a short edit, inline verification) yourself instead of spawning a sub-agent; keep spawn counts low and do not duplicate work you delegated. " +
				"Unless provider is \"fork\", the sub-agent starts with zero conversation context and does not see your private tools — write a self-contained brief explaining the goal and why it matters, relevant file paths, what you already know or ruled out, constraints, and desired output format. " +
				"For investigations, hand over the question rather than rigid step-by-step commands. " +
				"With background: true it returns at once and the result arrives later as a message — use it to run independent tracks in parallel without polling.",
			Params: tools.Schema(map[string]any{
				"acceptance_criteria": checkSchema("Required evidence, e.g. tool:read_file, test:go test ./..., answer:literal, json:key. Use only checks authorized by the user."),
				"deliverables":        checkSchema("Outputs to verify, e.g. file:report.md (write_file/edit_file), json:key or answer:literal."),
				"task_id":             tools.Prop("string", "When delegating an existing board task, supply its id (e.g. 2) from task_list. Review the result before marking the task done."),
				"task":                tools.Prop("string", "self-contained brief for the sub-agent: goal, context/why, relevant paths, what is already known or ruled out, constraints, and expected output"),
				"agent":               tools.Prop("string", "optional id of an existing agent to delegate to (default: a temporary sub-agent)"),
				"mode":                tools.Prop("string", "optional run mode: read-only or sandbox (never wider than yours)"),
				"provider":            tools.Prop("string", "local (default) or fork"),
				"background":          tools.Prop("boolean", "return at once; the result arrives later as a message (default false)"),
				"worktree":            tools.Prop("string", "optional: continue in this git worktree (an id like wt…, from an earlier delegation or a review) instead of a new one"),
			}, "task"),
			Category: tools.CategoryNone,
			Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
				var a DelegateArgs
				if err := call.Decode(&a); err != nil {
					return tools.Errorf("bad arguments: %v", err), nil
				}
				if strings.TrimSpace(a.Task) == "" {
					return tools.Errorf("task is required"), nil
				}
				switch a.Mode {
				case "", agent.ModeReadOnly, agent.ModeAsk, agent.ModeSandbox:
				case agent.ModeHost:
					return tools.Errorf("sub-agents cannot run in host mode"), nil
				default:
					return tools.Errorf("unknown mode %q", a.Mode), nil
				}
				switch a.Provider {
				case "", "local", "fork":
				default:
					return tools.Errorf("unknown provider %q (use local or fork)", a.Provider), nil
				}
				// teammates only: a named agent must be in the caller's team
				if a.Agent != "" {
					if to, ok := agents.Get(a.Agent); ok {
						if me, ok := agents.Get(call.Agent); ok && !to.Spec().Ephemeral && to.Spec().TeamID() != me.Spec().TeamID() {
							return tools.Errorf("%s is in another team; you can only hand work to your own team's agents", to.Spec().Name), nil
						}
					}
				}
				if a.Worktree != "" && a.Agent != "" {
					return tools.Errorf("worktree is for a temporary sub-agent; leave agent out"), nil
				}
				req := subagent.Request{
					CallID: call.ID, TaskID: strings.TrimPrefix(strings.TrimSpace(a.TaskID), "#"),
					AcceptanceCriteria: a.AcceptanceCriteria, Deliverables: a.Deliverables, Parent: call.Agent, Task: a.Task, Agent: a.Agent, Worktree: a.Worktree,
					Mode: agent.Stricter(call.Mode, a.Mode), Depth: 1,
				}
				if call.Session != nil {
					req.ParentSession = call.Session.ID()
					req.Depth = Depth(agents.Sessions(), call.Session) + 1
					req.Revision = reviewBinding(agents, call, a.Agent)
				}
				if a.TaskID != "" && req.TaskID == "" {
					return tools.Errorf("invalid task_id"), nil
				}
				if a.Background {
					return bg.start(call, a, req), nil
				}
				res, err := svc.Spawn(ctx, a.Provider, req)
				return formatResult(res, err), nil
			},
		})
		return nil
	},
})

// ---------------------------------------------------------------- background

// background runs delegations without blocking the delegating turn; each
// result comes back to the parent's conversation as a message.
type background struct {
	c      *kernel.Context
	svc    *subagent.Service
	agents *agent.Registry

	mu      sync.Mutex
	seq     int
	running map[string]context.CancelFunc // id → cancel (id = parent + "/" + n)
}

func (b *background) start(call tools.Call, a DelegateArgs, req subagent.Request) tools.Result {
	b.mu.Lock()
	b.seq++
	id := fmt.Sprintf("d%d", b.seq)
	ctx, cancel := context.WithCancel(context.Background())
	b.running[call.Agent+"/"+id] = cancel
	b.mu.Unlock()
	who := a.Agent
	if who == "" {
		who = "a sub-agent"
	}
	session := req.ParentSession
	b.c.Go(func(host context.Context) {
		stop := context.AfterFunc(host, cancel)
		defer stop()
		defer func() {
			b.mu.Lock()
			delete(b.running, call.Agent+"/"+id)
			b.mu.Unlock()
			cancel()
		}()
		res, err := b.svc.Spawn(ctx, a.Provider, req)
		if ctx.Err() != nil {
			return // cancelled (parent deleted, shutdown)
		}
		parent, ok := b.agents.Get(call.Agent)
		if !ok {
			return
		}
		r := formatResult(res, err)
		status := "completed"
		if r.IsError {
			status = "failed"
		}
		text := fmt.Sprintf("[Delegation result] %s (%s) %s:\n\n%s", id, who, status, clipText(r.Content, 12000))
		_, _ = parent.Enqueue(agent.Input{Session: session, Text: text, From: "delegation", Tag: "delegation:" + id})
	})
	return tools.Text(fmt.Sprintf("Delegated as %s to %s, running in the background. Do not duplicate this agent's work or poll it — its result will arrive automatically as a message. "+
		"Carry on with other independent work, or tell the user what is under way and end your turn.", id, who))
}

func (b *background) cancelFor(agentID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, cancel := range b.running {
		if strings.HasPrefix(k, agentID+"/") {
			cancel()
			delete(b.running, k)
		}
	}
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "\n…(output truncated)"
	}
	return s
}

// Team renders the roster an agent can delegate to: the other agents with
// their role (not blank chats or sub-agents). Empty when there are none.
func Team(agents *agent.Registry, self string) string {
	team := agent.DefaultTeam
	if me, ok := agents.Get(self); ok {
		if me.Spec().Primary {
			return ""
		} // its private coordinator supplies the authorized roster
		team = me.Spec().TeamID()
	}
	var lines []string
	for _, a := range agents.List() {
		s := a.Spec()
		if s.Primary || s.ID == self || s.Kind == agent.KindChat || s.Ephemeral || s.TeamID() != team {
			continue
		}
		line := fmt.Sprintf("- %s (id %s)", s.Name, s.ID)
		if s.Role != "" {
			line += ": " + s.Role
		}
		lines = append(lines, line)
		if len(lines) == 30 {
			lines = append(lines, "- …")
			break
		}
	}
	if len(lines) == 0 {
		return ""
	}
	sort.Strings(lines)
	return "Teammates you can hand work to with delegate (agent = their id):\n" + strings.Join(lines, "\n")
}
