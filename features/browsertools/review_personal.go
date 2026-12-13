package browsertools

import (
	"context"
	"errors"
	"fmt"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
)

// A numbered click can submit a form. Treat it as a write for personal
// assistants, including their temporary children and scheduled read-only runs.
func (t *bt) assistant(id string) bool {
	reg, ok := t.agents()
	if !ok {
		return false
	}
	a, ok := reg.Get(id)
	return ok && a.Spec().Kind == agent.KindAssistant
}

func (t *bt) clickSummary(call tools.Call) (string, string) {
	n, _ := refArg(call)
	summary := fmt.Sprintf("click [%d] in the browser", n)
	if !t.assistant(call.Agent) {
		return "", summary
	}
	if rf, _, ok := t.lookup(call.Agent, n); ok {
		summary = fmt.Sprintf("click [%d] on %s · %s", n, rf.origin, textutil.TruncateRunes(rf.label, 160))
	}
	return tools.CategoryWrite, summary
}

// Bind the approval to the snapshot that supplied the numbered reference.
// An intervening navigation, new snapshot or changed control needs a new review.
func (t *bt) reviewClick(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
	call := d.Call
	if call == nil || (call.Name != ToolClick && call.Name != ToolType && call.Name != ToolSelect) || !t.assistant(call.Agent) {
		return next(ctx, d)
	}
	if call.Mode == agent.ModeReadOnly {
		return d.DenyWith("read-only assistant cannot interact with controls"), nil
	}
	n, _ := refArg(*call)
	rf, pr, ok := t.lookup(call.Agent, n)
	if !ok {
		return d.DenyWith(staleMsg), nil
	}
	d.ReviewScope = pr.id
	if call.Name != ToolClick {
		d.Summary = fmt.Sprintf("%s · %s · %s", rf.origin, textutil.TruncateRunes(rf.label, 160), d.Summary)
	}
	out, err := next(ctx, d)
	if err != nil || out == nil {
		return out, err
	}
	out.RequireApproval("请核对网页与操作目标，此操作可能提交表单或修改业务数据")
	out.Rememberable = false
	prev := out.Recheck
	out.Recheck = func(ctx context.Context) error {
		if prev != nil {
			if err := prev(ctx); err != nil {
				return err
			}
		}
		if _, cur, ok := t.lookup(call.Agent, n); !ok || cur != pr {
			return errors.New(staleMsg)
		}
		s, ctx, cancel, err := t.session(ctx, *call)
		if err != nil {
			return err
		}
		defer cancel()
		fresh, refs, err := fullSnapshot(ctx, s)
		if err != nil {
			return err
		}
		t.setRefs(call.Agent, refs)
		if fresh.URL != pr.url || n < 1 || n > len(refs.refs) || refs.refs[n-1] != rf {
			return errors.New(staleMsg)
		}
		return nil
	}
	return out, nil
}
