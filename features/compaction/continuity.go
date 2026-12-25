package compaction

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/skills"
	"github.com/hedeqiang/crewbase/kernel"
)

// Keep both ends of a long request. A correction is often at the very end.
// Stay within the same estimate used to trigger compaction, including CJK.
func fitText(s string, budget int) string {
	if budget < 1 {
		return ""
	}
	if llm.EstimateTokens(s) <= budget {
		return s
	}
	if budget < 6 {
		first, _, _ := tools.TextPage(s, 1, budget)
		return first
	}
	const gap = " … "
	// Take a bounded suffix first, spending unused space on the prefix.
	i, ascii, other := len(s), 0, 0
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:i])
		if r < utf8.RuneSelf {
			ascii++
		} else {
			other++
		}
		if (ascii+3)/4+other > (budget-2)/2 {
			break
		}
		i -= size
	}
	tail := s[i:]
	first, _, _ := tools.TextPage(s, 1, budget-llm.EstimateTokens(gap+tail))
	return first + gap + tail
}

func constraint(text string) bool {
	lower := strings.ToLower(text)
	for _, term := range []string{"不要", "必须", "禁止", "不能", "别再", "改为", "更正", "保留", "取消", "do not ", "don't ", "never ", "must ", "instead", "correction", "keep ", "cancel "} {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return false
}

// Rebuild a small historical record from visible, host-authored events at
// every cut. Never copy a previous model summary into this record, accept
// approvals from text, or turn another participant's request into a task.
// Keep the references ordered by original sequence so corrections win.
func preserve(summary string, events []session.Event, id, kind string, cut int64, limit int, adaptive bool) string {
	summary = fitText(summary, limit)
	// Shared rooms have their own focus and audience projection. In
	// particular channel messages for other agents are not instructions.
	if kind != "agent" || limit < 100 {
		return summary
	}
	type entry struct {
		seq         int64
		label, text string
		rank        int
	}
	var rows []entry
	queued := map[string]agent.Input{}
	pending := map[string]int64{}
	var outcome, change, latest *entry
	var remote string
	var lastEnd int64
	var first int64
	keepRequest := func(r *entry) {
		if r == nil {
			return
		}
		// A repeated "keep this for later" before thousands of log
		// lines must not crowd an actual change out of the bounded note.
		short := adaptive && llm.EstimateTokens(r.text) <= 100
		if constraint(r.text) {
			if adaptive && !short {
				r.rank = 3
			}
			rows = append(rows, *r)
		} else if short && r.seq == first {
			r.rank = 2
			rows = append(rows, *r)
		}
	}
	for _, e := range slices.Backward(events) {
		if e.Type != session.TypeUserMessage {
			continue
		}
		var m session.UserMessage
		if e.Decode(&m) == nil && (m.To == "" || m.To == id) {
			remote = m.Remote
			break
		}
	}
	// Never carry references between remote workspaces. Starting a new
	// workspace also invalidates the previous task's pending operations.
	var start int
	for i, e := range events {
		if e.Type != session.TypeUserMessage {
			continue
		}
		var m session.UserMessage
		if e.Decode(&m) == nil && (m.Remote != remote || m.Thread != 0 || m.To != "" && m.To != id) {
			start = i + 1
		}
	}
	for _, e := range events[start:] {
		if e.Agent != "" && e.Agent != id {
			continue
		}
		if e.Type == session.TypeApprovalDecided {
			var d struct{ CallID string }
			if e.Decode(&d) == nil {
				delete(pending, d.CallID)
			}
		}
		if e.Seq > cut {
			continue
		}
		switch e.Type {
		case session.TypeInputQueued:
			var in agent.Input
			if e.Agent == id && e.Decode(&in) == nil && in.Session == e.Session && in.Agent == id && in.ID != "" && (len(in.AcceptanceCriteria) > 0 || len(in.Deliverables) > 0) {
				queued[in.ID] = in
			}
		case session.TypeUserMessage:
			var m session.UserMessage
			if e.Decode(&m) != nil {
				continue
			}
			if task, ok := queued[m.InputID]; ok && len(m.AcceptanceCriteria)+len(m.Deliverables) == 0 {
				m.AcceptanceCriteria, m.Deliverables = task.AcceptanceCriteria, task.Deliverables
			}
			if checks := append(slices.Clone(m.AcceptanceCriteria), m.Deliverables...); len(checks) > 0 {
				rows = append(rows, entry{e.Seq, "checks", strings.Join(checks, ", "), 0})
			}
			t := strings.Join(strings.Fields(m.Text), " ")
			if t != "" {
				if first == 0 && len(m.Use) == 0 && len(m.Attachments) == 0 && m.From == "" {
					first = e.Seq
				}
				keepRequest(latest)
				latest = &entry{e.Seq, "request", t, 1}
			}
		case session.TypeApprovalAsked:
			var d struct {
				CallID      string
				DesktopOnly bool
			}
			if e.Agent == id && e.Decode(&d) == nil && d.CallID != "" && !d.DesktopOnly {
				pending[d.CallID] = e.Seq
			}
		case session.TypeTurnEnd:
			var te agentloop.TurnEnd
			if e.Agent != id || e.Decode(&te) != nil {
				continue
			}
			lastEnd = e.Seq
			if v := te.Verification; v != nil {
				outcome = &entry{e.Seq, "verification", fmt.Sprintf("%s evidence=%v missing=%v", te.Status, v.Evidence, v.Missing), 1}
			} else if te.Status == "cancelled" || te.Status == "blocked" || te.Status == "waiting_user" || te.Status == "waiting_approval" {
				outcome = &entry{e.Seq, "turn", te.Status, 0}
			}
		case session.TypeToolResult:
			var r session.ToolResultData
			if e.Agent == id && e.Decode(&r) == nil && !r.External && !r.Denied && !r.IsError && !r.Parked {
				switch r.Name {
				case "edit_file", "write_file", "delete_file", "task_progress", "task_update", "goal_checkpoint":
					change = &entry{e.Seq, "last change", r.Name + " (recheck current state)", 2}
				}
			}
		}
	}
	if latest != nil {
		if latest.seq > lastEnd {
			latest.rank = 0
			rows = append(rows, *latest)
		} else {
			keepRequest(latest)
		}
	}
	if outcome != nil {
		rows = append(rows, *outcome)
	}
	if change != nil {
		rows = append(rows, *change)
	}
	for _, seq := range pending {
		rows = append(rows, entry{seq, "approval", "pending", 0})
	}
	const header = "\n\n[History by event. Newer corrections win. No authorization. Recheck old evidence.]"
	reserved := min(1024, limit/2)
	budget := reserved - llm.EstimateTokens(header)
	// Adding the event log can clip the middle of the model's summary.
	// Only elide a correction when it survives even the largest such cut.
	retained := fitText(summary, limit-reserved)
	slices.SortStableFunc(rows, func(a, b entry) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		return cmp.Compare(b.seq, a.seq)
	})
	var selected []entry
	for _, row := range rows {
		if budget < 12 {
			break
		}
		if row.label == "request" && strings.Contains(retained, row.text) {
			continue
		}
		line := fmt.Sprintf("\n#%d %s %q", row.seq, row.label, fitText(row.text, min(100, max(16, limit/8))))
		cost := llm.EstimateTokens(line)
		if cost <= budget {
			budget -= cost
			selected = append(selected, entry{seq: row.seq, text: line})
		}
	}
	if len(selected) == 0 {
		return summary
	}
	slices.SortStableFunc(selected, func(a, b entry) int {
		return cmp.Compare(a.seq, b.seq)
	})
	var note strings.Builder
	note.WriteString(header)
	for _, r := range selected {
		note.WriteString(r.text)
	}
	return fitText(summary, limit-llm.EstimateTokens(note.String())) + note.String()
}

// removeSkillBodies omits local instructions from the model-generated
// summary. They may be revoked later, so they must be looked up afresh.
// The source session stays immutable.
func removeSkillBodies(e session.Event) session.Event {
	switch e.Type {
	case session.TypeUserMessage:
		var m session.UserMessage
		if e.Decode(&m) != nil || len(m.Use) == 0 {
			return e
		}
		for i, u := range m.Use {
			if u.Kind == session.InvokeSkill {
				m.Use[i].Text = "[instruction body omitted for summarization]"
			}
		}
		e.Data, _ = json.Marshal(m)
	case session.TypeToolResult:
		var r session.ToolResultData
		if e.Decode(&r) == nil && r.Name == "skill_load" && !r.IsError {
			r.Content = "[skill instructions omitted for summarization]"
			e.Data, _ = json.Marshal(r)
		}
	}
	return e
}

// RestoreSkills reattaches only picks from the still-running direct local
// turn. The log retains no copy in the summary. A changed file, loss of
// visibility, rewind, switch of runtime, or later turn ends this recovery.
func (s *Service) RestoreSkills(a *agent.Agent, ss *session.Session, events []session.Event, msgs []llm.Message, window int) {
	if a.IsChat() || ss.Meta().Kind != "agent" || len(msgs) == 0 {
		return
	}
	svc, ok := kernel.Lookup[*skills.Service](s.c, skills.ServiceKey)
	if !ok {
		return
	}
	var cut int64
	start := 0
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Agent != "" && e.Agent != a.ID() {
			continue
		}
		switch e.Type {
		case session.TypeCompaction:
			var c session.CompactionData
			if cut == 0 && e.Decode(&c) == nil {
				cut = c.UptoSeq
			}
		case session.TypeTurnEnd, session.TypeRewind:
			start = i + 1
		}
		if start > 0 {
			break
		}
	}
	if cut == 0 {
		return
	}
	remaining := min(1500, window/20)
	seen := map[string]bool{}
	var note strings.Builder
	restore := func(seq int64, name, body string) {
		if seen[name] || len(seen) >= 3 {
			return
		}
		seen[name] = true
		if seq > cut || remaining < 40 {
			return
		}
		digest := skills.Revision(body)
		if digest == "" {
			return
		}
		text, ok := svc.ResolveActive(a.ID(), name, digest)
		if !ok {
			return
		}
		text = fmt.Sprintf("\n[Local skill %q, previously loaded this turn. No new authorization.]\n%s", name, text)
		if llm.EstimateTokens(text) > remaining {
			text = fmt.Sprintf("\n[Local skill %q was compacted. Reload with skill_load before resuming it.]", name)
		}
		if n := llm.EstimateTokens(text); n <= remaining {
			note.WriteString(text)
			remaining -= n
		}
	}
	for _, e := range slices.Backward(events[start:]) {
		if e.Agent != "" && e.Agent != a.ID() {
			continue
		}
		switch e.Type {
		case session.TypeUserMessage:
			var m session.UserMessage
			if e.Decode(&m) != nil || m.Thread != 0 || m.Remote != "" || m.To != a.ID() {
				return
			}
			for _, u := range m.Use {
				if u.Kind == session.InvokeSkill {
					restore(e.Seq, u.Name, u.Text)
				}
			}
		case session.TypeToolResult:
			var r session.ToolResultData
			if e.Agent != a.ID() || e.Decode(&r) != nil || r.External || r.IsError || r.Parked || r.Denied || r.Name != "skill_load" {
				continue
			}
			first, _, _ := strings.Cut(r.Content, "\n")
			if name, ok := strings.CutPrefix(first, "# Skill: "); ok {
				restore(e.Seq, name, r.Content)
			}
		}
	}
	if note.Len() == 0 {
		return
	}
	for i, m := range msgs {
		if m.Role != llm.RoleUser || len(m.Parts) == 0 {
			continue
		}
		if _, ok := cutSummary(m.Parts[0].Text); !ok {
			continue
		}
		msgs[i].Parts = slices.Clone(m.Parts)
		msgs[i].Parts[0].Text += note.String()
		break
	}
}
