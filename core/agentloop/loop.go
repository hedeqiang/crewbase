// Package agentloop is the default agent driver. For each agent it claims
// queued inputs and runs turns: each step assembles the prompt and tools,
// asks the router for a model, streams the response, records it, and runs
// tool calls through the pipeline until the model stops calling tools.
// The whole driver is a plugin and can be replaced.
package agentloop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// Router picks models for an agent. The `router` service implements it; if
// absent, the agent's first model is used and failover is disabled.
type Router interface {
	// Select picks the model at the start of a turn.
	Select(a *agent.Agent) (llm.ModelRef, bool)
	// Failover is called when ref failed with a failover-class error; it
	// returns the next usable model.
	Failover(ctx context.Context, a *agent.Agent, ref llm.ModelRef, err error) (llm.ModelRef, bool)
}

// InputSelector is optionally implemented by routers that route by task
// type (e.g. summaries and routine checks to a local model).
type InputSelector interface {
	SelectFor(a *agent.Agent, in agent.Input) (llm.ModelRef, bool)
}

// PrivateContext supplies request-only context. It is not part of the
// shared session transcript or the inspectable last-request snapshot.
type PrivateContext interface {
	Recall(agent.Input) string
	HideTool(agent.Input, string) bool
}

const PrivateContextKey = "memory.personal"

// Compactor shrinks a session's model context (the `compaction` service).
type Compactor interface {
	Compact(ctx context.Context, a *agent.Agent, ss *session.Session, model llm.ModelRef, reason string) error
}

// Hydrator loads attachment parts right before a request (the
// `attachments` service): the bytes for files the adapter takes natively
// (llm.FileAccepter), extracted text for the rest. Without it, models see
// a note with the workspace path.
type Hydrator interface {
	Hydrate(ctx context.Context, workspace string, ad llm.Adapter, model string, req *llm.Request)
}

const (
	RouterKey         = "router"
	CompactionKey     = "compaction"
	AttachmentsKey    = "attachments"
	ExternalRunnerKey = "agent.external"
)

// ExternalTurnResult summarizes one turn executed by an ExternalRunner.
type ExternalTurnResult struct {
	// ChangedFiles is measured by the local host around the CLI call,
	// never copied from the external runtime's tool messages.
	ChangedFiles []string
	Answer       string
	StopReason   string
	Steps        int
}

// ExternalRunner executes turns for agents bound to an external local CLI
// runtime (agent.Spec.LocalAgent != ""), keeping local CLIs outside llm.Registry.
type ExternalRunner interface {
	RunTurn(ctx context.Context, disp kernel.Dispatcher, a *agent.Agent, ss *session.Session, in agent.Input, localAgent string) (ExternalTurnResult, error)
}

// Turn/step payloads (also session events).
type TurnStart struct {
	Plan  []string     `json:"plan,omitempty"`
	Input string       `json:"input"`
	Model llm.ModelRef `json:"model"`
	// Tag is the input's tag (e.g. GreetingTag), for views.
	Tag string `json:"tag,omitempty"`
	// Thread is the channel topic the turn works in (agent.Input.Thread).
	Thread int64 `json:"thread,omitempty"`
}

// GreetingTag marks the input that has a new agent introduce itself. Its
// text is an instruction to the agent, recorded as an agent/inject (the
// person does not see it as something they said); the answer is a normal
// message.
const GreetingTag = "greeting"

// GreetingPrompt asks a new agent to introduce itself.
const GreetingPrompt = `The person has just created you and opened this conversation. Before they ask anything, introduce yourself to them, in the language of your name and instructions:
- one or two sentences on who you are and what you can do for them;
- what they should tell you or give you first to get good results (files, context, constraints);
- then two or three example requests they could send you, each on its own line starting with "> ", written as they would type it.
Keep it short (under 120 words), plain and friendly. Do not use any tools and do not start working on anything yet.`

type TurnEnd struct {
	// A failed turn may never have emitted turn/start.
	InputID      string        `json:"input,omitempty"`
	Status       string        `json:"status"`
	StopReason   string        `json:"stopReason,omitempty"`
	Verification *Verification `json:"verification,omitempty"`
	Error        string        `json:"error,omitempty"`
	Steps        int           `json:"steps"`
}

// StopMaxSteps is a TurnEnd's StopReason when the step cap ended the turn
// (Status "failed") before the model finished.
const StopMaxSteps = "max_steps"

// Unsuccessful reports terminal errors that must not advance dependent work.
func (te TurnEnd) Unsuccessful() bool {
	switch te.Status {
	case "failed", "rejected", "blocked", "refused", "incomplete":
		return true
	}
	return false
}

type StepStart struct {
	SSHBoot string       `json:"sshBoot,omitempty"`
	Step    int          `json:"step"`
	Model   llm.ModelRef `json:"model"`
	// ContextTokens is the estimated size of the request.
	ContextTokens int `json:"contextTokens"`
	ContextWindow int `json:"contextWindow"`
}

// StreamEvent carries live chunks to the UI (not logged; the final message is).
type StreamEvent struct {
	Agent   string    `json:"agent"`
	Session string    `json:"session"`
	Chunk   llm.Chunk `json:"chunk"`
}

// RequestArgs flow through agent/request.
type RequestArgs struct {
	Agent   *agent.Agent
	Session *session.Session
	Request *llm.Request
}

var (
	// PreStep can accept, rewrite or reject the claimed input.
	PreStep = kernel.NewWaterfall[*agent.Input, *agent.Input]("agent/pre-step")
	// ResolveUse fills in what a message's / picks stand for (a skill's
	// instructions, an MCP prompt) before the message is recorded, and may
	// turn "/name" typed at its start into a pick. An error refuses the
	// message: the person asked for something by name.
	ResolveUse = kernel.NewWaterfall[*UseRequest, *UseRequest]("agent/resolve-use")
	// Request adjusts request parameters (not the model choice).
	Request = kernel.NewWaterfall[RequestArgs, *llm.Request]("agent/request")
	// Response may rewrite a complete model response before it is logged
	// (redaction across stream chunks, tool-call argument scrubbing).
	Response = kernel.NewWaterfall[llm.Response, llm.Response]("agent/response")
	// RequestError notifies failures before routing.
	RequestError = kernel.NewEmit[error]("agent/request-error")
	// TurnStopping may return true to continue with another step (a
	// listener that does so must have injected new input).
	TurnStopping = kernel.NewSerial[*agent.Agent, bool]("agent/turn-stopping")
	Stream       = kernel.NewEmit[StreamEvent]("agent/stream")
	// TurnStarted fires after an input is claimed, before the first step.
	TurnStarted = kernel.NewEmit[TurnStartEvent]("agent/turn-start")
	TurnEnded   = kernel.NewEmit[TurnEndEvent]("agent/turn-end")
)

// TurnStartEvent reports a starting turn.
type TurnStartEvent struct {
	Agent   *agent.Agent
	Session *session.Session
	Input   agent.Input
}

// TurnEndEvent reports a finished turn.
type TurnEndEvent struct {
	Agent   string
	Session string
	Input   agent.Input
	// Joined contains subsequent inputs recorded in this turn.
	Joined []agent.Input `json:"-"`
	// Text is the final assistant text of the turn.
	Text string
	// AnswerSeq points at the assistant message that supplied Text.
	AnswerSeq int64 `json:"-"`
	TurnEnd
}

// Config of the loop.
type Config struct {
	// ModelReview runs an isolated, metered completion check on consequential turns.
	ModelReview      bool    `json:"modelReview"`
	MaxSteps         int     `json:"maxSteps"`
	CompactThreshold float64 `json:"compactThreshold"`
	DefaultWindow    int     `json:"defaultWindow"`
	// ToolSearch sets when deferred tools are held back for tool search
	// (default auto: more than 30 of them, or their schemas over 10% of
	// the model's context window). See toolsearch.go.
	ToolSearch tools.DeferConfig `json:"toolSearch"`
}

type loop struct {
	c        *kernel.Context
	cfg      Config
	agents   *agent.Registry
	llms     *llm.Registry
	toolsReg *tools.Registry
	prompts  *prompt.Assembler

	cur        sync.Map // agent id → agent.Input of the running turn
	parked     parkBook
	offers     offers
	sent       sentLog
	sentLocks  sessionLocks  // per-session sharded mutexes for sent.json
	sentWriter sentPersister // coalesced async writer for sent.json
}

// Plugin is the default driver.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/agent-loop",
	Inject:      []string{agent.ServiceKey, llm.ServiceKey, tools.ServiceKey, prompt.ServiceKey},
	Description: "Default agent loop (turns, steps, failover, compaction trigger).",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		if cfg.MaxSteps <= 0 {
			cfg.MaxSteps = 50
		}
		if cfg.CompactThreshold <= 0 {
			cfg.CompactThreshold = 0.8
		}
		if cfg.DefaultWindow <= 0 {
			cfg.DefaultWindow = 128000
		}
		l := &loop{c: c, cfg: cfg,
			agents:   kernel.Use[*agent.Registry](c, agent.ServiceKey),
			llms:     kernel.Use[*llm.Registry](c, llm.ServiceKey),
			toolsReg: kernel.Use[*tools.Registry](c, tools.ServiceKey),
			prompts:  kernel.Use[*prompt.Assembler](c, prompt.ServiceKey),
		}
		l.prompts.Register(c, prompt.Static("task-guidance", 35, TaskGuidance))
		llm.ExtraCallEnded.Listen(c, l.recordExtraUsage)
		l.sentWriter.locks = &l.sentLocks
		l.sentWriter.log = c.Log().Warn
		c.Defer(l.sentWriter.flush)
		l.toolsReg.Register(c, l.searchTool())
		l.toolsReg.Register(c, l.callTool())
		l.toolsReg.SetGate(l.gate)
		c.Defer(func() { l.toolsReg.SetGate(nil) })
		if err := c.Provide(ContextDefaultsKey, ContextDefaults{CompactThreshold: cfg.CompactThreshold, Window: cfg.DefaultWindow}); err != nil {
			return err
		}
		if err := c.Provide(ToolPlannerKey, ToolPlanner(l)); err != nil {
			return err
		}
		if err := c.Provide(SentRequestsKey, SentRequests(l)); err != nil {
			return err
		}
		var dmu sync.Mutex
		drivers := map[string]*kernel.Context{}
		start := func(a *agent.Agent) {
			dmu.Lock()
			defer dmu.Unlock()
			if _, ok := drivers[a.ID()]; ok {
				return
			}
			dc := c.Fork(a.ID())
			drivers[a.ID()] = dc
			dc.Go(func(ctx context.Context) { l.drive(ctx, a) })
		}
		agent.Created.Listen(c, func(_ context.Context, a *agent.Agent) (struct{}, error) {
			start(a)
			return struct{}{}, nil
		})
		agent.Deleted.Listen(c, func(id string) {
			l.offers.deleteAgent(id)
			dmu.Lock()
			dc, ok := drivers[id]
			delete(drivers, id)
			dmu.Unlock()
			if ok {
				dc.Dispose()
			}
		})
		for _, a := range l.agents.List() {
			start(a)
		}
		agent.QueueChanged.Listen(c, l.replyInsteadOfApproval)
		l.startParking()
		return nil
	},
})

func (l *loop) drive(ctx context.Context, a *agent.Agent) {
	if ready := l.c.Host().EntriesApplied(); ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return
		}
	}
	for {
		for ctx.Err() == nil {
			if l.c.Host().Closing() {
				return
			}
			in, ok := a.Claim()
			if !ok {
				break
			}
			l.turn(ctx, a, in)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.Wake():
		}
	}
}

func (l *loop) turn(parent context.Context, a *agent.Agent, in agent.Input) {
	ctx, cancel := context.WithCancel(parent)
	l.cur.Store(a.ID(), in)
	defer l.cur.Delete(a.ID())
	a.SetCurrent(in.ID, cancel)
	a.SetStatusIn(agent.StatusRunning, "", in.Session)
	defer func() {
		a.SetCurrent("", nil)
		cancel()
	}()
	d := kernel.For(l.c, a.ID())
	var (
		ss     *session.Session
		steps  int
		ended  bool
		joined []agent.Input
		wanted asks
	)
	wanted.add(in)
	finish := func(te TurnEnd) {
		// Shutdown may withdraw the SSH service before cancelling the driver.
		// Preserve the unfinished turn instead of logging a terminal failure.
		if in.Remote != "" && te.Status == "failed" && l.c.Host().Closing() {
			te.Status, te.Error = StatusInterrupted, ""
		}
		ended = true
		l.endTurn(a, ss, in, joined, te)
	}
	defer func() {
		l.toolsReg.Unpark(a.ID())
		if rec := recover(); rec != nil {
			l.c.Log().Error("turn panic", "agent", a.ID(), "session", in.Session, "panic", rec, "stack", string(debug.Stack()))
			if !ended {
				errText := fmt.Sprintf("internal error: %v", rec)
				if ss != nil {
					l.endTurn(a, ss, in, joined, TurnEnd{Status: "failed", Error: errText, Steps: steps})
				} else {
					a.SetStatus(agent.StatusFailed, errText)
					TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: in.Session, Input: in, TurnEnd: TurnEnd{Status: "failed", Error: errText, Steps: steps}})
				}
			}
		}
	}()
	var err error
	ss, err = l.agents.Sessions().Get(in.Session)
	if err != nil {
		l.c.Log().Error("turn: session", "err", err)
		a.SetStatus(agent.StatusFailed, "session unavailable")
		ended = true
		TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: in.Session, Input: in, TurnEnd: TurnEnd{Status: "failed", Error: "session unavailable: " + err.Error()}})
		return
	}
	// a session is in use while a turn runs: its events stay in RAM
	defer ss.Pin()()
	var inp *agent.Input
	lifetime, err := l.inboundContext(a, in)
	if lifetime != nil {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
	}
	if err == nil && in.RecheckFrom != "" && (in.RecheckScope != a.VerificationScope(in.Session) || len(in.RecheckAllowed) == 0) {
		err = errors.New("补验工作区或验收要求已变更，请先核对原任务。")
	}
	if err == nil && in.Scope != "" && in.Scope != l.agents.ConversationScope(a.ID(), in.Session) {
		err = errors.New("scheduled conversation changed before execution")
	}
	if err == nil {
		inp, err = PreStep.Run(d, ctx, &in, func(_ context.Context, x *agent.Input) (*agent.Input, error) { return x, nil })
	}
	if err != nil || inp == nil {
		_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"rejectedInput": in.ID, "text": fmt.Sprintf("input rejected: %v", err)})
		// a resumed turn rejected now is over: not resumed on every restart
		if in.Resumed {
			_, _ = ss.Append(session.TypeTurnEnd, a.ID(), TurnEnd{InputID: in.ID, Status: "rejected"})
		}
		a.SetStatus(agent.StatusIdle, "")
		ended = true
		// Waiters (workflows, subagents) track inputs by turn end.
		TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in, TurnEnd: TurnEnd{Status: "rejected", Error: fmt.Sprint(err)}})
		return
	}
	in = *inp
	if !in.Resumed && !in.Logged {
		if err := ResolveInput(d, ctx, &in); err != nil {
			if l.stopStatus(parent) == StatusInterrupted {
				// Cut off by the shutdown, not refused: the claim stays open
				// and the restart delivers the message.
				a.SetStatus(agent.StatusIdle, "")
				ended = true
				TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in, TurnEnd: TurnEnd{Status: StatusInterrupted}})
				return
			}
			_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"rejectedInput": in.ID, "text": fmt.Sprintf("input rejected: %v", err)})
			a.SetStatus(agent.StatusIdle, "")
			ended = true
			TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in, TurnEnd: TurnEnd{Status: "rejected", Error: err.Error()}})
			return
		}
	}
	state := turnState{}
	if in.Resumed {
		if err := state.recover(ctx, l, a, ss, in); err != nil {
			if ctx.Err() != nil {
				finish(TurnEnd{Status: l.stopStatus(parent)})
			} else {
				finish(TurnEnd{Status: "blocked", Error: err.Error()})
			}
			return
		}
		if state.answer == nil && !state.stop {
			note := ResumeNote
			if in.Remote != "" {
				note += " The remote job may still be running. Inspect the existing terminal with bash terminal=read and check remote results before acting. Never relaunch a job just because SSH disconnected."
			}
			if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "restart", Text: note}); err != nil {
				finish(TurnEnd{Status: "failed", Error: err.Error()})
				return
			}
		}
	} else if in.Logged {
		// Already recorded. Wait for the initial joins before refocusing.
	} else if in.Tag == GreetingTag {
		// an instruction to the agent, not something the person said
		if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: GreetingTag, Text: in.Text}); err != nil {
			a.SetStatus(agent.StatusFailed, err.Error())
			ended = true
			TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in, TurnEnd: TurnEnd{Status: "failed", Error: "could not record input: " + err.Error()}})
			return
		}
	} else if _, err := recordUserMessage(ss, a.ID(), in, in.ID); err != nil {
		a.SetStatus(agent.StatusFailed, err.Error())
		ended = true
		TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in, TurnEnd: TurnEnd{Status: "failed", Error: "could not record input: " + err.Error()}})
		return
	}
	localTarget := a.Spec().LocalAgent
	if in.LocalAgent != "" && in.Model == nil {
		localTarget = in.LocalAgent
	} else if in.Model != nil && in.Model.Provider != "" {
		localTarget = ""
	}
	// External peers consume a single input. Absorbing a queued turn would
	// lose its prompt on a warm peer and mix authorization boundaries.
	if localTarget == "" && !in.Resumed {
		l.join(ctx, a, ss, in, &joined, &wanted)
		if in.Logged {
			if note := focusNote(ss, a.ID(), in.ID); note != "" {
				if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: FocusTag, Text: note}); err != nil {
					finish(TurnEnd{Status: "failed", Error: err.Error()})
					return
				}
			}
		}
	}
	nameChat(a, in.Text)
	if localTarget != "" {
		if in.RecheckFrom != "" {
			finish(TurnEnd{Status: "blocked", Error: "本机 CLI 不支持受限补验。"})
			return
		}
		if in.Resumed {
			finish(TurnEnd{Status: "blocked", Error: "本机 Agent 上次执行被中断，请先检查工作区再手动重试。"})
			return
		}
		if in.Remote != "" {
			finish(TurnEnd{Status: "rejected", Error: "本机 Agent 仅支持在本机目录运行，请先断开 SSH 远端工作区。"})
			return
		}
		runner, ok := kernel.Lookup[ExternalRunner](l.c, ExternalRunnerKey)
		if !ok {
			finish(TurnEnd{Status: "failed", Error: "本机 Agent 驱动服务未启用。"})
			return
		}
		localRef := llm.ModelRef{Provider: "local", Model: localTarget}
		if state.answer == nil && !state.stop {
			if _, err := ss.Append(session.TypeTurnStart, a.ID(), TurnStart{Input: in.ID, Model: localRef, Tag: in.Tag, Thread: in.Thread}); err != nil {
				finish(TurnEnd{Status: "failed", Error: "could not record turn start: " + err.Error()})
				return
			}
		}
		TurnStarted.Emit(d, TurnStartEvent{Agent: a, Session: ss, Input: in})
		if state.stop {
			v := l.verify(ctx, a, ss, in, "", nil)
			if v != nil && !v.Passed {
				finish(TurnEnd{Status: "blocked", Verification: v, Error: "缺少验收证据，任务未完成。"})
				return
			}
			finish(TurnEnd{Status: "completed", StopReason: "stop_turn", Verification: v})
			return
		}
		res, runErr := runner.RunTurn(ctx, d, a, ss, in, localTarget)
		stCount := max(1, res.Steps)
		if ctx.Err() != nil || errors.Is(runErr, context.Canceled) {
			finish(TurnEnd{Status: l.stopStatus(parent), Steps: stCount})
			return
		}
		if runErr != nil {
			finish(TurnEnd{Status: "failed", Error: runErr.Error(), Steps: stCount, StopReason: res.StopReason})
			return
		}
		v := l.verify(ctx, a, ss, in, res.Answer, nil, res.ChangedFiles...)
		if v != nil {
			v.Retryable, v.CanRecheck = false, false
		}
		if v != nil && !v.Passed {
			finish(TurnEnd{Status: "blocked", Steps: stCount, StopReason: res.StopReason, Verification: v, Error: "缺少验收证据，任务未完成。"})
			return
		}
		stopReason := res.StopReason
		if stopReason == "" {
			stopReason = "end_turn"
		}
		finish(TurnEnd{Status: "completed", Steps: stCount, StopReason: stopReason, Verification: v})
		return
	}

	ref, ok := l.selectModel(a, in)
	if !ok {
		finish(TurnEnd{Status: "failed", Error: "no model configured"})
		return
	}
	var plan []string
	if !a.IsChat() && !in.Resumed {
		plan = workingPlan(in)
	}
	if state.answer == nil && !state.stop {
		if _, err := ss.Append(session.TypeTurnStart, a.ID(), TurnStart{Input: in.ID, Model: ref, Tag: in.Tag, Plan: plan, Thread: in.Thread}); err != nil {
			finish(TurnEnd{Status: "failed", Error: "could not record turn start: " + err.Error()})
			return
		}
	}
	TurnStarted.Emit(d, TurnStartEvent{Agent: a, Session: ss, Input: in})

	if state.stop {
		v := l.verify(ctx, a, ss, in, "", nil)
		if v != nil && !v.Passed {
			finish(TurnEnd{Status: "blocked", Verification: v, Error: "缺少验收证据，任务未完成。"})
			return
		}
		finish(TurnEnd{Status: "completed", StopReason: "stop_turn", Verification: v})
		return
	}
	if len(plan) > 0 {
		if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "plan", Text: planPrompt(plan, in)}); err != nil {
			finish(TurnEnd{Status: "failed", Error: err.Error()})
			return
		}
	}

	verifyAnswer := func(answer string) *Verification {
		var updates []string
		if len(wanted) > 1 {
			updates = append(updates, wanted[1:]...)
		}
		for _, x := range joined {
			if x.Logged && x.Text != "" {
				updates = append(updates, x.Text)
			}
		}
		return l.verify(ctx, a, ss, in, answer, updates)
	}
	repair := func(v *Verification) bool {
		if !v.Retryable || state.replans >= 2 || steps >= l.cfg.MaxSteps || ctx.Err() != nil {
			return false
		}
		state.replans++
		_, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "verify", Text: replan(v)})
		return err == nil
	}
	var verification *Verification
	var reason string
	finished := false
	for steps < l.cfg.MaxSteps {
		if ctx.Err() != nil || (in.Remote != "" && l.c.Host().Closing()) {
			finish(TurnEnd{Status: l.stopStatus(parent), Steps: steps})
			return
		}
		if steps > 0 {
			// a message sent while the agent works is seen at the next step
			l.join(ctx, a, ss, in, &joined, &wanted)
		}
		steps++
		var resp llm.Response
		if state.answer != nil {
			resp = *state.answer
			state.answer = nil
		} else {
			ref, resp, err = l.step(ctx, a, ss, ref, steps, in, &state)
		}
		if err != nil {
			if ctx.Err() != nil {
				status := l.stopStatus(parent)
				if status == "cancelled" {
					l.keepPartial(ctx, d, a, ss, ref, state.partial)
				}
				finish(TurnEnd{Status: status, Steps: steps})
				return
			}
			finish(TurnEnd{Status: "failed", Error: err.Error(), Steps: steps})
			return
		}
		if lifetime != nil && lifetime.Err() != nil {
			finish(TurnEnd{Status: l.stopStatus(parent), Steps: steps})
			return
		}
		reason = resp.StopReason
		calls := resp.Message.ToolCalls()
		answer := resp.Message.FinalText()
		empty := len(calls) == 0 && strings.TrimSpace(answer) == ""
		progressOnly := empty && strings.TrimSpace(resp.Message.Text()) != ""
		if reason == llm.StopRefusal || reason == "max_tokens" || empty && (!progressOnly || state.progress >= 2) {
			te := TurnEnd{Status: "incomplete", Steps: steps, StopReason: reason, Error: "模型未返回正文。"}
			if reason == llm.StopRefusal {
				te.Status, te.Error = "refused", "模型拒绝了本次请求。"
			} else if reason == "max_tokens" {
				te.Error = "模型达到输出上限，回答不完整。请提高输出上限或降低推理强度。"
			}
			finish(te)
			return
		}
		stop := l.runToolCalls(ctx, a, ss, in, calls, ref, &state)
		if state.recordErr != nil {
			finish(TurnEnd{Status: "blocked", Steps: steps, Error: "工具日志写入失败，请核对执行结果后再继续。"})
			return
		}
		switch v := state.watch.verdict(); v.action {
		case stuckNudge:
			_, _ = ss.Append(session.TypeInject, a.ID(), session.InjectData{Text: v.text, Source: "watchdog"})
		case stuckStop:
			_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"text": v.text})
			finish(TurnEnd{Status: "failed", Error: v.text, Steps: steps})
			return
		}
		if _, err := ss.Append(session.TypeStepEnd, a.ID(), map[string]int{"step": steps}); err != nil {
			finish(TurnEnd{Status: "failed", Steps: steps, Error: err.Error()})
			return
		}
		if ctx.Err() != nil || (in.Remote != "" && l.c.Host().Closing()) {
			finish(TurnEnd{Status: l.stopStatus(parent), Steps: steps})
			return
		}
		if stop {
			verification = verifyAnswer(answer)
			if ctx.Err() != nil {
				finish(TurnEnd{Status: l.stopStatus(parent), Steps: steps})
				return
			}
			if verification != nil && !verification.Passed {
				if len(calls) == 1 && calls[0].Name == "goal_complete" && repair(verification) {
					ReviewRejected.Emit(d, ReviewRequest{a, ss})
					continue
				}
				finish(TurnEnd{Status: "blocked", Steps: steps, StopReason: "stop_turn", Verification: verification, Error: "缺少验收证据，任务未完成。"})
				return
			}
			reason = "stop_turn"
			finished = true
			break
		}
		if len(calls) > 0 {
			state.progress = 0
			if note := state.strategy.next(); note != "" && !state.parked {
				if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "strategy", Text: note}); err != nil {
					finish(TurnEnd{Status: "failed", Error: err.Error(), Steps: steps})
					return
				}
			}
			continue
		}
		if state.parked {
			finish(TurnEnd{Status: "waiting_approval", Steps: steps, StopReason: reason, Error: "等待审批。"})
			return
		}
		if progressOnly {
			state.progress++
			if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "progress", Text: "Continue from your progress update. Finish the outstanding work or give the final response with any blockers."}); err != nil {
				finish(TurnEnd{Status: "failed", Steps: steps, Error: err.Error()})
				return
			}
			continue
		}
		// Do not absorb a message without a remaining step to answer it.
		if steps < l.cfg.MaxSteps && l.join(ctx, a, ss, in, &joined, &wanted) > 0 {
			continue
		}
		verification = verifyAnswer(answer)
		if ctx.Err() != nil {
			finish(TurnEnd{Status: l.stopStatus(parent), Steps: steps})
			return
		}
		if steps < l.cfg.MaxSteps && l.join(ctx, a, ss, in, &joined, &wanted) > 0 {
			continue
		}
		if verification != nil && !verification.Passed {
			if repair(verification) {
				continue
			}
			finish(TurnEnd{Status: "blocked", Steps: steps, StopReason: reason, Verification: verification, Error: "缺少验收证据，任务未完成。"})
			return
		}
		more, _ := TurnStopping.Run(d, ctx, a)
		cont := false
		for _, m := range more {
			cont = cont || m
		}
		if !cont {
			finished = true
			break
		}
	}
	status := "completed"
	errMsg := ""
	if !finished {
		if ctx.Err() != nil {
			status = l.stopStatus(parent)
		} else {
			status = "failed"
			errMsg = fmt.Sprintf("stopped after %d steps", steps)
			reason = StopMaxSteps
		}
	}
	finish(TurnEnd{Status: status, Error: errMsg, Steps: steps, StopReason: reason, Verification: verification})
}

const maxParallelTools = 8

type preparedCall struct {
	call     tools.Call
	parallel bool
}

func isStatefulTool(name string) bool {
	switch name {
	case ToolSearchName, CallToolName, "delegate", "handover", "wait_for_member", "ask_user", "task_plan", "plan_propose", llm.NativeComputer:
		return true
	}
	return strings.HasPrefix(name, "computer_") || strings.HasPrefix(name, "browser_")
}

func safeToolCategory(t *tools.Tool, call tools.Call) (cat string, ok bool) {
	cat = t.Category
	if t.Classify == nil {
		return cat, true
	}
	defer func() {
		if recover() != nil {
			cat, ok = "", false
		}
	}()
	if c, _ := t.Classify(call); c != "" {
		cat = c
	}
	return cat, true
}

func (l *loop) canRunParallel(agentID string, ss *session.Session, ssKind string, call tools.Call) bool {
	if isStatefulTool(call.Name) {
		return false
	}
	t, ok := l.toolsReg.Get(agentID, call.Name)
	if !ok || t == nil {
		return false
	}
	if !t.AvailableIn(ssKind) {
		return false
	}
	if offered, gated := l.offers.get(agentID, ss.ID()); gated && !offered[call.Name] {
		return false
	}
	cat, ok := safeToolCategory(t, call)
	if !ok {
		return false
	}
	return cat == tools.CategoryRead || cat == tools.CategoryNone
}

// runToolCalls executes a step's tool calls, running consecutive batches of >=2
// parallel-safe read-only calls concurrently (bounded by maxParallelTools) and
// running mutating or stateful calls strictly sequentially. Results are folded
// into stop, parkedNow, and watch in exact calls[i] order.
func (l *loop) runToolCalls(ctx context.Context, a *agent.Agent, ss *session.Session, in agent.Input, calls []llm.ToolCall, ref llm.ModelRef, state *turnState) bool {
	if len(calls) == 0 {
		return false
	}
	rw, ro := a.ExtraRoots()
	effMode := agent.Stricter(a.Mode(), in.Mode)
	ws := a.Workspace()
	agentID := a.ID()
	ssKind := ss.Meta().Kind

	prep := make([]preparedCall, len(calls))
	for i, tc := range calls {
		// a call through call_tool runs (and is recorded) as the tool it names
		name, args, _ := unwrapCall(tc.Name, tc.Args)
		c := tools.Call{
			OwnerConfirmed: in.OwnerConfirmed && !in.Resumed && in.Remote == "", ID: tc.ID, Name: name, Args: args, Agent: agentID, Session: ss, Remote: in.Remote, SSHStep: state.ssh.SSHStep,
			Mode: effMode, Workspace: ws, Roots: rw, ReadRoots: ro, Thread: in.Thread,
		}
		if strings.HasPrefix(in.Tag, "im:") {
			c.OriginInput = in.OriginInput
			if c.OriginInput == "" {
				c.OriginInput = in.ID
			}
			c.CheckAccess = func() bool {
				return ctx.Err() == nil && l.authorizedIM(a, in)
			}
		}
		par := len(calls) > 1 && l.canRunParallel(agentID, ss, ssKind, c)
		prep[i] = preparedCall{call: c, parallel: par}
	}

	// A batch may wait on an earlier tool or approval. Respect a mode
	// downgrade when each call actually starts, never a later upgrade.
	run := func(c tools.Call) tools.Execution {
		c.Mode = agent.Stricter(c.Mode, a.Mode())
		if in.RecheckFrom != "" {
			c.Recheck = append([]string{}, in.RecheckAllowed...)
		}
		if c.Name == "bash" && c.Remote == "" {
			contract := in
			if checks, ok := CompletionChecks.Run(kernel.For(l.c, a.ID()), ctx, CompletionCheckRequest{Agent: a.ID(), Session: ss, Capture: true}); ok {
				contract.AcceptanceCriteria = slices.Concat(in.AcceptanceCriteria, checks)
			}
			bindTestVersion(&c, contract)
		}
		return l.toolsReg.Run(ctx, l.c, c)
	}
	stop := false
	fold := func(c tools.Call, exe tools.Execution) {
		if exe.RecordError != nil {
			state.recordErr = exe.RecordError
			return
		}
		if !exe.Parked {
			if c.Remote != "" && !exe.Denied {
				state.ssh.record(c.Name, c.Args, !exe.Result.IsError)
			}
			ToolMeasured.Emit(kernel.For(l.c, agentID), ToolMetric{Model: ref, OK: !exe.Result.IsError})
		}
		state.parked = state.parked || exe.Parked
		stop = stop || exe.Result.StopTurn
		if exe.Parked {
			l.parkedNow(agentID, ss.ID(), exe)
		} else {
			// A timed read of a quiet remote PTY is a legitimate wait. Keep
			// the failure, short-poll and overall turn limits in force.
			if c.Remote != "" && !exe.Result.IsError && sshReadWait(c.Name, c.Args) >= 5000 && strings.HasPrefix(exe.Result.Content, "[PTY active") {
				state.watch = stuckWatch{}
			} else {
				state.watch.see(c.Name, c.Args, exe.Result)
				state.strategy.observe(c.Name, exe.Result, exe.Denied)
			}
		}
	}

	for i := 0; i < len(prep); {
		if ctx.Err() != nil {
			break
		}
		if state.recordErr != nil {
			break
		}
		if prev, ok := state.previous(prep[i].call); ok {
			c := prep[i].call
			prev.CallID = c.ID
			_, state.recordErr = ss.Append(session.TypeToolResult, agentID, prev)
			state.watch.see(c.Name, c.Args, tools.Text(prev.Content))
			i++
			continue
		}
		if len(state.successes) > 0 || !prep[i].parallel || i+1 == len(prep) || !prep[i+1].parallel {
			state.successes = nil // a call runs: results from before the restart may be stale now
			exe := run(prep[i].call)
			fold(prep[i].call, exe)
			i++
			continue
		}
		j := i + 2
		for j < len(prep) && prep[j].parallel {
			j++
		}
		batch := prep[i:j]
		res := make([]tools.Execution, len(batch))
		ran := make([]bool, len(batch))
		sem := make(chan struct{}, min(maxParallelTools, len(batch)))
		var wg sync.WaitGroup
		for idx, pc := range batch {
			wg.Add(1)
			go func(idx int, c tools.Call) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				if ctx.Err() != nil {
					return
				}
				res[idx] = run(c)
				ran[idx] = true
			}(idx, pc.call)
		}
		wg.Wait()
		for idx, pc := range batch {
			if ran[idx] {
				fold(pc.call, res[idx])
			}
		}
		i = j
	}
	return stop
}

// join records the queued messages that can join the turn of in
// (agent.Absorb) as user messages of this turn; it returns how many. When
// people wrote them, a note after them lists all the turn has to answer.
func (l *loop) join(ctx context.Context, a *agent.Agent, ss *session.Session, in agent.Input, joined *[]agent.Input, wanted *asks) int {
	d := kernel.For(l.c, a.ID())
	n := 0
	before := len(*wanted)
	batch := a.Absorb(in)
	for i, x := range batch {
		xp, err := PreStep.Run(d, ctx, &x, func(_ context.Context, y *agent.Input) (*agent.Input, error) { return y, nil })
		if err != nil || xp == nil {
			_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"rejectedInput": x.ID, "text": fmt.Sprintf("input rejected: %v", err)})
			continue
		}
		if !xp.Logged {
			if err := ResolveInput(d, ctx, xp); err != nil {
				if l.c.Host().Closing() {
					break // not refused: its claim stays open for the restart
				}
				_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"rejectedInput": x.ID, "text": fmt.Sprintf("input rejected: %v", err)})
				continue
			}
		}
		if xp.Logged {
			*joined = append(*joined, *xp)
			n++
		} else if _, err := recordUserMessage(ss, a.ID(), *xp, in.ID); err != nil {
			l.c.Log().Warn("join: failed to record user message", "agent", a.ID(), "session", ss.ID(), "input", xp.ID, "err", err)
			a.ReturnJoined(batch[i:])
			break
		} else {
			if xp.Personal != "" {
				*joined = append(*joined, *xp)
			}
			wanted.add(*xp)
			n++
		}
	}
	if len(*wanted) > before {
		if err := wanted.noteTogether(ss, a.ID()); err != nil {
			l.c.Log().Warn("join: failed to record the note", "agent", a.ID(), "session", ss.ID(), "err", err)
		}
	}
	return n
}

func recordUserMessage(ss *session.Session, to string, in agent.Input, turn string) (session.Event, error) {
	msg := session.UserMessage{
		Remote: in.Remote, InputID: in.ID, Text: in.Text, From: in.From, To: to, Attachments: in.Attachments,
		Reply: in.Reply, Use: in.Use, Thread: in.Thread, Mode: in.Mode, ChecksKnown: true, Recheck: in.RecheckFrom != "", Joined: turn != "" && turn != in.ID,
		AcceptanceCriteria: in.AcceptanceCriteria, Deliverables: in.Deliverables,
	}
	if ss.Meta().Kind == "channel" && in.Tag == "" {
		msg.Inputs = map[string]string{to: turn}
	}
	return ss.Append(session.TypeUserMessage, "", msg)
}

func (l *loop) endTurn(a *agent.Agent, ss *session.Session, in agent.Input, joined []agent.Input, te TurnEnd) {
	l.toolsReg.Unpark(a.ID())
	te.InputID = in.ID
	if _, err := ss.Append(session.TypeTurnEnd, a.ID(), te); err != nil {
		te.Status, te.Error = "failed", "could not record turn end: "+err.Error()
	}
	if te.Status == "failed" {
		a.SetStatus(agent.StatusFailed, te.Error)
	} else {
		a.SetStatus(agent.StatusIdle, "")
	}
	text, seq := turnAnswer(ss, a.ID(), in.ID)
	TurnEnded.Emit(kernel.For(l.c, a.ID()), TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: in, Joined: joined, Text: text, AnswerSeq: seq, TurnEnd: te})
}

// turnAnswer finds the text and sequence of the agent's last reply in the turn that just
// ended: none when the turn wrote no reply (stopped before the model
// answered, failed on its first step), never an earlier turn's.
func turnAnswer(ss *session.Session, agentID, inputID string) (string, int64) {
	// back from the end: past this turn's own turn/end (just appended;
	// other agents may have written after it in a channel), up to its start
	own := false
	for e := range ss.Backward() {
		if e.Agent != agentID {
			continue
		}
		switch e.Type {
		case session.TypeTurnEnd:
			if !own {
				own = true
				continue
			}
			var prev TurnEnd
			if e.Decode(&prev) == nil && prev.Status == StatusInterrupted && prev.InputID == inputID {
				continue
			}
			return "", 0 // the turn before: this one wrote nothing
		case session.TypeTurnStart:
			return "", 0
		case session.TypeAssistantMessage:
			var m session.AssistantMessage
			if e.Decode(&m) == nil {
				return m.Message.FinalText(), e.Seq
			}
			return "", 0
		}
	}
	return "", 0
}

func (l *loop) router() (Router, bool) {
	return kernel.Lookup[Router](l.c, RouterKey)
}

func (l *loop) selectModel(a *agent.Agent, in agent.Input) (llm.ModelRef, bool) {
	if in.Model != nil {
		return *in.Model, true
	}
	if r, ok := l.router(); ok {
		if is, ok := r.(InputSelector); ok {
			return is.SelectFor(a, in)
		}
		return r.Select(a)
	}
	ms := a.Spec().Models
	if len(ms) == 0 {
		return llm.ModelRef{}, false
	}
	return ms[0], true
}

func (l *loop) window(ctx context.Context, ad llm.Adapter, ref llm.ModelRef) int {
	if w := l.llms.ContextWindow(ctx, ad, ref.Model); w > 0 {
		return w
	}
	return l.cfg.DefaultWindow
}

// nameChat names an unnamed blank chat after its first message (a
// generated topic, when available, is shown instead later).
func nameChat(a *agent.Agent, text string) {
	if !a.IsChat() || a.Spec().Name != agent.ChatDefaultName {
		return
	}
	if t := agent.ChatNameFrom(text); t != "" {
		_ = a.Update(func(s *agent.Spec) { s.Name = t })
	}
}

// SystemSections are the prompt sections a's requests carry: all of them
// for an agent, none for a blank chat (a plain conversation with the
// model: no system prompt, no tools; compacted history still arrives as
// a summary message).
func SystemSections(p *prompt.Assembler, a *agent.Agent) []prompt.Section {
	return SystemSectionsFor(p, a, "")
}

// SystemSectionsFor is shared by the driver, request reconstruction and context meter.
func SystemSectionsFor(p *prompt.Assembler, a *agent.Agent, kind string) []prompt.Section {
	if a.IsChat() {
		return nil
	}
	secs := p.Sections(a.ID())
	if kind == "im" {
		// An agent can serve multiple rooms. Its private notes, task titles
		// and previous reports do not belong in group prompts.
		secs = slices.DeleteFunc(secs, func(s prompt.Section) bool {
			return s.Name == "agent-memory" || s.Name == "working-memory" || s.Name == "team-memory"
		})
	}
	return secs
}

// JoinSections renders a single snapshot of the prompt.
func JoinSections(secs []prompt.Section) string {
	var parts []string
	for _, s := range secs {
		parts = append(parts, s.Text)
	}
	return strings.Join(parts, "\n\n")
}

// System renders a's system prompt (as prompt.Assembler.Assemble does).
func System(p *prompt.Assembler, a *agent.Agent) string {
	return JoinSections(SystemSections(p, a))
}

// SystemFor renders the system prompt for the given conversation kind.
func SystemFor(p *prompt.Assembler, a *agent.Agent, kind string) string {
	return JoinSections(SystemSectionsFor(p, a, kind))
}

// buildWith makes the request of a step using pre-snapshotted prompt sections
// and the session's incremental message projection; section is the tool search
// section added to its system prompt.
func (l *loop) buildWith(a *agent.Agent, ss *session.Session, ad llm.Adapter, ref llm.ModelRef, mode string, win int, secs []prompt.Section) (req llm.Request, section string) {
	plan := l.planTools(a, ss, ad, ref.Model, win)
	l.offers.set(a.ID(), ss.ID(), plan)
	system := JoinSections(secs)
	if plan.Section != "" {
		system = strings.TrimSpace(system + "\n\n" + plan.Section)
	}
	messages := ss.DeriveMessages(a.ID(), l.agents.Names(), session.DeriveOptions{AppendOnly: llm.KeepsPrefix(ad, ref.Model)})
	if restorer, ok := kernel.Lookup[SkillRestorer](l.c, CompactionKey); ok {
		restorer.RestoreSkills(a, ss, ss.View(), messages, win)
	}
	return llm.Request{
		Model:       ref.Model,
		Effort:      ref.Effort,
		System:      system,
		Messages:    messages,
		Tools:       plan.Tools,
		NativeTools: a.Spec().NativeTools,
		Agent:       a.ID(),
		Session:     ss.ID(),
		Workspace:   a.Workspace(),
		Mode:        mode,
	}, plan.Section
}

func transientRetryDelay(err error, attempt int) (time.Duration, bool) {
	var le *llm.Error
	if !errors.As(err, &le) {
		return 0, false
	}
	if le.Kind != llm.ErrRateLimited && le.Kind != llm.ErrUnavailable {
		return 0, false
	}
	const maxBackoff = 5 * time.Second
	if attempt < 0 || attempt >= 5 || le.RetryAfter > maxBackoff {
		return 0, false
	}
	delay := 200 * time.Millisecond << attempt
	delay += time.Duration(rand.Int64N(int64(delay / 2)))
	if le.RetryAfter > 0 {
		delay = le.RetryAfter
	}
	if delay > maxBackoff {
		delay = maxBackoff
	}
	return delay, true
}

// visualInputs records new image/PDF references only after a successful model
// call. Ignore prior turns, text-only fallbacks and tool results (shown with
// their own steps). This also covers messages joined while a turn runs.
func visualInputs(messages []llm.Message) []llm.Attachment {
	start := len(messages)
	for start > 0 && messages[start-1].Role != llm.RoleAssistant {
		start--
	}
	var refs []llm.Attachment
	for _, msg := range messages[start:] {
		if msg.Role != llm.RoleUser {
			continue
		}
		for _, part := range msg.Parts {
			a := part.Attachment
			if part.Type != llm.PartAttachment || a == nil || a.FromTool || a.Path == "" || len(a.Data) == 0 || (!a.IsImage() && !a.IsPDF()) {
				continue
			}
			if !slices.ContainsFunc(refs, func(ref llm.Attachment) bool { return ref.Path == a.Path }) {
				refs = append(refs, llm.Attachment{Path: a.Path, Name: a.Name, Mime: a.Mime, Size: a.Size})
			}
		}
	}
	return refs
}

// step performs one model request with failover; returns the model that
// finally answered.
func (l *loop) step(ctx context.Context, a *agent.Agent, ss *session.Session, ref llm.ModelRef, n int, in agent.Input, state *turnState) (llm.ModelRef, llm.Response, error) {
	budget := &state.retry
	mode := agent.Stricter(a.Mode(), in.Mode)
	d := kernel.For(l.c, a.ID())
	tried := map[string]bool{}
	const (
		maxCompactionsPerStep = 2
		maxTransientRetries   = 2
	)
	compactions := 0
	compacted := false
	prevWin := 0
	retries := 0
	for {
		ad, ok := l.llms.Get(ref.Provider)
		if !ok {
			err := &llm.Error{Kind: llm.ErrUnavailable, Provider: ref.Provider, Message: "provider not configured"}
			next, ok2 := l.failover(ctx, a, ss, ref, err, tried)
			if !ok2 || !budget.take(0) {
				return ref, llm.Response{}, err
			}
			ref = next
			retries = 0
			continue
		}
		win := l.window(ctx, ad, ref)
		if prevWin > 0 && win < prevWin && compactions < maxCompactionsPerStep {
			compacted = false
		}
		prevWin = win
		secs := SystemSectionsFor(l.prompts, a, ss.Meta().Kind)
		if in.Remote != "" {
			// Local project instructions and paths must not follow a turn to a different project.
			secs = slices.DeleteFunc(secs, func(s prompt.Section) bool { return s.Name == "project-instructions" })
			for i, s := range secs {
				if s.Name == "agent-identity" {
					secs[i].Text = fmt.Sprintf("Your name is %s (agent id %s).\n\n%s", a.Spec().Name, a.ID(), a.Instructions())
				}
			}
		}
		req, section := l.buildWith(a, ss, ad, ref, mode, win, secs)
		req.Tools = ChatTools(a, req.Tools)
		if in.Remote != "" {
			svc, ok := kernel.Lookup[tools.SSHService](l.c, tools.SSHKey)
			if !ok {
				return ref, llm.Response{}, errors.New("SSH service unavailable")
			}
			if restorer, ok := svc.(tools.SSHResumer); ok {
				if err := restorer.ResumeWorkspace(ctx, a.ID(), ss.ID(), in.Remote); err != nil {
					return ref, llm.Response{}, err
				}
			}
			host, dir, ok := svc.Target(a.ID(), ss.ID(), in.Remote)
			if !ok {
				return ref, llm.Response{}, errors.New("SSH workspace disconnected")
			}
			req.NativeTools = nil
			req.Tools = tools.SSHSchemas(req.Tools)
			req.System += fmt.Sprintf("\n\nACTIVE SSH WORKSPACE: host %q, root %q. This overrides any local working directory or previous location. All available tools run on that server. Use relative paths. Read files before editing. Only regular UTF-8 files up to 1 MiB are supported. Never use local file paths or local project instructions for this project.", host, dir)
			if reporter, ok := svc.(tools.SSHBootReporter); ok {
				if state.ssh.observeBoot(reporter.BootMarker(a.ID(), ss.ID(), in.Remote)) {
					state.successes = nil // A pre-reboot status result is no longer evidence.
				}
				req.System += state.ssh.guidance()
			}
		}
		plannedTools := req.Tools[:len(req.Tools):len(req.Tools)]
		if h, ok := kernel.Lookup[Hydrator](l.c, AttachmentsKey); ok {
			h.Hydrate(ctx, a.Workspace(), ad, ref.Model, &req)
		}
		est := EstimateContext(req)
		threshold := CompactRatio(ss.View(), a.ID(), ref, a.Spec().CompactRatio(l.cfg.CompactThreshold)) * float64(win)
		if !compacted && compactions < maxCompactionsPerStep && float64(est) > threshold {
			if cp, ok := kernel.Lookup[Compactor](l.c, CompactionKey); ok {
				compacted = true
				compactions++
				if err := cp.Compact(ctx, a, ss, ref, "threshold"); err != nil {
					l.c.Log().Warn("compaction failed", "agent", a.ID(), "err", err)
				}
				continue
			}
		}
		preSys, preMsgs, preTools := req.System, len(req.Messages), len(req.Tools)
		reqp, err := Request.Run(d, ctx, RequestArgs{Agent: a, Session: ss, Request: &req}, func(_ context.Context, x RequestArgs) (*llm.Request, error) {
			return x.Request, nil
		})
		if err != nil {
			return ref, llm.Response{}, err
		}
		req = *reqp
		req.Model = ref.Model // the model choice is not adjustable here
		if in.Remote != "" {
			req.NativeTools = nil
			req.Tools = tools.SSHSchemas(req.Tools)
		}
		if a.IsChat() {
			// a plain chat stays plain whatever a Request listener added
			req.System, req.Tools, req.NativeTools = "", nil, nil
		}
		// Only the adapter receives private notes. Include them in sizing and
		// prefix validation, but don't persist them in sent.json or the log.
		publicSystem := req.System
		if in.Personal != "" && !a.IsChat() {
			if source, ok := kernel.Lookup[PrivateContext](l.c, PrivateContextKey); ok {
				req.Tools = slices.DeleteFunc(slices.Clone(req.Tools), func(t llm.ToolSchema) bool { return source.HideTool(in, t.Name) })
				if extra := source.Recall(in); extra != "" {
					req.System += "\n\n" + extra
				}
			}
		}
		// Re-estimate after Request middleware only if it altered the request.
		if req.System != preSys || len(req.Messages) != preMsgs || len(req.Tools) != preTools {
			est = EstimateContext(req)
			if !compacted && compactions < maxCompactionsPerStep && float64(est) > threshold {
				if cp, ok := kernel.Lookup[Compactor](l.c, CompactionKey); ok {
					compacted = true
					compactions++
					if err := cp.Compact(ctx, a, ss, ref, "threshold"); err != nil {
						l.c.Log().Warn("compaction failed", "agent", a.ID(), "err", err)
					}
					continue
				}
			}
		}
		if llm.KeepsPrefix(ad, ref.Model) {
			// what an append-only provider needs to keep its requests'
			// start as it was (see llm.PrefixKeeper)
			req.SystemParts = systemParts(secs, section, req.System)
			req.Store = sessionStore{ss: ss, agent: a.ID()}
		}
		snapshot := req
		snapshot.System = publicSystem
		// The discovery index is part of the plan, not a middleware
		// addition. Do not record it a second time in sent.json.
		if section != "" {
			secs = append(secs, prompt.Section{Name: "tool-search", Text: section})
		}
		reusable := publicSystem == req.System && len(req.NativeTools) == 0 && req.Store == nil && in.Remote == "" && in.LocalAgent == "" && req.System == JoinSections(secs)
		l.recordWith(a, ss, snapshot, secs, plannedTools, reusable)
		if _, err := ss.Append(session.TypeStepStart, a.ID(), StepStart{Step: n, Model: ref, SSHBoot: state.ssh.Boot, ContextTokens: est, ContextWindow: win}); err != nil {
			return ref, llm.Response{}, err
		}
		started := time.Now()
		var first time.Duration
		var firstOnce sync.Once
		// The answer text this attempt has shown so far (as the person saw
		// it, after the chunk listeners): kept if they stop the reply.
		var shown strings.Builder

		emit := func(c llm.Chunk) {
			if c.Type == "text" {
				shown.WriteString(c.Text)
			}
			if c.Type != "done" {
				Stream.Emit(d, StreamEvent{Agent: a.ID(), Session: ss.ID(), Chunk: c})
			}
		}
		identity := func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil }
		attemptCtx, cancelAttempt := context.WithCancel(ctx)
		streamCtx := llm.WithStreamFlush(attemptCtx, emit)
		resp, err := ad.Stream(attemptCtx, req, func(ch llm.Chunk) error {
			if ch.Text != "" || ch.ToolCall != nil {
				firstOnce.Do(func() { first = time.Since(started) })
			}
			out, err := llm.StreamChunk.Run(d, streamCtx, ch, identity)
			if err != nil {
				return err
			}
			emit(out)
			return nil
		})
		if err == nil {
			if out, ferr := llm.StreamChunk.Run(d, streamCtx, llm.Chunk{Type: "done"}, identity); ferr == nil && out.Text != "" {
				emit(out)
			}
		} else {
			// Clear per-attempt stream middleware state without emitting residual text.
			_, _ = llm.StreamChunk.Run(d, llm.WithStreamFlush(attemptCtx, nil), llm.Chunk{Type: "done"}, identity)
		}
		cancelAttempt()
		recordFailure := func(cause error) {
			llm.TrackExtra(d, llm.ExtraCall{Purpose: "attempt", Agent: a.ID(), Session: ss.ID(), InputID: in.ID, Model: ref, Kind: ad.Kind(), Usage: resp.Usage}, started, ctx, cause)
		}
		if err != nil {
			recordFailure(err)
		}
		state.partial = ""
		if err != nil && ctx.Err() != nil {
			state.partial = shown.String()
		}
		if ctx.Err() == nil {
			AttemptMeasured.Emit(d, AttemptMetric{Model: ref, Latency: time.Since(started), First: first, OK: err == nil && resp.StopReason != llm.StopRefusal && resp.StopReason != "max_tokens" && (strings.TrimSpace(resp.Message.Text()) != "" || len(resp.Message.ToolCalls()) > 0)})
		}
		if err == nil {
			// Last chance to scrub the complete reply (and tool-call
			// arguments) before it is recorded and executed.
			out, rerr := Response.Run(d, ctx, resp, func(_ context.Context, r llm.Response) (llm.Response, error) { return r, nil })
			if rerr != nil {
				recordFailure(rerr)
				// Fail closed: the raw reply may hold what a listener
				// (redaction) was meant to remove; never log or run it.
				return ref, llm.Response{}, fmt.Errorf("response post-processing failed: %w", rerr)
			}
			resp = out
			if _, err := ss.Append(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Message: resp.Message, Model: ref, Usage: resp.Usage, Stop: resp.StopReason, VisualInputs: visualInputs(req.Messages)}); err != nil {
				recordFailure(err)
				return ref, resp, err
			}
			recordNativeLoads(ss, a.ID(), resp.Message)
			return ref, resp, nil
		}
		if ctx.Err() != nil {
			return ref, llm.Response{}, ctx.Err()
		}
		RequestError.Emit(d, err)
		if llm.KindOf(err) == llm.ErrContextOverflow && !compacted && compactions < maxCompactionsPerStep {
			if cp, ok := kernel.Lookup[Compactor](l.c, CompactionKey); ok {
				compacted = true
				compactions++
				if cerr := cp.Compact(ctx, a, ss, ref, "overflow"); cerr == nil {
					continue
				}
			}
		}
		if !llm.ShouldFailover(err) {
			return ref, llm.Response{}, err
		}
		next, ok := l.failover(ctx, a, ss, ref, err, tried)
		if !ok {
			if retries < maxTransientRetries {
				if delay, retryable := transientRetryDelay(err, retries); retryable && budget.take(delay) {
					retries++
					timer := time.NewTimer(delay)
					select {
					case <-ctx.Done():
						timer.Stop()
						return ref, llm.Response{}, ctx.Err()
					case <-timer.C:
					}
					continue
				}
			}
			return ref, llm.Response{}, fmt.Errorf("no available model: %w", err)
		}
		if !budget.take(0) {
			return ref, llm.Response{}, fmt.Errorf("turn retry budget exhausted: %w", err)
		}
		retries = 0
		ref = next
	}
}

func (l *loop) failover(ctx context.Context, a *agent.Agent, ss *session.Session, ref llm.ModelRef, cause error, tried map[string]bool) (llm.ModelRef, bool) {
	tried[ref.String()] = true
	// A gateway answers a model it does not have with a generic error
	// (magpie: 503 无可用渠道); the provider's own list says what it is.
	if llm.KindOf(cause) != llm.ErrRateLimited && !l.modelListed(ctx, ref) {
		cause = &llm.Error{Kind: llm.ErrModelNotFound, Provider: ref.Provider, Message: cause.Error()}
	}
	r, ok := l.router()
	if !ok {
		return ref, false
	}
	next, ok := r.Failover(ctx, a, ref, cause)
	if !ok || tried[next.String()] {
		return ref, false
	}
	var le *llm.Error
	reason := "error"
	if errors.As(cause, &le) {
		reason = string(le.Kind)
	}
	_, _ = ss.Append(session.TypeModelSwitched, a.ID(), session.ModelSwitchData{From: ref, To: next, Reason: reason, Detail: cause.Error()})
	return next, true
}

// modelListed reports whether ref's provider lists the model; true when
// it cannot tell (no list, an error, or the CLI-style "default").
func (l *loop) modelListed(ctx context.Context, ref llm.ModelRef) bool {
	ad, ok := l.llms.Get(ref.Provider)
	if !ok {
		return false
	}
	if ref.Model == "" || ref.Model == "default" {
		return true
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ms, err := l.llms.ModelsOf(c, ad)
	if err != nil || len(ms) == 0 {
		return true
	}
	for _, m := range ms {
		if m.ID == ref.Model {
			return true
		}
	}
	return false
}

// WaitIdle blocks until the agent has no queued input and is not running,
// or the timeout passes. Useful for tests and the CLI.
func WaitIdle(a *agent.Agent, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for !a.Idle() {
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

// ---------------------------------------------------------------- stuck

// stuckWatch notices a turn going round in circles: the same tool call
// (name + arguments) getting the same result again and again, or a long
// run of failing calls. It first nudges the model to change approach, and
// stops the turn if that does not help, instead of burning the step budget.
type stuckWatch struct {
	window   []string
	cycles   int
	lastSig  string
	repeats  int // consecutive identical call+result
	failures int // consecutive failing calls
	nudged   bool
}

// Thresholds.
const (
	stuckRepeatNudge = 3
	stuckRepeatStop  = 5
	stuckFailNudge   = 6
	stuckFailStop    = 10
)

type stuckAction int

const (
	stuckNone stuckAction = iota
	stuckNudge
	stuckStop
)

type stuckVerdict struct {
	action stuckAction
	text   string
}

func (w *stuckWatch) see(name string, args json.RawMessage, r tools.Result) {
	h := sha256.Sum256([]byte(callKey(name, args) + fmt.Sprint(r.IsError) + "\x00" + r.Content))
	sig := hex.EncodeToString(h[:8])
	w.window = append(w.window, sig)
	if len(w.window) > 30 {
		w.window = w.window[1:]
	}
	w.cycles = 0
	for size := 2; size <= 6; size++ {
		n := len(w.window)
		count := 1
		for end := n - size; end >= size && slices.Equal(w.window[end-size:end], w.window[n-size:]); end -= size {
			count++
		}
		w.cycles = max(w.cycles, count)
	}
	if sig == w.lastSig {
		w.repeats++
	} else {
		w.lastSig, w.repeats = sig, 1
	}
	if r.IsError {
		w.failures++
	} else {
		w.failures = 0
	}
	// Reset nudged once the agent makes progress (a non-repeated succeeding
	// call), so a subsequent stall later in the turn gets nudged again.
	if w.repeats < stuckRepeatNudge && w.cycles < stuckRepeatNudge && w.failures == 0 {
		w.nudged = false
	}
}

func (w *stuckWatch) verdict() stuckVerdict {
	switch {
	case w.repeats >= stuckRepeatStop:
		return stuckVerdict{stuckStop, fmt.Sprintf("已停止：连续 %d 次用相同参数调用同一个工具，结果都一样，Agent 在原地打转。请给它更具体的指示，或换个做法。", w.repeats)}
	case w.cycles >= stuckRepeatStop:
		return stuckVerdict{stuckStop, "已停止：多组工具调用反复返回相同结果，请检查任务条件。"}
	case !w.nudged && w.cycles >= stuckRepeatNudge:
		w.nudged = true
		return stuckVerdict{stuckNudge, "[watchdog] A cycle of tool calls is returning unchanged results. Re-plan using existing evidence, try a different check, or report the blocker."}
	case w.failures >= stuckFailStop:
		return stuckVerdict{stuckStop, fmt.Sprintf("已停止：连续 %d 次工具调用失败。请查看最近的错误，给 Agent 更具体的指示或放宽权限后再继续。", w.failures)}
	case !w.nudged && w.repeats >= stuckRepeatNudge:
		w.nudged = true
		return stuckVerdict{stuckNudge, fmt.Sprintf("[watchdog] You have made the same tool call with the same arguments %d times and got the same result each time. "+
			"Repeating it will not change the outcome. Stop, think about why, and try a different approach — or, if you are blocked, explain what you need and end your turn.", w.repeats)}
	case !w.nudged && w.failures >= stuckFailNudge:
		w.nudged = true
		return stuckVerdict{stuckNudge, fmt.Sprintf("[watchdog] Your last %d tool calls all failed. Step back: read the errors, check your assumptions (paths, permissions, run mode), "+
			"and change approach. If something outside your control is blocking you, tell the user what you need and end your turn.", w.failures)}
	}
	return stuckVerdict{}
}

// keepPartial records the text a reply had streamed when a person stopped
// it. They had read it, and the live view drops its stream buffer when the
// turn ends: without a record the text vanishes and the next turn's model
// cannot tell what it had said. Only the text is kept: a half-received tool
// call never ran, and a call without a result breaks the history. A turn cut
// off by a shutdown is answered again after the restart, so it keeps none.
func (l *loop) keepPartial(ctx context.Context, d kernel.Dispatcher, a *agent.Agent, ss *session.Session, ref llm.ModelRef, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	// The turn's context is cancelled; the listeners that scrub a complete
	// reply still have to see this one. Fail closed, as for a full reply.
	out, err := Response.Run(d, context.WithoutCancel(ctx), llm.Response{Message: llm.TextMessage(llm.RoleAssistant, text), StopReason: "cancelled"}, func(_ context.Context, r llm.Response) (llm.Response, error) { return r, nil })
	if err != nil || strings.TrimSpace(out.Message.Text()) == "" || len(out.Message.ToolCalls()) > 0 {
		return
	}
	if _, err := ss.Append(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Message: out.Message, Model: ref, Stop: "cancelled"}); err != nil {
		l.c.Log().Warn("stopped reply: could not record the partial answer", "agent", a.ID(), "session", ss.ID(), "err", err)
	}
}

// stopStatus is how a cancelled turn ends: "interrupted" when the host is
// shutting down (picked up again after the restart), "cancelled" when a
// person stopped it.
func (l *loop) stopStatus(parent context.Context) string {
	// The gateway can close before the driver in the shutdown sequence.
	if parent.Err() != nil || l.c.Host().Closing() {
		return StatusInterrupted
	}
	return "cancelled"
}

// StatusInterrupted ends a turn cut off by a shutdown.
const StatusInterrupted = "interrupted"

// ResumeNote starts a turn picked up again after a restart.
const ResumeNote = "[Crewbase restarted] Your previous turn was cut off in the middle by a restart; tool calls that were running then were interrupted. " +
	"Pick up the same request where you left off: first check what is already done (files, commands' effects) instead of assuming, " +
	"do not repeat actions with side effects that already happened, then finish the work."

// RejectForReply is the rejection a pending approval gets when the person
// writes instead of answering it.
const RejectForReply = "The user sent a new message instead of approving this. Do not retry it; read their message and follow it."

// UseRequest is a message's text and / picks, for the agent it goes to.
type UseRequest struct {
	Agent string
	Text  string
	Use   []session.Invoke
}

// ResolveInput runs ResolveUse on in.
func ResolveInput(d kernel.Dispatcher, ctx context.Context, in *agent.Input) error {
	if len(in.Use) == 0 && !strings.HasPrefix(in.Text, "/") {
		return nil
	}
	r, err := ResolveUse.Run(d, ctx, &UseRequest{Agent: in.Agent, Text: in.Text, Use: in.Use}, func(_ context.Context, r *UseRequest) (*UseRequest, error) { return r, nil })
	if err != nil {
		return err
	}
	if r != nil {
		in.Text, in.Use = r.Text, r.Use
	}
	return nil
}
