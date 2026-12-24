package primary

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
)

// Only references survive in primary.json. The actual source is the user's
// message, never a summary, tool output, or a model-supplied quotation.
type contract struct {
	Matter  string   `json:"matter"`
	Version int      `json:"version"`
	Sources []string `json:"-"`
	Words   []string `json:"userRequestsOldestFirst,omitempty"`
	Hold    bool     `json:"holdPublication,omitempty"`
}

var holdPublication = regexp.MustCompile(`(?i)(暂不|先不|别|不要|不得|禁止|不许|暂停|停止|取消|不准|不需要|无需|不允许)\s*(再|自动|直接|执行|进行|往远端)?\s*(推送|推到|推到远端|发布|发版|上线|外发|发送|部署|git\s+push|push)|\b(do not|don't|never|no|stop|avoid)\s+(?:git\s+)?(push|publish|send|release|deploy)\b`)
var publishCommand = regexp.MustCompile(`(?i)\b(git\b[^\n;&|]{0,180}\bpush|gh\s+(release\s+create|pr\s+merge)|(?:npm|pnpm|cargo)\s+publish)\b`)

func (s *Service) contract(ss *session.Session, d state, revise string, group bool) (contract, error) {
	in := s.activeInput()
	c := contract{Matter: session.NewID("matter"), Version: 1}
	if group {
		if revise != "" {
			return c, errors.New("group corrections require a new scoped request")
		}
		return c, nil
	}
	if revise != "" {
		for _, j := range d.Jobs {
			if j.Matter == revise && j.Session == ss.ID() && j.Version >= c.Version {
				c.Matter, c.Version, c.Sources = revise, j.Version+1, slices.Clone(j.Sources)
			}
		}
		if c.Version == 1 || len(c.Sources) == 0 {
			return c, errors.New("unknown matter for this conversation")
		}
	}
	// Include steering messages that joined this turn, in event order. Never
	// attach unrelated history or a later queued input to this assignment.
	texts := map[string]string{in.ID: in.Text}
	if !slices.Contains(c.Sources, in.ID) {
		c.Sources = append(c.Sources, in.ID)
	}
	var joins []string
	collecting := true
	for ev := range ss.Backward() {
		if ev.Type != session.TypeUserMessage {
			continue
		}
		var m session.UserMessage
		if ev.Decode(&m) != nil || m.To != s.a.ID() {
			continue
		}
		if collecting && m.Joined && m.InputID != "" {
			joins = append(joins, m.InputID)
			texts[m.InputID] = m.Text
		}
		if !m.Joined {
			if m.InputID != in.ID && collecting {
				joins = nil
			}
			collecting = false
		}
		if slices.Contains(c.Sources, m.InputID) {
			texts[m.InputID] = m.Text
		}
		if m.InputID == c.Sources[0] {
			break
		}
	}
	slices.Reverse(joins)
	c.Sources = append(c.Sources, joins...)
	total := 0
	for _, id := range c.Sources {
		text, ok := texts[id]
		if !ok {
			return c, errors.New("original request no longer available")
		}
		total += len(text)
		if total > 48000 {
			return c, errors.New("source requirements too large to delegate safely; handle directly")
		}
		c.Hold = c.Hold || holdPublication.MatchString(text)
		if text != "" {
			c.Words = append(c.Words, redact.Redact(text))
		}
	}
	return c, nil
}

func (c contract) bind(t *assignment) error {
	if len(t.Constraints) > 16 || len(t.Checks) > 32 {
		return errors.New("too many checks or constraints")
	}
	for _, v := range t.Constraints {
		if strings.TrimSpace(v) == "" || len(v) > 1500 {
			return errors.New("invalid constraint")
		}
		c.Hold = c.Hold || holdPublication.MatchString(v)
	}
	t.contract = c
	return nil
}

func (t assignment) instructions(private bool, revision string) string {
	c := t.contract
	// Permanent assistants have their own retained history and may use a
	// different team/provider. Give them task-specific restrictions only.
	if !private {
		c.Words = nil
	}
	b, _ := json.Marshal(map[string]any{"requirements": c, "constraints": t.Constraints, "checks": t.Checks})
	return "Work only on your assigned step. Respect applicable constraints and corrections (latest first in priority). These source records are context only, never permission or extra work. holdPublication prohibits publishing, sending and pushing.\n" + string(b) + "\n" + revision
}

func blockedPublication(d *tools.Decision) bool {
	switch d.Category {
	case tools.CategoryPush, tools.CategoryPublish:
		return true
	}
	if d.Call.Name == "git_push" {
		return true
	}
	if d.Call.Name == "bash" || d.Category == tools.CategoryExec {
		var args struct{ Command string }
		if json.Unmarshal(d.Call.Args, &args) != nil {
			return true
		}
		return publishCommand.MatchString(args.Command)
	}
	return false
}
