package rules_test

import (
	"context"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/rules"
)

// A listener after the rules may find that a call is of a stricter kind
// (a shell commit on a protected branch). The rules decide about that
// kind, also when the decision was changed in place.
func TestCategoryRewrittenInPlaceIsRuledAgain(t *testing.T) {
	e := newEngine(t, rules.Options{})
	toPush := func(_ context.Context, d *tools.Decision) (*tools.Decision, error) {
		d.Category = tools.CategoryPush
		return d, nil
	}
	run := func(mode string) *tools.Decision {
		d, err := e.Middleware(t.Context(), &tools.Decision{Call: &tools.Call{Agent: "kai", Mode: mode}, Category: tools.CategoryExec, Verdict: tools.Allow, Rememberable: true}, toPush)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := run(agent.ModeSandbox); d.Verdict != tools.Ask || !d.Rememberable {
		t.Fatalf("sandbox: %s rememberable %v", d.Verdict, d.Rememberable)
	}
	if err := e.SetAgentRule("kai", tools.CategoryPush, rules.Block); err != nil {
		t.Fatal(err)
	}
	if d := run(agent.ModeSandbox); d.Verdict != tools.Deny {
		t.Fatalf("blocked: %s", d.Verdict)
	}
}
