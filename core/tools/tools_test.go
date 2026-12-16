package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// greet-tool and tool-logger: the Phase 0 equivalent of Harness tutorial ch.7.
var greetTool = kernel.Spec{
	Name:   "greet-tool",
	Inject: []string{"tools"},
	Apply: func(ctx *kernel.Context) error {
		reg := kernel.Use[*tools.Registry](ctx, "tools")
		reg.Register(ctx, &tools.Tool{
			Name:        "greet",
			Description: "Greet the named person.",
			Params:      tools.Schema(map[string]any{"name": tools.Prop("string", "who")}, "name"),
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				return tools.Text("Hello, " + call.String("name") + "!"), nil
			},
		})
		return nil
	},
}

func setup(t *testing.T) (*kernel.Host, *tools.Registry, *session.Session) {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, s := range []kernel.Spec{session.Plugin, tools.Plugin, approval.Plugin, approval.DesktopPlugin} {
		if _, err := h.Load(s, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	ss, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	return h, kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey), ss
}

func call(ss *session.Session, agent, name string, args any) tools.Call {
	b, _ := json.Marshal(args)
	return tools.Call{ID: session.NewID("call"), Name: name, Args: b, Agent: agent, Session: ss}
}

func TestGreetAndLogger(t *testing.T) {
	h, reg, ss := setup(t)
	var logged []string
	h.Load(kernel.Spec{Name: "tool-logger", Inject: []string{"tools"}, Apply: func(ctx *kernel.Context) error {
		tools.OnResult.Listen(ctx, func(e tools.Execution) { logged = append(logged, e.Call.Name+":"+e.Result.Content) })
		return nil
	}}, kernel.LoadOptions{})
	h.Load(greetTool, kernel.LoadOptions{})

	exe := reg.Run(context.Background(), h.Root(), call(ss, "", "greet", map[string]string{"name": "Ada"}))
	if exe.Result.Content != "Hello, Ada!" || len(logged) != 1 {
		t.Fatalf("%+v %v", exe, logged)
	}
	// logged first, then result
	evs := ss.Events()
	if evs[len(evs)-2].Type != session.TypeToolCall || evs[len(evs)-1].Type != session.TypeToolResult {
		t.Fatalf("log order: %v", evs)
	}
	// missing arg
	exe = reg.Run(context.Background(), h.Root(), call(ss, "", "greet", map[string]string{}))
	if !exe.Result.IsError || !strings.Contains(exe.Result.Content, "missing required: name") {
		t.Fatal(exe.Result)
	}
	// unloading the plugin removes the tool
	h.Unload("greet-tool")
	exe = reg.Run(context.Background(), h.Root(), call(ss, "", "greet", map[string]string{"name": "x"}))
	if !strings.Contains(exe.Result.Content, "unknown tool") {
		t.Fatal(exe.Result)
	}
}

func TestShadowingAndRestriction(t *testing.T) {
	h, reg, ss := setup(t)
	h.Load(greetTool, kernel.LoadOptions{})
	agentCtx := h.Root().Fork("kai")
	reg.Register(agentCtx, &tools.Tool{Name: "greet", Execute: func(context.Context, tools.Call) (tools.Result, error) {
		return tools.Text("yo"), nil
	}})
	if r := reg.Run(context.Background(), h.Root(), call(ss, "kai", "greet", map[string]string{"name": "a"})); r.Result.Content != "yo" {
		t.Fatal("agent tool should shadow global", r.Result)
	}
	if r := reg.Run(context.Background(), h.Root(), call(ss, "nova", "greet", map[string]string{"name": "a"})); r.Result.Content != "Hello, a!" {
		t.Fatal("other agents see global", r.Result)
	}
	reg.Restrict(agentCtx, func(name string) bool { return name != "greet" })
	if len(reg.Schemas("kai")) != 0 {
		t.Fatal("restricted tool must not appear in schemas")
	}
	if r := reg.Run(context.Background(), h.Root(), call(ss, "kai", "greet", nil)); !strings.Contains(r.Result.Content, "unknown tool") {
		t.Fatal("restricted tool indistinguishable from absent", r.Result)
	}
	agentCtx.Dispose()
	if len(reg.Schemas("kai")) != 1 {
		t.Fatal("agent registrations removed on dispose")
	}
}

func askAll(h *kernel.Host) {
	h.Load(kernel.Spec{Name: "ask-all", Apply: func(c *kernel.Context) error {
		tools.PreExecute.Use(c, func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
			d.RequireApproval("test rule")
			return next(ctx, d)
		})
		return nil
	}}, kernel.LoadOptions{})
}

func TestApprovalSuspendAndResume(t *testing.T) {
	h, reg, ss := setup(t)
	h.Load(greetTool, kernel.LoadOptions{})
	askAll(h)
	inbox := kernel.Use[*approval.Inbox](h.Root(), approval.InboxKey)

	var remembered []tools.Remembered
	tools.OnRemember.Listen(h.Root(), func(r tools.Remembered) { remembered = append(remembered, r) })

	done := make(chan tools.Execution)
	c := call(ss, "kai", "greet", map[string]string{"name": "Bo"})
	go func() { done <- reg.Run(context.Background(), h.Root(), c) }()
	waitPending(t, inbox, 1)
	if !inbox.Decide(c.ID, approval.Decision{Outcome: approval.OutcomeAllowedOnce, Remember: true}) {
		t.Fatal("decide")
	}
	exe := <-done
	if exe.Result.Content != "Hello, Bo!" || exe.Outcome != approval.OutcomeAllowedOnce || len(remembered) != 1 {
		t.Fatalf("%+v %v", exe, remembered)
	}
	if _, ok := ss.Last(session.TypeApprovalAsked); !ok {
		t.Fatal("approval/asked not logged")
	}

	// rejection
	c = call(ss, "kai", "greet", map[string]string{"name": "Bo"})
	go func() { done <- reg.Run(context.Background(), h.Root(), c) }()
	waitPending(t, inbox, 1)
	inbox.Decide(c.ID, approval.Decision{Outcome: approval.OutcomeRejected, Message: "not now"})
	if exe = <-done; !exe.Denied || !strings.Contains(exe.Result.Content, "not now") {
		t.Fatal(exe.Result)
	}

	// cancellation of the tool call cancels the approval
	ctx, cancel := context.WithCancel(context.Background())
	c = call(ss, "kai", "greet", map[string]string{"name": "Bo"})
	go func() { done <- reg.Run(ctx, h.Root(), c) }()
	waitPending(t, inbox, 1)
	cancel()
	if exe = <-done; exe.Outcome != approval.OutcomeCancelled {
		t.Fatal(exe.Outcome, exe.Result)
	}
}

func TestFailClosed(t *testing.T) {
	h, reg, ss := setup(t)
	h.Load(greetTool, kernel.LoadOptions{})
	askAll(h)

	// no responder → unavailable
	h.Unload("@crewbase/approval-desktop")
	exe := reg.Run(context.Background(), h.Root(), call(ss, "kai", "greet", map[string]string{"name": "x"}))
	if exe.Outcome != approval.OutcomeUnavailable || !exe.Denied {
		t.Fatal(exe)
	}
	h.Load(approval.DesktopPlugin, kernel.LoadOptions{})

	// policy never is enforced before dispatch
	ss.Append(session.TypeApprovalPolicy, "", approval.PolicyData{Policy: approval.PolicyNever})
	exe = reg.Run(context.Background(), h.Root(), call(ss, "kai", "greet", map[string]string{"name": "x"}))
	if exe.Outcome != approval.OutcomeRejected {
		t.Fatal(exe)
	}
	ss.Append(session.TypeApprovalPolicy, "", approval.PolicyData{Policy: approval.PolicyAsk})

	// audit write failure → approval fails
	svc := kernel.Use[*approval.Service](h.Root(), approval.ServiceKey)
	ss.SetFailAppend(errors.New("disk full"))
	d := svc.Ask(context.Background(), ss, approval.Request{CallID: "x"})
	ss.SetFailAppend(nil)
	if d.Outcome != approval.OutcomeUnavailable {
		t.Fatal(d)
	}
}

func TestGuardCannotBeOverridden(t *testing.T) {
	h, reg, ss := setup(t)
	h.Load(greetTool, kernel.LoadOptions{})
	h.Load(kernel.Spec{Name: "guard", Apply: func(c *kernel.Context) error {
		tools.Guard.Listen(c, func(_ context.Context, d *tools.Decision) (string, bool) {
			return "path outside workspace", true
		})
		return nil
	}}, kernel.LoadOptions{})
	exe := reg.Run(context.Background(), h.Root(), call(ss, "", "greet", map[string]string{"name": "x"}))
	if !exe.Denied || !strings.Contains(exe.Result.Content, "outside workspace") {
		t.Fatal(exe.Result)
	}
}

func TestPostExecuteRedaction(t *testing.T) {
	h, reg, ss := setup(t)
	h.Load(greetTool, kernel.LoadOptions{})
	h.Load(kernel.Spec{Name: "redact", Apply: func(c *kernel.Context) error {
		tools.PostExecute.Use(c, func(ctx context.Context, e tools.Execution, next kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			r, err := next(ctx, e)
			r.Content = strings.ReplaceAll(r.Content, "Secret", "[redacted]")
			return r, err
		})
		return nil
	}}, kernel.LoadOptions{})
	reg.Run(context.Background(), h.Root(), call(ss, "", "greet", map[string]string{"name": "Secret"}))
	last, _ := ss.Last(session.TypeToolResult)
	if strings.Contains(string(last.Data), "Secret") {
		t.Fatal("secret reached the log", string(last.Data))
	}
}

func waitPending(t *testing.T, in *approval.Inbox, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(in.Pending()) == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("pending=%d want %d", len(in.Pending()), n)
}

func TestFailClosedWithoutPolicyAndOnPostExecuteError(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	h.Load(session.Plugin, kernel.LoadOptions{})
	h.Load(tools.Plugin, kernel.LoadOptions{Config: map[string]any{"requirePolicy": "rules"}})
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	ss, _ := kernel.Use[*session.Store](h.Root(), session.ServiceKey).Create(session.Meta{})
	reg.Register(h.Root(), &tools.Tool{Name: "rm", Category: tools.CategoryDelete,
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("deleted"), nil }})
	reg.Register(h.Root(), &tools.Tool{Name: "cat", Category: tools.CategoryRead,
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("secret-ish"), nil }})
	if exe := reg.Run(context.Background(), h.Root(), call(ss, "", "rm", nil)); !exe.Denied {
		t.Fatal("must deny when policy engine is missing", exe.Result)
	}
	if exe := reg.Run(context.Background(), h.Root(), call(ss, "", "cat", nil)); exe.Denied {
		t.Fatal("read tools still run", exe.Result)
	}
	h.Load(kernel.Spec{Name: "broken-post", Apply: func(c *kernel.Context) error {
		tools.PostExecute.Use(c, func(context.Context, tools.Execution, kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			return tools.Result{}, errors.New("boom")
		})
		return nil
	}}, kernel.LoadOptions{})
	exe := reg.Run(context.Background(), h.Root(), call(ss, "", "cat", nil))
	if strings.Contains(exe.Result.Content, "secret-ish") {
		t.Fatal("raw result leaked after post-execute failure")
	}
}

func TestSessionKindScopedTool(t *testing.T) {
	h, reg, ss := setup(t) // ss is an "agent" session
	reg.Register(h.Root(), &tools.Tool{Name: "handover", SessionKinds: []string{"channel"},
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("ok"), nil }})
	for _, s := range reg.SchemasFor("", "agent") {
		if s.Name == "handover" {
			t.Fatal("channel-only tool offered in an agent session")
		}
	}
	if len(reg.SchemasFor("", "channel")) != 1 {
		t.Fatal("channel tool missing in channel session")
	}
	if exe := reg.Run(context.Background(), h.Root(), call(ss, "", "handover", nil)); !strings.Contains(exe.Result.Content, "unknown tool") {
		t.Fatal(exe.Result)
	}
}

// Progress lands in the call's session as tool/progress, cut to 500
// characters (whole runes); outside a session it does nothing.
func TestProgress(t *testing.T) {
	_, _, ss := setup(t)
	c := call(ss, "a1", "slow", nil)
	tools.Progress(c, "第 1 步")
	tools.Progress(c, strings.Repeat("长", 600))
	tools.Progress(tools.Call{ID: "x"}, "nowhere")
	var got []tools.ProgressData
	for _, ev := range ss.Events() {
		if ev.Type == session.TypeToolProgress {
			var d tools.ProgressData
			if err := ev.Decode(&d); err != nil {
				t.Fatal(err)
			}
			got = append(got, d)
		}
	}
	if len(got) != 2 || got[0].CallID != c.ID || got[0].Text != "第 1 步" || []rune(got[1].Text)[499] != '长' || !strings.HasSuffix(got[1].Text, "…") || len([]rune(got[1].Text)) != 501 {
		t.Fatalf("%+v", got)
	}
}

func TestClassifyPanicRecoveredAndNilSettersSafe(t *testing.T) {
	h, reg, ss := setup(t)
	reg.SetGate(nil)
	reg.SetTeamOf(nil)
	reg.Register(h.Root(), &tools.Tool{
		Name:     "panicky",
		Category: tools.CategoryRead,
		Classify: func(tools.Call) (string, string) { panic("classify boom") },
		Execute:  func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("ok"), nil },
	})
	exe := reg.Run(context.Background(), h.Root(), call(ss, "a1", "panicky", map[string]string{"x": "1"}))
	if exe.Result.IsError || exe.Result.Content != "ok" {
		t.Fatalf("expected panic in Classify to recover cleanly, got %+v", exe)
	}
}

func TestPostExecuteRunsOnCancelledCtxAndSkipsResultOnCallAppendFailure(t *testing.T) {
	h, reg, ss := setup(t)
	h.Load(greetTool, kernel.LoadOptions{})

	var postSawAliveCtx bool
	h.Load(kernel.Spec{Name: "redact-on-cancel", Apply: func(c *kernel.Context) error {
		tools.PostExecute.Use(c, func(ctx context.Context, e tools.Execution, next kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			postSawAliveCtx = ctx.Err() == nil
			r, err := next(ctx, e)
			r.Content = strings.ReplaceAll(r.Content, "Secret", "[redacted]")
			return r, err
		})
		return nil
	}}, kernel.LoadOptions{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	exe := reg.Run(ctx, h.Root(), call(ss, "a1", "greet", map[string]string{"name": "Secret"}))
	if !postSawAliveCtx {
		t.Fatal("PostExecute received already-cancelled ctx")
	}
	if strings.Contains(exe.Result.Content, "Secret") {
		t.Fatalf("Secret leaked after cancel: %q", exe.Result.Content)
	}

	// If TypeToolCall append fails, TypeToolResult must NOT be appended.
	before := len(ss.Events())
	ss.SetFailAppend(errors.New("disk full"))
	exe = reg.Run(context.Background(), h.Root(), call(ss, "a1", "greet", map[string]string{"name": "x"}))
	ss.SetFailAppend(nil)
	if !exe.Denied || len(ss.Events()) != before {
		t.Fatalf("expected denied with no new events, got denied=%v events=%d->%d", exe.Denied, before, len(ss.Events()))
	}
}

func TestParkedGrantRechecksScope(t *testing.T) {
	for _, change := range []string{"unchanged", "workspace", "policy", "mode", "full-access", "deleted", "unloaded", "audit", "other input"} {
		t.Run(change, func(t *testing.T) {
			h, reg, ss := setup(t)
			h.Load(greetTool, kernel.LoadOptions{})
			askAll(h)
			inbox := kernel.Use[*approval.Inbox](h.Root(), approval.InboxKey)
			c := call(ss, "kai", "greet", map[string]string{"name": "Al"})
			if change == "other input" {
				c.OriginInput = "first-input"
			}
			first := c.ID
			late := make(chan struct{}, 1)
			tools.ParkedDecided.Listen(h.Root(), func(tools.ParkedDecision) { late <- struct{}{} })
			run := func(c tools.Call) <-chan tools.Execution {
				done := make(chan tools.Execution, 1)
				go func() { done <- reg.Run(t.Context(), h.Root(), c) }()
				return done
			}
			done := run(c)
			waitPending(t, inbox, 1)
			if !reg.Park(c.Agent) || !(<-done).Parked {
				t.Fatal("not parked")
			}
			reg.Unpark(c.Agent)
			if !inbox.Decide(c.ID, approval.Decision{Outcome: approval.OutcomeAllowedOnce}) {
				t.Fatal("not pending")
			}
			select {
			case <-late:
			case <-time.After(time.Second):
				t.Fatal("late decision missing")
			}
			c.ID = session.NewID("retry")
			switch change {
			case "other input":
				c.OriginInput = "another-input"
			case "workspace":
				c.Workspace = "a different directory"
			case "mode":
				c.Mode = "ask"
			case "full-access":
				c.Mode = "host"
			case "policy":
				ss.MustAppend(session.TypeApprovalPolicy, "", approval.PolicyData{Policy: approval.PolicyNever})
			case "deleted":
				if err := ss.UpdateMeta(func(m *session.Meta) { m.Deleted = true }); err != nil {
					t.Fatal(err)
				}
			case "unloaded":
				h.Unload("greet-tool")
				h.Load(greetTool, kernel.LoadOptions{})
			case "audit":
				tools.OnCall.Listen(h.Root(), func(tools.Call) { ss.SetFailAppend(errors.New("disk full")) })
			}
			done = run(c)
			switch change {
			case "workspace", "mode", "unloaded", "other input":
				waitPending(t, inbox, 1)
				inbox.Decide(c.ID, approval.Decision{Outcome: approval.OutcomeRejected})
			}
			select {
			case result := <-done:
				if change == "full-access" {
					ev, _ := ss.Last(session.TypeApprovalDecided)
					var dd approval.DecidedData
					if result.Denied || ev.Decode(&dd) != nil || dd.GrantedByCall != "" || dd.By != approval.ByFullAccess || dd.CallID != c.ID || len(inbox.Pending()) != 0 {
						t.Fatal("must use current mode without consuming old grant", result, dd)
					}
					return
				}
				if change != "unchanged" {
					if !result.Denied {
						t.Fatal(result)
					}
					return
				}
				ev, _ := ss.Last(session.TypeApprovalDecided)
				var dd approval.DecidedData
				if result.Denied || ev.Decode(&dd) != nil || dd.GrantedByCall != first || dd.Session != ss.ID() || dd.CallID != c.ID {
					t.Fatal(result, dd)
				}
			case <-time.After(time.Second):
				t.Fatal("retry stalled")
			}
		})
	}
}

func TestAccessRevokedDuringApproval(t *testing.T) {
	h, reg, ss := setup(t)
	h.Load(greetTool, kernel.LoadOptions{})
	askAll(h)
	inbox := kernel.Use[*approval.Inbox](h.Root(), approval.InboxKey)
	c := call(ss, "kai", "greet", map[string]string{"name": "Al"})
	access := make(chan struct{})
	c.CheckAccess = func() bool {
		select {
		case <-access:
			return false
		default:
			return true
		}
	}
	done := make(chan tools.Execution, 1)
	go func() { done <- reg.Run(t.Context(), h.Root(), c) }()
	waitPending(t, inbox, 1)
	close(access)
	if !inbox.Decide(c.ID, approval.Decision{Outcome: approval.OutcomeAllowedOnce}) {
		t.Fatal("missing approval")
	}
	select {
	case result := <-done:
		if !result.Denied || !result.Result.IsError {
			t.Fatal("ran after revocation", result)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled after approval")
	}
}

type sshStub struct{}

func (sshStub) Target(_, _, id string) (string, string, bool) { return "host", "/src", id == "live" }
func (sshStub) Execute(_ context.Context, c tools.Call) (tools.Result, error) {
	if c.Workspace != "" || len(c.Roots)+len(c.ReadRoots) > 0 {
		return tools.Errorf("local roots leaked"), nil
	}
	return tools.Text("remote"), nil
}

func TestSSHNeverFallsBackToLocal(t *testing.T) {
	h, reg, ss := setup(t)
	for _, name := range []string{"read_file", "edit_file", "bash", "unrelated"} {
		reg.Register(h.Root(), &tools.Tool{Name: name, Description: name, Params: tools.Schema(map[string]any{}), Execute: func(context.Context, tools.Call) (tools.Result, error) {
			t.Fatal("executed local tool")
			return tools.Text("local"), nil
		}})
	}
	invoke := func(name, remote, mode string) tools.Execution {
		c := call(ss, "a", name, map[string]any{})
		c.Remote, c.Mode, c.Workspace, c.Roots = remote, mode, "/local", []string{"/local"}
		return reg.Run(t.Context(), h.Root(), c)
	}
	if !invoke("read_file", "live", "host").Denied {
		t.Fatal("missing executor accepted")
	}
	h.Root().MustProvide(tools.SSHKey, sshStub{})
	if !invoke("read_file", "dead", "host").Denied || !invoke("unrelated", "live", "host").Denied {
		t.Fatal("unbound call accepted")
	}
	for _, name := range []string{"bash", "edit_file"} {
		if !invoke(name, "live", "read-only").Denied {
			t.Fatalf("read-only allowed %s", name)
		}
		if got := invoke(name, "live", "host"); got.Result.Content != "remote" {
			t.Fatal(got)
		}
	}
}
