package toolsbasic_test

import (
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
)

func TestAskUserStructuredOptionsAndCustomSupplement(t *testing.T) {
	h, reg, ss, _, inbox, ws := setupSecretsEnv(t)

	done := make(chan tools.Execution, 1)
	go func() {
		done <- runTool(t, h, reg, ss, ws, "ask_user", map[string]any{
			"questions": []map[string]any{
				{
					"header":   "Visual style",
					"question": "Which visual style do you prefer?",
					"options": []map[string]any{
						{"label": "Minimal light", "description": "Clean white surfaces", "recommended": true},
						{"label": "Dark mode", "description": "Low-glare dark canvas"},
					},
				},
				{
					"header":       "Features",
					"question":     "Which features should be included?",
					"multi_select": true,
					"options": []map[string]any{
						{"label": "Categories", "recommended": true},
						{"label": "Shortcuts"},
						{"label": "Export"},
					},
				},
			},
		})
	}()

	req := waitPending(t, inbox)
	if req.Category != toolsbasic.CategoryQuestion {
		t.Fatalf("unexpected category: %q", req.Category)
	}
	if req.Elicit == nil || req.Elicit.Mode != "question" || len(req.Elicit.Questions) != 2 {
		t.Fatalf("unexpected elicit payload: %+v", req.Elicit)
	}
	q1, q2 := req.Elicit.Questions[0], req.Elicit.Questions[1]
	if q1.ID != "q1" || q2.ID != "q2" || !q2.MultiSelect || !q1.Options[0].Recommended {
		t.Fatalf("unexpected normalized questions: %+v", req.Elicit.Questions)
	}

	ok := inbox.Decide(req.CallID, approval.Decision{
		Outcome: approval.OutcomeAllowedOnce,
		By:      "desktop",
		Values: map[string]any{
			"answers": map[string]any{
				q1.ID: map[string]any{
					"selected": []any{"Minimal light"},
					"custom":   "Add a dark-mode toggle in the header",
				},
				q2.ID: map[string]any{
					"selected": []any{"Categories", "Shortcuts"},
				},
			},
			"note": "Keep everything in a single index.html",
		},
	})
	if !ok {
		t.Fatal("inbox.Decide returned false")
	}

	exec := <-done
	if exec.Result.IsError {
		t.Fatalf("ask_user returned error: %s", exec.Result.Content)
	}
	for _, want := range []string{
		"Selected: Minimal light",
		"Custom supplement: Add a dark-mode toggle in the header",
		"Selected: Categories, Shortcuts",
		"Additional note: Keep everything in a single index.html",
	} {
		if !strings.Contains(exec.Result.Content, want) {
			t.Fatalf("expected %q in result:\n%s", want, exec.Result.Content)
		}
	}
}

func TestAskUserSkipReturnsGracefulResult(t *testing.T) {
	h, reg, ss, _, inbox, ws := setupSecretsEnv(t)

	done := make(chan tools.Execution, 1)
	go func() {
		done <- runTool(t, h, reg, ss, ws, "ask_user", map[string]any{
			"questions": []map[string]any{
				{
					"question": "Pick storage",
					"options": []map[string]any{
						{"label": "localStorage", "recommended": true},
						{"label": "In-memory"},
					},
				},
			},
		})
	}()

	req := waitPending(t, inbox)
	if !inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeCancelled, By: "desktop"}) {
		t.Fatal("inbox.Decide returned false")
	}

	exec := <-done
	if exec.Result.IsError {
		t.Fatalf("skip should not error: %s", exec.Result.Content)
	}
	if !strings.Contains(exec.Result.Content, "skipped") {
		t.Fatalf("expected skipped notice, got: %s", exec.Result.Content)
	}
}

func TestAskUserValidation(t *testing.T) {
	h, reg, ss, _, _, ws := setupSecretsEnv(t)

	exec := runTool(t, h, reg, ss, ws, "ask_user", map[string]any{
		"questions": []map[string]any{
			{"question": "Only one option", "options": []map[string]any{{"label": "Only"}}},
		},
	})
	if !exec.Result.IsError {
		t.Fatalf("expected error for <2 options, got: %s", exec.Result.Content)
	}
}
