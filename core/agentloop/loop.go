// Package agentloop is the default agent driver. For each agent it claims
// queued inputs and runs turns: each step assembles the prompt and tools,
// asks the router for a model, streams the response, records it, and runs
// tool calls through the pipeline until the model stops calling tools.
// The whole driver is a plugin and can be replaced.
package agentloop

import (
	"context"
	"fmt"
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

// CompactorResult is optionally implemented by Compactor services that report
// whether a compaction event was actually committed (false when skipped, e.g.
// due to negligible projected savings).
type CompactorResult interface {
	CompactWithResult(ctx context.Context, a *agent.Agent, ss *session.Session, model llm.ModelRef, reason string) (bool, error)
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
	// ModelReview runs an isolated, metered completion check on turns with an
	// explicit delivery contract (goal_complete, acceptanceCriteria/deliverables,
	// or a BeforeReview scope).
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

type turnRunner struct {
	l        *loop
	parent   context.Context
	ctx      context.Context
	d        kernel.Dispatcher
	a        *agent.Agent
	ss       *session.Session
	in       agent.Input
	lifetime context.Context
	steps    int
	ended    bool
	joined   []agent.Input
	wanted   asks
	state    turnState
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

	tr := &turnRunner{
		l:      l,
		parent: parent,
		ctx:    ctx,
		d:      kernel.For(l.c, a.ID()),
		a:      a,
		in:     in,
	}
	tr.wanted.add(in)
	defer tr.recoverPanic()

	ss, err := l.agents.Sessions().Get(in.Session)
	if err != nil {
		l.c.Log().Error("turn: session", "err", err)
		a.SetStatus(agent.StatusFailed, "session unavailable")
		tr.ended = true
		TurnEnded.Emit(tr.d, TurnEndEvent{Agent: a.ID(), Session: in.Session, Input: in, TurnEnd: TurnEnd{Status: "failed", Error: "session unavailable: " + err.Error()}})
		return
	}
	tr.ss = ss
	// a session is in use while a turn runs: its events stay in RAM
	defer ss.Pin()()

	lifetime, err := l.inboundContext(a, in)
	if lifetime != nil {
		tr.lifetime = lifetime
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
	}

	localTarget, ok := tr.prepareInput(err)
	if !ok {
		return
	}
	if localTarget != "" {
		tr.runExternal(localTarget)
		return
	}
	tr.runModelLoop()
}

func (tr *turnRunner) runModelLoop() {
	l, a, ss, in := tr.l, tr.a, tr.ss, tr.in
	ref, ok := l.selectModel(a, in)
	if !ok {
		tr.finish(TurnEnd{Status: "failed", Error: "no model configured"})
		return
	}
	var plan []string
	if !a.IsChat() && !in.Resumed {
		plan = workingPlan(in)
	}
	if tr.state.answer == nil && !tr.state.stop {
		if _, err := ss.Append(session.TypeTurnStart, a.ID(), TurnStart{Input: in.ID, Model: ref, Tag: in.Tag, Plan: plan, Thread: in.Thread}); err != nil {
			tr.finish(TurnEnd{Status: "failed", Error: "could not record turn start: " + err.Error()})
			return
		}
	}
	TurnStarted.Emit(tr.d, TurnStartEvent{Agent: a, Session: ss, Input: in})

	if tr.state.stop {
		v := l.verify(tr.ctx, a, ss, in, "", nil)
		if v != nil && !v.Passed {
			tr.finish(TurnEnd{Status: "blocked", Verification: v, Error: "缺少验收证据，任务未完成。"})
			return
		}
		tr.finish(TurnEnd{Status: "completed", StopReason: "stop_turn", Verification: v})
		return
	}
	if len(plan) > 0 {
		if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "plan", Text: planPrompt(plan, in)}); err != nil {
			tr.finish(TurnEnd{Status: "failed", Error: err.Error()})
			return
		}
	}

	const maxContinuations = 2
	var verification *Verification
	var reason string
	var continuedText strings.Builder
	finished := false
	for tr.steps < l.cfg.MaxSteps {
		if tr.ctx.Err() != nil || (in.Remote != "" && l.c.Host().Closing()) {
			tr.finish(TurnEnd{Status: l.stopStatus(tr.parent), Steps: tr.steps})
			return
		}
		if tr.steps > 0 {
			// a message sent while the agent works is seen at the next step
			l.join(tr.ctx, a, ss, in, &tr.joined, &tr.wanted)
		}
		tr.steps++
		var resp llm.Response
		var err error
		if tr.state.answer != nil {
			resp = *tr.state.answer
			tr.state.answer = nil
		} else {
			ref, resp, err = l.step(tr.ctx, a, ss, ref, tr.steps, in, &tr.state)
		}
		if err != nil {
			if tr.ctx.Err() != nil {
				status := l.stopStatus(tr.parent)
				if status == "cancelled" {
					l.keepPartial(tr.ctx, tr.d, a, ss, ref, tr.state.partial)
				}
				tr.finish(TurnEnd{Status: status, Steps: tr.steps})
				return
			}
			tr.finish(TurnEnd{Status: "failed", Error: err.Error(), Steps: tr.steps})
			return
		}
		if tr.lifetime != nil && tr.lifetime.Err() != nil {
			tr.finish(TurnEnd{Status: l.stopStatus(tr.parent), Steps: tr.steps})
			return
		}
		reason = resp.StopReason
		calls := resp.Message.ToolCalls()
		answer := resp.Message.FinalText()
		empty := len(calls) == 0 && strings.TrimSpace(answer) == ""
		progressOnly := empty && strings.TrimSpace(resp.Message.Text()) != ""
		canContinue := reason == "max_tokens" && len(calls) == 0 && strings.TrimSpace(answer) != "" &&
			tr.state.continuations < maxContinuations && tr.steps < l.cfg.MaxSteps
		if reason == llm.StopRefusal || (reason == "max_tokens" && !canContinue) || empty && (!progressOnly || tr.state.progress >= 2) {
			te := TurnEnd{Status: "incomplete", Steps: tr.steps, StopReason: reason, Error: "模型未返回正文。"}
			if reason == llm.StopRefusal {
				te.Status, te.Error = "refused", "模型拒绝了本次请求。"
			} else if reason == "max_tokens" {
				te.Error = "模型达到输出上限，回答不完整。请提高输出上限或降低推理强度。"
			}
			tr.finish(te)
			return
		}
		if canContinue {
			if _, err := ss.Append(session.TypeStepEnd, a.ID(), map[string]int{"step": tr.steps}); err != nil {
				tr.finish(TurnEnd{Status: "failed", Steps: tr.steps, Error: err.Error()})
				return
			}
			if tr.ctx.Err() != nil || (in.Remote != "" && l.c.Host().Closing()) {
				tr.finish(TurnEnd{Status: l.stopStatus(tr.parent), Steps: tr.steps})
				return
			}
			continuedText.WriteString(answer)
			tr.state.continuations++
			if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{
				Source: "continue",
				Text:   "Your previous response was cut off at the output token limit. Continue directly from exactly where you stopped without repeating earlier text.",
			}); err != nil {
				tr.finish(TurnEnd{Status: "failed", Steps: tr.steps, Error: err.Error()})
				return
			}
			continue
		}
		stop := l.runToolCalls(tr.ctx, a, ss, in, calls, ref, &tr.state)
		if tr.state.recordErr != nil {
			tr.finish(TurnEnd{Status: "blocked", Steps: tr.steps, Error: "工具日志写入失败，请核对执行结果后再继续。"})
			return
		}
		switch v := tr.state.watch.verdict(); v.action {
		case stuckNudge:
			_, _ = ss.Append(session.TypeInject, a.ID(), session.InjectData{Text: v.text, Source: "watchdog"})
		case stuckStop:
			_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"text": v.text})
			tr.finish(TurnEnd{Status: "failed", Error: v.text, Steps: tr.steps})
			return
		}
		if _, err := ss.Append(session.TypeStepEnd, a.ID(), map[string]int{"step": tr.steps}); err != nil {
			tr.finish(TurnEnd{Status: "failed", Steps: tr.steps, Error: err.Error()})
			return
		}
		if tr.ctx.Err() != nil || (in.Remote != "" && l.c.Host().Closing()) {
			tr.finish(TurnEnd{Status: l.stopStatus(tr.parent), Steps: tr.steps})
			return
		}
		if stop {
			fullAnswer := answer
			if continuedText.Len() > 0 {
				fullAnswer = continuedText.String() + answer
				continuedText.Reset()
			}
			verification = tr.verifyAnswer(fullAnswer)
			if tr.ctx.Err() != nil {
				tr.finish(TurnEnd{Status: l.stopStatus(tr.parent), Steps: tr.steps})
				return
			}
			if verification != nil && !verification.Passed {
				if len(calls) == 1 && calls[0].Name == "goal_complete" && tr.repairVerification(verification) {
					ReviewRejected.Emit(tr.d, ReviewRequest{a, ss})
					continue
				}
				tr.finish(TurnEnd{Status: "blocked", Steps: tr.steps, StopReason: "stop_turn", Verification: verification, Error: "缺少验收证据，任务未完成。"})
				return
			}
			reason = "stop_turn"
			finished = true
			break
		}
		if len(calls) > 0 {
			tr.state.progress = 0
			tr.state.continuations = 0
			continuedText.Reset()
			if note := tr.state.strategy.next(); note != "" && !tr.state.parked {
				if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "strategy", Text: note}); err != nil {
					tr.finish(TurnEnd{Status: "failed", Error: err.Error(), Steps: tr.steps})
					return
				}
			}
			continue
		}
		if tr.state.parked {
			tr.finish(TurnEnd{Status: "waiting_approval", Steps: tr.steps, StopReason: reason, Error: "等待审批。"})
			return
		}
		if progressOnly {
			tr.state.progress++
			if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "progress", Text: "Continue from your progress update. Finish the outstanding work or give the final response with any blockers."}); err != nil {
				tr.finish(TurnEnd{Status: "failed", Steps: tr.steps, Error: err.Error()})
				return
			}
			continue
		}
		// Do not absorb a message without a remaining step to answer it.
		if tr.steps < l.cfg.MaxSteps && l.join(tr.ctx, a, ss, in, &tr.joined, &tr.wanted) > 0 {
			continue
		}
		fullAnswer := answer
		if continuedText.Len() > 0 {
			fullAnswer = continuedText.String() + answer
			continuedText.Reset()
		}
		verification = tr.verifyAnswer(fullAnswer)
		if tr.ctx.Err() != nil {
			tr.finish(TurnEnd{Status: l.stopStatus(tr.parent), Steps: tr.steps})
			return
		}
		if tr.steps < l.cfg.MaxSteps && l.join(tr.ctx, a, ss, in, &tr.joined, &tr.wanted) > 0 {
			continue
		}
		if verification != nil && !verification.Passed {
			if tr.repairVerification(verification) {
				continue
			}
			tr.finish(TurnEnd{Status: "blocked", Steps: tr.steps, StopReason: reason, Verification: verification, Error: "缺少验收证据，任务未完成。"})
			return
		}
		more, _ := TurnStopping.Run(tr.d, tr.ctx, a)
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
		if tr.ctx.Err() != nil {
			status = l.stopStatus(tr.parent)
		} else {
			status = "failed"
			errMsg = fmt.Sprintf("stopped after %d steps", tr.steps)
			reason = StopMaxSteps
		}
	}
	tr.finish(TurnEnd{Status: status, Error: errMsg, Steps: tr.steps, StopReason: reason, Verification: verification})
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
