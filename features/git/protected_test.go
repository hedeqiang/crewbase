package git

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// git_commit asks on a protected branch; the same commit in bash does too.
func TestShellCommitOnProtectedBranchIsPush(t *testing.T) {
	t.Parallel()
	r := setup(t)
	w, err := r.s.Spawn(t.Context(), SpawnRequest{Dir: r.repo, Holder: "lead", Parent: "lead", Origin: "tool"})
	if err != nil {
		t.Fatal(err)
	}
	lead, _ := r.agents.Get("lead")
	category := func(mode, command, cwd string) (string, string) {
		args, _ := json.Marshal(map[string]string{"command": command, "cwd": cwd})
		d := &tools.Decision{Call: &tools.Call{Name: "bash", Agent: "lead", Workspace: lead.Workspace(), Mode: mode, Args: args}, Category: tools.CategoryExec, Verdict: tools.Allow}
		out, err := tools.PreExecute.Run(kernel.For(r.h.Root(), "lead"), t.Context(), d, func(_ context.Context, d *tools.Decision) (*tools.Decision, error) { return d, nil })
		if err != nil {
			t.Fatal(err)
		}
		return out.Category, out.Summary
	}
	for _, tc := range []struct{ mode, command, cwd, want string }{
		{agent.ModeSandbox, "git add -A && git commit -m x", "", tools.CategoryPush},
		{agent.ModeSandbox, "git commit -m x", r.repo, tools.CategoryPush},
		{agent.ModeSandbox, "git -C " + r.repo + " commit -m x", w.Path, tools.CategoryPush},
		{agent.ModeSandbox, "git checkout -b fix && git commit -m x", "", tools.CategoryExec},
		{agent.ModeSandbox, "cd " + w.Path + " && git commit -m x", "", tools.CategoryExec},
		{agent.ModeSandbox, "git commit -m x", w.Path, tools.CategoryExec},
		{agent.ModeSandbox, "git switch main && git merge fix", w.Path, tools.CategoryPush},
		{agent.ModeSandbox, "git status", "", tools.CategoryExec},
		{agent.ModeReadOnly, "git commit -m x", "", tools.CategoryExec}, // cannot write anyway
	} {
		cat, summary := category(tc.mode, tc.command, tc.cwd)
		if cat != tc.want {
			t.Errorf("%s: %q in %q = %s, want %s", tc.mode, tc.command, tc.cwd, cat, tc.want)
		}
		if cat == tools.CategoryPush && !strings.HasPrefix(summary, "Commit on protected branch main: git ") {
			t.Errorf("%q: summary %q", tc.command, summary)
		}
	}
}
