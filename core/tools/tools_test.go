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

func TestValidateArgumentsEnhanced(t *testing.T) {
	h, reg, ss := setup(t)
	reg.Register(h.Root(), &tools.Tool{
		Name: "read_sample",
		Params: tools.Schema(map[string]any{
			"path":       tools.Prop("string", "file path"),
			"start_line": tools.Prop("integer", "first line"),
			"ratio":      tools.Prop("number", "sample ratio"),
			"verbose":    tools.Prop("boolean", "verbose output"),
			"tags":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"meta":       map[string]any{"type": "object"},
			"mode":       map[string]any{"type": "string", "enum": []string{"fast", "thorough"}},
		}, "path"),
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("ok"), nil },
	})
	reg.Register(h.Root(), &tools.Tool{
		Name: "open_schema",
		Params: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"known": tools.Prop("string", "known")},
			"additionalProperties": true,
		},
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("open-ok"), nil },
	})
	reg.Register(h.Root(), &tools.Tool{
		Name:    "no_props",
		Params:  map[string]any{"type": "object"},
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("noprops-ok"), nil },
	})
	reg.Register(h.Root(), &tools.Tool{
		Name: "strict_empty",
		Params: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		},
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("strict-empty-ok"), nil },
	})
	reg.Register(h.Root(), &tools.Tool{
		Name:    "empty_props",
		Params:  tools.Schema(map[string]any{}),
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("empty-ok"), nil },
	})

	// Valid call with all types + optional null.
	exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "read_sample", map[string]any{
		"path":       "main.go",
		"start_line": 10,
		"ratio":      0.5,
		"verbose":    true,
		"tags":       []string{"go"},
		"meta":       map[string]any{"k": "v"},
		"mode":       "fast",
	}))
	if exe.Result.IsError || exe.Result.Content != "ok" {
		t.Fatalf("valid call failed: %+v", exe.Result)
	}

	// Optional null is tolerated.
	exe = reg.Run(t.Context(), h.Root(), call(ss, "a", "read_sample", map[string]any{
		"path": "main.go", "start_line": nil, "mode": nil,
	}))
	if exe.Result.IsError || exe.Result.Content != "ok" {
		t.Fatalf("optional null should succeed: %+v", exe.Result)
	}

	// Unknown parameter lists valid parameters.
	exe = reg.Run(t.Context(), h.Root(), call(ss, "a", "read_sample", map[string]any{
		"path": "main.go", "file_path": "typo.go",
	}))
	if !exe.Result.IsError || !strings.Contains(exe.Result.Content, `unknown parameter "file_path"`) || !strings.Contains(exe.Result.Content, "valid parameters:") || !strings.Contains(exe.Result.Content, "path") {
		t.Fatalf("expected unknown parameter hint, got: %+v", exe.Result)
	}

	// Tool with empty properties and additionalProperties:false rejects unknown args;
	// plain empty properties (e.g. schemaless MCP tools) allows args.
	exe = reg.Run(t.Context(), h.Root(), call(ss, "a", "strict_empty", map[string]any{"extra": 1}))
	if !exe.Result.IsError || !strings.Contains(exe.Result.Content, "takes no parameters") {
		t.Fatalf("expected takes no parameters error, got: %+v", exe.Result)
	}
	if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "empty_props", map[string]any{"extra": 1})); exe.Result.IsError || exe.Result.Content != "empty-ok" {
		t.Fatalf("plain empty properties should allow extras: %+v", exe.Result)
	}

	// additionalProperties: true and missing properties both allow unknown params.
	if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "open_schema", map[string]any{"extra": "allowed"})); exe.Result.IsError || exe.Result.Content != "open-ok" {
		t.Fatalf("additionalProperties:true should allow extras: %+v", exe.Result)
	}
	if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "no_props", map[string]any{"anything": 123})); exe.Result.IsError || exe.Result.Content != "noprops-ok" {
		t.Fatalf("missing properties should allow extras: %+v", exe.Result)
	}

	// Type checks.
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"string", map[string]any{"path": 123}, `parameter "path" must be string`},
		{"integer-string", map[string]any{"path": "a", "start_line": "10"}, `parameter "start_line" must be integer`},
		{"integer-float", map[string]any{"path": "a", "start_line": 1.5}, `parameter "start_line" must be integer`},
		{"number-string", map[string]any{"path": "a", "ratio": "0.5"}, `parameter "ratio" must be number`},
		{"boolean-string", map[string]any{"path": "a", "verbose": "true"}, `parameter "verbose" must be boolean`},
		{"array-object", map[string]any{"path": "a", "tags": map[string]any{}}, `parameter "tags" must be array`},
		{"object-array", map[string]any{"path": "a", "meta": []string{"x"}}, `parameter "meta" must be object`},
		{"enum", map[string]any{"path": "a", "mode": "turbo"}, `mode must be one of: fast, thorough`},
		{"required-null", map[string]any{"path": nil}, `missing required: path`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "read_sample", tc.args))
			if !exe.Result.IsError || !strings.Contains(exe.Result.Content, tc.want) {
				t.Fatalf("case %s: want %q, got %+v", tc.name, tc.want, exe.Result)
			}
		})
	}
}

func TestValidateEnumUncomparableTypesAndMCPCombinators(t *testing.T) {
	h, reg, ss := setup(t)
	// 1. Array / object enum values must not panic (previously used ==).
	reg.Register(h.Root(), &tools.Tool{
		Name: "complex_enum",
		Params: tools.Schema(map[string]any{
			"pair": map[string]any{
				"type": "array",
				"enum": []any{[]any{"a", "b"}, []any{"c", "d"}},
			},
			"filter": map[string]any{
				"type": "object",
				"enum": []any{map[string]any{"kind": "exact"}, map[string]any{"kind": "prefix"}},
			},
		}),
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("enum-ok"), nil },
	})

	if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "complex_enum", map[string]any{
		"pair":   []any{"a", "b"},
		"filter": map[string]any{"kind": "exact"},
	})); exe.Result.IsError || exe.Result.Content != "enum-ok" {
		t.Fatalf("valid array/object enum failed: %+v", exe.Result)
	}
	if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "complex_enum", map[string]any{
		"pair": []any{"x", "y"},
	})); !exe.Result.IsError || !strings.Contains(exe.Result.Content, "pair must be one of:") {
		t.Fatalf("invalid array enum should error cleanly without panic: %+v", exe.Result)
	}
	if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "complex_enum", map[string]any{
		"filter": map[string]any{"kind": "regex"},
	})); !exe.Result.IsError || !strings.Contains(exe.Result.Content, "filter must be one of:") {
		t.Fatalf("invalid object enum should error cleanly without panic: %+v", exe.Result)
	}

	// 2. FastMCP / Pydantic v2 / Zod nullable required field using anyOf / oneOf.
	reg.Register(h.Root(), &tools.Tool{
		Name: "fastmcp_nullable",
		Params: tools.Schema(map[string]any{
			"cursor": map[string]any{
				"anyOf": []any{
					map[string]any{"type": "string"},
					map[string]any{"type": "null"},
				},
			},
			"tag": map[string]any{
				"oneOf": []any{
					map[string]any{"type": "string"},
					map[string]any{"type": "null"},
				},
			},
		}, "cursor", "tag"),
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("nullable-ok"), nil },
	})
	if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", "fastmcp_nullable", map[string]any{
		"cursor": nil,
		"tag":    nil,
	})); exe.Result.IsError || exe.Result.Content != "nullable-ok" {
		t.Fatalf("FastMCP nullable required anyOf/oneOf should accept null: %+v", exe.Result)
	}

	// 3. Top-level oneOf / anyOf / allOf / patternProperties allow extra keys.
	for _, combinator := range []string{"oneOf", "anyOf", "allOf", "patternProperties"} {
		name := "mcp_" + combinator
		params := map[string]any{
			"type":       "object",
			"properties": map[string]any{"common": tools.Prop("string", "common")},
			combinator:   []any{map[string]any{"properties": map[string]any{"branch_arg": tools.Prop("string", "branch")}}},
		}
		if combinator == "patternProperties" {
			params[combinator] = map[string]any{"^x-": map[string]any{"type": "string"}}
		}
		reg.Register(h.Root(), &tools.Tool{
			Name:    name,
			Params:  params,
			Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text(combinator + "-ok"), nil },
		})
		if exe := reg.Run(t.Context(), h.Root(), call(ss, "a", name, map[string]any{
			"common":     "ok",
			"branch_arg": "value",
		})); exe.Result.IsError || exe.Result.Content != combinator+"-ok" {
			t.Fatalf("%s combinator should allow extra top-level keys: %+v", combinator, exe.Result)
		}
	}
}

func TestValidateParamsTrack2EdgeCases(t *testing.T) {
	h, reg, ss := setup(t)

	// 1. Call.Decode handles whitespace-only and null arguments identically to validateParams.
	var dst struct{ X string }
	if err := (tools.Call{Args: []byte("   \t\n ")}).Decode(&dst); err != nil {
		t.Fatalf("whitespace Call.Decode failed: %v", err)
	}
	if err := (tools.Call{Args: []byte(" null ")}).Decode(&dst); err != nil {
		t.Fatalf("null Call.Decode failed: %v", err)
	}

	// 2. UseNumber exact integer/enum checks, null enum/const, anyOf non-null type checking.
	reg.Register(h.Root(), &tools.Tool{
		Name: "strict_types",
		Params: tools.Schema(map[string]any{
			"big_int":     tools.Prop("integer", "big integer"),
			"big_enum":    map[string]any{"type": "integer", "enum": []int64{9007199254740992}},
			"flag_enum":   map[string]any{"type": "boolean", "enum": []bool{true}},
			"null_enum":   map[string]any{"enum": []any{nil, "auto"}},
			"null_const":  map[string]any{"const": nil},
			"nullable_id": map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}}},
		}, "null_enum", "null_const"),
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("ok"), nil },
	})
	runRaw := func(name, raw string) tools.Execution {
		return reg.Run(t.Context(), h.Root(), tools.Call{ID: "c", Name: name, Agent: "a", Session: ss, Args: []byte(raw)})
	}
	// Valid null for enum:[null,"auto"] and const:null, and valid string for anyOf.
	if exe := runRaw("strict_types", `{"null_enum":null,"null_const":null,"nullable_id":"abc","big_enum":9007199254740992,"flag_enum":true}`); exe.Result.IsError {
		t.Fatalf("valid payload rejected: %+v", exe.Result)
	}
	// Large fractional number must NOT pass "integer" via float64 rounding.
	if exe := runRaw("strict_types", `{"null_enum":null,"null_const":null,"big_int":10000000000000000.5}`); !exe.Result.IsError {
		t.Fatalf("large fractional value should fail integer check: %+v", exe.Result)
	}
	// Large 64-bit integer must NOT collide with neighbor in enum.
	if exe := runRaw("strict_types", `{"null_enum":null,"null_const":null,"big_enum":9007199254740993}`); !exe.Result.IsError {
		t.Fatalf("adjacent 64-bit int should not match enum: %+v", exe.Result)
	}
	// Non-null wrong type on anyOf:[string,null] must be rejected.
	if exe := runRaw("strict_types", `{"null_enum":null,"null_const":null,"nullable_id":123}`); !exe.Result.IsError {
		t.Fatalf("integer should fail anyOf[string,null]: %+v", exe.Result)
	}

	// 3. SSH bash validates against sshBashParams() (rejects background/secrets/fractional timeout_seconds).
	h.Root().MustProvide(tools.SSHKey, sshStub{})
	reg.Register(h.Root(), &tools.Tool{
		Name: "bash",
		Params: tools.Schema(map[string]any{
			"command":         tools.Prop("string", "cmd"),
			"background":      tools.Prop("boolean", "bg"),
			"secrets":         map[string]any{"type": "array"},
			"timeout_seconds": tools.Prop("number", "timeout"),
		}, "command"),
		Execute: func(context.Context, tools.Call) (tools.Result, error) { return tools.Text("local"), nil },
	})
	runSSH := func(raw string) tools.Execution {
		return reg.Run(t.Context(), h.Root(), tools.Call{ID: "c", Name: "bash", Agent: "a", Session: ss, Remote: "live", Mode: "host", Args: []byte(raw)})
	}
	if exe := runSSH(`{"command":"ls","timeout_seconds":10}`); exe.Result.IsError || exe.Result.Content != "remote" {
		t.Fatalf("valid SSH bash call failed: %+v", exe.Result)
	}
	for _, bad := range []string{
		`{"command":"ls","background":true}`,
		`{"command":"ls","secrets":["x"]}`,
		`{"command":"ls","timeout_seconds":1.5}`,
	} {
		if exe := runSSH(bad); !exe.Result.IsError {
			t.Fatalf("SSH bash should reject %s, got %+v", bad, exe.Result)
		}
	}
}
