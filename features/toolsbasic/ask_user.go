package toolsbasic

import (
	"context"
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/tools"
)

// CategoryQuestion is the approval category for interactive agent questions
// (ask_user). Any non-viewer participant in the session may answer.
const CategoryQuestion = "question"

func (b *basic) askUserTool() *tools.Tool {
	return &tools.Tool{
		Name: "ask_user",
		Description: "Ask the user 1 to 4 structured clarifying questions via interactive clickable option cards before proceeding. " +
			"Use this whenever the result depends on user preferences, requirements, or design choices with 2-5 concrete options, instead of dumping numbered text option lists in chat. " +
			"The UI automatically provides an inline custom/freeform supplement input for every question, so do NOT include a generic 'Other' or 'Custom' option yourself. " +
			"Put your recommended choice first with recommended: true when you have a clear pick. " +
			"Do not use this for information you can look up directly in the workspace, or for trivial yes/no confirmations.",
		Params: tools.Schema(map[string]any{
			"questions": map[string]any{
				"type":        "array",
				"minItems":    1,
				"maxItems":    4,
				"description": "1 to 4 concise questions to present to the user.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":           tools.Prop("string", "Optional short identifier for this question (defaults to q1, q2, ...)."),
						"header":       tools.Prop("string", "Optional short 1-3 word pill label shown on the question tab (e.g. 'Visual style', 'Storage', 'Scope')."),
						"question":     tools.Prop("string", "Clear, specific question text in the user's language (do not append '(multi-select)' — the UI shows that automatically)."),
						"multi_select": tools.Prop("boolean", "Allow selecting multiple options (default false: single-select)."),
						"options": map[string]any{
							"type":        "array",
							"minItems":    2,
							"maxItems":    5,
							"description": "2 to 5 concrete selectable choices (do not add an 'Other' option; the UI adds custom input automatically).",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"label":       tools.Prop("string", "Short, scannable option title."),
									"description": tools.Prop("string", "Optional concise explanation of tradeoffs or what this choice implies."),
									"recommended": tools.Prop("boolean", "Mark true on your recommended option (put it first)."),
								},
								"required": []string{"label"},
							},
						},
					},
					"required": []string{"question", "options"},
				},
			},
		}, "questions"),
		Category: tools.CategoryNone,
		Execute:  b.askUser,
	}
}

func (b *basic) askUser(ctx context.Context, call tools.Call) (tools.Result, error) {
	var args struct {
		Questions []struct {
			ID          string `json:"id"`
			Header      string `json:"header"`
			Question    string `json:"question"`
			MultiSelect bool   `json:"multi_select"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
				Recommended bool   `json:"recommended"`
			} `json:"options"`
		} `json:"questions"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}
	if len(args.Questions) == 0 {
		return tools.Errorf("questions must contain at least 1 question"), nil
	}
	if len(args.Questions) > 4 {
		return tools.Errorf("questions must contain at most 4 questions (got %d)", len(args.Questions)), nil
	}

	ap := b.approvals()
	if ap == nil || call.Session == nil {
		return tools.Errorf("interactive questions are not available in this session; ask the user directly in text"), nil
	}

	seenIDs := map[string]bool{}
	qs := make([]approval.Question, 0, len(args.Questions))
	for i, raw := range args.Questions {
		qText := strings.TrimSpace(raw.Question)
		if qText == "" {
			return tools.Errorf("questions[%d].question is empty", i), nil
		}
		if len(qText) > 500 {
			qText = qText[:500] + "…"
		}
		header := strings.TrimSpace(raw.Header)
		if len([]rune(header)) > 24 {
			header = string([]rune(header)[:24]) + "…"
		}
		id := strings.TrimSpace(raw.ID)
		if id == "" || seenIDs[id] {
			id = fmt.Sprintf("q%d", i+1)
			for seenIDs[id] {
				id += "_"
			}
		}
		seenIDs[id] = true

		seenLabels := map[string]bool{}
		opts := make([]approval.QuestionOption, 0, len(raw.Options))
		for _, o := range raw.Options {
			lbl := strings.TrimSpace(o.Label)
			if lbl == "" || seenLabels[strings.ToLower(lbl)] {
				continue
			}
			seenLabels[strings.ToLower(lbl)] = true
			if len(lbl) > 120 {
				lbl = lbl[:120] + "…"
			}
			desc := strings.TrimSpace(o.Description)
			if len(desc) > 260 {
				desc = desc[:260] + "…"
			}
			opts = append(opts, approval.QuestionOption{
				Label:       lbl,
				Description: desc,
				Recommended: o.Recommended,
			})
			if len(opts) >= 5 {
				break
			}
		}
		if len(opts) < 2 {
			return tools.Errorf("questions[%d] must have at least 2 distinct non-empty options", i), nil
		}
		qs = append(qs, approval.Question{
			ID:          id,
			Header:      header,
			Question:    qText,
			MultiSelect: raw.MultiSelect,
			Options:     opts,
		})
	}

	summary := qs[0].Question
	if len(qs) > 1 {
		summary = fmt.Sprintf("%s (+%d)", qs[0].Question, len(qs)-1)
	}
	if len([]rune(summary)) > 96 {
		summary = string([]rune(summary)[:96]) + "…"
	}

	req := approval.Request{
		CallID:   call.ID + "~ask",
		Parent:   call.ID,
		Session:  call.Session.ID(),
		Agent:    call.Agent,
		Tool:     call.Name,
		Category: CategoryQuestion,
		Summary:  summary,
		Reason:   "agent question",
		Elicit: &approval.Elicitation{
			Server:    "agent",
			Mode:      "question",
			Message:   qs[0].Question,
			Questions: qs,
		},
	}

	d := ap.Ask(ctx, call.Session, req)
	switch d.Outcome {
	case approval.OutcomeAllowedOnce:
		return formatQuestionAnswers(qs, d.Values), nil
	case approval.OutcomeRejected, approval.OutcomeCancelled:
		msg := strings.TrimSpace(d.Message)
		if msg != "" {
			return tools.Result{
				Content: fmt.Sprintf("User skipped the structured options and replied: %s", msg),
				Data:    map[string]any{"skipped": true, "message": msg},
			}, nil
		}
		return tools.Result{
			Content: "User skipped the questions without selecting options. Proceed using your recommended defaults or ask briefly in text only if strictly blocked.",
			Data:    map[string]any{"skipped": true},
		}, nil
	default:
		return tools.Errorf("question request timed out or could not be answered"), nil
	}
}

func formatQuestionAnswers(qs []approval.Question, values map[string]any) tools.Result {
	rawAnswers, _ := values["answers"].(map[string]any)
	note := strings.TrimSpace(stringVal(values["note"]))

	var sb strings.Builder
	sb.WriteString("User answered the questions:\n")
	structured := make([]map[string]any, 0, len(qs))

	for i, q := range qs {
		var selected []string
		var custom string
		if entry, ok := rawAnswers[q.ID].(map[string]any); ok {
			selected = stringSlice(entry["selected"])
			custom = strings.TrimSpace(stringVal(entry["custom"]))
		}
		label := q.Question
		if q.Header != "" {
			label = fmt.Sprintf("[%s] %s", q.Header, q.Question)
		}
		fmt.Fprintf(&sb, "%d. %s\n", i+1, label)
		if len(selected) > 0 {
			fmt.Fprintf(&sb, "   Selected: %s\n", strings.Join(selected, ", "))
		}
		if custom != "" {
			fmt.Fprintf(&sb, "   Custom supplement: %s\n", custom)
		}
		if len(selected) == 0 && custom == "" {
			sb.WriteString("   (no selection — use recommended default)\n")
		}
		structured = append(structured, map[string]any{
			"id":       q.ID,
			"header":   q.Header,
			"question": q.Question,
			"selected": selected,
			"custom":   custom,
		})
	}
	if note != "" {
		fmt.Fprintf(&sb, "Additional note: %s\n", note)
	}
	return tools.Result{
		Content: strings.TrimSpace(sb.String()),
		Data: map[string]any{
			"answers": structured,
			"note":    note,
		},
	}
}

func stringVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func stringSlice(v any) []string {
	switch a := v.(type) {
	case []string:
		out := make([]string, 0, len(a))
		for _, s := range a {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(a))
		for _, x := range a {
			if s, ok := x.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	return nil
}
