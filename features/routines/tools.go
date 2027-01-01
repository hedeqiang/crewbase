package routines

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/kernel"
)

// Limits on routines an agent sets up itself (the person can set up
// anything in 设置 › 自动化).
const (
	MaxAgentRoutines = 10
	MinAgentInterval = time.Hour
)

// Tool names.
const (
	ToolCreate = "routine_create"
	ToolList   = "routine_list"
	ToolUpdate = "routine_update"
	ToolCancel = "routine_cancel"
)

type routineArgs struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Prompt   string  `json:"prompt"`
	Schedule string  `json:"schedule"`
	Mode     string  `json:"mode"`
	Model    *string `json:"model"`
	Enabled  *bool   `json:"enabled"`
}

// Omitting model preserves the selection. An explicit empty string clears it.
func (a routineArgs) modelOr(current string) string {
	if a.Model != nil {
		return strings.TrimSpace(*a.Model)
	}
	return current
}

// Use the same normalization for the approval preview and the change.
func (a routineArgs) apply(r *Routine) {
	if v := strings.TrimSpace(a.Name); v != "" {
		r.Name = v
	}
	if v := strings.TrimSpace(a.Prompt); v != "" {
		r.Prompt = v
	}
	if v := strings.TrimSpace(a.Schedule); v != "" {
		r.Schedule = v
	}
	if a.Mode != "" {
		r.Mode = a.Mode
	}
	r.Model = a.modelOr(r.Model)
	if a.Enabled != nil {
		r.Enabled = *a.Enabled
	}
}

// checkAgentSchedule: a real schedule (no webhook), at most hourly.
func checkAgentSchedule(spec string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" || spec == "webhook" || spec == "manual" {
		return fmt.Errorf("give a schedule: daily HH:MM, weekly mon HH:MM, every 2h, or a 5-field cron expression (webhooks are set up by the person in Settings)")
	}
	sp, err := schedule.Parse(spec)
	if err != nil {
		return fmt.Errorf("schedule %q: %v", spec, err)
	}
	if strings.HasPrefix(strings.ToLower(spec), "at ") {
		return fmt.Errorf("a routine repeats; for a one-time check use followup_set")
	}
	now := time.Now()
	a := sp.Next(now)
	b := sp.Next(a)
	c := sp.Next(b)
	if a.IsZero() || b.IsZero() {
		return fmt.Errorf("schedule %q never repeats", spec)
	}
	if b.Sub(a) < MinAgentInterval-time.Second || (!c.IsZero() && c.Sub(b) < MinAgentInterval-time.Second) {
		return fmt.Errorf("a routine you set up may run at most once an hour")
	}
	return nil
}

func modeOf(m string) (string, error) {
	switch m {
	case "", agent.ModeSandbox:
		return agent.ModeSandbox, nil
	case agent.ModeAsk:
		return agent.ModeAsk, nil
	case agent.ModeReadOnly:
		return agent.ModeReadOnly, nil
	}
	return "", modeErr(m)
}

// A shared agent is not a shared mailbox. Only the conversation that
// created this routine can manage it via tools. Settings remains available.
func (s *Service) manages(call tools.Call, r Routine) bool {
	if call.Session == nil || call.Agent != r.Agent || !s.current(r) {
		return false
	}
	if r.Origin != "" {
		return call.Session.ID() == r.Origin
	}
	a, ok := s.agents.Get(r.Agent)
	return ok && call.Session.ID() == a.Spec().Session && call.Session.Meta().Kind == "agent"
}

func (s *Service) own(call tools.Call, id string) (Routine, error) {
	r, ok := s.Get(strings.TrimSpace(id))
	if !ok || !s.manages(call, r) {
		return Routine{}, fmt.Errorf("you have no routine %q (routine_list shows yours)", id)
	}
	return r, nil
}

func describeRoutine(r Routine) string {
	state := "on"
	if !r.Enabled {
		state = "off"
	}
	next := ""
	if r.Enabled && !r.NextRun.IsZero() {
		next = ", next " + r.NextRun.Local().Format("Mon 2006-01-02 15:04")
	}
	return fmt.Sprintf("%s  %s  [%s, %s, model=%s, %s%s]\n    %s", r.ID, r.Name, r.Schedule, r.Mode, modelWords(r.Model), state, next, clipRunes(r.Prompt, 200))
}

func modelWords(model string) string {
	if model == "" {
		return "automatic routing"
	}
	return model
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// scheduleWords is a schedule in plain words for the approval card.
func scheduleWords(spec string) string {
	f := strings.Fields(strings.ToLower(strings.TrimSpace(spec)))
	days := map[string]string{"mon": "Monday", "tue": "Tuesday", "wed": "Wednesday", "thu": "Thursday", "fri": "Friday", "sat": "Saturday", "sun": "Sunday"}
	switch {
	case len(f) == 2 && f[0] == "daily":
		return "every day at " + f[1]
	case len(f) == 3 && f[0] == "weekly" && days[f[1][:min(3, len(f[1]))]] != "":
		return "every " + days[f[1][:3]] + " at " + f[2]
	case len(f) == 2 && f[0] == "every":
		d := strings.NewReplacer("h", " h", "m", " min").Replace(f[1])
		return "every " + d
	}
	return spec
}

func modeWords(m string) string {
	switch m {
	case agent.ModeAsk:
		return "ask"
	case agent.ModeReadOnly:
		return "read-only"
	}
	return "sandbox"
}

func (s *Service) registerTools(c *kernel.Context) {
	reg, ok := kernel.Lookup[*tools.Registry](c, tools.ServiceKey)
	if !ok {
		return
	}
	reg.Register(c, &tools.Tool{
		Name: ToolCreate,
		Load: tools.LoadDeferred,
		Description: "Set up a routine: a task you run again and again on a schedule, in its own conversation (e.g. \"every morning at 8 " +
			"check the competitors' pricing pages\", \"every Friday 17:00 write the weekly report\"). Use it when the person asks for something " +
			"recurring. The person confirms it before it is saved. For a one-time check later, use followup_set instead. " +
			"Specify whether the person wants a report each run or alerts only. A verified normal check with nothing to report stays quiet via NO_ISSUES.",
		Params: tools.Schema(map[string]any{
			"name":     tools.Prop("string", "Short name, e.g. Competitor pricing check."),
			"prompt":   tools.Prop("string", "What to do each run, written for your future self: what to check, how, and what counts as worth reporting."),
			"schedule": tools.Prop("string", "When: daily 08:30, weekly fri 17:00, every 2h, or a 5-field cron expression (local time; at most hourly)."),
			"mode":     tools.Prop("string", "sandbox (default: run inside your workspace sandbox) or ask (confirm before writes and commands)."),
			"model":    tools.Prop("string", "Optional provider/model or provider/model@effort for each run. Omit for normal routine routing."),
		}, "name", "prompt", "schedule"),
		Category: tools.CategoryWrite,
		Group:    "routines",
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			var a routineArgs
			if err := call.Decode(&a); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			if strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Prompt) == "" {
				return tools.Errorf("name and prompt are required"), nil
			}
			if err := checkAgentSchedule(a.Schedule); err != nil {
				return tools.Errorf("%v", err), nil
			}
			mode, err := modeOf(a.Mode)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			n := 0
			for _, r := range s.List() {
				if r.Agent == call.Agent {
					n++
				}
			}
			if n >= MaxAgentRoutines {
				return tools.Errorf("you already have %d routines; cancel one first (routine_list, routine_cancel)", n), nil
			}
			origin := ""
			if call.Session != nil {
				origin = call.Session.ID()
			}
			r, err := s.Create(Routine{Name: strings.TrimSpace(a.Name), Agent: call.Agent, Prompt: strings.TrimSpace(a.Prompt),
				Schedule: strings.TrimSpace(a.Schedule), Mode: mode, Model: a.modelOr(""), Enabled: true, By: "agent", Origin: origin})
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			return tools.Text(fmt.Sprintf("Routine %s created: %s, %s, model=%s. Next run %s. The person can see, edit and turn it off in Settings › Automation.",
				r.ID, r.Name, r.Schedule, modelWords(r.Model), r.NextRun.Local().Format("Mon 2006-01-02 15:04"))), nil
		},
	})
	reg.Register(c, &tools.Tool{
		Name:        ToolList,
		Load:        tools.LoadDeferred,
		Description: "List routines managed from this conversation: id, name, schedule, mode, model, on/off, next run, prompt.",
		Params:      tools.Schema(map[string]any{}),
		Category:    tools.CategoryRead,
		Group:       "routines",
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			var b strings.Builder
			for _, r := range s.List() {
				if s.manages(call, r) {
					b.WriteString(describeRoutine(r) + "\n")
				}
			}
			if b.Len() == 0 {
				return tools.Text("You have no routines."), nil
			}
			return tools.Text(b.String()), nil
		},
	})
	reg.Register(c, &tools.Tool{
		Name: ToolUpdate,
		Load: tools.LoadDeferred,
		Description: "Change one of your routines: its name, prompt, schedule, mode or model, or turn it off/on (enabled). Give only what changes. " +
			"Changes other than turning it off are confirmed by the person.",
		Params: tools.Schema(map[string]any{
			"id":       tools.Prop("string", "Routine id (routine_list)."),
			"name":     tools.Prop("string", "New name."),
			"prompt":   tools.Prop("string", "New prompt."),
			"schedule": tools.Prop("string", "New schedule: daily 08:30, weekly fri 17:00, every 2h, or cron."),
			"mode":     tools.Prop("string", "read-only or sandbox."),
			"model":    tools.Prop("string", "New provider/model or provider/model@effort. An empty string restores normal routine routing. Omit to keep the current selection."),
			"enabled":  tools.Prop("boolean", "false pauses it, true resumes it."),
		}, "id"),
		Category: tools.CategoryWrite,
		Group:    "routines",
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			var a routineArgs
			if err := call.Decode(&a); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			if _, err := s.own(call, a.ID); err != nil {
				return tools.Errorf("%v", err), nil
			}
			if a.Schedule != "" {
				if err := checkAgentSchedule(a.Schedule); err != nil {
					return tools.Errorf("%v", err), nil
				}
			}
			if _, err := modeOf(a.Mode); err != nil {
				return tools.Errorf("%v", err), nil
			}
			r, err := s.Update(strings.TrimSpace(a.ID), a.apply)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			return tools.Text("Updated:\n" + describeRoutine(r)), nil
		},
	})
	reg.Register(c, &tools.Tool{
		Name:        ToolCancel,
		Load:        tools.LoadDeferred,
		Description: "Ask the person to confirm permanent deletion of one of your routines (when the person no longer wants it). To pause it instead, use routine_update with enabled: false.",
		Params:      tools.Schema(map[string]any{"id": tools.Prop("string", "Routine id (routine_list).")}, "id"),
		Category:    tools.CategoryDelete,
		Group:       "routines",
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			r, err := s.own(call, call.String("id"))
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			if a, ok := s.agents.Get(call.Agent); ok && a.Spec().Primary {
				if control, ok := kernel.Lookup[interface {
					DeleteRoutine(context.Context, string) (string, error)
				}](c, "control"); ok {
					sid, err := control.DeleteRoutine(ctx, r.ID)
					if err != nil {
						return tools.Errorf("%v", err), nil
					}
					return tools.Text(fmt.Sprintf("Deleted routine %s. Recovery snapshot %s.", r.ID, sid)), nil
				}
			}
			if err := s.Delete(r.ID); err != nil {
				return tools.Errorf("%v", err), nil
			}
			return tools.Text(fmt.Sprintf("Routine %s (%s) deleted; its earlier runs stay in its conversation.", r.ID, r.Name)), nil
		},
	})

	// Setting up or changing a routine is confirmed by the person every
	// time, with what it will do in plain words; pausing is not.
	tools.PreExecute.Use(c, func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
		name := ""
		if d.Call != nil {
			name = d.Call.Name
		}
		if name != ToolCreate && name != ToolUpdate && name != ToolCancel {
			return next(ctx, d)
		}
		out, err := next(ctx, d)
		if err != nil || out == nil || out.Verdict == tools.Deny {
			return out, err
		}
		// Profiles can load routines without the optional runmode guard.
		// Even a pause changes daemon state.
		if d.Call.Mode == agent.ModeReadOnly {
			return out.DenyWith("read-only mode does not allow schedule changes"), nil
		}
		var a routineArgs
		if err := d.Call.Decode(&a); err != nil {
			return out.DenyWith("invalid arguments: " + err.Error()), nil
		}
		if a.Model != nil && name != ToolCancel {
			if _, err := parseModel(a.modelOr("")); err != nil {
				return out.DenyWith(err.Error()), nil
			}
		}
		if d.Call.Session == nil {
			return out.DenyWith("routine needs an active conversation"), nil
		}
		scope := s.agents.ConversationScope(d.Call.Agent, d.Call.Session.ID())
		if scope == "" {
			return out.DenyWith("conversation unavailable"), nil
		}
		revision := ""
		if name == ToolUpdate || name == ToolCancel {
			r, err := s.own(*d.Call, a.ID)
			if err != nil {
				return out.DenyWith(err.Error()), nil
			}
			revision = r.revision()
			if name == ToolCancel {
				model := modelWords(r.Model)
				out.Summary = fmt.Sprintf("Delete routine “%s” · %s · model=%s", r.Name, scheduleWords(r.Schedule), model)
				out.Preview = "**Model** " + model + "\n\n**What it does**\n\n" + r.Prompt
			} else {
				pauseOnly := a.Name == "" && a.Prompt == "" && a.Schedule == "" && a.Mode == "" && a.Model == nil && a.Enabled != nil && !*a.Enabled
				if pauseOnly {
					return out, nil
				}
				if a.Schedule != "" && checkAgentSchedule(a.Schedule) != nil {
					return out, nil
				}
				if _, err := modeOf(a.Mode); err != nil {
					return out, nil
				}
				merged := r
				a.apply(&merged)
				model := modelWords(merged.Model)
				out.Summary = fmt.Sprintf("Change routine “%s”: %s · %s · model=%s · enabled=%t", merged.Name, scheduleWords(merged.Schedule), modeWords(merged.Mode), model, merged.Enabled)
				out.Preview = "**Model** " + model + "\n\n**What it does**\n\n" + merged.Prompt
			}
		} else {
			// what the tool would refuse anyway is not asked about
			mode, err := modeOf(a.Mode)
			if err != nil || strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Prompt) == "" || checkAgentSchedule(a.Schedule) != nil {
				return out, nil
			}
			model := modelWords(a.modelOr(""))
			out.Summary = fmt.Sprintf("Set up routine “%s”: %s · %s · model=%s", strings.TrimSpace(a.Name), scheduleWords(a.Schedule), modeWords(mode), model)
			out.Preview = "**Model** " + model + "\n\n**What each run does**\n\n" + strings.TrimSpace(a.Prompt)
		}
		previous := out.Recheck
		out.ReviewScope += "|routine:" + scope + ":" + revision
		out.Recheck = func(ctx context.Context) error {
			if previous != nil {
				if err := previous(ctx); err != nil {
					return err
				}
			}
			if s.agents.ConversationScope(d.Call.Agent, d.Call.Session.ID()) != scope {
				return fmt.Errorf("the conversation changed during review")
			}
			if revision != "" {
				latest, err := s.own(*d.Call, a.ID)
				if err != nil || latest.revision() != revision {
					return fmt.Errorf("the routine changed during review")
				}
			}
			return nil
		}
		out.RequireApproval("routines: confirm creation, changes and deletion")
		out.Rememberable, out.ConfirmRemember = false, false
		return out, nil
	})
}
