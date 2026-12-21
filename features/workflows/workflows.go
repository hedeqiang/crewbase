// Package workflows implements Workflows (PRD R-3, R-5): reusable pipelines
// "trigger → serial / parallel multi-agent steps → approval gates". A
// workflow is a plugin-provided strategy on top of the agent loop, not part
// of it: agent steps are ordinary tagged inputs in the run's own session.
//
// Definitions are JSON files (`<dir>/workflows/<id>.json`); timed and
// webhook triggers go through the schedule service (owner "workflow";
// manual workflows have no job). Every run gets its own session (kind
// "workflow") and its state is folded from that session's workflow/run and
// workflow/step events, so it survives restarts and can be rerun from a
// failed step reusing the recorded outputs of the steps before it.
package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
)

const ServiceKey = "workflows"

// Owner is the schedule owner kind of workflow triggers.
const Owner = "workflow"

// SessionKind is the session kind of workflow runs.
const SessionKind = "workflow"

// Session event types.
const (
	TypeRun  = "workflow/run"
	TypeStep = "workflow/step"
)

// Step kinds.
const (
	KindAgent    = "agent"
	KindParallel = "parallel"
	KindApproval = "approval"
)

// Triggers other than a schedule spec.
const (
	TriggerManual  = "manual"
	TriggerWebhook = "webhook"
)

// Run and step statuses.
const (
	StatusRunning   = "running"
	StatusWaiting   = "waiting" // approval step waiting for a person
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"
)

// MaxRecordedOutput bounds outputs recorded in workflow/step events.
const MaxRecordedOutput = 16000

// Step is one pipeline step.
type Step struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind"` // agent | parallel | approval
	// Agent steps.
	AcceptanceCriteria []string `json:"acceptanceCriteria,omitempty"`
	Deliverables       []string `json:"deliverables,omitempty"`
	Agent              string   `json:"agent,omitempty"`
	// Prompt is a template: {{input}} (trigger payload / manual input),
	// {{prev}} (previous step output), {{steps.<id>}} (a named step's output).
	Prompt string `json:"prompt,omitempty"`
	Mode   string `json:"mode,omitempty"` // read-only | sandbox (default); host is forbidden
	// Timeout bounds an agent step, from being queued to the end of its
	// turn: a Go duration ("45m", "2h"). Empty or "0" uses the default
	// (Config.StepTimeout, 30 minutes). When it passes, the agent's turn
	// is stopped and the step fails with "timed out after …", like any
	// failed step (the run fails and can be rerun from it). On a parallel
	// step it is the default of its sub-steps; approval steps wait for a
	// person and take none.
	Timeout string `json:"timeout,omitempty"`
	// Parallel steps: agent steps run concurrently, outputs joined.
	Parallel []Step `json:"parallel,omitempty"`
	// Approval steps.
	Approval *ApprovalGate `json:"approval,omitempty"`
}

// ApprovalGate configures an approval step.
type ApprovalGate struct {
	Summary string `json:"summary,omitempty"` // template, shown on the approval card
}

// Participant pins the identity behind an agent name. Recreating the
// same name or moving teams requires reviewing and saving the workflow.
type Participant struct {
	Team    string    `json:"team"`
	Created time.Time `json:"created"`
}

// Workflow is a persisted definition.
type Workflow struct {
	Participants map[string]Participant `json:"participants,omitempty"`
	MissPolicy   schedule.MissPolicy    `json:"missPolicy,omitempty"`

	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Trigger     string    `json:"trigger"` // manual | schedule spec | webhook
	Steps       []Step    `json:"steps"`
	Created     time.Time `json:"created,omitzero"`
	Updated     time.Time `json:"updated,omitzero"`
}

// View is a workflow with its trigger state.
type View struct {
	Miss          *schedule.Miss `json:"miss,omitempty"`
	ScheduleError string         `json:"scheduleError,omitempty"`

	Workflow
	Job     string    `json:"job,omitempty"`  // schedule job id
	Hook    string    `json:"hook,omitempty"` // webhook path
	Secret  string    `json:"secret,omitempty"`
	NextRun time.Time `json:"nextRun,omitzero"`
	LastRun time.Time `json:"lastRun,omitzero"`
}

// RunEvent is the payload of workflow/run. The first event of a run carries
// the definition snapshot; later ones carry the status changes.
type RunEvent struct {
	Run        string    `json:"run"`
	Workflow   string    `json:"workflow"`
	Status     string    `json:"status"`
	Trigger    string    `json:"trigger,omitempty"` // manual | schedule | webhook | rerun
	Input      string    `json:"input,omitempty"`
	RerunOf    string    `json:"rerunOf,omitempty"`
	FromStep   string    `json:"fromStep,omitempty"`
	Output     string    `json:"output,omitempty"`
	Error      string    `json:"error,omitempty"`
	Definition *Workflow `json:"definition,omitempty"`
}

// StepEvent is the payload of workflow/step.
type StepEvent struct {
	Truncated bool   `json:"truncated,omitempty"`
	Step      string `json:"step"`
	Group     string `json:"group,omitempty"` // parent parallel step
	Kind      string `json:"kind"`
	Agent     string `json:"agent,omitempty"`
	Status    string `json:"status"`
	Input     string `json:"input,omitempty"` // queued input id (agent steps)
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
	Reused    bool   `json:"reused,omitempty"` // output reused from RerunOf
}

// StepView is the folded state of one step.
type StepView struct {
	inputID   string    // internal link to the agent turn that ran this step
	Truncated bool      `json:"truncated,omitempty"`
	ID        string    `json:"id"`
	Group     string    `json:"group,omitempty"`
	Kind      string    `json:"kind"`
	Agent     string    `json:"agent,omitempty"`
	Status    string    `json:"status"`
	Output    string    `json:"output,omitempty"`
	Error     string    `json:"error,omitempty"`
	Reused    bool      `json:"reused,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	Ended     time.Time `json:"ended,omitzero"`
}

// RunView is the folded state of one run (run id = session id).
type RunView struct {
	ID       string     `json:"id"`
	Workflow string     `json:"workflow"`
	Name     string     `json:"name"`
	Status   string     `json:"status"`
	Trigger  string     `json:"trigger,omitempty"`
	Input    string     `json:"input,omitempty"`
	RerunOf  string     `json:"rerunOf,omitempty"`
	FromStep string     `json:"fromStep,omitempty"`
	Output   string     `json:"output,omitempty"`
	Error    string     `json:"error,omitempty"`
	Started  time.Time  `json:"started"`
	Ended    time.Time  `json:"ended,omitzero"`
	Steps    []StepView `json:"steps"`
	// Definition is the snapshot the run started with.
	Definition *Workflow `json:"definition,omitempty"`
}

// Done reports whether the run reached a final status.
func (r RunView) Done() bool { return r.Status != StatusRunning && r.Status != "" }

// Step returns a step's view.
func (r RunView) Step(id string) (StepView, bool) {
	for _, s := range r.Steps {
		if s.ID == id {
			return s, true
		}
	}
	return StepView{}, false
}

// ---------------------------------------------------------------- validation

var (
	idRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	stepRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	tplRe  = regexp.MustCompile(`\{\{\s*(input|prev|steps\.([A-Za-z0-9_-]+))\s*\}\}`)
	slugRe = regexp.MustCompile(`[^a-z0-9-]+`)
)

func refs(tpl string) []string {
	var out []string
	for _, m := range tplRe.FindAllStringSubmatch(tpl, -1) {
		if m[2] != "" {
			out = append(out, m[2])
		}
	}
	return out
}

// Render expands a step template.
func Render(tpl, input, prev string, outputs map[string]string) string {
	return tplRe.ReplaceAllStringFunc(tpl, func(m string) string {
		sm := tplRe.FindStringSubmatch(m)
		switch {
		case sm[1] == "input":
			return input
		case sm[1] == "prev":
			return prev
		default:
			return outputs[sm[2]]
		}
	})
}

func checkMode(m string) error {
	switch m {
	case "", agent.ModeReadOnly, agent.ModeAsk, agent.ModeSandbox:
		return nil
	case agent.ModeHost:
		return errors.New("workflow steps cannot run in host mode")
	}
	return fmt.Errorf("unknown mode %q", m)
}

func (s *Service) checkAgentStep(st *Step) error {
	if err := agent.CheckRequirements(st.AcceptanceCriteria, st.Deliverables); err != nil {
		return err
	}
	if st.Agent == "" {
		return fmt.Errorf("step %s: agent is required", st.ID)
	}
	// An agent that exists but may not run steps is named with the reason:
	// "unknown agent" sends the person looking for a typo that is not there.
	a, ok := s.agents.Get(st.Agent)
	switch {
	case !ok:
		return fmt.Errorf("step %s: unknown agent %q", st.ID, st.Agent)
	case a.Spec().Primary:
		return fmt.Errorf("step %s: %q is your private assistant, which workflows cannot use; pick another agent", st.ID, a.Spec().Name)
	case a.IsChat():
		return fmt.Errorf("step %s: %q is a chat, not an agent; workflows run their steps on agents", st.ID, a.Spec().Name)
	case a.Spec().Ephemeral:
		return fmt.Errorf("step %s: %q is a temporary helper that will be gone when the workflow runs; pick a lasting agent", st.ID, a.Spec().Name)
	}
	if strings.TrimSpace(st.Prompt) == "" {
		return fmt.Errorf("step %s: prompt is required", st.ID)
	}
	if err := checkMode(st.Mode); err != nil {
		return fmt.Errorf("step %s: %w", st.ID, err)
	}
	if err := checkTimeout(st.Timeout); err != nil {
		return fmt.Errorf("step %s: %w", st.ID, err)
	}
	if st.Mode == "" {
		st.Mode = agent.ModeSandbox
	}
	return nil
}

// DefaultStepTimeout bounds an agent step that sets no timeout.
const DefaultStepTimeout = 30 * time.Minute

// parseTimeout reads Step.Timeout; 0 means "the default".
func parseTimeout(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("timeout %q: want a duration such as 30m or 2h", s)
	}
	if d < 0 {
		return 0, fmt.Errorf("timeout %q must not be negative", s)
	}
	return d, nil
}

func checkTimeout(s string) error {
	_, err := parseTimeout(s)
	return err
}

// stepTimeout is how long st may run: its own timeout, else its parallel
// group's (group), else the service default.
func (s *Service) stepTimeout(st Step, group string) time.Duration {
	for _, v := range []string{st.Timeout, group} {
		if d, _ := parseTimeout(v); d > 0 {
			return d
		}
	}
	if s.defTimeout > 0 {
		return s.defTimeout
	}
	return DefaultStepTimeout
}

// Check validates and normalizes a definition without touching state:
// unique step ids, known agents, no host mode, referenced steps exist and
// come earlier, a valid trigger.
func (s *Service) Check(wf Workflow) (Workflow, error) {
	wf.Name = strings.TrimSpace(wf.Name)
	if wf.Name == "" {
		return wf, errors.New("name is required")
	}
	if wf.ID != "" && !idRe.MatchString(wf.ID) {
		return wf, fmt.Errorf("invalid workflow id %q", wf.ID)
	}
	if err := wf.MissPolicy.Validate(); err != nil {
		return wf, err
	}
	switch wf.Trigger {
	case "", TriggerManual:
		wf.Trigger = TriggerManual
	case TriggerWebhook:
	default:
		if _, err := schedule.Parse(wf.Trigger); err != nil {
			return wf, fmt.Errorf("trigger: %w", err)
		}
	}
	if len(wf.Steps) == 0 {
		return wf, errors.New("a workflow needs at least one step")
	}
	steps := make([]Step, len(wf.Steps))
	copy(steps, wf.Steps)
	pos := map[string]int{} // step id → top-level index
	type pendingRef struct {
		at        int
		step, ref string
	}
	var pending []pendingRef
	for i := range steps {
		st := &steps[i]
		if !stepRe.MatchString(st.ID) {
			return wf, fmt.Errorf("step %d: invalid id %q", i+1, st.ID)
		}
		if _, dup := pos[st.ID]; dup {
			return wf, fmt.Errorf("duplicate step id %q", st.ID)
		}
		pos[st.ID] = i
		if st.Kind == "" {
			st.Kind = KindAgent
			if len(st.Parallel) > 0 {
				st.Kind = KindParallel
			}
		}
		var tpls []string
		switch st.Kind {
		case KindAgent:
			if len(st.Parallel) > 0 {
				return wf, fmt.Errorf("step %s: only parallel steps have sub-steps", st.ID)
			}
			if err := s.checkAgentStep(st); err != nil {
				return wf, err
			}
			tpls = append(tpls, st.Prompt)
		case KindParallel:
			if len(st.Parallel) == 0 {
				return wf, fmt.Errorf("step %s: parallel step needs sub-steps", st.ID)
			}
			if err := checkTimeout(st.Timeout); err != nil {
				return wf, fmt.Errorf("step %s: %w", st.ID, err)
			}
			subs := make([]Step, len(st.Parallel))
			copy(subs, st.Parallel)
			for j := range subs {
				sub := &subs[j]
				if !stepRe.MatchString(sub.ID) {
					return wf, fmt.Errorf("step %s: sub-step %d: invalid id %q", st.ID, j+1, sub.ID)
				}
				if _, dup := pos[sub.ID]; dup {
					return wf, fmt.Errorf("duplicate step id %q", sub.ID)
				}
				pos[sub.ID] = i
				if sub.Kind == "" {
					sub.Kind = KindAgent
				}
				if sub.Kind != KindAgent || len(sub.Parallel) > 0 {
					return wf, fmt.Errorf("step %s: sub-steps of a parallel step must be agent steps", sub.ID)
				}
				if err := s.checkAgentStep(sub); err != nil {
					return wf, err
				}
				tpls = append(tpls, sub.Prompt)
			}
			st.Parallel = subs
			st.Agent, st.Prompt, st.Mode = "", "", ""
		case KindApproval:
			if len(st.Parallel) > 0 || st.Agent != "" {
				return wf, fmt.Errorf("step %s: approval steps have no agent or sub-steps", st.ID)
			}
			if st.Timeout != "" {
				return wf, fmt.Errorf("step %s: approval steps wait for a person and take no timeout", st.ID)
			}
			if st.Approval == nil {
				st.Approval = &ApprovalGate{}
			}
			tpls = append(tpls, st.Approval.Summary)
		default:
			return wf, fmt.Errorf("step %s: unknown kind %q", st.ID, st.Kind)
		}
		for _, t := range tpls {
			for _, ref := range refs(t) {
				pending = append(pending, pendingRef{i, st.ID, ref})
			}
		}
	}
	for _, r := range pending {
		p, ok := pos[r.ref]
		if !ok {
			return wf, fmt.Errorf("step %s: {{steps.%s}} refers to an unknown step", r.step, r.ref)
		}
		if p >= r.at {
			return wf, fmt.Errorf("step %s: {{steps.%s}} must refer to an earlier step", r.step, r.ref)
		}
	}
	wf.Steps = steps
	// Never trust participant information supplied by an API client.
	wf.Participants = nil
	for _, id := range agentIDs(wf) {
		a, ok := s.agents.Get(id)
		if !ok {
			return wf, fmt.Errorf("unknown agent %q", id)
		}
		sp := a.Spec()
		if wf.Participants == nil {
			wf.Participants = map[string]Participant{}
		}
		wf.Participants[id] = Participant{sp.TeamID(), sp.Created}
	}
	return cloneWorkflow(wf), nil
}

func agentIDs(wf Workflow) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, st := range wf.Steps {
		add(st.Agent)
		for _, sub := range st.Parallel {
			add(sub.Agent)
		}
	}
	return out
}

// ---------------------------------------------------------------- service

type liveRun struct {
	id     string
	source string
	wf     Workflow
	ss     *session.Session
	input  string
	cancel context.CancelFunc
	done   chan struct{}
}

// Service is the `workflows` service.
type Service struct {
	c        *kernel.Context
	sched    *schedule.Service
	agents   *agent.Registry
	sessions *session.Store
	dir      string // "" = definitions in memory only
	// defTimeout bounds agent steps without a timeout of their own
	// (Config.StepTimeout; 0 = DefaultStepTimeout).
	defTimeout time.Duration

	// Serialise definition + trigger writes separately from live runs.
	editMu sync.Mutex
	mu     sync.Mutex
	defs   map[string]Workflow
	index  map[string][]string // workflow id → run ids
	live   map[string]*liveRun
}

// ---------------------------------------------------------------- runs

// Start runs a workflow now with input (manual run).
func (s *Service) Start(id, input string) (RunView, error) {
	return s.startTrigger(id, input, TriggerManual)
}

func (s *Service) startTrigger(id, input, trigger string) (RunView, error) {
	s.mu.Lock()
	wf, ok := s.defs[id]
	s.mu.Unlock()
	if !ok {
		return RunView{}, fmt.Errorf("workflow %s not found", id)
	}
	return s.start(wf, input, RunEvent{Trigger: trigger}, 0, nil, nil)
}

// fire accepts a delivery only for the workflow version that was scheduled.
func (s *Service) fire(_ context.Context, f schedule.Firing) error {
	var p triggerRef
	if err := json.Unmarshal(f.Job.Payload, &p); err != nil {
		return fmt.Errorf("invalid workflow trigger: %w", err)
	}
	trig := "schedule"
	if f.Job.IsWebhook() {
		trig = TriggerWebhook
	}
	// A claim can arrive after the scheduler writes a new trigger but
	// before the corresponding definition is published.
	s.editMu.Lock()
	s.mu.Lock()
	wf, ok := s.defs[p.Workflow]
	s.mu.Unlock()
	s.editMu.Unlock()
	if !ok || (p.Version != "" && p.Version != wf.Updated.Format(time.RFC3339Nano)) {
		return errors.New("scheduled workflow changed")
	}
	// A run slower than its schedule must not have another started beside
	// it at every firing; a webhook brings a new event each time.
	if !f.Job.IsWebhook() && s.running(wf.ID) {
		s.c.Log().Info("workflow still running: scheduled firing skipped", "workflow", wf.ID)
		return nil
	}
	_, err := s.start(wf, inputFromBody(f.Body), RunEvent{Trigger: trig}, 0, nil, nil)
	return err
}

// running reports whether a run of workflow id is live.
func (s *Service) running(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, lr := range s.live {
		if lr.wf.ID == id {
			return true
		}
	}
	return false
}

// inputFromBody turns a trigger payload into {{input}}: a JSON string is
// unquoted, {"input": "..."} is unwrapped, anything else is used verbatim.
func inputFromBody(b json.RawMessage) string {
	if len(b) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(b, &str) == nil {
		return str
	}
	var obj struct {
		Input *string `json:"input"`
	}
	if json.Unmarshal(b, &obj) == nil && obj.Input != nil {
		return *obj.Input
	}
	return string(b)
}

// current rechecks the saved definition and identities before dispatch.
func (s *Service) current(wf Workflow, source string) error {
	s.mu.Lock()
	cur, ok := s.defs[wf.ID]
	s.mu.Unlock()
	if !ok || !cur.Created.Equal(wf.Created) || !cur.Updated.Equal(wf.Updated) {
		return errors.New("workflow changed or removed; start a new run")
	}
	if source != "" {
		m, err := s.sessions.Meta(source)
		if err != nil || m.Deleted || m.Kind != SessionKind {
			return errors.New("original run no longer available")
		}
	}
	for _, id := range agentIDs(wf) {
		a, exists := s.agents.Get(id)
		who, known := wf.Participants[id]
		if !exists || !known {
			return fmt.Errorf("workflow agent %s unavailable; review workflow", id)
		}
		sp := a.Spec()
		if sp.Ephemeral || sp.Kind == agent.KindChat || sp.Primary || who.Team != sp.TeamID() || !who.Created.Equal(sp.Created) {
			return fmt.Errorf("workflow agent %s changed; review workflow", id)
		}
	}
	return nil
}

func (s *Service) start(wf Workflow, input string, head RunEvent, from int, reused []StepEvent, outputs map[string]string) (RunView, error) {
	if s.c.Disposed() {
		return RunView{}, errors.New("workflows service stopped")
	}
	if err := s.current(wf, head.RerunOf); err != nil {
		return RunView{}, err
	}
	var teams []string
	for _, id := range agentIDs(wf) {
		if team := wf.Participants[id].Team; !slices.Contains(teams, team) {
			teams = append(teams, team)
		}
	}
	ss, err := s.sessions.Create(session.Meta{Kind: SessionKind, Title: wf.Name, Agents: agentIDs(wf), SourceTeams: teams})
	if err != nil {
		return RunView{}, err
	}
	head.Run, head.Workflow, head.Status, head.Input = ss.ID(), wf.ID, StatusRunning, input
	def := wf
	head.Definition = &def
	if _, err := ss.Append(TypeRun, "", head); err != nil {
		return RunView{}, err
	}

	if outputs == nil {
		outputs = map[string]string{}
	}
	ctx, cancel := context.WithCancel(s.c.Context())
	lr := &liveRun{id: ss.ID(), source: head.RerunOf, wf: wf, ss: ss, input: input, cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	s.live[lr.id] = lr
	s.index[wf.ID] = append(s.index[wf.ID], lr.id)
	s.mu.Unlock()
	view := buildRun(ss)
	s.c.Go(func(context.Context) {
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.live, lr.id)
			s.mu.Unlock()
			close(lr.done)
		}()
		s.execute(ctx, lr, from, outputs, reused)
	})
	return view, nil
}

type stepErr struct {
	status string
	msg    string
}

func (e *stepErr) Error() string { return e.msg }

func failWith(status, format string, a ...any) error {
	return &stepErr{status: status, msg: fmt.Sprintf(format, a...)}
}

func statusOf(ctx context.Context, err error) (string, string) {
	if err == nil {
		return StatusCompleted, ""
	}
	var se *stepErr
	if errors.As(err, &se) {
		return se.status, se.msg
	}
	if ctx.Err() != nil {
		return StatusCancelled, "cancelled"
	}
	return StatusFailed, err.Error()
}

func (s *Service) execute(ctx context.Context, lr *liveRun, from int, outputs map[string]string, reused []StepEvent) {
	prev := lr.input
	// A one-time decision belongs to its original run. Recheck each gate
	// before importing the next block of completed work.
	for _, st := range lr.wf.Steps[:from] {
		if ctx.Err() != nil {
			s.finish(lr, StatusCancelled, "", "cancelled")
			return
		}
		if st.Kind == KindApproval {
			out, err := s.runApproval(ctx, lr, st, prev, outputs)
			if err != nil {
				status, msg := statusOf(ctx, err)
				s.finish(lr, status, "", fmt.Sprintf("step %s: %s", st.ID, msg))
				return
			}
			outputs[st.ID] = out
		} else {
			for _, ev := range reused {
				if ev.Step == st.ID || ev.Group == st.ID {
					s.record(lr, ev)
				}
			}
		}
		prev = outputs[st.ID]
	}
	for i := from; i < len(lr.wf.Steps); i++ {
		st := lr.wf.Steps[i]
		if ctx.Err() != nil {
			s.finish(lr, StatusCancelled, "", "cancelled")
			return
		}
		out, err := s.runStep(ctx, lr, st, prev, outputs)
		if err != nil {
			status, msg := statusOf(ctx, err)
			s.finish(lr, status, "", fmt.Sprintf("step %s: %s", st.ID, msg))
			return
		}
		outputs[st.ID] = out
		prev = out
	}
	s.finish(lr, StatusCompleted, prev, "")
}

// interrupted is the error of a run or step that the process stopping cut
// off (cleanly or not).
const (
	interruptedRun  = "interrupted: the process stopped during the run; rerun from the failed step"
	interruptedStep = "interrupted: the process stopped during this step"
)

// stopping reports whether the service itself is going away (shutdown or
// reload). Its context ends every live run, which then looks cancelled, but
// nobody cancelled it: the history must say it was interrupted, the same as
// after a crash, not that a person stopped it.
func (s *Service) stopping() bool { return s.c.Context().Err() != nil }

func (s *Service) finish(lr *liveRun, status, output, msg string) {
	if status == StatusCancelled && s.stopping() {
		status, msg = StatusFailed, interruptedRun
	}
	ev := RunEvent{Run: lr.id, Workflow: lr.wf.ID, Status: status, Output: textutil.TruncateBytes(output, MaxRecordedOutput), Error: msg}
	_, _ = lr.ss.Append(TypeRun, "", ev)
	RunFinished.Emit(s.c, RunDone{RunEvent: ev, Name: lr.wf.Name, Agents: agentIDs(lr.wf)})
}

// RunDone is a finished workflow run (RunFinished).
type RunDone struct {
	RunEvent
	Name   string   `json:"name"`
	Agents []string `json:"agents,omitempty"`
}

// RunFinished is emitted when a workflow run ends (completed, failed,
// cancelled).
var RunFinished = kernel.NewEmit[RunDone]("workflow/run-finished")

// StartTriggered runs a workflow now, recording what triggered it
// (webhook, …).
func (s *Service) StartTriggered(id, input, trigger string) (RunView, error) {
	return s.startTrigger(id, input, trigger)
}

func (s *Service) record(lr *liveRun, ev StepEvent) {
	if ev.Status == StatusCancelled && s.stopping() {
		ev.Status, ev.Error = StatusFailed, interruptedStep
	}
	ev.Truncated = len(ev.Output) > MaxRecordedOutput
	ev.Output = textutil.TruncateBytes(ev.Output, MaxRecordedOutput)
	_, _ = lr.ss.Append(TypeStep, ev.Agent, ev)
}

// Only the run goroutine writes outputs. Parallel children read the
// completed steps and publish their results together after the join.
func (s *Service) runStep(ctx context.Context, lr *liveRun, st Step, prev string, outputs map[string]string) (string, error) {
	switch st.Kind {
	case KindAgent:
		return s.runAgentStep(ctx, lr, st, "", s.stepTimeout(st, ""), Render(st.Prompt, lr.input, prev, outputs))
	case KindApproval:
		return s.runApproval(ctx, lr, st, prev, outputs)
	case KindParallel:
		s.record(lr, StepEvent{Step: st.ID, Kind: KindParallel, Status: StatusRunning})
		gctx, cancel := context.WithCancel(ctx)
		defer cancel()
		results := make([]string, len(st.Parallel))
		errs := make([]error, len(st.Parallel))
		var wg sync.WaitGroup
		for j, sub := range st.Parallel {
			// A partial retry only supplies outputs for completed siblings
			// of this exact group, after the earlier gates have passed.
			if out, reused := outputs[sub.ID]; reused {
				results[j] = out
				s.record(lr, StepEvent{Step: sub.ID, Group: st.ID, Kind: sub.Kind, Agent: sub.Agent, Status: StatusCompleted, Output: out, Reused: true})
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				out, err := s.runAgentStep(gctx, lr, sub, st.ID, s.stepTimeout(sub, st.Timeout), Render(sub.Prompt, lr.input, prev, outputs))
				results[j], errs[j] = out, err
				if err != nil {
					cancel() // first failure stops the siblings
				}
			}()
		}
		wg.Wait()
		// Report the root cause, not the siblings cancelled because of it.
		var first error
		for j, err := range errs {
			if err == nil {
				continue
			}
			wrapped := fmt.Errorf("%s: %w", st.Parallel[j].ID, err)
			if first == nil {
				first = wrapped
			}
			if status, _ := statusOf(gctx, err); status != StatusCancelled {
				first = wrapped
				break
			}
		}
		if first != nil {
			status, _ := statusOf(ctx, first)
			msg := first.Error()
			if ctx.Err() == nil && status == StatusCancelled {
				status = StatusFailed
			}
			s.record(lr, StepEvent{Step: st.ID, Kind: KindParallel, Status: status, Error: msg})
			return "", &stepErr{status: status, msg: msg}
		}
		var b strings.Builder
		for j, sub := range st.Parallel {
			outputs[sub.ID] = results[j]
			if j > 0 {
				b.WriteString("\n\n")
			}
			title := sub.Name
			if title == "" {
				title = sub.ID
			}
			b.WriteString("## " + title + "\n" + results[j])
		}
		s.record(lr, StepEvent{Step: st.ID, Kind: KindParallel, Status: StatusCompleted, Output: b.String()})
		return b.String(), nil
	}
	return "", failWith(StatusFailed, "unknown step kind %q", st.Kind)
}

func (s *Service) runApproval(ctx context.Context, lr *liveRun, st Step, prev string, outputs map[string]string) (string, error) {
	summary := ""
	if st.Approval != nil {
		summary = Render(st.Approval.Summary, lr.input, prev, outputs)
	}
	if strings.TrimSpace(summary) == "" {
		name := st.Name
		if name == "" {
			name = st.ID
		}
		summary = fmt.Sprintf("Workflow %q: continue past %q?", lr.wf.Name, name)
	}
	s.record(lr, StepEvent{Step: st.ID, Kind: KindApproval, Status: StatusWaiting})
	d := approval.Decision{Outcome: approval.OutcomeUnavailable, Message: "approval service unavailable"}
	if svc, ok := kernel.Lookup[*approval.Service](s.c, approval.ServiceKey); ok {
		d = svc.Ask(ctx, lr.ss, approval.Request{
			CallID: lr.id + "/" + st.ID, Session: lr.id, Tool: "workflow", Category: "workflow",
			Summary: oneLine(summary, 160), Preview: textutil.TruncateRunes(prev, 4000), Reason: "workflow approval gate", Rememberable: false,
		})
	}
	if d.Outcome == approval.OutcomeAllowedOnce {
		if err := s.current(lr.wf, lr.source); err != nil {
			s.record(lr, StepEvent{Step: st.ID, Kind: KindApproval, Status: StatusFailed, Error: err.Error()})
			return "", err
		}
		s.record(lr, StepEvent{Step: st.ID, Kind: KindApproval, Status: StatusCompleted, Output: prev})
		return prev, nil // the gate passes the previous output through
	}
	status := StatusRejected
	if ctx.Err() != nil {
		status = StatusCancelled
	}
	msg := string(d.Outcome)
	if d.Message != "" {
		msg += ": " + d.Message
	}
	s.record(lr, StepEvent{Step: st.ID, Kind: KindApproval, Status: status, Error: msg})
	return "", &stepErr{status: status, msg: msg}
}

// A workflow may be changed, cancelled or interrupted between enqueue
// and claim. Validate again before recording the prompt or calling a model.
func (s *Service) beforeStep(ctx context.Context, in *agent.Input, next kernel.Next[*agent.Input, *agent.Input]) (*agent.Input, error) {
	if strings.HasPrefix(in.Tag, "workflow:") {
		s.mu.Lock()
		run := s.live[in.Session]
		s.mu.Unlock()
		if run == nil || run.ss.Meta().Deleted || !strings.HasPrefix(in.Tag, "workflow:"+run.id+":") {
			return nil, errors.New("workflow run no longer active")
		}
		if err := s.current(run.wf, run.source); err != nil {
			return nil, err
		}
	}
	return next(ctx, in)
}

// runAgentStep queues text for st's agent and waits for the turn, at most
// limit (then the turn is stopped and the step fails as timed out).
func (s *Service) runAgentStep(ctx context.Context, lr *liveRun, st Step, group string, limit time.Duration, text string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if lr.ss.Meta().Deleted {
		return "", errors.New("run deleted")
	}
	a, ok := s.agents.Get(st.Agent)
	if err := s.current(lr.wf, lr.source); err != nil {
		return "", err
	}
	if !ok {
		msg := fmt.Sprintf("agent %s not found", st.Agent)
		s.record(lr, StepEvent{Step: st.ID, Group: group, Kind: KindAgent, Agent: st.Agent, Status: StatusFailed, Error: msg})
		return "", failWith(StatusFailed, "%s", msg)
	}
	mode := st.Mode
	if mode == "" || mode == agent.ModeHost {
		mode = agent.ModeSandbox
	}
	tag := "workflow:" + lr.id + ":" + st.ID
	stepCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	e, err := agentloop.RunInput(stepCtx, s.c, a, agent.Input{
		AcceptanceCriteria: st.AcceptanceCriteria, Deliverables: st.Deliverables,
		Session: lr.id, Text: text, From: "workflow", Mode: agent.Stricter(mode, a.Mode()), Tag: tag,
	}, func(in agent.Input) {
		s.record(lr, StepEvent{Step: st.ID, Group: group, Kind: KindAgent, Agent: a.ID(), Status: StatusRunning, Input: in.ID})
	})
	if err != nil {
		status, msg := StatusFailed, "enqueue: "+err.Error()
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			msg = fmt.Sprintf("timed out after %s", limit)
		} else if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			status, msg = StatusCancelled, "cancelled"
		}
		s.record(lr, StepEvent{Step: st.ID, Group: group, Kind: KindAgent, Agent: a.ID(), Status: status, Error: msg})
		return "", failWith(status, "%s", msg)
	}
	out := e.Text
	if e.Status == "completed" && strings.TrimSpace(out) == "" {
		e.Status, e.Error = "incomplete", "agent returned no output"
	}
	switch e.Status {
	case "completed":
		s.record(lr, StepEvent{Step: st.ID, Group: group, Kind: KindAgent, Agent: a.ID(), Status: StatusCompleted, Input: e.Input.ID, Output: out})
		return out, nil
	case "cancelled":
		status := StatusCancelled
		if ctx.Err() == nil {
			status = StatusFailed // stopped from outside the workflow
		}
		s.record(lr, StepEvent{Step: st.ID, Group: group, Kind: KindAgent, Agent: a.ID(), Status: status, Input: e.Input.ID, Error: "agent turn cancelled"})
		return "", failWith(status, "agent turn cancelled")
	default:
		msg := e.Error
		if msg == "" {
			msg = "agent turn " + e.Status
		}
		s.record(lr, StepEvent{Step: st.ID, Group: group, Kind: KindAgent, Agent: a.ID(), Status: StatusFailed, Input: e.Input.ID, Error: msg})
		return "", failWith(StatusFailed, "%s", msg)
	}
}

// Cancel stops a running run.
func (s *Service) Cancel(runID string) error {
	s.mu.Lock()
	lr, ok := s.live[runID]
	s.mu.Unlock()
	if ok {
		lr.cancel()
		return nil
	}
	rv, err := s.Run(runID)
	if err != nil {
		return err
	}
	if rv.Done() {
		return fmt.Errorf("run %s is already %s", runID, rv.Status)
	}
	ss, err := s.sessions.Get(runID)
	if err != nil {
		return err
	}
	_, err = ss.Append(TypeRun, "", RunEvent{Run: runID, Workflow: rv.Workflow, Status: StatusCancelled, Error: "cancelled"})
	return err
}

// Wait blocks until a live run finishes (or ctx ends) and returns its state.
func (s *Service) Wait(ctx context.Context, runID string) (RunView, error) {
	s.mu.Lock()
	lr, ok := s.live[runID]
	s.mu.Unlock()
	if ok {
		select {
		case <-lr.done:
		case <-ctx.Done():
			return RunView{}, ctx.Err()
		}
	}
	return s.Run(runID)
}

// Run returns a run's state, folded from its session events.
func (s *Service) Run(runID string) (RunView, error) {
	ss, err := s.sessions.Get(runID)
	if err != nil || ss.Meta().Deleted || ss.Meta().Kind != SessionKind {
		return RunView{}, fmt.Errorf("run %s not found", runID)
	}
	rv := buildRun(ss)
	if rv.Workflow == "" {
		return RunView{}, fmt.Errorf("run %s not found", runID)
	}
	return rv, nil
}

// Runs lists a workflow's runs, newest first.
func (s *Service) Runs(id string) ([]RunView, error) {
	s.mu.Lock()
	_, ok := s.defs[id]
	ids := append([]string(nil), s.index[id]...)
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("workflow %s not found", id)
	}
	out := make([]RunView, 0, len(ids))
	for _, rid := range ids {
		if rv, err := s.Run(rid); err == nil {
			out = append(out, rv)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Started.After(out[j].Started) })
	return out, nil
}

// Rerun starts a new run of the run's workflow (current definition) from
// step fromStep ("" = the first step that did not complete), reusing the
// recorded outputs of every step before it.
func (s *Service) Rerun(runID, fromStep string) (RunView, error) {
	src, err := s.Run(runID)
	if err != nil {
		return RunView{}, err
	}
	if !src.Done() {
		return RunView{}, fmt.Errorf("run %s is still running", runID)
	}
	s.mu.Lock()
	wf, ok := s.defs[src.Workflow]
	s.mu.Unlock()
	if !ok {
		return RunView{}, fmt.Errorf("workflow %s no longer exists", src.Workflow)
	}
	if src.Definition == nil || !maps.Equal(src.Definition.Participants, wf.Participants) || !reflect.DeepEqual(src.Definition.Steps, wf.Steps) || !src.Definition.Created.Equal(wf.Created) {
		return RunView{}, errors.New("workflow steps changed since this run; start a new run")
	}
	retryMissing := fromStep == ""
	if retryMissing {
		for _, st := range wf.Steps {
			if sv, ok := src.Step(st.ID); !ok || sv.Status != StatusCompleted {
				fromStep = st.ID
				break
			}
		}
		if fromStep == "" {
			return RunView{}, errors.New("every step completed; name the step to rerun from")
		}
	}
	from := -1
	for i, st := range wf.Steps {
		if st.ID == fromStep {
			from = i
		}
	}
	if from < 0 {
		return RunView{}, fmt.Errorf("unknown top-level step %q", fromStep)
	}
	outputs := map[string]string{}
	var reused []StepEvent
	take := func(st Step, group string) error {
		sv, ok := src.Step(st.ID)
		if !ok || sv.Status != StatusCompleted {
			return fmt.Errorf("step %s has no completed output in run %s", st.ID, runID)
		}
		if st.Kind == KindApproval {
			return nil
		}
		// The log stores a bounded preview. Never feed a partial result
		// back into an agent as if it were the complete input.
		if sv.Truncated {
			return fmt.Errorf("step %s output was truncated; rerun from that step", st.ID)
		}
		outputs[st.ID] = sv.Output
		reused = append(reused, StepEvent{Step: st.ID, Group: group, Kind: st.Kind, Agent: sv.Agent, Status: StatusCompleted, Output: sv.Output, Reused: true})
		return nil
	}
	for _, st := range wf.Steps[:from] {
		for _, sub := range st.Parallel {
			if err := take(sub, st.ID); err != nil {
				return RunView{}, err
			}
		}
		if err := take(st, ""); err != nil {
			return RunView{}, err
		}
	}
	if retryMissing {
		ss, err := s.sessions.Get(runID)
		if err != nil {
			return RunView{}, err
		}
		st := wf.Steps[from]
		retry := st.Parallel
		if st.Kind == KindAgent {
			retry = []Step{st}
		}
		for _, sub := range retry {
			sv, ok := src.Step(sub.ID)
			if !ok {
				continue
			}
			if sv.Status == StatusCompleted {
				if sv.Agent != sub.Agent || sv.Group != st.ID {
					return RunView{}, fmt.Errorf("step %s changed; review workflow", sub.ID)
				}
				if err := take(sub, st.ID); err != nil {
					return RunView{}, err
				}
				continue
			}
			if s.possibleEffect(ss, sv) {
				return RunView{}, fmt.Errorf("step %s may have changed external state; verify the result before explicitly rerunning %s", sub.ID, st.ID)
			}
		}
	}
	return s.start(wf, src.Input, RunEvent{Trigger: "rerun", RerunOf: runID, FromStep: fromStep}, from, reused, outputs)
}

// A failed turn can have made a write before its last model request failed.
// Automatic retries must not silently repeat a side effect. Explicit reruns
// still require the original review, approval gates and tool permissions.
func (s *Service) possibleEffect(ss *session.Session, step StepView) bool {
	// Older step records can lack a turn link. In that case check the
	// participant's activity rather than assuming nothing happened.
	inTurn := step.inputID == ""
	unsafe := map[string]bool{}
	for e := range ss.All() {
		if e.Agent != step.Agent {
			continue
		}
		if e.Type == session.TypeTurnStart && step.inputID != "" {
			var start agentloop.TurnStart
			inTurn = e.Decode(&start) == nil && start.Input == step.inputID
		}
		if !inTurn {
			continue
		}
		switch e.Type {
		case session.TypeTurnEnd:
			inTurn = step.inputID == ""
		case session.TypeToolCall:
			var d session.ToolCallData
			if e.Decode(&d) != nil || d.Call.ID == "" || unsafe[d.Call.ID] {
				return true
			}
			unsafe[d.Call.ID] = true
		case session.TypeToolResult:
			// Use the host's recorded classification, not the current
			// registry. Tools may change or disappear across restarts.
			var r session.ToolResultData
			if e.Decode(&r) != nil || r.External {
				return true
			}
			// CategoryNone includes stateful internal operations such as
			// scheduling and delegation. Only a recorded read or denial
			// establishes that this call is safe for implicit replay.
			if !r.Denied && r.Category != tools.CategoryRead {
				return true
			}
			delete(unsafe, r.CallID)
		}
	}
	return len(unsafe) > 0
}

// buildRun folds a run session's events.
func buildRun(ss *session.Session) RunView {
	rv := RunView{ID: ss.ID(), Name: ss.Meta().Title, Steps: []StepView{}}
	idx := map[string]int{}
	for e := range ss.All() {
		switch e.Type {
		case TypeRun:
			var r RunEvent
			if e.Decode(&r) != nil {
				continue
			}
			if rv.Workflow == "" {
				rv.Workflow, rv.Trigger, rv.Input = r.Workflow, r.Trigger, r.Input
				rv.RerunOf, rv.FromStep, rv.Definition = r.RerunOf, r.FromStep, r.Definition
				rv.Started = e.Time
			}
			rv.Status = r.Status
			if r.Status != StatusRunning {
				rv.Output, rv.Error, rv.Ended = r.Output, r.Error, e.Time
			}
		case TypeStep:
			var st StepEvent
			if e.Decode(&st) != nil {
				continue
			}
			i, ok := idx[st.Step]
			if !ok {
				i = len(rv.Steps)
				idx[st.Step] = i
				rv.Steps = append(rv.Steps, StepView{ID: st.Step, Started: e.Time})
			}
			v := &rv.Steps[i]
			if st.Input != "" {
				v.inputID = st.Input
			}
			v.Group, v.Kind, v.Status, v.Reused = st.Group, st.Kind, st.Status, st.Reused
			if st.Agent != "" {
				v.Agent = st.Agent
			}
			v.Output, v.Error = st.Output, st.Error
			v.Truncated = st.Truncated || (len(st.Output) >= MaxRecordedOutput && strings.HasSuffix(st.Output, textutil.Ellipsis))
			if st.Status != StatusRunning && st.Status != StatusWaiting {
				v.Ended = e.Time
			}
		}
	}
	return rv
}

// recoverRuns folds every existing run session into the index and closes runs
// left "running" by a previous process.
func (s *Service) recoverRuns() {
	for _, m := range s.sessions.List() {
		if m.Deleted || m.Kind != SessionKind {
			continue
		}
		ss, err := s.sessions.Get(m.ID)
		if err != nil {
			continue
		}
		rv := buildRun(ss)
		if rv.Workflow == "" {
			continue
		}
		s.index[rv.Workflow] = append(s.index[rv.Workflow], rv.ID)
		if !rv.Done() {
			// nothing wrote the end of the steps that were under way: a
			// failed run must not show one still running or waiting
			for _, st := range rv.Steps {
				if st.Status == StatusRunning || st.Status == StatusWaiting {
					_, _ = ss.Append(TypeStep, st.Agent, StepEvent{Step: st.ID, Group: st.Group, Kind: st.Kind, Agent: st.Agent, Status: StatusFailed, Error: interruptedStep})
				}
			}
			_, _ = ss.Append(TypeRun, "", RunEvent{Run: rv.ID, Workflow: rv.Workflow, Status: StatusFailed, Error: interruptedRun})
		}
	}
}

// ---------------------------------------------------------------- plugin

// Config of the workflows plugin: {"dir": "${root}"} stores definitions in
// ${root}/workflows/<id>.json ("" keeps them in memory).
type Config struct {
	Dir string `json:"dir"`
	// StepTimeout bounds agent steps that set no timeout of their own (a
	// Go duration; default 30m).
	StepTimeout string `json:"stepTimeout,omitempty"`
}

// Plugin provides the `workflows` service.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/workflows",
	Inject:      []string{schedule.ServiceKey, agent.ServiceKey, session.ServiceKey},
	Optional:    []string{approval.ServiceKey},
	Description: "Workflows: trigger → serial/parallel agent steps → approval gates, rerun from a failed step.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		s := &Service{c: c,
			sched:    kernel.Use[*schedule.Service](c, schedule.ServiceKey),
			agents:   kernel.Use[*agent.Registry](c, agent.ServiceKey),
			sessions: kernel.Use[*session.Store](c, session.ServiceKey),
			defs:     map[string]Workflow{}, index: map[string][]string{}, live: map[string]*liveRun{},
		}
		if cfg.Dir != "" {
			s.dir = filepath.Join(cfg.Dir, "workflows")
		}
		if s.defTimeout, err = parseTimeout(cfg.StepTimeout); err != nil {
			return fmt.Errorf("stepTimeout: %w", err)
		}
		if err := s.load(); err != nil {
			return err
		}
		s.recoverRuns()
		s.reconcileJobs()
		s.sched.Handle(c, Owner, s.fire)
		agentloop.PreStep.Use(c, s.beforeStep)
		return c.Provide(ServiceKey, s)
	},
})

// oneLine squashes s to its first line, at most n runes.
func oneLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	return textutil.TruncateRunes(s, n)
}
