package agentloop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

type localModelCtxKey struct{}

// WithLocalModel annotates ctx with whether the active turn runs exclusively
// on local model adapters (adapter Kind() == "local", with no non-local
// failover target). Downstream tool middleware such as redaction uses this to
// skip broad regex pattern scrubbing when no data leaves the local machine.
func WithLocalModel(ctx context.Context, local bool) context.Context {
	return context.WithValue(ctx, localModelCtxKey{}, local)
}

// IsLocalModel reports whether ctx is annotated as running exclusively on a
// local model adapter.
func IsLocalModel(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(localModelCtxKey{}).(bool)
	return v
}

// isPureLocalModel reports whether ref and every configured fallback model on
// agent a resolve to a local adapter (Kind() == "local"). Fails closed when a
// is nil or has no explicitly configured models, or when any configured
// fallback is non-local (API or gateway), so tool results recorded in the
// session cannot leak to a cloud provider on failover.
func (l *loop) isPureLocalModel(a *agent.Agent, ss *session.Session, ref llm.ModelRef) bool {
	if l.llms == nil || ref.Provider == "" || a == nil {
		return false
	}
	if ss != nil && ss.Meta().Kind == "channel" {
		return false
	}
	models := a.Spec().Models
	if len(models) == 0 {
		return false
	}
	ad, ok := l.llms.Get(ref.Provider)
	if !ok || ad.Kind() != "local" {
		return false
	}
	for _, m := range models {
		if m.Provider == ref.Provider {
			continue
		}
		mad, ok := l.llms.Get(m.Provider)
		if !ok || mad.Kind() != "local" {
			return false
		}
	}
	return true
}

const (
	maxParallelTools     = 8
	maxParallelDelegates = subagent.DefaultMaxConcurrent
)

func (l *loop) delegateConcurrencyLimit(agentID string) int {
	if l.c != nil {
		if svc, ok := kernel.Lookup[*subagent.Service](l.c, subagent.ServiceKey); ok && svc != nil {
			if n := svc.Limits().MaxConcurrent; n > 0 {
				avail := max(1, n-svc.Active(agentID))
				return min(avail, maxParallelTools)
			}
		}
	}
	return maxParallelDelegates
}

type parallelKind uint8

const (
	parallelNone parallelKind = iota
	parallelRead
	parallelDelegate
)

type preparedCall struct {
	call     tools.Call
	parallel parallelKind
	// For delegate calls: optional conflict keys that must not overlap in one
	// parallel batch (same board task_id, worktree, or named teammate).
	taskID   string
	target   string
	worktree string
}

func isStatefulTool(name string) bool {
	switch name {
	case ToolSearchName, CallToolName, "handover", "wait_for_member", "ask_user", "task_plan", "plan_propose", llm.NativeComputer:
		return true
	}
	return strings.HasPrefix(name, "computer_") || strings.HasPrefix(name, "browser_")
}

func parseDelegateConflictKeys(args json.RawMessage) (taskID, target, worktree string, ok bool) {
	if len(args) == 0 {
		return "", "", "", true
	}
	var p struct {
		TaskID   string `json:"task_id"`
		Agent    string `json:"agent"`
		Worktree string `json:"worktree"`
	}
	if json.Unmarshal(args, &p) != nil {
		return "", "", "", false
	}
	return strings.TrimPrefix(strings.TrimSpace(p.TaskID), "#"), strings.TrimSpace(p.Agent), strings.TrimSpace(p.Worktree), true
}

func safeToolCategory(t *tools.Tool, call tools.Call) (cat string, ok bool) {
	cat = t.Category
	if t.Classify == nil {
		return cat, true
	}
	defer func() {
		if recover() != nil {
			cat, ok = "", false
		}
	}()
	if c, _ := t.Classify(call); c != "" {
		cat = c
	}
	return cat, true
}

func (l *loop) parallelMode(agentID string, ss *session.Session, ssKind string, call tools.Call) parallelKind {
	if isStatefulTool(call.Name) {
		return parallelNone
	}
	t, ok := l.toolsReg.Get(agentID, call.Name)
	if !ok || t == nil {
		return parallelNone
	}
	if !t.AvailableIn(ssKind) {
		return parallelNone
	}
	if offered, gated := l.offers.get(agentID, ss.ID()); gated && !offered[call.Name] {
		return parallelNone
	}
	cat, ok := safeToolCategory(t, call)
	if !ok {
		return parallelNone
	}
	if call.Name == "delegate" && (cat == tools.CategoryRead || cat == tools.CategoryNone) {
		return parallelDelegate
	}
	if cat != tools.CategoryRead {
		return parallelNone
	}
	return parallelRead
}

// runToolCalls executes a step's tool calls, running consecutive batches of >=2
// parallel-safe read-only calls concurrently (bounded by maxParallelTools) and
// running mutating or stateful calls strictly sequentially. Results are folded
// into stop, parkedNow, and watch in exact calls[i] order.
func (l *loop) runToolCalls(ctx context.Context, a *agent.Agent, ss *session.Session, in agent.Input, calls []llm.ToolCall, ref llm.ModelRef, state *turnState) bool {
	if len(calls) == 0 {
		return false
	}
	rw, ro := a.ExtraRoots()
	effMode := agent.Stricter(a.Mode(), in.Mode)
	ws := a.Workspace()
	agentID := a.ID()
	ssKind := ss.Meta().Kind

	prep := make([]preparedCall, len(calls))
	for i, tc := range calls {
		// a call through call_tool runs (and is recorded) as the tool it names
		name, args, _ := unwrapCall(tc.Name, tc.Args)
		c := tools.Call{
			OwnerConfirmed: in.OwnerConfirmed && !in.Resumed && in.Remote == "", ID: tc.ID, Name: name, Args: args, Agent: agentID, Session: ss, Remote: in.Remote, SSHStep: state.ssh.SSHStep,
			Mode: effMode, Workspace: ws, Roots: rw, ReadRoots: ro, Thread: in.Thread,
		}
		if strings.HasPrefix(in.Tag, "im:") {
			c.OriginInput = in.OriginInput
			if c.OriginInput == "" {
				c.OriginInput = in.ID
			}
			c.CheckAccess = func() bool {
				return ctx.Err() == nil && l.authorizedIM(a, in)
			}
		}
		par := parallelNone
		var taskID, target, worktree string
		if len(calls) > 1 {
			par = l.parallelMode(agentID, ss, ssKind, c)
			if par == parallelDelegate {
				var ok bool
				taskID, target, worktree, ok = parseDelegateConflictKeys(c.Args)
				if !ok {
					par = parallelNone
				}
			}
		}
		prep[i] = preparedCall{call: c, parallel: par, taskID: taskID, target: target, worktree: worktree}
	}

	toolCtx := ctx
	if l.isPureLocalModel(a, ss, ref) {
		toolCtx = WithLocalModel(ctx, true)
	}

	// A batch may wait on an earlier tool or approval. Respect a mode
	// downgrade when each call actually starts, never a later upgrade.
	run := func(c tools.Call) tools.Execution {
		c.Mode = agent.Stricter(c.Mode, a.Mode())
		if in.RecheckFrom != "" {
			c.Recheck = append([]string{}, in.RecheckAllowed...)
		}
		if c.Name == "bash" && c.Remote == "" {
			contract := in
			if checks, ok := CompletionChecks.Run(kernel.For(l.c, a.ID()), ctx, CompletionCheckRequest{Agent: a.ID(), Session: ss, Capture: true}); ok {
				contract.AcceptanceCriteria = slices.Concat(in.AcceptanceCriteria, checks)
			}
			bindTestVersion(&c, contract)
		}
		return l.toolsReg.Run(toolCtx, l.c, c)
	}
	stop := false
	fold := func(c tools.Call, exe tools.Execution) {
		if exe.RecordError != nil {
			state.recordErr = exe.RecordError
			return
		}
		if !exe.Parked {
			if c.Remote != "" && !exe.Denied {
				state.ssh.record(c.Name, c.Args, !exe.Result.IsError)
			}
			ToolMeasured.Emit(kernel.For(l.c, agentID), ToolMetric{Model: ref, OK: !exe.Result.IsError})
		}
		state.parked = state.parked || exe.Parked
		stop = stop || exe.Result.StopTurn
		if exe.Parked {
			l.parkedNow(agentID, ss.ID(), exe)
		} else {
			// A timed read of a quiet remote PTY is a legitimate wait. Clear
			// repeat/cycle counters while keeping failure limits in force.
			if c.Remote != "" && !exe.Result.IsError && sshReadWait(c.Name, c.Args) >= 5000 && strings.HasPrefix(exe.Result.Content, "[PTY active") {
				state.watch.resetRepeats()
			} else {
				state.watch.see(c.Name, c.Args, exe.Result)
				state.strategy.observe(c.Name, exe.Result, exe.Denied)
			}
		}
	}

	for i := 0; i < len(prep); {
		if ctx.Err() != nil {
			break
		}
		if state.recordErr != nil {
			break
		}
		if prev, ok := state.previous(prep[i].call); ok {
			c := prep[i].call
			prev.CallID = c.ID
			_, state.recordErr = ss.Append(session.TypeToolResult, agentID, prev)
			state.watch.see(c.Name, c.Args, tools.Text(prev.Content))
			i++
			continue
		}
		if len(state.successes) > 0 || prep[i].parallel == parallelNone || i+1 == len(prep) || prep[i+1].parallel != prep[i].parallel {
			state.successes = nil // a call runs: results from before the restart may be stale now
			exe := run(prep[i].call)
			fold(prep[i].call, exe)
			i++
			continue
		}
		kind := prep[i].parallel
		j := i + 1
		if kind == parallelDelegate {
			seenTasks := map[string]bool{}
			seenTargets := map[string]bool{}
			seenWorktrees := map[string]bool{}
			recordKeys := func(pc preparedCall) bool {
				if pc.taskID != "" && seenTasks[pc.taskID] {
					return false
				}
				if pc.target != "" && seenTargets[pc.target] {
					return false
				}
				if pc.worktree != "" && seenWorktrees[pc.worktree] {
					return false
				}
				if pc.taskID != "" {
					seenTasks[pc.taskID] = true
				}
				if pc.target != "" {
					seenTargets[pc.target] = true
				}
				if pc.worktree != "" {
					seenWorktrees[pc.worktree] = true
				}
				return true
			}
			recordKeys(prep[i])
			for j < len(prep) && prep[j].parallel == kind && recordKeys(prep[j]) {
				j++
			}
		} else {
			for j < len(prep) && prep[j].parallel == kind {
				j++
			}
		}
		if j == i+1 {
			exe := run(prep[i].call)
			fold(prep[i].call, exe)
			i++
			continue
		}
		batch := prep[i:j]
		res := make([]tools.Execution, len(batch))
		ran := make([]bool, len(batch))
		limit := maxParallelTools
		if kind == parallelDelegate {
			limit = l.delegateConcurrencyLimit(agentID)
		}
		sem := make(chan struct{}, min(limit, len(batch)))
		var wg sync.WaitGroup
		for idx, pc := range batch {
			wg.Add(1)
			go func(idx int, c tools.Call) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				if ctx.Err() != nil {
					return
				}
				res[idx] = run(c)
				ran[idx] = true
			}(idx, pc.call)
		}
		wg.Wait()
		for idx, pc := range batch {
			if ran[idx] {
				fold(pc.call, res[idx])
			}
		}
		i = j
	}
	return stop
}

// ---------------------------------------------------------------- stuck

// stuckWatch notices a turn going round in circles: the same tool call
// (name + arguments) getting the same result again and again, or a long
// run of failing calls. It first nudges the model to change approach, and
// stops the turn if that does not help, instead of burning the step budget.
type stuckWatch struct {
	window   []string
	cycles   int
	lastSig  string
	lastTool string
	repeats  int // consecutive identical call+result
	failures int // consecutive failing calls
	nudged   bool
}

// Thresholds.
const (
	stuckRepeatNudge     = 3
	stuckRepeatStop      = 5
	stuckPollRepeatNudge = 8
	stuckPollRepeatStop  = 15
	stuckFailNudge       = 6
	stuckFailStop        = 10
)

func isPollingTool(name string) bool {
	switch name {
	case "job_output", "job_list":
		return true
	}
	return false
}

// resetRepeats clears repeat and cycle counters (e.g. for legitimate long
// remote PTY waits) while preserving consecutive failure tracking.
func (w *stuckWatch) resetRepeats() {
	w.window = nil
	w.cycles = 0
	w.lastSig = ""
	w.lastTool = ""
	w.repeats = 0
	if w.failures < stuckFailNudge {
		w.nudged = false
	}
}

type stuckAction int

const (
	stuckNone stuckAction = iota
	stuckNudge
	stuckStop
)

type stuckVerdict struct {
	action stuckAction
	text   string
}

func (w *stuckWatch) see(name string, args json.RawMessage, r tools.Result) {
	h := sha256.Sum256([]byte(callKey(name, args) + fmt.Sprint(r.IsError) + "\x00" + r.Content))
	sig := hex.EncodeToString(h[:8])
	w.window = append(w.window, sig)
	if len(w.window) > 30 {
		w.window = w.window[1:]
	}
	w.cycles = 0
	for size := 2; size <= 6; size++ {
		n := len(w.window)
		count := 1
		for end := n - size; end >= size && slices.Equal(w.window[end-size:end], w.window[n-size:]); end -= size {
			count++
		}
		w.cycles = max(w.cycles, count)
	}
	if sig == w.lastSig {
		w.repeats++
	} else {
		w.lastSig, w.repeats = sig, 1
	}
	w.lastTool = name
	if r.IsError {
		w.failures++
	} else {
		w.failures = 0
	}
	repeatNudge := stuckRepeatNudge
	if w.failures == 0 && isPollingTool(name) {
		repeatNudge = stuckPollRepeatNudge
	}
	// Reset nudged once the agent makes progress (a non-repeated succeeding
	// call), so a subsequent stall later in the turn gets nudged again.
	if w.repeats < repeatNudge && w.cycles < repeatNudge && w.failures == 0 {
		w.nudged = false
	}
}

func (w *stuckWatch) verdict() stuckVerdict {
	repeatNudge, repeatStop := stuckRepeatNudge, stuckRepeatStop
	if w.failures == 0 && isPollingTool(w.lastTool) {
		repeatNudge, repeatStop = stuckPollRepeatNudge, stuckPollRepeatStop
	}
	switch {
	case w.repeats >= repeatStop:
		return stuckVerdict{stuckStop, fmt.Sprintf("已停止：连续 %d 次用相同参数调用同一个工具，结果都一样，Agent 在原地打转。请给它更具体的指示，或换个做法。", w.repeats)}
	case w.cycles >= repeatStop:
		return stuckVerdict{stuckStop, "已停止：多组工具调用反复返回相同结果，请检查任务条件。"}
	case !w.nudged && w.cycles >= repeatNudge:
		w.nudged = true
		return stuckVerdict{stuckNudge, "[watchdog] A cycle of tool calls is returning unchanged results. Re-plan using existing evidence, try a different check, or report the blocker."}
	case w.failures >= stuckFailStop:
		return stuckVerdict{stuckStop, fmt.Sprintf("已停止：连续 %d 次工具调用失败。请查看最近的错误，给 Agent 更具体的指示或放宽权限后再继续。", w.failures)}
	case !w.nudged && w.repeats >= repeatNudge:
		w.nudged = true
		return stuckVerdict{stuckNudge, fmt.Sprintf("[watchdog] You have made the same tool call with the same arguments %d times and got the same result each time. "+
			"Repeating it will not change the outcome. Stop, think about why, and try a different approach — or, if you are blocked, explain what you need and end your turn.", w.repeats)}
	case !w.nudged && w.failures >= stuckFailNudge:
		w.nudged = true
		return stuckVerdict{stuckNudge, fmt.Sprintf("[watchdog] Your last %d tool calls all failed. Step back: read the errors, check your assumptions (paths, permissions, run mode), "+
			"and change approach. If something outside your control is blocking you, tell the user what you need and end your turn.", w.failures)}
	}
	return stuckVerdict{}
}
