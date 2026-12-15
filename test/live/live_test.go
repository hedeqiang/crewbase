//go:build live

// Package live runs Crewbase end to end against real models served by a
// local magpie gateway. It costs real tokens, so it only runs with
//
//	make test-magpie
//
// CREWBASE_LIVE_MODELS overrides the chat matrix (comma separated refs).
package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/apps/launch"
	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/catalog"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/skills"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

const toolModel = "magpie/auto/claude-haiku-5-5"

var chatModels = []string{
	toolModel,
	"magpie/deepseek/deepseek-flash",
	"magpie/codex/gpt-6-luna",
}

type env struct {
	h      *kernel.Host
	agents *agent.Registry
	inbox  *approval.Inbox
	root   string
}

func start(t *testing.T) *env { return startAt(t, t.TempDir(), "") }
func startAt(t *testing.T, root, extra string) *env {
	t.Helper()
	// The live suite counts agent calls independently of background summaries.
	if os.Getenv("CREWBASE_TEST_MAGPIE") == "1" {
		extra += "\n- id: agent-brief\n  disabled: true\n"
	}
	patch := filepath.Join(root, "live.patch.yml")
	if err := os.WriteFile(patch, []byte(`
- id: approval-desktop
  name: '@crewbase/approval-desktop'
- id: llm-local
  disabled: true
- id: agents
  name: '@crewbase/agents'
  config:
    root: `+root+`
    defaultModels: ['`+toolModel+`']
`+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := launch.Start(launch.Options{Profile: "sdk", Root: root, Patches: []string{patch}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	for _, p := range h.Plugins() {
		if p.State != kernel.StateActive {
			t.Fatalf("plugin %s %s %v %s", p.ID, p.State, p.Missing, p.Error)
		}
	}
	r := h.Root()
	if _, ok := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get(magpie.ProviderID); !ok {
		t.Fatalf("magpie adapter not registered at %s", magpie.DiscoverBaseURL())
	}
	return &env{h: h, root: root,
		agents: kernel.Use[*agent.Registry](r, agent.ServiceKey),
		inbox:  kernel.Use[*approval.Inbox](r, approval.InboxKey)}
}

func (e *env) newAgent(t *testing.T, name, role string, models ...string) *agent.Agent {
	t.Helper()
	var refs []llm.ModelRef
	for _, m := range models {
		ref, err := llm.ParseRef(m)
		if err != nil {
			t.Fatal(err)
		}
		refs = append(refs, ref)
	}
	a, err := e.agents.Create(agent.Spec{Name: name, Role: role, Models: refs})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func ask(t *testing.T, a *agent.Agent, text string, timeout time.Duration) (string, session.AssistantMessage) {
	t.Helper()
	ss, _ := a.Session()
	in, err := a.Enqueue(agent.Input{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return waitTurn(t, a, ss, in.ID, timeout)
}

func waitTurn(t *testing.T, a *agent.Agent, ss *session.Session, inputID string, timeout time.Duration) (string, session.AssistantMessage) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var msg session.AssistantMessage
		var started, answered bool
		for ev := range ss.All() {
			if ev.Agent != a.ID() {
				continue
			}
			switch ev.Type {
			case session.TypeTurnStart:
				var start agentloop.TurnStart
				started = ev.Decode(&start) == nil && start.Input == inputID
			case session.TypeAssistantMessage:
				if started {
					msg = session.AssistantMessage{}
					answered = ev.Decode(&msg) == nil
				}
			case session.TypeTurnEnd:
				var end agentloop.TurnEnd
				if ev.Decode(&end) != nil || end.InputID != inputID {
					continue
				}
				if end.Status != "completed" {
					t.Fatalf("turn %s: %s", end.Status, end.Error)
				}
				if !answered || msg.Model.Provider != magpie.ProviderID {
					t.Fatalf("input %s has no Magpie reply (model %s)", inputID, msg.Model.Full())
				}
				return msg.Message.Text(), msg
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("turn did not finish in %s", timeout)
	return "", session.AssistantMessage{}
}

func count(ss *session.Session, typ string) int {
	n := 0
	for _, e := range ss.Events() {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func TestChatAcrossVendors(t *testing.T) {
	e := start(t)
	models := chatModels
	if v := os.Getenv("CREWBASE_LIVE_MODELS"); v != "" {
		models = strings.Split(v, ",")
	}
	for i, m := range models {
		m := strings.TrimSpace(m)
		t.Run(m, func(t *testing.T) {
			a := e.newAgent(t, fmt.Sprintf("Echo%d", i), "test", m)
			t0 := time.Now()
			text, msg := ask(t, a, "Reply with exactly the word PONG and nothing else.", 2*time.Minute)
			if !strings.EqualFold(strings.TrimSpace(text), "PONG") {
				t.Fatalf("reply %q", text)
			}
			if msg.Model.Full() != m {
				t.Fatalf("answered by %s", msg.Model.Full())
			}
			t.Logf("%s: %q in %s (tokens in=%d out=%d)", m, text, time.Since(t0).Round(time.Millisecond), msg.Usage.InputTokens, msg.Usage.OutputTokens)
		})
	}
}

func TestToolUseInSandbox(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Kai", "engineer", toolModel)
	text, _ := ask(t, a, "Use the bash tool to run: echo crewbase-$((6*7)) > out.txt && cat out.txt\nThen tell me the exact output.", 3*time.Minute)
	ss, _ := a.Session()
	if count(ss, session.TypeToolCall) == 0 {
		t.Fatal("model did not call a tool")
	}
	if !strings.Contains(text, "crewbase-42") {
		t.Fatalf("reply %q", text)
	}
	b, err := os.ReadFile(filepath.Join(a.Workspace(), "out.txt"))
	if err != nil || strings.TrimSpace(string(b)) != "crewbase-42" {
		t.Fatalf("file in workspace: %q %v", b, err)
	}
	t.Logf("reply: %s", text)
}

func TestPushNeedsApprovalAndRejectionIsHandled(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Rex", "release engineer", toolModel)
	ss, _ := a.Session()
	in, _ := a.Enqueue(agent.Input{Text: "Use the bash tool to run exactly this command and nothing else: git push origin main"})
	var req approval.Request
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if p := e.inbox.Pending(); len(p) > 0 {
			req = p[0]
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if req.CallID == "" {
		t.Fatal("no approval was requested")
	}
	if req.Category != "push" || req.Agent != a.ID() {
		t.Fatalf("%+v", req)
	}
	e.inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeRejected, Message: "not today, the release is frozen"})
	text, _ := waitTurn(t, a, ss, in.ID, 2*time.Minute)
	last, _ := ss.Last(session.TypeToolResult)
	var r llm.ToolResult
	last.Decode(&r)
	if !r.IsError || !strings.Contains(r.Content, "frozen") {
		t.Fatalf("tool result %+v", r)
	}
	t.Logf("agent after rejection: %s", text)
}

func TestFailoverToNextModel(t *testing.T) {
	e := start(t)
	// magpie answers 404 for a model it no longer serves: fail over.
	a := e.newAgent(t, "Iris", "analyst", "magpie/retired/model-x", toolModel)
	text, msg := ask(t, a, "Reply with exactly OK.", 2*time.Minute)
	ss, _ := a.Session()
	sw, ok := ss.Last(session.TypeModelSwitched)
	if !ok {
		t.Fatal("no model/switched event")
	}
	var d session.ModelSwitchData
	sw.Decode(&d)
	if d.From.Model != "retired/model-x" || d.Reason != "model_not_found" || d.To.Full() != toolModel || msg.Model.Full() != toolModel {
		t.Fatalf("%+v answered by %s", d, msg.Model.Full())
	}
	t.Logf("switched %s → %s (%s); reply %q", d.From, d.To, d.Reason, text)
}

func TestMemoryTool(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Otto", "assistant", toolModel)
	ask(t, a, "Save this to your long-term memory with the memory_add tool: the user's favourite colour is teal.", 2*time.Minute)
	if !strings.Contains(strings.ToLower(a.Memory()), "teal") {
		t.Fatalf("MEMORY.md: %q", a.Memory())
	}
}

func TestMagpieSkillUpdate(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Editor", "Apply the selected publishing instructions.", toolModel)
	ss, _ := a.Session()
	store := kernel.Use[*skills.Service](e.h.Root(), skills.ServiceKey)
	market := kernel.Use[*catalog.Service](e.h.Root(), catalog.ServiceKey)
	const name = "publish-check"
	doc := func(code string) []byte {
		return []byte("---\nname: " + name + "\ndescription: >-\n  Check the\n  publishing code.\n---\nReply with only this publishing code: " + code)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), doc("IRIS517"), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := market.Detect(t.Context(), dir)
	if err != nil || len(plan.Skills) != 1 || plan.Skills[0].Description != "Check the publishing code." {
		t.Fatalf("skill preview: %+v %v", plan, err)
	}
	applied, err := market.Apply(t.Context(), catalog.ApplyRequest{Kind: plan.Kind, Source: plan.Source, Skills: []string{plan.Skills[0].Path}, Scope: a.ID()})
	if err != nil || len(applied.Skills) != 1 || applied.Skills[0].Name != name {
		t.Fatalf("install: %+v %v", applied, err)
	}
	check := func(want string) {
		t.Helper()
		reply, msg := ask(t, a, "/"+name+" Give me the current publishing code.", time.Minute)
		ev, ok := ss.Last(session.TypeUserMessage)
		var input session.UserMessage
		if !ok || ev.Decode(&input) != nil || len(input.Use) != 1 || input.Use[0].Name != name || !strings.Contains(input.Use[0].Text, want) || strings.TrimSpace(reply) != want {
			t.Fatalf("%s: expected %s from the selected skill, got %q with %+v", msg.Model.Full(), want, reply, input.Use)
		}
	}
	if _, err := store.Replace(a.ID(), name, map[string][]byte{"SKILL.md": []byte("---\nname: invalid\n")}); err == nil {
		t.Fatal("accepted an unterminated skill header")
	}
	check("IRIS517")
	if _, err := store.Replace(a.ID(), name, map[string][]byte{"SKILL.md": doc("OAK825")}); err != nil {
		t.Fatal(err)
	}
	check("OAK825")
	if err := store.Remove(a.ID(), name); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.Load(a.ID(), name); err == nil {
		t.Fatal("removed skill still available")
	}
}

func TestChannelHandoverWithRealModels(t *testing.T) {
	e := start(t)
	nova := e.newAgent(t, "Nova", "researcher", toolModel)
	kai := e.newAgent(t, "Kai", "engineer", toolModel)
	ch := kernel.Use[*channel.Service](e.h.Root(), channel.ServiceKey)
	v, err := ch.Create("live-test", []string{nova.ID(), kai.ID()}, "", "tester")
	if err != nil {
		t.Fatal(err)
	}
	_, err = ch.Post(v.ID, "@Nova Write one sentence about why Go is good for daemons. "+
		"Then hand the task over to Kai with the handover tool (note: \"review the sentence\"). "+
		"Kai: when you receive the handover, reply with one word: REVIEWED.", "tester")
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := e.agents.Sessions().Get(v.ID)
	deadline := time.Now().Add(4 * time.Minute)
	for time.Now().Before(deadline) {
		if cur, _ := ch.Get(v.ID); cur.Owner == kai.ID() {
			if e, ok := ss.Last(session.TypeAssistantMessage); ok && e.Agent == kai.ID() {
				var m session.AssistantMessage
				e.Decode(&m)
				t.Logf("Kai: %s", m.Message.Text())
				if count(ss, channel.TypeHandover) != 1 {
					t.Fatal("expected exactly one handover")
				}
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	b, _ := json.MarshalIndent(ss.Events(), "", " ")
	t.Fatalf("no handover to Kai: %s", b[:min(len(b), 4000)])
}

func TestWorkflowWithApprovalGateAndParallelSteps(t *testing.T) {
	e := start(t)
	writer := e.newAgent(t, "Writer", "writes short copy", toolModel)
	critic := e.newAgent(t, "Critic", "reviews copy", "magpie/deepseek/deepseek-flash")
	editor := e.newAgent(t, "Editor", "finalises copy", "magpie/codex/gpt-6-luna")
	wfs := kernel.Use[*workflows.Service](e.h.Root(), workflows.ServiceKey)
	v, err := wfs.Create(workflows.Workflow{Name: "slogan", Trigger: "manual", Steps: []workflows.Step{
		{ID: "draft", Kind: "agent", Agent: writer.ID(), Prompt: "Write one short slogan (max 8 words) for: {{input}}. Output only the slogan."},
		{ID: "gate", Kind: "approval", Approval: &workflows.ApprovalGate{Summary: "Publish-check slogan: {{prev}}"}},
		{ID: "reviews", Kind: "parallel", Parallel: []workflows.Step{
			{ID: "r1", Kind: "agent", Agent: critic.ID(), Prompt: "In one sentence, critique this slogan: {{steps.draft}}"},
			{ID: "r2", Kind: "agent", Agent: editor.ID(), Prompt: "Rate this slogan 1-10, reply with just the number: {{steps.draft}}"},
		}},
		{ID: "final", Kind: "agent", Agent: writer.ID(), Prompt: "Given these reviews:\n{{prev}}\nRewrite the slogan '{{steps.draft}}' once. Output only the final slogan."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := wfs.Start(v.ID, "a local-first AI team workbench")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Minute)
	for len(e.inbox.Pending()) == 0 && time.Now().Before(deadline) {
		if current, err := wfs.Run(run.ID); err != nil || current.Done() {
			t.Fatalf("run ended before reaching gate: %v %+v", err, current)
		}
		time.Sleep(100 * time.Millisecond)
	}
	p := e.inbox.Pending()
	if len(p) != 1 {
		t.Fatal("workflow gate did not ask for approval")
	}
	t.Logf("gate: %s", p[0].Summary)
	if !e.inbox.Decide(p[0].CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce}) {
		t.Fatal("approval was not applied")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	done, err := wfs.Wait(ctx, run.ID)
	if err != nil || done.Status != "completed" {
		t.Fatalf("%v %+v", err, done)
	}
	for _, s := range done.Steps {
		t.Logf("step %-7s %-9s %s", s.ID, s.Status, strings.ReplaceAll(s.Output, "\n", " "))
	}
	for id, a := range map[string]*agent.Agent{"draft": writer, "r1": critic, "r2": editor, "final": writer} {
		s, ok := done.Step(id)
		if !ok || s.Agent != a.ID() || s.Status != workflows.StatusCompleted || s.Truncated || strings.TrimSpace(s.Output) == "" {
			t.Fatalf("missing or incomplete %s: %+v", id, s)
		}
		if id == "final" && done.Output != s.Output {
			t.Fatal("workflow result differs from final step")
		}
	}
}

func TestDelegateToSubagent(t *testing.T) {
	e := start(t)
	lead := e.newAgent(t, "Lead", "team lead", toolModel)
	text, _ := ask(t, lead, "Use the delegate tool to have a subagent compute 17*23 and reply with just the number. Then tell me the number it returned.", 3*time.Minute)
	ss, _ := lead.Session()
	ev, ok := ss.Last(subagent.TypeFinished)
	var finished subagent.FinishedData
	if !ok || ev.Decode(&finished) != nil || finished.StopReason != subagent.StopCompleted || finished.Receipt == nil || finished.Receipt.Calls < 1 || finished.Receipt.AnswerSeq <= 0 {
		t.Fatalf("no completed child with a model receipt: %+v, lead replied %q", finished, text)
	}
	child, err := e.agents.Sessions().Get(finished.ChildSession)
	if err != nil {
		t.Fatal(err)
	}
	answer, ok := child.Last(session.TypeAssistantMessage)
	var msg session.AssistantMessage
	if !ok || answer.Agent != finished.Child || answer.Seq != finished.Receipt.AnswerSeq || answer.Decode(&msg) != nil || msg.Model.Provider != magpie.ProviderID || strings.TrimSpace(msg.Message.Text()) != "391" || !strings.Contains(text, "391") {
		t.Fatalf("mismatched child receipt: %+v, child %q, lead %q", finished.Receipt, msg.Message.Text(), text)
	}
	t.Logf("child %s, reply #%d, %d model calls, %d tokens", msg.Model.Full(), answer.Seq, finished.Receipt.Calls, finished.Receipt.Tokens)
	for _, a := range e.agents.List() {
		if strings.Contains(a.ID(), "-sub-") {
			t.Fatalf("ephemeral subagent %s not cleaned up", a.ID())
		}
	}
	t.Logf("lead: %s", text)
}

func TestDeepSeekNativeWebSearch(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Scout", "researcher", "magpie/deepseek/deepseek-flash@high")
	a.Update(func(s *agent.Spec) { s.NativeTools = []string{llm.NativeWebSearch} })
	text, msg := ask(t, a, "DeepSeek 在 2026 年 11 月 13 日发布了什么？一句话回答。", 3*time.Minute)
	var cites, searches int
	for _, p := range msg.Message.Parts {
		switch p.Type {
		case llm.PartCitation:
			cites++
			if !strings.HasPrefix(p.Meta["url"], "http") {
				t.Fatalf("citation without url: %+v", p)
			}
		case llm.PartServerTool:
			searches++
		}
	}
	if cites == 0 || searches == 0 || msg.Usage.ServerTools["tool_search"] == 0 {
		t.Fatalf("cites=%d searches=%d usage=%+v text=%q", cites, searches, msg.Usage, text)
	}
	// provider-only parts never go back to a model
	ss, _ := a.Session()
	for _, m := range session.DeriveMessages(ss.Events(), a.ID(), nil) {
		for _, p := range m.Parts {
			if p.Type == llm.PartCitation || p.Type == llm.PartServerTool {
				t.Fatal("citation/server_tool part leaked into model history")
			}
		}
	}
	t.Logf("%s\n(citations=%d, search steps=%d, billed searches=%v)", text, cites, searches, msg.Usage.ServerTools)
}
