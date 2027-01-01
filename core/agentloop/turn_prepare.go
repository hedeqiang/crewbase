package agentloop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// prepareInput validates the claimed input, runs PreStep / ResolveInput,
// recovers or records the user message, absorbs any immediately queued joins,
// and resolves any local external runtime target. Returning ok=false means the
// turn has already terminated and emitted TurnEnded.
func (tr *turnRunner) prepareInput(inboundErr error) (localTarget string, ok bool) {
	l, a, ss, d := tr.l, tr.a, tr.ss, tr.d
	var inp *agent.Input
	err := inboundErr
	if err == nil && tr.in.RecheckFrom != "" && (tr.in.RecheckScope != a.VerificationScope(tr.in.Session) || len(tr.in.RecheckAllowed) == 0) {
		err = errors.New("补验工作区或验收要求已变更，请先核对原任务。")
	}
	if err == nil && tr.in.Scope != "" && tr.in.Scope != l.agents.ConversationScope(a.ID(), tr.in.Session) {
		err = errors.New("scheduled conversation changed before execution")
	}
	if err == nil {
		inp, err = PreStep.Run(d, tr.ctx, &tr.in, func(_ context.Context, x *agent.Input) (*agent.Input, error) { return x, nil })
	}
	if err != nil || inp == nil {
		_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"rejectedInput": tr.in.ID, "text": fmt.Sprintf("input rejected: %v", err)})
		// a resumed turn rejected now is over: not resumed on every restart
		if tr.in.Resumed {
			_, _ = ss.Append(session.TypeTurnEnd, a.ID(), TurnEnd{InputID: tr.in.ID, Status: "rejected"})
		}
		a.SetStatus(agent.StatusIdle, "")
		tr.ended = true
		// Waiters (workflows, subagents) track inputs by turn end.
		TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: tr.in, TurnEnd: TurnEnd{Status: "rejected", Error: fmt.Sprint(err)}})
		return "", false
	}
	tr.in = *inp
	if !tr.in.Resumed && !tr.in.Logged {
		if err := ResolveInput(d, tr.ctx, &tr.in); err != nil {
			if l.stopStatus(tr.parent) == StatusInterrupted {
				// Cut off by the shutdown, not refused: the claim stays open
				// and the restart delivers the message.
				a.SetStatus(agent.StatusIdle, "")
				tr.ended = true
				TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: tr.in, TurnEnd: TurnEnd{Status: StatusInterrupted}})
				return "", false
			}
			_, _ = ss.Append(session.TypeNotice, a.ID(), map[string]string{"rejectedInput": tr.in.ID, "text": fmt.Sprintf("input rejected: %v", err)})
			a.SetStatus(agent.StatusIdle, "")
			tr.ended = true
			TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: tr.in, TurnEnd: TurnEnd{Status: "rejected", Error: err.Error()}})
			return "", false
		}
	}
	if tr.in.Resumed {
		if err := tr.state.recover(tr.ctx, l, a, ss, tr.in); err != nil {
			if tr.ctx.Err() != nil {
				tr.finish(TurnEnd{Status: l.stopStatus(tr.parent)})
			} else {
				tr.finish(TurnEnd{Status: "blocked", Error: err.Error()})
			}
			return "", false
		}
		if tr.state.answer == nil && !tr.state.stop {
			note := ResumeNote
			if tr.in.Remote != "" {
				note += " The remote job may still be running. Inspect the existing terminal with bash terminal=read and check remote results before acting. Never relaunch a job just because SSH disconnected."
			}
			if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: "restart", Text: note}); err != nil {
				tr.finish(TurnEnd{Status: "failed", Error: err.Error()})
				return "", false
			}
		}
	} else if tr.in.Logged {
		// Already recorded. Wait for the initial joins before refocusing.
	} else if tr.in.Tag == GreetingTag {
		// an instruction to the agent, not something the person said
		if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: GreetingTag, Text: tr.in.Text}); err != nil {
			a.SetStatus(agent.StatusFailed, err.Error())
			tr.ended = true
			TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: tr.in, TurnEnd: TurnEnd{Status: "failed", Error: "could not record input: " + err.Error()}})
			return "", false
		}
	} else if _, err := recordUserMessage(ss, a.ID(), tr.in, tr.in.ID); err != nil {
		a.SetStatus(agent.StatusFailed, err.Error())
		tr.ended = true
		TurnEnded.Emit(d, TurnEndEvent{Agent: a.ID(), Session: ss.ID(), Input: tr.in, TurnEnd: TurnEnd{Status: "failed", Error: "could not record input: " + err.Error()}})
		return "", false
	}
	localTarget = a.Spec().LocalAgent
	if tr.in.LocalAgent != "" && tr.in.Model == nil {
		localTarget = tr.in.LocalAgent
	} else if tr.in.Model != nil && tr.in.Model.Provider != "" {
		localTarget = ""
	}
	// External peers consume a single input. Absorbing a queued turn would
	// lose its prompt on a warm peer and mix authorization boundaries.
	if localTarget == "" && !tr.in.Resumed {
		l.join(tr.ctx, a, ss, tr.in, &tr.joined, &tr.wanted)
		if tr.in.Logged {
			if note := focusNote(ss, a.ID(), tr.in.ID); note != "" {
				if _, err := ss.Append(session.TypeInject, a.ID(), session.InjectData{Source: FocusTag, Text: note}); err != nil {
					tr.finish(TurnEnd{Status: "failed", Error: err.Error()})
					return "", false
				}
			}
		}
	}
	nameChat(a, tr.in.Text)
	return localTarget, true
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
		Model:          ref.Model,
		Effort:         ref.Effort,
		System:         system,
		Messages:       messages,
		Tools:          plan.Tools,
		NativeTools:    a.Spec().NativeTools,
		Agent:          a.ID(),
		Session:        ss.ID(),
		Workspace:      a.Workspace(),
		Mode:           mode,
		PromptCacheKey: llm.PromptCacheKey(a.ID(), ss.ID()),
	}, plan.Section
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

type preparedStep struct {
	req llm.Request
	est int
	win int
}

func runCompaction(ctx context.Context, cp Compactor, a *agent.Agent, ss *session.Session, ref llm.ModelRef, reason string) (bool, error) {
	if cr, ok := cp.(CompactorResult); ok {
		return cr.CompactWithResult(ctx, a, ss, ref, reason)
	}
	before := ss.LastSeq()
	if err := cp.Compact(ctx, a, ss, ref, reason); err != nil {
		return false, err
	}
	for _, e := range ss.Since(before) {
		if e.Type == session.TypeCompaction && (e.Agent == a.ID() || e.Agent == "") {
			return true, nil
		}
	}
	return false, nil
}

// prepareStepRequest assembles prompt sections, tool schemas, SSH workspace
// overrides, attachments, compaction checks, Request middleware, private
// context, prefix-keeping metadata, and the sent.json snapshot for one step.
// Returning retryCompact=true asks the caller to rebuild after compaction.
func (l *loop) prepareStepRequest(
	ctx context.Context,
	d kernel.Dispatcher,
	a *agent.Agent,
	ss *session.Session,
	ad llm.Adapter,
	ref llm.ModelRef,
	mode string,
	in agent.Input,
	state *turnState,
	win int,
	thresholdTried *bool,
	compactions *int,
	maxCompactions int,
) (ps preparedStep, retryCompact bool, err error) {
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
			return ps, false, errors.New("SSH service unavailable")
		}
		if restorer, ok := svc.(tools.SSHResumer); ok {
			if err := restorer.ResumeWorkspace(ctx, a.ID(), ss.ID(), in.Remote); err != nil {
				return ps, false, err
			}
		}
		host, dir, ok := svc.Target(a.ID(), ss.ID(), in.Remote)
		if !ok {
			return ps, false, errors.New("SSH workspace disconnected")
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
	if !*thresholdTried && *compactions < maxCompactions && float64(est) > threshold {
		if cp, ok := kernel.Lookup[Compactor](l.c, CompactionKey); ok {
			*thresholdTried = true
			didCompact, cerr := runCompaction(ctx, cp, a, ss, ref, "threshold")
			if cerr != nil {
				l.c.Log().Warn("compaction failed", "agent", a.ID(), "err", cerr)
			} else if didCompact {
				*compactions++
				return ps, true, nil
			}
		}
	}
	preSys, preMsgs, preTools, preReminders := req.System, len(req.Messages), len(req.Tools), len(req.Reminders)
	reqp, err := Request.Run(d, ctx, RequestArgs{Agent: a, Session: ss, Request: &req}, func(_ context.Context, x RequestArgs) (*llm.Request, error) {
		return x.Request, nil
	})
	if err != nil {
		return ps, false, err
	}
	req = *reqp
	req.Model = ref.Model // the model choice is not adjustable here
	if in.Remote != "" {
		req.NativeTools = nil
		req.Tools = tools.SSHSchemas(req.Tools)
	}
	if a.IsChat() {
		// a plain chat stays plain whatever a Request listener added
		req.System, req.Tools, req.NativeTools, req.Reminders = "", nil, nil, nil
	}
	// Only the adapter receives private notes. Attach them as transient tail
	// reminders so they are sized for compaction without mutating req.System
	// (preserving publicSystem == req.System and shared_prefix reuse) or
	// leaking into sent.json or the persisted session log.
	publicSystem := req.System
	if in.Personal != "" && !a.IsChat() {
		if source, ok := kernel.Lookup[PrivateContext](l.c, PrivateContextKey); ok {
			req.Tools = slices.DeleteFunc(slices.Clone(req.Tools), func(t llm.ToolSchema) bool { return source.HideTool(in, t.Name) })
			if extra := source.Recall(in); extra != "" {
				req.Reminders = append(req.Reminders, extra)
			}
		}
	}
	// Re-estimate after Request middleware only if it altered the request.
	if req.System != preSys || len(req.Messages) != preMsgs || len(req.Tools) != preTools || len(req.Reminders) != preReminders {
		est = EstimateContext(req)
		if !*thresholdTried && *compactions < maxCompactions && float64(est) > threshold {
			if cp, ok := kernel.Lookup[Compactor](l.c, CompactionKey); ok {
				*thresholdTried = true
				didCompact, cerr := runCompaction(ctx, cp, a, ss, ref, "threshold")
				if cerr != nil {
					l.c.Log().Warn("compaction failed", "agent", a.ID(), "err", cerr)
				} else if didCompact {
					*compactions++
					return ps, true, nil
				}
			}
		}
	}
	storeBound := false
	if llm.KeepsPrefix(ad, ref.Model) {
		// what an append-only provider needs to keep its requests'
		// start as it was (see llm.PrefixKeeper)
		req.SystemParts = systemParts(secs, section, req.System)
		base := sessionStore{ss: ss, agent: a.ID()}
		storeBound = base.hasState()
		req.Store = &trackingStore{
			base: base,
			onSave: func() {
				l.sent.markNotReusable(a.ID(), ss.ID())
			},
		}
	}
	snapshot := req
	snapshot.System = publicSystem
	// The discovery index is part of the plan, not a middleware
	// addition. Do not record it a second time in sent.json.
	if section != "" {
		secs = append(secs, prompt.Section{Name: "tool-search", Text: section})
	}
	reusable := publicSystem == req.System && len(req.NativeTools) == 0 && !storeBound && in.Remote == "" && in.LocalAgent == "" && req.System == JoinSections(secs)
	l.recordWith(a, ss, snapshot, secs, plannedTools, reusable)
	// Materialize transient reminders onto the outgoing request's tail message
	// without mutating System, sent.json, or the persisted session log.
	if len(req.Reminders) > 0 {
		req.Messages = llm.ApplyReminders(req.Messages, req.Reminders)
		req.Reminders = nil
	}
	return preparedStep{req: req, est: est, win: win}, false, nil
}
