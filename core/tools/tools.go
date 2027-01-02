// Package tools provides the tool registry and the single execution pipeline
// every tool call goes through:
//
//	tool/call (logged first) → tools/pre-execute (Waterfall: hooks, rules,
//	run mode) → guards (deny-or-abstain) → approval (on ask) → tools/execute
//	(Waterfall around the body) → body → tools/post-execute (Waterfall:
//	redaction, rewrite) → finalize → tools/result (Emit) → tool/result (log)
//
// Tools themselves know nothing about policy, sandboxing or approval.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/scope"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
)

const ServiceKey = "tools"

// Action categories used by the rules engine (docs/06 §3).
const (
	CategoryRead    = "read"    // read files and web pages
	CategoryExec    = "exec"    // run commands (in sandbox)
	CategoryInstall = "install" // install dependencies
	CategoryWrite   = "write"   // write files in the workspace
	CategoryPush    = "push"    // push code, merge PR
	CategoryDelete  = "delete"  // delete files
	CategoryPublish = "publish" // send messages / publish externally
	CategoryPayment = "payment" // external payment
	// CategorySpend is work billed per call that is not a payment (e.g.
	// generating a video): Ask by default, rememberable.
	CategorySpend = "spend"
	CategoryNone  = "none" // pure / internal tools
)

// Call is one tool invocation.
type Call struct {
	// A host-created nested read must still resolve to the same built-in
	// tool. It may not park the parent for a separate approval.
	BatchRead *Tool  `json:"-"`
	ParentID  string `json:"-"`
	// Capture the workspace when an explicitly requested acceptance test exits.
	TestVersion func() string `json:"-"`
	// Non-nil restricts a follow-up to these exact missing checks.
	Recheck []string `json:"-"`
	// Only the host can propagate provenance to a foreground delegation.
	OwnerConfirmed bool             `json:"-"`
	SSHStep        SSHStep          `json:"-"`
	Remote         string           `json:"remote,omitempty"`
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Args           json.RawMessage  `json:"args"`
	Agent          string           `json:"agent"`
	Session        *session.Session `json:"-"`
	// OriginInput prevents an unrelated turn from consuming an IM approval.
	OriginInput string `json:"-"`
	// Thread is the channel topic the calling turn works in (0: none). Work
	// the call leaves running in the background reports back in it.
	Thread      int64       `json:"-"`
	CheckAccess func() bool `json:"-"`
	// Mode is the effective run mode preset for this call (read-only,
	// sandbox, host), carried per call, never fixed on providers.
	Mode string `json:"mode,omitempty"`
	// Workspace is the agent's working directory.
	Workspace string `json:"workspace,omitempty"`
	// Roots are further folders the call may work in like its workspace
	// (agent.Registry.ExtraRoots: e.g. the git worktrees the agent holds).
	Roots []string `json:"roots,omitempty"`
	// ReadRoots may be read but not written (an untrusted worktree).
	ReadRoots []string `json:"readRoots,omitempty"`
	// Offline: the command runs with no network (a policy decided it,
	// e.g. code from an untrusted pull request).
	Offline bool `json:"offline,omitempty"`
}

// Decode unmarshals args into v.
func (c Call) Decode(v any) error {
	trimmed := bytes.TrimSpace(c.Args)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return json.Unmarshal(trimmed, v)
}

// String returns a string argument.
func (c Call) String(key string) string {
	var m map[string]any
	_ = json.Unmarshal(c.Args, &m)
	s, _ := m[key].(string)
	return s
}

// Result is a tool outcome. Content is what the model sees.
type Result struct {
	// FileDigest is host evidence, never a model-provided tool argument.
	FileDigest string `json:"-"`
	Content    string `json:"content"`
	IsError    bool   `json:"isError,omitempty"`
	Data       any    `json:"data,omitempty"`    // structured, for UI cards
	Blocked    bool   `json:"blocked,omitempty"` // sandbox refused at least one operation
	// PersistData opts a compact, non-sensitive UI payload into the session
	// after post-processing. Other tools' Data may contain raw command output.
	PersistData bool `json:"-"`
	// StopTurn ends the agent's turn after this step without another
	// model call (e.g. after handing the task over).
	StopTurn bool `json:"stopTurn,omitempty"`
	// Attachments are workspace images the model should see with this
	// result (references only; see llm.ToolResult.Attachments).
	Attachments []llm.Attachment `json:"attachments,omitempty"`
}

// Text is a success result.
func Text(s string) Result { return Result{Content: s} }

// Errorf is an error result shown to the model.
func Errorf(format string, a ...any) Result {
	return Result{Content: fmt.Sprintf(format, a...), IsError: true}
}

// ProgressData is the data of a tool/progress session event: where a
// running call stands, as a line the person reads on its step until the
// result comes.
type ProgressData struct {
	CallID string `json:"callId"`
	Text   string `json:"text"`
}

// Progress records in the call's session where the running call stands
// (no-op outside a session). Call it when that changes, not on every poll.
func Progress(call Call, text string) {
	if call.Session == nil || call.ID == "" {
		return
	}
	if r := []rune(text); len(r) > 500 {
		text = string(r[:500]) + "…"
	}
	_, _ = call.Session.Append(session.TypeToolProgress, call.Agent, ProgressData{CallID: call.ID, Text: text})
}

// Tool is a model-callable tool.
type Tool struct {
	Name        string
	Description string
	Params      map[string]any // JSON Schema object
	Category    string         // default action category
	// PathArgs names the arguments that are file-system paths, so guards
	// can confine them (relative paths resolve against the workspace).
	PathArgs []string
	// AllowedRoots are directories outside the workspace this tool was
	// explicitly granted (e.g. the folder a filesystem MCP server serves);
	// guards accept paths inside them in confined modes.
	AllowedRoots []string
	// SessionKinds limits the tool to sessions of these kinds (e.g.
	// "channel"); elsewhere it is invisible and indistinguishable from
	// absent. Empty = every session.
	SessionKinds []string
	// ExcludeSessionKinds suppresses both discovery and execution.
	ExcludeSessionKinds []string
	// Teams limits the tool to agents of these teams (e.g. an MCP server a
	// team shares); elsewhere it is invisible. Empty = every agent.
	Teams []string
	// Source is the connector the tool comes from (an MCP server's name, a
	// built-in connector's name such as "gmail"); "" for built-in tools.
	// Agents with a connector list see only the listed sources' tools
	// (connectors.go); tools without a Source are never filtered by it.
	Source string
	// Plugin is the installed plugin package the tool comes from ("" = built
	// in or a connector); its tools are a family named after it.
	Plugin string
	// Unconfined marks tools whose work happens outside Crewbase's sandbox
	// (e.g. a host-trusted MCP server's process): in read-only mode only
	// their read / none categories may run, whatever sandbox is loaded.
	Unconfined bool
	// Native marks a tool the model reaches through a provider's own tool
	// (llm.NativeComputer): it runs through this pipeline like any other,
	// but is not offered as a function schema; adapters declare the
	// provider tool when the request asks for it (Request.NativeTools).
	Native bool
	// OfferTo omits unavailable capabilities from model discovery (e.g.
	// database queries when no source is connected). Never a permission grant:
	// execution must check access again, including for a direct call by name.
	OfferTo func(agentID string) bool
	// Relevant optionally skips an inapplicable core schema in auto mode.
	// This is a prompt hint only. Visibility and execution policy still apply.
	Relevant func(*session.Session) bool
	// Load is the tool's load tier: "" / LoadCore is always offered to the
	// model; LoadDeferred is offered on demand (tool search) once the
	// agent's deferred tools are too many or too large to send every step
	// (see Defer); LoadMeta is offered only when the agent loop asks for
	// it (the tool_search meta-tool itself).
	Load string
	// Group names the family a deferred tool belongs to in the tool index
	// (an MCP server's name, "browser", "computer"); empty = derived from
	// the name (GroupOf).
	Group string
	// Classify optionally derives the category and a human summary from
	// the arguments (e.g. bash: `git push` → push).
	Classify func(call Call) (category, summary string)
	Execute  func(ctx context.Context, call Call) (Result, error)
}

// Schema builds a JSON Schema object.
func Schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// Prop is a schema property helper.
func Prop(typ, desc string) map[string]any { return map[string]any{"type": typ, "description": desc} }

// Verdict of the pre-execute stage.
type Verdict string

const (
	Allow Verdict = "allow"
	Ask   Verdict = "ask"
	Deny  Verdict = "deny"
)

// Decision flows through tools/pre-execute.
type Decision struct {
	// HumanRequired is reserved for an external provider's explicit human check.
	HumanRequired bool `json:"-"`
	// ReviewScope distinguishes dynamic targets with identical arguments.
	ReviewScope string
	// OnApproved handles grants scoped more narrowly than the tool category.
	OnApproved func(remember bool) `json:"-"`
	// Recheck verifies a dynamic target immediately before execution.
	Recheck  func(context.Context) error `json:"-"`
	Call     *Call
	Tool     *Tool
	Category string
	Summary  string
	Verdict  Verdict
	Reason   string
	// Rememberable / ConfirmRemember shape the approval card.
	Rememberable    bool
	ConfirmRemember bool
	// Preview is longer context the card shows on demand (Markdown), e.g.
	// the full source of a script.
	Preview string
}

// DenyWith short-circuit helper: marks the decision denied.
func (d *Decision) DenyWith(reason string) *Decision {
	d.Verdict, d.Reason = Deny, reason
	return d
}

// RequireApproval upgrades allow → ask (never downgrades deny).
func (d *Decision) RequireApproval(reason string) {
	if d.Verdict == Deny {
		return
	}
	d.Verdict, d.Reason = Ask, reason
}

// Execution is the finalized record of one call.
type Execution struct {
	RecordError error `json:"-"`
	Call        Call
	Category    string
	Result      Result
	Denied      bool
	Outcome     approval.Outcome `json:",omitempty"`
	// Parked: the call stopped waiting for its approval (see Park).
	Parked bool `json:",omitempty"`
}

// Remembered is emitted when a person chose "always allow" on an approval
// card; the rules engine turns it into an agent-scoped Allow rule.
type Remembered struct {
	Agent    string
	Category string
	// Confirmed: the person gave the second confirmation (required for
	// categories with ConfirmRemember; the approval service enforces it).
	Confirmed bool
}

var (
	PreExecute  = kernel.NewWaterfall[*Decision, *Decision]("tools/pre-execute")
	Guard       = kernel.NewBail[*Decision, string]("tools/guard")
	ExecuteHook = kernel.NewWaterfall[Call, Result]("tools/execute")
	PostExecute = kernel.NewWaterfall[Execution, Result]("tools/post-execute")
	OnResult    = kernel.NewEmit[Execution]("tools/result")
	OnCall      = kernel.NewEmit[Call]("tools/call")
	OnRemember  = kernel.NewEmit[Remembered]("tools/remembered")
	Changed     = kernel.NewEmit[struct{}]("tools/changed")
)

// Registry is the `tools` service.
type Registry struct {
	host    *kernel.Host
	hostCtx context.Context
	reg     *scope.Registry[*Tool]
	// policy is the service key of the required policy plugin (rules
	// engine). While it is missing, only read/none categories run.
	policy string
	// teamOf resolves an agent's team, for team-scoped tools (set by the
	// agents plugin).
	teamOf atomic.Pointer[func(agent string) string]
	park   parking
	conns  connectorState
	gate   atomic.Pointer[Gate]
	index  atomic.Pointer[Index]
}

// Gate inspects a recorded call before it runs: tool is the resolved tool
// (found=false: unknown or unavailable here). Returning stop=true ends the
// call with res (e.g. a deferred tool the model has not loaded yet).
type Gate func(call Call, tool *Tool, found bool) (res Result, stop bool)

// SetGate installs the call gate (the agent loop's tool-search gate).
func (r *Registry) SetGate(g Gate) {
	if g == nil {
		r.gate.Store(nil)
		return
	}
	r.gate.Store(&g)
}

// SetTeamOf installs the agent → team resolver team-scoped tools need.
func (r *Registry) SetTeamOf(f func(agent string) string) {
	if f == nil {
		r.teamOf.Store(nil)
		return
	}
	r.teamOf.Store(&f)
}

func (r *Registry) inTeam(agent string, t *Tool) bool {
	if len(t.Teams) == 0 {
		return true
	}
	fp := r.teamOf.Load()
	if agent == "" || fp == nil || *fp == nil {
		return false
	}
	return slices.Contains(t.Teams, (*fp)(agent))
}

// visibleTo applies the per-agent filters on top of scoping: the tool's
// teams and the agent's connector list.
func (r *Registry) visibleTo(agent string, t *Tool) bool {
	return r.inTeam(agent, t) && r.connectorAllowed(agent, t)
}

func NewRegistry(h *kernel.Host) *Registry {
	r := &Registry{host: h}
	r.reg = scope.New[*Tool](func() { r.index.Store(nil); Changed.Emit(h, struct{}{}) })
	return r
}

// Register adds a tool in ctx's scope (agent scope shadows global).
func (r *Registry) Register(c *kernel.Context, t *Tool) {
	if t.Category == "" {
		t.Category = CategoryNone
	}
	r.reg.Register(c, t.Name, t)
}

// Restrict filters tools for ctx's scope; multiple restrictions intersect.
func (r *Registry) Restrict(c *kernel.Context, keep scope.Filter) { r.reg.Restrict(c, keep) }

// Get resolves a tool visible to agent.
func (r *Registry) Get(agent, name string) (*Tool, bool) {
	t, ok := r.reg.Get(agent, name)
	if ok && !r.visibleTo(agent, t) {
		return nil, false
	}
	return t, ok
}

// Visible lists tools for agent.
func (r *Registry) Visible(agent string) []*Tool {
	return r.visible(agent, "", false)
}

// Apply scoping and connector restrictions before any session filtering.
func (r *Registry) visible(agent, kind string, offer bool) []*Tool {
	visible := r.reg.Visible(agent)
	var out []*Tool
	for _, n := range visible {
		t := n.Value
		if !r.visibleTo(agent, t) || (offer && (t.Native || !t.AvailableIn(kind) || (t.OfferTo != nil && !t.OfferTo(agent)))) {
			continue
		}
		if out == nil {
			out = make([]*Tool, 0, len(visible))
		}
		out = append(out, t)
	}
	return out
}

// Schemas returns tool schemas for prompt assembly (all session kinds).
func (r *Registry) Schemas(agent string) []llm.ToolSchema { return r.SchemasFor(agent, "") }

// AvailableIn reports whether this tool may be offered or run in kind.
func (t *Tool) AvailableIn(kind string) bool {
	if kind != "" && slices.Contains(t.ExcludeSessionKinds, kind) {
		return false
	}
	return kind == "" || len(t.SessionKinds) == 0 || slices.Contains(t.SessionKinds, kind)
}

// SchemasFor returns the schemas visible to agent in a session of kind.
func (r *Registry) SchemasFor(agent, kind string) []llm.ToolSchema {
	offer := r.Offerable(agent, kind)
	var out []llm.ToolSchema
	for _, t := range offer {
		if t.Load != LoadMeta {
			if out == nil {
				out = make([]llm.ToolSchema, 0, len(offer))
			}
			out = append(out, t.Schema())
		}
	}
	return out
}

// Offerable lists the tools agent may be offered as function schemas in
// a session of kind (not native, available in kind), meta-tools included,
// in registration order.
func (r *Registry) Offerable(agent, kind string) []*Tool {
	return r.visible(agent, kind, true)
}

// Schema is the tool's function schema.
func (t *Tool) Schema() llm.ToolSchema {
	p := t.Params
	if p == nil {
		p = Schema(map[string]any{})
	}
	return llm.ToolSchema{Name: t.Name, Description: t.Description, Parameters: p}
}

// Run executes call through the pipeline and records it in the session.
// It never returns an error: failures become error results the model sees.
func (r *Registry) Run(ctx context.Context, c *kernel.Context, call Call) Execution {
	d := kernel.For(c, call.Agent)
	ss := call.Session
	if ss != nil {
		// Record before executing so a crash leaves a visible open call.
		if _, err := ss.Append(session.TypeToolCall, call.Agent, session.ToolCallData{ParentID: call.ParentID, Call: llm.ToolCall{ID: call.ID, Name: call.Name, Args: call.Args}}); err != nil {
			return r.finish(ctx, d, Execution{Call: call, RecordError: err, Result: Errorf("tool call could not be recorded: %v", err), Denied: true}, false)
		}
	}
	var remote SSHService
	var target string
	if call.Remote != "" {
		remote, _ = kernel.Lookup[SSHService](c, SSHKey)
		if remote == nil || ss == nil || !SSHAllowed(call.Name) {
			return r.finish(ctx, d, Execution{Call: call, Result: Errorf("tool unavailable in SSH workspace"), Denied: true}, true)
		}
		host, dir, ok := remote.Target(call.Agent, ss.ID(), call.Remote)
		if !ok {
			return r.finish(ctx, d, Execution{Call: call, Result: Errorf("SSH workspace disconnected"), Denied: true}, true)
		}
		target = host + " " + dir
		call.Workspace, call.Roots, call.ReadRoots = "", nil, nil
	}
	OnCall.Emit(d, call)

	tool, ok := r.Get(call.Agent, call.Name)
	if ok && ss != nil && !tool.AvailableIn(ss.Meta().Kind) {
		ok = false
	}
	if call.BatchRead != nil && (!ok || call.BatchRead != tool || tool.Category != CategoryRead || call.Remote != "") {
		return r.finish(ctx, d, Execution{Call: call, Result: Errorf("batch read unavailable"), Denied: true}, true)
	}
	if g := r.gate.Load(); g != nil && *g != nil {
		if res, stop := (*g)(call, tool, ok); stop {
			return r.finish(ctx, d, Execution{Call: call, Result: res}, true)
		}
	}
	if !ok {
		return r.finish(ctx, d, Execution{Call: call, Result: Errorf("unknown tool: %s", call.Name)}, true)
	}
	if !tool.Native {
		params := tool.Params
		if remote != nil && call.Name == "bash" {
			params = sshBashValidateParams(tool.Params)
		}
		if err := validateParams(params, call.Args); err != nil {
			return r.finish(ctx, d, Execution{Call: call, Result: Errorf("invalid arguments for %s: %v", call.Name, err)}, true)
		}
	}

	dec := &Decision{Call: &call, Tool: tool, Category: tool.Category, Verdict: Allow, Rememberable: true}
	if tool.Classify != nil {
		cat, sum := r.safeClassify(tool, call)
		if cat != "" {
			dec.Category, dec.Summary = cat, sum
		} else {
			dec.Summary = sum
		}
	}
	if dec.Summary == "" {
		dec.Summary = call.Name + " " + textutil.TruncateRunes(string(call.Args), 200)
	}
	dec, err := PreExecute.Run(d, ctx, dec, func(_ context.Context, x *Decision) (*Decision, error) { return x, nil })
	if err != nil || dec == nil {
		return r.finish(ctx, d, Execution{Call: call, Result: Errorf("denied: pre-execute failed: %v", err), Denied: true}, true)
	}
	exe := Execution{Call: call, Category: dec.Category}
	if r.policy != "" && (dec.Verdict == Allow || call.Mode == "host" && dec.Verdict == Ask) && dec.Category != CategoryRead && dec.Category != CategoryNone {
		if _, ok := kernel.Lookup[any](c, r.policy); !ok {
			dec.DenyWith("policy engine unavailable (" + r.policy + "); only read-only tools may run")
		}
	}
	if remote != nil {
		if call.Name == "bash" && call.String("terminal") != "" {
			dec.Summary = "PTY " + call.String("terminal") + " · " + dec.Summary
		}
		dec.Summary = "SSH " + target + " · " + dec.Summary
		dec.Rememberable = false
		if call.Offline || call.Mode == "read-only" && call.Name != "read_file" && call.Name != "list_dir" {
			dec.DenyWith("remote operation unavailable in this mode")
		} else if call.Name == "bash" && call.Mode != "host" {
			dec.RequireApproval("SSH commands run with the remote account's permissions, outside the local sandbox")
			dec.HumanRequired = true
		}
	}
	if tool.Deferred() && ss != nil && dec.Category != CategoryRead && dec.Category != CategoryNone && ambiguousMatch(ss, call.Agent, call.Name) {
		if dec.Verdict == Allow {
			dec.RequireApproval("Several tools matched the search. Confirm the selected action.")
		}
		dec.HumanRequired, dec.Rememberable = true, false
	}
	if call.Recheck != nil {
		restrictRecheck(dec)
	}
	if dec.Verdict == Deny {
		exe.Result, exe.Denied = Errorf("denied: %s", dec.Reason), true
		return r.finish(ctx, d, exe, true)
	}
	// Guards may only deny or abstain; they cannot re-allow.
	if reason, denied := Guard.Run(d, ctx, dec); denied {
		exe.Result, exe.Denied = Errorf("denied: %s", reason), true
		return r.finish(ctx, d, exe, true)
	}
	checkAccess := func() bool { return call.CheckAccess == nil || call.CheckAccess() }
	if !checkAccess() {
		exe.Result, exe.Denied = Errorf("denied: original request is no longer authorized"), true
		return r.finish(ctx, d, exe, true)
	}
	if call.BatchRead != nil && (dec.Verdict != Allow || dec.Category != CategoryRead) {
		exe.Result, exe.Denied = Errorf("batch read requires separate authorization"), true
		return r.finish(ctx, d, exe, true)
	}
	if dec.Verdict == Ask {
		if call.OriginInput != "" {
			// A chat approval must not create an agent-wide grant.
			dec.Rememberable = false
		}
		svc, ok := kernel.Lookup[*approval.Service](c, approval.ServiceKey)
		dd := approval.Decision{Outcome: approval.OutcomeUnavailable, Message: "approval service unavailable"}
		if ok && ss != nil {
			key := grantKey(call, tool, dec)
			req := approval.Request{
				SSH: target, DesktopOnly: remote != nil,
				OriginInput: call.OriginInput, CallID: call.ID, Session: ss.ID(), Agent: call.Agent, Tool: call.Name,
				Category: dec.Category, Summary: dec.Summary, Reason: dec.Reason, Preview: dec.Preview,
				Rememberable: dec.Rememberable, ConfirmRemember: dec.ConfirmRemember,
			}
			if call.Recheck != nil {
				// A supplementary check cannot use a parked grant. Keep this
				// one-time decision in the restricted follow-up itself.
				dd = svc.Ask(ctx, ss, req)
				dd.Remember = false
			} else if call.Mode == "host" && !dec.HumanRequired {
				dd = svc.Authorize(ctx, ss, req, call.Mode)
			} else if original := r.park.take(key); original != "" {
				dd = svc.RecordGrant(ctx, ss, req, original)
			} else {
				var parked bool
				dd, parked = r.ask(ctx, call.Agent, call.ID,
					func(actx context.Context) approval.Decision { return svc.Ask(actx, ss, req) },
					func(late approval.Decision) {
						if late.Outcome == approval.OutcomeAllowedOnce {
							r.park.grant(key, call.ID)
							if late.Remember && dec.OnApproved == nil {
								OnRemember.Emit(d, Remembered{Agent: call.Agent, Category: dec.Category, Confirmed: late.Confirmed || !dec.ConfirmRemember})
							}
						}
						ParkedDecided.Emit(d, ParkedDecision{Remote: call.Remote, OriginInput: call.OriginInput, Agent: call.Agent, Session: ss.ID(), CallID: call.ID, Tool: call.Name, Summary: dec.Summary, Decision: late})
					})
				if parked {
					exe.Result, exe.Parked = Text(ParkedResult), true
					return r.finish(ctx, d, exe, true)
				}
			}
		}
		exe.Outcome = dd.Outcome
		if dd.Outcome != approval.OutcomeAllowedOnce {
			msg := string(dd.Outcome)
			if dd.Message != "" {
				msg += ": " + dd.Message
			}
			exe.Result, exe.Denied = Errorf("not approved (%s). Re-plan without this action or ask the user.", msg), true
			return r.finish(ctx, d, exe, true)
		}
		current, visible := r.Get(call.Agent, call.Name)
		if !visible || current != tool || ctx.Err() != nil || !checkAccess() || ss.Meta().Deleted || (approval.Policy(ss) == approval.PolicyNever && call.Mode != "host") {
			exe.Result, exe.Denied = Errorf("denied: the tool or session changed during approval"), true
			return r.finish(ctx, d, exe, true)
		}
		if reason, denied := Guard.Run(d, ctx, dec); denied {
			exe.Result, exe.Denied = Errorf("denied: %s", reason), true
			return r.finish(ctx, d, exe, true)
		}
		if dec.Recheck != nil {
			if err := dec.Recheck(ctx); err != nil {
				exe.Result, exe.Denied = Errorf("denied: %v", err), true
				return r.finish(ctx, d, exe, true)
			}
		}
		if dec.OnApproved != nil && dd.By != approval.ByFullAccess {
			dec.OnApproved(dd.Remember)
		} else if dd.Remember {
			OnRemember.Emit(d, Remembered{Agent: call.Agent, Category: dec.Category, Confirmed: dd.Confirmed || !dec.ConfirmRemember})
		}
	}
	res, err := ExecuteHook.Run(d, ctx, call, func(ctx context.Context, cl Call) (res Result, err error) {
		defer func() {
			if rec := recover(); rec != nil {
				res, err = Errorf("tool %s crashed: %v", cl.Name, rec), nil
			}
		}()
		if !checkAccess() {
			exe.Denied = true
			return Errorf("denied: original request is no longer authorized"), nil
		}
		if remote != nil {
			return remote.Execute(ctx, cl)
		}
		return tool.Execute(ctx, cl)
	})
	if err != nil {
		res = Errorf("%v", err)
	}
	if ctx.Err() != nil && !res.IsError {
		res = Errorf("cancelled")
	}
	exe.Result = res
	return r.finish(ctx, d, exe, true)
}

func (r *Registry) safeClassify(tool *Tool, call Call) (cat, sum string) {
	defer func() {
		if rec := recover(); rec != nil {
			if r.host != nil {
				r.host.Log().Error("tool classify panic", "tool", tool.Name, "agent", call.Agent, "panic", rec)
			}
			cat, sum = "", ""
		}
	}()
	return tool.Classify(call)
}

func (r *Registry) finish(ctx context.Context, d kernel.Dispatcher, exe Execution, recordResult bool) Execution {
	postCtx, postCancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	res, err := PostExecute.Run(d, postCtx, exe, func(_ context.Context, e Execution) (Result, error) { return e.Result, nil })
	postCancel()
	if err == nil {
		exe.Result = res
	} else {
		// Fail closed: the raw result may hold data a post-execute
		// listener (e.g. redaction) was supposed to remove.
		exe.Result = Errorf("tool result withheld: post-processing failed")
	}
	// finalized: immutable from here
	OnResult.Emit(d, exe)
	if recordResult {
		if ss := exe.Call.Session; ss != nil {
			record := struct {
				session.ToolResultData
				Data json.RawMessage `json:"data,omitempty"`
			}{}
			record.Category = exe.Category
			record.Blocked = exe.Result.Blocked
			if !exe.Denied && !exe.Parked && !exe.Result.IsError && (exe.Call.Name == "write_file" || exe.Call.Name == "edit_file") {
				record.FileDigest = exe.Result.FileDigest
			}
			if exe.Call.TestVersion != nil && !exe.Denied && !exe.Parked && !exe.Result.IsError {
				record.TestVersion = exe.Call.TestVersion()
			}
			record.StopTurn, record.Parked, record.Denied = exe.Result.StopTurn, exe.Parked, exe.Denied
			record.ToolResult = llm.ToolResult{
				CallID: exe.Call.ID, Name: exe.Call.Name, Content: exe.Result.Content, IsError: exe.Result.IsError, Attachments: exe.Result.Attachments,
			}
			// Nested file reads are evidence of the checks performed. Persist
			// the parent link and outcome without copying unrequested file
			// contents into the log or counting them in later compaction.
			if exe.Call.BatchRead != nil {
				record.ParentID = exe.Call.ParentID
				record.Content = ""
				record.Attachments = nil
			} else if exe.Result.PersistData && !exe.Result.IsError && exe.Result.Data != nil {
				if data, err := json.Marshal(exe.Result.Data); err == nil && len(data) <= 16<<10 {
					record.Data = data
				}
			}
			if _, err := ss.Append(session.TypeToolResult, exe.Call.Agent, record); err != nil {
				exe.RecordError = err
				if r.host == nil {
					return exe
				}
				r.host.Log().Warn("tools: failed to append tool result", "agent", exe.Call.Agent, "callId", exe.Call.ID, "err", err)
			}
		}
	}
	return exe
}

func validate(t *Tool, args json.RawMessage) error {
	return validateParams(t.Params, args)
}

func validateParams(params map[string]any, args json.RawMessage) error {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return fmt.Errorf("arguments must be a JSON object")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("arguments must be a JSON object")
	}
	if len(params) == 0 {
		return nil
	}

	props, hasProps := params["properties"].(map[string]any)
	req := schemaStrings(params["required"])
	reqSet := make(map[string]bool, len(req))
	var missing []string
	for _, k := range req {
		reqSet[k] = true
		val, ok := m[k]
		if !ok {
			missing = append(missing, k)
			continue
		}
		if val == nil {
			prop, _ := props[k].(map[string]any)
			if !schemaAllowsNull(prop) {
				missing = append(missing, k)
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required: %s", strings.Join(missing, ", "))
	}

	if hasProps && (len(props) > 0 || explicitNoAdditionalProperties(params)) && !allowsAdditionalProperties(params) {
		var unknown []string
		for k := range m {
			if _, ok := props[k]; !ok {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			quoted := make([]string, len(unknown))
			for i, k := range unknown {
				quoted[i] = fmt.Sprintf("%q", k)
			}
			label := "unknown parameter"
			if len(unknown) > 1 {
				label = "unknown parameters"
			}
			if len(props) == 0 {
				return fmt.Errorf("%s %s; this tool takes no parameters", label, strings.Join(quoted, ", "))
			}
			valid := make([]string, 0, len(props))
			for k := range props {
				valid = append(valid, k)
			}
			sort.Strings(valid)
			return fmt.Errorf("%s %s; valid parameters: %s", label, strings.Join(quoted, ", "), strings.Join(valid, ", "))
		}
	}

	if !hasProps {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val := m[k]
		prop, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		// Optional parameters sent as null are tolerated (matches Go json.Unmarshal zero-value behavior),
		// as are required parameters whose schema explicitly allows null (including anyOf/oneOf/enum/const).
		if val == nil && (!reqSet[k] || schemaAllowsNull(prop)) {
			continue
		}
		if types := schemaTypes(prop["type"]); len(types) > 0 {
			if !matchesAnyType(val, types) {
				return fmt.Errorf("parameter %q must be %s, got %s", k, strings.Join(types, " or "), jsonTypeName(val))
			}
		} else if branches := schemaUnionBranches(prop); len(branches) > 0 {
			if !matchesAnyBranch(val, branches) {
				if want := branchTypes(branches); len(want) > 0 {
					return fmt.Errorf("parameter %q must be %s, got %s", k, strings.Join(want, " or "), jsonTypeName(val))
				}
				return fmt.Errorf("parameter %q does not match allowed schema, got %s", k, jsonTypeName(val))
			}
		}
		if c, hasConst := prop["const"]; hasConst && !matchesEnum(val, []any{c}) {
			return fmt.Errorf("%s must be %q (got %q)", k, fmt.Sprint(c), fmt.Sprint(val))
		}
		if allowed, hasEnum := schemaEnum(prop["enum"]); hasEnum && !matchesEnum(val, allowed) {
			disp := make([]string, len(allowed))
			for i, v := range allowed {
				disp[i] = fmt.Sprint(v)
			}
			return fmt.Errorf("%s must be one of: %s (got %q)", k, strings.Join(disp, ", "), fmt.Sprint(val))
		}
	}
	return nil
}

func schemaStrings(raw any) []string {
	switch xs := raw.(type) {
	case []string:
		return xs
	case []any:
		out := make([]string, 0, len(xs))
		for _, x := range xs {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func explicitNoAdditionalProperties(params map[string]any) bool {
	ap, ok := params["additionalProperties"].(bool)
	return ok && !ap
}

func allowsAdditionalProperties(params map[string]any) bool {
	for _, k := range []string{"oneOf", "anyOf", "allOf", "patternProperties"} {
		if _, exists := params[k]; exists {
			return true
		}
	}
	ap, exists := params["additionalProperties"]
	if !exists {
		return false
	}
	switch v := ap.(type) {
	case bool:
		return v
	case map[string]any:
		return true
	}
	return false
}

func schemaTypes(raw any) []string {
	switch t := raw.(type) {
	case string:
		if t != "" {
			return []string{t}
		}
	case []string:
		return t
	case []any:
		return schemaStrings(t)
	}
	return nil
}

func schemaAllowsNull(prop map[string]any) bool {
	if prop == nil {
		return false
	}
	if slices.Contains(schemaTypes(prop["type"]), "null") {
		return true
	}
	if c, exists := prop["const"]; exists && c == nil {
		return true
	}
	if allowed, ok := schemaEnum(prop["enum"]); ok {
		for _, v := range allowed {
			if v == nil {
				return true
			}
		}
	}
	for _, sub := range schemaUnionBranches(prop) {
		if schemaAllowsNull(sub) {
			return true
		}
	}
	return false
}

func schemaUnionBranches(prop map[string]any) []map[string]any {
	var out []map[string]any
	for _, key := range []string{"anyOf", "oneOf"} {
		switch branches := prop[key].(type) {
		case []any:
			for _, b := range branches {
				if sub, ok := b.(map[string]any); ok {
					out = append(out, sub)
				}
			}
		case []map[string]any:
			out = append(out, branches...)
		}
	}
	return out
}

func matchesSchemaBranch(val any, sub map[string]any) bool {
	if c, exists := sub["const"]; exists {
		return matchesEnum(val, []any{c})
	}
	if types := schemaTypes(sub["type"]); len(types) > 0 && !matchesAnyType(val, types) {
		return false
	}
	if allowed, hasEnum := schemaEnum(sub["enum"]); hasEnum && !matchesEnum(val, allowed) {
		return false
	}
	if nested := schemaUnionBranches(sub); len(nested) > 0 {
		return matchesAnyBranch(val, nested)
	}
	return true
}

func matchesAnyBranch(val any, branches []map[string]any) bool {
	for _, sub := range branches {
		if matchesSchemaBranch(val, sub) {
			return true
		}
	}
	return false
}

func branchTypes(branches []map[string]any) []string {
	var out []string
	for _, sub := range branches {
		for _, t := range schemaTypes(sub["type"]) {
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return out
}

func isNumberValue(val any) bool {
	switch n := val.(type) {
	case json.Number:
		_, ok := new(big.Rat).SetString(string(n))
		return ok
	case float64:
		return !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	return false
}

func isIntegerValue(val any) bool {
	switch n := val.(type) {
	case json.Number:
		if _, err := n.Int64(); err == nil {
			return true
		}
		if r, ok := new(big.Rat).SetString(string(n)); ok {
			return r.IsInt()
		}
		return false
	case float64:
		return !math.IsNaN(n) && !math.IsInf(n, 0) && math.Trunc(n) == n
	}
	return false
}

func matchesAnyType(val any, types []string) bool {
	for _, typ := range types {
		switch typ {
		case "string":
			if _, ok := val.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := val.(bool); ok {
				return true
			}
		case "number":
			if isNumberValue(val) {
				return true
			}
		case "integer":
			if isIntegerValue(val) {
				return true
			}
		case "array":
			if _, ok := val.([]any); ok {
				return true
			}
		case "object":
			if _, ok := val.(map[string]any); ok {
				return true
			}
		case "null":
			if val == nil {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func jsonTypeName(val any) string {
	switch v := val.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number:
		if isIntegerValue(v) {
			return "integer"
		}
		return "number"
	case float64:
		if math.Trunc(v) == v {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", val)
	}
}

func schemaEnum(raw any) ([]any, bool) {
	switch xs := raw.(type) {
	case []string:
		if len(xs) == 0 {
			return nil, false
		}
		out := make([]any, len(xs))
		for i, s := range xs {
			out[i] = s
		}
		return out, true
	case []int:
		if len(xs) == 0 {
			return nil, false
		}
		out := make([]any, len(xs))
		for i, v := range xs {
			out[i] = v
		}
		return out, true
	case []int64:
		if len(xs) == 0 {
			return nil, false
		}
		out := make([]any, len(xs))
		for i, v := range xs {
			out[i] = v
		}
		return out, true
	case []float64:
		if len(xs) == 0 {
			return nil, false
		}
		out := make([]any, len(xs))
		for i, v := range xs {
			out[i] = v
		}
		return out, true
	case []bool:
		if len(xs) == 0 {
			return nil, false
		}
		out := make([]any, len(xs))
		for i, v := range xs {
			out[i] = v
		}
		return out, true
	case []any:
		if len(xs) == 0 {
			return nil, false
		}
		return xs, true
	}
	return nil, false
}

func matchesEnum(val any, allowed []any) bool {
	vr, valNum := asRat(val)
	for _, a := range allowed {
		if valNum {
			if ar, ok := asRat(a); ok {
				if vr.Cmp(ar) == 0 {
					return true
				}
				continue
			}
		}
		if reflect.DeepEqual(val, a) {
			return true
		}
	}
	return false
}

func asRat(v any) (*big.Rat, bool) {
	switch n := v.(type) {
	case json.Number:
		return new(big.Rat).SetString(string(n))
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, false
		}
		return new(big.Rat).SetFloat64(n), true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, false
		}
		return new(big.Rat).SetFloat64(f), true
	case int:
		return big.NewRat(int64(n), 1), true
	case int64:
		return big.NewRat(n, 1), true
	case int32:
		return big.NewRat(int64(n), 1), true
	case uint64:
		return new(big.Rat).SetInt(new(big.Int).SetUint64(n)), true
	}
	return nil, false
}

// Plugin provides the `tools` service. Config: {"requirePolicy": "rules"}
// makes the pipeline fail closed while that service is missing.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/tools",
	Description: "Tool registry and execution pipeline (tools service).",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			RequirePolicy string `json:"requirePolicy"`
		}](c)
		if err != nil {
			return err
		}
		r := NewRegistry(c.Host())
		r.hostCtx = c.Context()
		r.policy = cfg.RequirePolicy
		c.Defer(r.CancelAllParked)
		return c.Provide(ServiceKey, r)
	},
})
