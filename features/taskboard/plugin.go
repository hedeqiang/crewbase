package taskboard

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// MemberLookup is implemented by the `members` service.
type MemberLookup interface {
	MemberExists(id string) bool
}

// MembersKey is the service key of MemberLookup.
const MembersKey = "members"

// Format renders a board for a model (and for logs).
func Format(b Board, self string) string {
	if len(b.Tasks) == 0 {
		return "The task board is empty. Use task_plan to create a step-by-step checklist, or task_add for team tasks with owners and dependencies."
	}
	var sb strings.Builder
	sb.WriteString("Task board (#id [status] title — owner; deps; scope):\n")
	for _, t := range b.Tasks {
		st := t.Status
		if t.Ready {
			st = "ready"
		}
		owner := t.Owner
		switch {
		case owner == "":
			owner = "unassigned"
		case owner == self:
			owner += " (you)"
		}
		fmt.Fprintf(&sb, "#%s [%s] %s — %s", t.ID, st, t.Title, owner)
		if len(t.Deps) > 0 {
			fmt.Fprintf(&sb, "; after #%s", strings.Join(t.Deps, ", #"))
		}
		if len(t.Waiting) > 0 {
			fmt.Fprintf(&sb, " (waiting for #%s)", strings.Join(t.Waiting, ", #"))
		}
		if len(t.Scope) > 0 {
			fmt.Fprintf(&sb, "; scope %s", strings.Join(t.Scope, ", "))
		}
		if t.Note != "" {
			fmt.Fprintf(&sb, "\n    note: %s", t.Note)
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("Scopes are coordination hints: stay inside your task's scope; other tasks' scopes belong to their owners.")
	return sb.String()
}

func strs(v any) *[]string {
	xs, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, x := range xs {
		if s, ok := x.(string); ok {
			out = append(out, s)
		} else if n, ok := x.(float64); ok {
			out = append(out, fmt.Sprint(int(n)))
		}
	}
	return &out
}

func change(args json.RawMessage) (Change, string, error) {
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return Change{}, "", fmt.Errorf("invalid arguments: %v", err)
	}
	var c Change
	sp := func(k string) *string {
		if v, ok := m[k].(string); ok {
			return &v
		}
		return nil
	}
	c.Title, c.Detail, c.Owner, c.Status, c.Note = sp("title"), sp("detail"), sp("owner"), sp("status"), sp("note")
	c.Deps, c.Scope = strs(m["deps"]), strs(m["scope"])
	id := ""
	switch v := m["id"].(type) {
	case string:
		id = strings.TrimPrefix(v, "#")
	case float64:
		id = fmt.Sprint(int(v))
	}
	return c, id, nil
}

// PlanGuidance tells agents when and how to publish live checklists via task_plan or request approval via plan_propose.
const PlanGuidance = `## Task planning
- When the user enables Plan Mode (` + "`/plan`" + `) or asks to review a plan before making edits on multi-file or architectural changes, explore read-only first (` + "`grep_search`" + `, ` + "`glob_files`" + `, ` + "`read_file`" + `), then call ` + "`plan_propose`" + ` to present an interactive Plan Review Card and wait for user approval before editing files.
- For multi-step tasks (3+ distinct steps, multiple files, or explicit checklists), call ` + "`task_plan`" + ` upfront to publish a concise plan visible to the user, and keep it updated as you work: mark the active step ` + "`doing`" + ` before starting it and ` + "`done`" + ` as soon as it completes (keep at most one step ` + "`doing`" + ` at a time, and mark ` + "`blocked`" + ` with a ` + "`note`" + ` if stuck).
- Skip ` + "`task_plan`" + ` for quick single-step questions, lookups, or trivial edits.
- For multi-agent work with explicit dependencies, owners, or write scopes, use ` + "`task_add`" + `, ` + "`task_update`" + `, and ` + "`task_list`" + ` on the same shared board.`

// Plugin provides the board, its tools and its API.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/taskboard",
	Inject:      []string{session.ServiceKey, agent.ServiceKey, tools.ServiceKey},
	Optional:    []string{MembersKey, prompt.ServiceKey, approval.ServiceKey},
	Description: "Team task board: one task DAG per delegation tree, one owner per task (A-7).",
	Apply: func(c *kernel.Context) error {
		agents := kernel.Use[*agent.Registry](c, agent.ServiceKey)
		s := New(c.Host(), kernel.Use[*session.Store](c, session.ServiceKey), func(o string) bool {
			if id, ok := strings.CutPrefix(o, MemberPrefix); ok {
				if m, ok := kernel.Lookup[MemberLookup](c, MembersKey); ok {
					return m.MemberExists(id)
				}
				return id == "owner"
			}
			a, ok := agents.Get(o)
			return ok && !a.IsChat()
		})
		if pa, ok := kernel.Lookup[*prompt.Assembler](c, prompt.ServiceKey); ok {
			pa.Register(c, prompt.Static("task-plan", 14, PlanGuidance))
		}
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		sessionOf := func(call tools.Call) (string, error) {
			if call.Session == nil {
				return "", fmt.Errorf("the task board needs a conversation")
			}
			return call.Session.ID(), nil
		}
		registerPlanPropose(c, reg, s)
		reg.Register(c, &tools.Tool{
			Name: "task_plan",
			// Intentionally CategoryNone: task_plan only updates the agent's own
			// live progress checklist (no workspace edits or cross-agent mutations),
			// so it remains usable during read-only planning and exploration.
			Category:    tools.CategoryNone,
			Description: "Set the live checklist shown above the composer and synced to the task board. Send the full list in order. Matches by id or title, so include the id when renaming. Set replace=false to merge.",
			Params: tools.Schema(map[string]any{
				"tasks": map[string]any{
					"type":        "array",
					"description": "Ordered list of tasks (1-50 items)",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":     tools.Prop("string", "optional existing task id, e.g. 2"),
							"title":  tools.Prop("string", "concise actionable task title"),
							"status": map[string]any{"type": "string", "enum": []string{StatusTodo, StatusDoing, StatusBlocked, StatusDone}, "description": "todo, doing, blocked, or done"},
							"note":   tools.Prop("string", "optional short progress or blocker note"),
						},
						"required": []string{"title", "status"},
					},
				},
				"replace": tools.Prop("boolean", "Default true removes only your omitted tasks."),
			}, "tasks"),
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				sid, err := sessionOf(call)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				var in struct {
					Tasks   []PlanItem `json:"tasks"`
					Replace *bool      `json:"replace"`
				}
				if err := json.Unmarshal(call.Args, &in); err != nil {
					return tools.Errorf("invalid arguments: %v", err), nil
				}
				replace := true
				if in.Replace != nil {
					replace = *in.Replace
				}
				b, err := s.SyncPlan(sid, Actor{Agent: call.Agent}, in.Tasks, replace)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				done := 0
				for _, t := range b.Tasks {
					if t.Status == StatusDone {
						done++
					}
				}
				return tools.Result{Content: fmt.Sprintf("Plan updated (%d/%d done).\n%s", done, len(b.Tasks), Format(b, call.Agent))}, nil
			}})
		reg.Register(c, &tools.Tool{
			Name:        "task_list",
			Load:        tools.LoadDeferred,
			Group:       "taskboard",
			Category:    tools.CategoryRead,
			Description: "Show the team task board shared by this conversation and its sub-agents: tasks, owners, dependencies (a DAG), what is ready to start, and write scopes.",
			Params:      tools.Schema(map[string]any{}),
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				sid, err := sessionOf(call)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				b, err := s.Get(sid)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				return tools.Result{Content: Format(b, call.Agent)}, nil
			}})
		reg.Register(c, &tools.Tool{
			Name:     "task_add",
			Load:     tools.LoadDeferred,
			Group:    "taskboard",
			Category: tools.CategoryWrite,
			Description: "Add a task to the shared board. Give it one owner (an agent id, member:<id> for a person, or leave empty), " +
				"the ids of tasks it depends on, and optionally the paths it will write (scope). Dependencies may not form a cycle.",
			Params: tools.Schema(map[string]any{
				"title":  tools.Prop("string", "short title"),
				"detail": tools.Prop("string", "what done looks like"),
				"owner":  tools.Prop("string", "agent id, member:<id>, or empty"),
				"deps":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "ids of tasks that must be done first"},
				"scope":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "workspace-relative paths this task writes (a hint, not a lock)"},
			}, "title"),
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				sid, err := sessionOf(call)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				ch, _, err := change(call.Args)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				v, err := s.Add(sid, Actor{Agent: call.Agent}, ch)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				return tools.Result{Content: fmt.Sprintf("added task #%s", v.ID)}, nil
			}})
		reg.Register(c, &tools.Tool{
			Name:     "task_update",
			Load:     tools.LoadDeferred,
			Group:    "taskboard",
			Category: tools.CategoryWrite,
			Description: "Update a task on the shared board: status (todo, doing, blocked with a note, done), note, deps, scope, or take an " +
				"unassigned task (owner = your id) / hand yours back (owner = \"\"). You can only change tasks you own or unassigned ones; " +
				"a task can start (doing) only when its dependencies are done.",
			Params: tools.Schema(map[string]any{
				"id":     tools.Prop("string", "task id, e.g. 3"),
				"status": map[string]any{"type": "string", "enum": []string{StatusTodo, StatusDoing, StatusBlocked, StatusDone}},
				"note":   tools.Prop("string", "progress, hand-off or blocker note"),
				"owner":  tools.Prop("string", "your id to take it, empty to hand it back"),
				"title":  tools.Prop("string", ""),
				"detail": tools.Prop("string", ""),
				"deps":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"scope":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}, "id"),
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				sid, err := sessionOf(call)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				ch, id, err := change(call.Args)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				v, err := s.Update(sid, id, Actor{Agent: call.Agent}, ch)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				msg := fmt.Sprintf("task #%s is %s", v.ID, v.Status)
				// tell the agent what became ready
				if v.Status == StatusDone {
					b, _ := s.Get(sid)
					var ready []string
					for _, t := range b.Tasks {
						if t.Ready && slices.Contains(t.Deps, v.ID) {
							ready = append(ready, "#"+t.ID)
						}
					}
					if len(ready) > 0 {
						msg += "; now ready: " + strings.Join(ready, ", ")
					}
				}
				return tools.Result{Content: msg}, nil
			}})
		// Agents in a tree with a non-empty board see it in their request
		// (blank chats included: the board belongs to the conversation).
		agentloop.Request.Use(c, func(ctx context.Context, x agentloop.RequestArgs, next kernel.Next[agentloop.RequestArgs, *llm.Request]) (*llm.Request, error) {
			req, err := next(ctx, x)
			if err != nil || req == nil || x.Session == nil {
				return req, err
			}
			b, err := s.Get(x.Session.ID())
			if err != nil || len(b.Tasks) == 0 {
				return req, nil
			}
			open := 0
			for _, t := range b.Tasks {
				if t.Status != StatusDone {
					open++
				}
			}
			if open == 0 {
				return req, nil
			}
			req.System = strings.TrimSpace(req.System + "\n\n" + Format(b, x.Agent.ID()) +
				"\nKeep the board current with task_plan (or task_update for individual tasks): mark doing when you start a step, done when finished, blocked with a note when stuck.")
			return req, nil
		})
		return c.Provide(ServiceKey, s)
	},
})

// PersonFunc names the person behind a request (the members service).
type PersonFunc interface {
	PersonFor(deviceID string) (name string, canEdit bool)
}

// APIPlugin exposes the board to people:
//
//	GET    /api/board?session=<id>
//	POST   /api/board/reviews?session=<id>     childSession, decision, note
//	POST   /api/board/revisions?session=<id>   childSession, reviewSeq
//	POST   /api/board/tasks?session=<id>          Change
//	PATCH  /api/board/tasks/{id}?session=<id>     Change
//	DELETE /api/board/tasks/{id}?session=<id>
var APIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/taskboard-api",
	Inject:      []string{gateway.ServiceKey, ServiceKey},
	Optional:    []string{MembersKey},
	Description: "Task board API and live updates.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*Service](c, ServiceKey)
		viewers := []string{"mobile", "viewer"}
		editors := []string{"mobile"}
		Changed.Listen(c, func(root string) { g.Hub().Publish("board.changed", map[string]string{"root": root}) })
		actor := func(r *gateway.Request) (Actor, error) {
			name := "你"
			if p, ok := kernel.Lookup[PersonFunc](c, MembersKey); ok && r.DeviceID != "" {
				n, can := p.PersonFor(r.DeviceID)
				if !can {
					return Actor{}, &gateway.Error{Status: 403, Code: "forbidden", Message: "your role cannot change the task board"}
				}
				name = n
			}
			return Actor{Person: name}, nil
		}
		// A child can belong to a different visible agent. Authorize both
		// sessions on every request and operate on the checked root.
		boardRoot := func(r *gateway.Request, write bool) (string, error) {
			sid := r.HTTP.URL.Query().Get("session")
			ss, err := s.sessions.Get(sid)
			if err != nil || ss.Meta().Deleted {
				return "", gateway.NotFound()
			}
			root, err := s.Root(sid)
			if err != nil || root.Meta().Deleted {
				return "", gateway.NotFound()
			}
			if service, ok := kernel.Lookup[any](c, "access"); ok {
				access, ok := service.(interface {
					SessionAccess(string, string, bool) bool
				})
				if !ok || !access.SessionAccess(r.DeviceID, sid, false) || !access.SessionAccess(r.DeviceID, root.ID(), false) {
					return "", gateway.NotFound()
				}
				if write && (!access.SessionAccess(r.DeviceID, sid, true) || !access.SessionAccess(r.DeviceID, root.ID(), true)) {
					return "", &gateway.Error{Status: 403, Code: "forbidden", Message: "read-only task board"}
				}
			}
			return root.ID(), nil
		}
		wrap := func(err error) error {
			switch {
			case err == nil:
				return nil
			case err == errNewRevision || err == errStaleReview:
				return gateway.Conflict("%v", err)
			case err == ErrNotFound || strings.Contains(err.Error(), "not found"):
				return gateway.NotFound()
			}
			var ge *gateway.Error
			if e, ok := err.(*gateway.Error); ok {
				ge = e
				return ge
			}
			return gateway.BadRequest("%v", err)
		}
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/board", Devices: viewers,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id, err := boardRoot(r, false)
				if err != nil {
					return nil, err
				}
				b, err := s.Get(id)
				if err != nil {
					return nil, gateway.NotFound()
				}
				return b, nil
			}})
		reviewer := func(r *gateway.Request, child string) (subagent.ReviewData, error) {
			var review subagent.ReviewData
			if _, err := boardRoot(r, true); err != nil {
				return review, err
			}
			a, err := actor(r)
			if err != nil {
				return review, err
			}
			if access, ok := kernel.Lookup[interface {
				SessionAccess(string, string, bool) bool
			}](c, "access"); ok && !access.SessionAccess(r.DeviceID, child, false) {
				return review, gateway.NotFound()
			}
			member := "owner"
			if m, ok := kernel.Lookup[interface{ MemberIDOf(string) string }](c, MembersKey); ok {
				if id := m.MemberIDOf(r.DeviceID); id != "" {
					member = id
				}
			}
			return subagent.ReviewData{ChildSession: child, Member: member, Name: a.Person}, nil
		}
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/board/reviews", Devices: editors,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var b struct {
					ChildSession string `json:"childSession"`
					Decision     string `json:"decision"`
					Note         string `json:"note"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				d, err := reviewer(r, b.ChildSession)
				if err != nil {
					return nil, err
				}
				d.Decision, d.Note = b.Decision, b.Note
				d, err = s.review(r.HTTP.URL.Query().Get("session"), d)
				return d, wrap(err)
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/board/revisions", Devices: editors,
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					ChildSession string `json:"childSession"`
					ReviewSeq    int64  `json:"reviewSeq"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				d, err := reviewer(r, b.ChildSession)
				if err != nil {
					return nil, err
				}
				res, err := s.revise(ctx, c, r.HTTP.URL.Query().Get("session"), d.ChildSession, d.Member, b.ReviewSeq, func(run subagent.SpawnedData) bool {
					service, ok := kernel.Lookup[any](c, "access")
					if !ok {
						return true
					}
					access, ok := service.(interface {
						Agents(string, []string, bool) bool
					})
					ids := []string{run.Parent}
					if !run.Ephemeral {
						ids = append(ids, run.Child)
					}
					return ok && access.Agents(r.DeviceID, ids, true)
				})
				return res, wrap(err)
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/board/tasks", Devices: editors,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id, err := boardRoot(r, true)
				if err != nil {
					return nil, err
				}
				a, err := actor(r)
				if err != nil {
					return nil, err
				}
				var ch Change
				if err := r.Decode(&ch); err != nil {
					return nil, err
				}
				v, err := s.Add(id, a, ch)
				return v, wrap(err)
			}})
		g.Handle(c, gateway.Route{Method: "PATCH", Path: "/api/board/tasks/{id}", Devices: editors,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id, err := boardRoot(r, true)
				if err != nil {
					return nil, err
				}
				a, err := actor(r)
				if err != nil {
					return nil, err
				}
				var ch Change
				if err := r.Decode(&ch); err != nil {
					return nil, err
				}
				v, err := s.Update(id, r.Params["id"], a, ch)
				return v, wrap(err)
			}})
		g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/board/tasks/{id}", Devices: editors,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				id, err := boardRoot(r, true)
				if err != nil {
					return nil, err
				}
				a, err := actor(r)
				if err != nil {
					return nil, err
				}
				return nil, wrap(s.Remove(id, r.Params["id"], a))
			}})
		return nil
	},
})
