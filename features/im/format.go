package im

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
)

// ChatReply distinguishes ordinary text from structured cards and reports.
func (m Message) ChatReply() bool {
	return m.Title == "" && m.Footer == "" && !m.Report && len(m.Buttons) == 0
}

// MarkdownReply reports whether this chat body benefits from rich rendering.
func (m Message) MarkdownReply() bool {
	return m.ChatReply() && textutil.HasMarkdown(m.Body)
}

// Text renders m as plain text (used by transports without rich layout and
// as a fallback/notification text).
func (m Message) Text() string {
	var b strings.Builder
	if m.Title != "" {
		b.WriteString(m.Title)
	}
	if m.Body != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(m.Body)
	}
	if m.Agent != "" && m.Title == "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("— " + m.Agent)
	}
	if m.Footer != "" {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(m.Footer)
	}
	return b.String()
}

// MaxRelay leaves room in a 3000-rune Slack section for code fences
// and the part number, including when rich formatting falls back to text.
const MaxRelay = 2950

// SplitReply budgets n UTF-16 units per chunk before numbering and balancing
// code fences. It prefers paragraphs, then lines, sentences and spaces.
// Long tables repeat their headers. Split code fences are closed and reopened.
func SplitReply(text string, n int) []string {
	if n <= 0 {
		return nil
	}
	r := []rune(strings.TrimSpace(text))
	var out []string
	open := false
	for len(r) > 0 {
		// Supplementary characters use two units in clients such as Discord.
		// Never cut in the middle of a rune, even with a one-unit budget.
		limit := 0
		for used := 0; limit < len(r); limit++ {
			used += utf16.RuneLen(r[limit])
			if used > n {
				break
			}
		}
		cut := max(1, limit)
		var header []rune
		if cut < len(r) {
			cut, header = replyCut(r, cut, open)
		}
		part := strings.TrimSpace(string(r[:cut]))
		if open {
			part = "```\n" + part
		}
		open = strings.Count(part, "```")%2 == 1
		if open {
			part += "\n```"
		}
		out = append(out, part)
		// Reuse the consumed rows for the next header without copying
		// the entire remaining reply on every page.
		if len(header) > 0 {
			cut -= len(header)
			copy(r[cut:], header)
		} else {
			for cut < len(r) && (r[cut] == ' ' || r[cut] == '\n') {
				cut++
			}
		}
		r = r[cut:]
	}
	if len(out) > 1 {
		for i := range out {
			out[i] = fmt.Sprintf("%s\n\n（%d/%d）", out[i], i+1, len(out))
		}
	}
	return out
}

func replyCut(r []rune, limit int, inCode bool) (int, []rune) {
	cut := bestCut(r[:limit])
	if inCode {
		return cut, nil
	}
	// Look one message ahead to keep a short table together when possible.
	for _, t := range textutil.MarkdownTables(string(r[:min(len(r), 2*limit)])) {
		if cut <= t.Start || cut >= t.End {
			continue
		}
		if t.End <= limit {
			return t.End, nil
		}
		if t.Start > 0 && t.End-t.Start <= limit {
			return t.Start, nil
		}
		// Continue on a row boundary. Always make progress even if a single
		// cell is larger than the transport budget.
		end := limit
		for end > t.Body && r[end-1] != '\n' {
			end--
		}
		if end > t.Body && t.Body-t.Start <= limit/2 {
			return end, r[t.Start:t.Body]
		}
		if t.Start > 0 {
			return t.Start, nil
		}
	}
	return cut, nil
}

func bestCut(r []rune) int {
	s := string(r)
	min := len(r) / 2
	for _, sep := range []string{"\n\n", "\n", "。", "！", "？", ". ", "! ", "? ", "；", "; ", " "} {
		if i := strings.LastIndex(s, sep); i >= 0 {
			at := utf8.RuneCountInString(s[:i+len(sep)])
			if at >= min {
				return at
			}
		}
	}
	return len(r)
}

// ChatNorm describes delivery and visibility. Layout depends on the request.
const ChatNorm = "This turn answers a message from a team chat (%s). Your final reply is automatically posted to the same thread. " +
	"Lead with the answer. Match the detail and format to the current question. A quick check may need only a sentence, while a comparison may benefit from a table and context. " +
	"Make the answer useful in the chat itself. Readers cannot expand desktop tool results or open local workspace paths from the chat."

func (g *Gateway) noteChatInput(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.chatInputs == nil {
		g.chatInputs = map[string]time.Time{}
	}
	now := g.now()
	g.chatInputs[id] = now
	if len(g.chatInputs) > 512 {
		for k, t := range g.chatInputs {
			if now.Sub(t) > 24*time.Hour {
				delete(g.chatInputs, k)
			}
		}
	}
}

func (g *Gateway) forgetChatInput(id string) {
	g.mu.Lock()
	delete(g.chatInputs, id)
	g.mu.Unlock()
}

func (g *Gateway) chatNorm(ctx context.Context, args agentloop.RequestArgs, next kernel.Next[agentloop.RequestArgs, *llm.Request]) (*llm.Request, error) {
	req, err := next(ctx, args)
	if err != nil || req == nil || args.Agent == nil {
		return req, err
	}
	g.mu.Lock()
	_, mine := g.chatInputs[args.Agent.CurrentInput()]
	g.mu.Unlock()
	if mine {
		req.System = strings.TrimRight(req.System, "\n") + "\n\n" + fmt.Sprintf(ChatNorm, g.platform())
		switch g.provider {
		case "feishu", "slack", "telegram", "discord":
			req.System += " You can combine plain text, Markdown headings, lists, code and pipe tables in one reply. Crewbase adapts the layout for this chat."
		}
	}
	return req, nil
}

func (g *Gateway) platform() string {
	switch g.provider {
	case "slack":
		return "Slack"
	case "telegram":
		return "Telegram"
	case "discord":
		return "Discord"
	case "feishu":
		return "Feishu / Lark"
	}
	return g.provider
}
