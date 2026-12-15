package compaction

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
)

// Item kinds are the segment keys, plus SegOther: what the provider counted
// beyond the estimate (a tokenizer difference; nothing to show).
const SegOther = "other"

// MaxItems caps Breakdown.Items; the smallest items beyond it are rolled
// up into one "N more" item per kind.
const MaxItems = 300

// MaxItemContent caps the text of one item's content (bytes).
const MaxItemContent = 100 << 10

// Item is one block of the context map: a system prompt section, a tool
// definition, a tool call with its result, a message, or a roll-up.
// The items of a kind add up to the segment of that kind.
type Item struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Group  string `json:"group,omitempty"`
	MCP    bool   `json:"mcp,omitempty"`
	Tokens int    `json:"tokens"`
	// Count is the number of items a roll-up ("N more") stands for.
	Count int `json:"count,omitempty"`

	content func() []ContentPart
}

// ContentPart is one titled block of an item's content.
type ContentPart struct {
	// Title: text | description | parameters | arguments | result | items.
	Title string `json:"title"`
	// Format: markdown | json | text.
	Format string `json:"format"`
	Text   string `json:"text"`
}

// ItemContent is what GET …/context/item returns.
type ItemContent struct {
	Item
	Parts []ContentPart `json:"parts"`
	// Truncated: the content was cut at MaxItemContent.
	Truncated bool `json:"truncated,omitempty"`
}

// Item returns the content of one context item of agentID in sessionID
// ("" = current), redacted and capped.
func (s *Service) Item(agentID, sessionID, id string) (ItemContent, error) {
	_, items, err := s.usage(agentID, sessionID)
	if err != nil {
		return ItemContent{}, err
	}
	for _, it := range items {
		if it.ID != id {
			continue
		}
		out := ItemContent{Item: *it}
		if it.content != nil {
			out.Parts, out.Truncated = capParts(it.content(), MaxItemContent)
		}
		if out.Parts == nil {
			out.Parts = []ContentPart{}
		}
		return out, nil
	}
	return ItemContent{}, fmt.Errorf("context item %q not found", id)
}

// capParts redacts parts and cuts them to max bytes in all.
func capParts(parts []ContentPart, max int) ([]ContentPart, bool) {
	out := make([]ContentPart, 0, len(parts))
	left := max
	for _, p := range parts {
		p.Text = redact.Redact(p.Text)
		if len(p.Text) > left {
			cut := left
			for cut > 0 && !utf8.RuneStart(p.Text[cut]) {
				cut--
			}
			p.Text = p.Text[:cut]
			if p.Format == "json" {
				p.Format = "text" // no longer valid JSON
			}
			out = append(out, p)
			return out, true
		}
		left -= len(p.Text)
		out = append(out, p)
	}
	return out, false
}

func one(title, format, text string) func() []ContentPart {
	return func() []ContentPart { return []ContentPart{{Title: title, Format: format, Text: text}} }
}

func prettyJSON(v any) string {
	if raw, ok := v.(json.RawMessage); ok {
		var x any
		if json.Unmarshal(raw, &x) != nil {
			return string(raw)
		}
		v = x
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// preview is a one-line, at most n-rune excerpt of s.
func preview(s string, n int) string {
	// Truncation can leave a token prefix too short for the redactor.
	s = strings.Join(strings.Fields(redact.Redact(s)), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// toolGroup is the family a tool is listed under (MCP server, tool group).
func (s *Service) toolGroup(agentID string, t llm.ToolSchema) string {
	if t.Group != "" {
		return t.Group
	}
	if s.toolsR != nil {
		if rt, ok := s.toolsR.Get(agentID, t.Name); ok {
			return tools.GroupOf(rt)
		}
	}
	return tools.GroupOf(&tools.Tool{Name: t.Name})
}

func toolItem(t llm.ToolSchema, group string, tokens int) *Item {
	return &Item{ID: "tool:" + t.Name, Kind: SegTools, MCP: strings.Index(t.Name, "__") > 0, Label: t.Name, Group: group, Tokens: tokens, content: func() []ContentPart {
		ps := []ContentPart{{Title: "description", Format: "markdown", Text: t.Description}}
		if t.Parameters != nil {
			ps = append(ps, ContentPart{Title: "parameters", Format: "json", Text: prettyJSON(t.Parameters)})
		}
		return ps
	}}
}

// messageItems groups text by message and tool results by call.
// Each item's token count contributes to its segment total.
func messageItems(msgs []llm.Message) []*Item {
	var out []*Item
	calls := map[string]*Item{}
	seen := map[string]int{}
	for i, m := range msgs {
		var text *Item
		var texts []string
		for _, p := range m.Parts {
			n := llm.EstimatePart(p)
			switch {
			case p.ToolCall != nil:
				tc := p.ToolCall
				id := "call:" + tc.ID
				if count := seen[tc.ID]; count > 0 { // call ids are not unique everywhere (e.g. after a restart)
					id = fmt.Sprintf("%s#%d", id, count)
				}
				seen[tc.ID]++
				it := &Item{ID: id, Kind: SegToolIO, Label: tc.Name, Group: preview(string(tc.Args), 60), Tokens: n}
				calls[tc.ID] = it
				args := tc.Args
				it.content = func() []ContentPart {
					return []ContentPart{{Title: "arguments", Format: "json", Text: prettyJSON(args)}}
				}
				out = append(out, it)
			case p.ToolResult != nil:
				tr := p.ToolResult
				it, ok := calls[tr.CallID]
				if !ok {
					name := cmp.Or(tr.Name, "tool")
					it = &Item{ID: "result:" + tr.CallID, Kind: SegToolIO, Label: name}
					out = append(out, it)
					it.content = func() []ContentPart { return nil }
				}
				it.Tokens += n
				prev, content := it.content, tr.Content
				it.content = func() []ContentPart {
					return append(prev(), ContentPart{Title: "result", Format: "text", Text: content})
				}
			default:
				if text == nil {
					text = &Item{ID: fmt.Sprintf("msg:%d", i), Kind: SegMessages, Group: string(m.Role)}
					out = append(out, text)
				}
				text.Tokens += n
				switch {
				case p.Attachment != nil:
					texts = append(texts, fmt.Sprintf("[%s: %s]", p.Attachment.Name, p.Attachment.Mime))
				case p.Type == "thinking":
					texts = append(texts, "> "+strings.ReplaceAll(p.Text, "\n", "\n> "))
				default:
					texts = append(texts, p.Text)
				}
			}
		}
		if text != nil {
			body := strings.Join(texts, "\n\n")
			text.Label = cmp.Or(preview(body, 60), string(m.Role))
			text.content = one("text", "markdown", body)
		}
	}
	return out
}

// sentGroup is the family of a tool a Request listener added: its Group,
// else the server of a connector name ("<server>__<tool>").
func sentGroup(t llm.ToolSchema) string {
	if t.Group != "" {
		return t.Group
	}
	if i := strings.Index(t.Name, "__"); i > 0 {
		return t.Name[:i]
	}
	return ""
}

// kindOrder is the display order of item kinds.
var kindOrder = map[string]int{SegSystem: 0, SegMemory: 1, SegSkills: 2, SegTools: 3, SegToolIO: 4, SegMessages: 5, SegOther: 6}

// Keep MCP and built-in rows separate even when the item limit is reached.
// The context map still sees the original segment kinds.
func rollKey(it *Item) string {
	if it.MCP {
		return "mcp:" + it.Kind
	}
	return it.Kind
}

// rollUp keeps the largest max items and folds the rest into one
// "more:<kind>" item per kind. The result is in kind order, largest first.
func rollUp(items []*Item, max int) []*Item {
	if len(items) > max {
		slices.SortStableFunc(items, func(a, b *Item) int { return b.Tokens - a.Tokens })
		kinds := map[string]bool{}
		for _, it := range items[max:] {
			kinds[rollKey(it)] = true
		}
		keep := max
		for keep > 0 && keep+len(kinds) > max {
			keep--
			kinds[rollKey(items[keep])] = true
		}
		rest := items[keep:]
		items = slices.Clone(items[:keep])
		more := map[string]*Item{}
		var order []string
		for _, it := range rest {
			key := rollKey(it)
			m, ok := more[key]
			if !ok {
				m = &Item{ID: "more:" + key, Kind: it.Kind, MCP: it.MCP}
				more[key] = m
				order = append(order, key)
			}
			m.Tokens += it.Tokens
			m.Count++
		}
		for _, k := range order {
			m := more[k]
			m.Label = fmt.Sprintf("%d more", m.Count)
			// The overview needs only totals. Format a group's markdown
			// when its detail is actually requested.
			m.content = func() []ContentPart {
				var body strings.Builder
				for _, it := range rest {
					if rollKey(it) != k {
						continue
					}
					if body.Len() > 0 {
						body.WriteByte('\n')
					}
					fmt.Fprintf(&body, "- %s · %d", it.Label, it.Tokens)
				}
				return []ContentPart{{Title: "items", Format: "markdown", Text: body.String()}}
			}
			items = append(items, m)
		}
	}
	slices.SortStableFunc(items, func(a, b *Item) int {
		if c := cmp.Compare(kindOrder[a.Kind], kindOrder[b.Kind]); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Count, b.Count); c != 0 {
			return c // roll-ups last
		}
		return b.Tokens - a.Tokens
	})
	return items
}
