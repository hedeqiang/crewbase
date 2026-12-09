package taskboard

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// CategoryPlan is the approval category for interactive implementation plan
// reviews (plan_propose). Any non-viewer session participant may decide it.
const CategoryPlan = "plan"

var inlinePlanRe = regexp.MustCompile(`(?i)^/plan(?:\s+|$)`)

func resolvePlanUse(r *agentloop.UseRequest) {
	if r == nil {
		return
	}
	if m := inlinePlanRe.FindString(r.Text); m != "" {
		r.Text = strings.TrimSpace(r.Text[len(m):])
		has := false
		for _, u := range r.Use {
			if u.Kind == session.InvokePlan {
				has = true
				break
			}
		}
		if !has {
			r.Use = append(r.Use, session.Invoke{Kind: session.InvokePlan, Name: "plan"})
		}
	}
}

func registerPlanPropose(c *kernel.Context, reg *tools.Registry, s *Service) {
	agentloop.ResolveUse.Use(c, func(ctx context.Context, r *agentloop.UseRequest, next kernel.Next[*agentloop.UseRequest, *agentloop.UseRequest]) (*agentloop.UseRequest, error) {
		resolvePlanUse(r)
		return next(ctx, r)
	})

	reg.Register(c, &tools.Tool{
		Name:     "plan_propose",
		Category: tools.CategoryNone,
		Description: "Present a structured implementation plan to the user as an interactive review card and pause for approval before editing files or running mutating commands. " +
			"Use this whenever the user enables Plan Mode (/plan) or asks to review a plan first on multi-file or high-impact changes. " +
			"If approved, the steps are automatically synced to the conversation task board so execution can proceed immediately; if revisions are requested, refine the plan and call plan_propose again.",
		Params: tools.Schema(map[string]any{
			"title":   tools.Prop("string", "Concise plan title summarizing the change."),
			"summary": tools.Prop("string", "Brief overview of the approach and key architectural decisions."),
			"files": map[string]any{
				"type":        "array",
				"description": "Optional list of workspace-relative file paths that will be created, modified, or removed.",
				"items":       map[string]any{"type": "string"},
			},
			"steps": map[string]any{
				"type":        "array",
				"minItems":    1,
				"maxItems":    25,
				"description": "Ordered, actionable implementation steps (1 to 25 items).",
				"items":       map[string]any{"type": "string"},
			},
			"risks": map[string]any{
				"type":        "array",
				"description": "Optional list of tradeoffs, caveats, or verification checks to highlight.",
				"items":       map[string]any{"type": "string"},
			},
		}, "title", "steps"),
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			if call.Session == nil {
				return tools.Errorf("plan review requires an active conversation"), nil
			}
			ap, ok := kernel.Lookup[*approval.Service](c, approval.ServiceKey)
			if !ok || ap == nil {
				return tools.Errorf("interactive plan review is unavailable in this session; share your plan concisely in text and ask for confirmation"), nil
			}

			var in struct {
				Title   string   `json:"title"`
				Summary string   `json:"summary"`
				Files   []string `json:"files"`
				Steps   []string `json:"steps"`
				Risks   []string `json:"risks"`
			}
			if err := json.Unmarshal(call.Args, &in); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			title := strings.TrimSpace(in.Title)
			if title == "" {
				return tools.Errorf("title is required"), nil
			}
			title = trimPlanText(title, 140)
			summary := trimPlanText(strings.TrimSpace(in.Summary), 1200)

			steps := cleanPlanList(in.Steps, 25, 240)
			if len(steps) == 0 {
				return tools.Errorf("steps must contain at least 1 non-empty step"), nil
			}
			files := cleanPlanList(in.Files, 30, 180)
			risks := cleanPlanList(in.Risks, 10, 240)

			plan := &approval.PlanProposal{
				Title:   title,
				Summary: summary,
				Files:   files,
				Steps:   steps,
				Risks:   risks,
			}

			req := approval.Request{
				CallID:   call.ID + "~plan",
				Parent:   call.ID,
				Session:  call.Session.ID(),
				Agent:    call.Agent,
				Tool:     call.Name,
				Category: CategoryPlan,
				Summary:  title,
				Reason:   "plan review",
				Elicit: &approval.Elicitation{
					Server:  "agent",
					Mode:    "plan",
					Message: title,
					Plan:    plan,
				},
			}

			dec := ap.Ask(ctx, call.Session, req)
			switch dec.Outcome {
			case approval.OutcomeAllowedOnce:
				items := make([]PlanItem, len(steps))
				for i, st := range steps {
					status := StatusTodo
					if i == 0 {
						status = StatusDoing
					}
					items[i] = PlanItem{Title: st, Status: status}
				}
				boardNote := ""
				if b, err := s.SyncPlan(call.Session.ID(), Actor{Agent: call.Agent}, items, true); err == nil {
					boardNote = "\n" + Format(b, call.Agent)
				}
				note := strings.TrimSpace(dec.Message)
				if note != "" {
					return tools.Result{
						Content: fmt.Sprintf("Plan approved by user with note: %s\nThe steps have been synced to the task board (step 1 marked doing). Proceed with execution.%s", note, boardNote),
						Data:    map[string]any{"approved": true, "note": note, "steps": len(steps)},
					}, nil
				}
				return tools.Result{
					Content: fmt.Sprintf("Plan approved by user. The %d steps have been synced to the task board (step 1 marked doing). Proceed with execution.%s", len(steps), boardNote),
					Data:    map[string]any{"approved": true, "steps": len(steps)},
				}, nil
			case approval.OutcomeRejected:
				msg := strings.TrimSpace(dec.Message)
				if msg != "" {
					return tools.Result{
						Content: fmt.Sprintf("User requested revisions to the plan: %s\nUpdate your plan to address this feedback and call plan_propose again before making edits.", msg),
						Data:    map[string]any{"approved": false, "revision": msg},
					}, nil
				}
				return tools.Result{
					Content: "User declined the proposed plan without specific notes. Ask briefly what they want changed or propose an alternative approach before making edits.",
					Data:    map[string]any{"approved": false},
				}, nil
			case approval.OutcomeCancelled:
				return tools.Result{
					Content: "User cancelled the plan review. Do not make edits; wait for their next instruction.",
					Data:    map[string]any{"cancelled": true},
				}, nil
			default:
				return tools.Errorf("plan review timed out or could not be answered"), nil
			}
		},
	})
}

func cleanPlanList(in []string, maxItems, maxRunes int) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimPlanText(s, maxRunes))
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func trimPlanText(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
