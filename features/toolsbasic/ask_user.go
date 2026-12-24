package toolsbasic

import (
	"context"
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// CategoryQuestion is the approval category for interactive agent questions
// (ask_user). Any non-viewer participant in the session may answer.
const CategoryQuestion = "question"

func (b *basic) askUserTool() *tools.Tool {
	return &tools.Tool{
		Name:        "ask_user",
		Description: "Ask 1–4 clickable questions when user preferences, requirements or design decisions matter. Use cards instead of numbered chat lists. Skip trivial confirmations and facts available in the workspace. The UI adds free text automatically. Put a clear recommendation first and mark it recommended.",
		Params: tools.Schema(map[string]any{
			"questions": map[string]any{
				"type":        "array",
				"minItems":    1,
				"maxItems":    4,
				"description": "Concise questions.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":           tools.Prop("string", "Defaults to q1, q2, …"),
						"header":       tools.Prop("string", "Tab label, 1–3 words."),
						"question":     tools.Prop("string", "Ask in the user’s language. UI indicates multi-select."),
						"multi_select": tools.Prop("boolean", "Allow multiple answers (default false)."),
						"options": map[string]any{
							"type":        "array",
							"minItems":    2,
							"maxItems":    5,
							"description": "2–5 concrete choices. Omit Other and Custom.",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"label":       tools.Prop("string", "Short, scannable option title."),
									"description": tools.Prop("string", "Brief tradeoffs."),
									"recommended": tools.Prop("boolean", "Recommended choice."),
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

	work, scoped := kernel.Lookup[interface{ WorkRevision(string) string }](b.c, "primary")
	if scoped {
		req.Elicit.WorkRevision = work.WorkRevision(req.Session)
	}
	d := ap.Ask(ctx, call.Session, req)
	if rev := req.Elicit.WorkRevision; rev != "" && work.WorkRevision(req.Session) != rev {
		return tools.Errorf("question no longer applies to this task"), nil
	}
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
