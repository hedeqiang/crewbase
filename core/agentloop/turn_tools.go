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

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

const maxParallelTools = 8

type preparedCall struct {
	call     tools.Call
	parallel bool
}

func isStatefulTool(name string) bool {
	switch name {
	case ToolSearchName, CallToolName, "delegate", "handover", "wait_for_member", "ask_user", "task_plan", "plan_propose", llm.NativeComputer:
		return true
	}
	return strings.HasPrefix(name, "computer_") || strings.HasPrefix(name, "browser_")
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

func (l *loop) canRunParallel(agentID string, ss *session.Session, ssKind string, call tools.Call) bool {
	if isStatefulTool(call.Name) {
		return false
	}
	t, ok := l.toolsReg.Get(agentID, call.Name)
	if !ok || t == nil {
		return false
	}
	if !t.AvailableIn(ssKind) {
		return false
	}
	if offered, gated := l.offers.get(agentID, ss.ID()); gated && !offered[call.Name] {
		return false
	}
	cat, ok := safeToolCategory(t, call)
	if !ok {
		return false
	}
	return cat == tools.CategoryRead || cat == tools.CategoryNone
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
		par := len(calls) > 1 && l.canRunParallel(agentID, ss, ssKind, c)
		prep[i] = preparedCall{call: c, parallel: par}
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
		return l.toolsReg.Run(ctx, l.c, c)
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
			// A timed read of a quiet remote PTY is a legitimate wait. Keep
			// the failure, short-poll and overall turn limits in force.
			if c.Remote != "" && !exe.Result.IsError && sshReadWait(c.Name, c.Args) >= 5000 && strings.HasPrefix(exe.Result.Content, "[PTY active") {
				state.watch = stuckWatch{}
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
		if len(state.successes) > 0 || !prep[i].parallel || i+1 == len(prep) || !prep[i+1].parallel {
			state.successes = nil // a call runs: results from before the restart may be stale now
			exe := run(prep[i].call)
			fold(prep[i].call, exe)
			i++
			continue
		}
		j := i + 2
		for j < len(prep) && prep[j].parallel {
			j++
		}
		batch := prep[i:j]
		res := make([]tools.Execution, len(batch))
		ran := make([]bool, len(batch))
		sem := make(chan struct{}, min(maxParallelTools, len(batch)))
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
	repeats  int // consecutive identical call+result
	failures int // consecutive failing calls
	nudged   bool
}

// Thresholds.
const (
	stuckRepeatNudge = 3
	stuckRepeatStop  = 5
	stuckFailNudge   = 6
	stuckFailStop    = 10
)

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
	if r.IsError {
		w.failures++
	} else {
		w.failures = 0
	}
	// Reset nudged once the agent makes progress (a non-repeated succeeding
	// call), so a subsequent stall later in the turn gets nudged again.
	if w.repeats < stuckRepeatNudge && w.cycles < stuckRepeatNudge && w.failures == 0 {
		w.nudged = false
	}
}

func (w *stuckWatch) verdict() stuckVerdict {
	switch {
	case w.repeats >= stuckRepeatStop:
		return stuckVerdict{stuckStop, fmt.Sprintf("已停止：连续 %d 次用相同参数调用同一个工具，结果都一样，Agent 在原地打转。请给它更具体的指示，或换个做法。", w.repeats)}
	case w.cycles >= stuckRepeatStop:
		return stuckVerdict{stuckStop, "已停止：多组工具调用反复返回相同结果，请检查任务条件。"}
	case !w.nudged && w.cycles >= stuckRepeatNudge:
		w.nudged = true
		return stuckVerdict{stuckNudge, "[watchdog] A cycle of tool calls is returning unchanged results. Re-plan using existing evidence, try a different check, or report the blocker."}
	case w.failures >= stuckFailStop:
		return stuckVerdict{stuckStop, fmt.Sprintf("已停止：连续 %d 次工具调用失败。请查看最近的错误，给 Agent 更具体的指示或放宽权限后再继续。", w.failures)}
	case !w.nudged && w.repeats >= stuckRepeatNudge:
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
