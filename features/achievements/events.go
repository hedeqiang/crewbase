package achievements

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
)

// sessState is what the engine remembers about one live session.
type sessState struct {
	kind      string // agent | channel | workflow | subagent | …
	turns     int
	firstTurn time.Time
	tag       string // tag of the turn in flight (from turn/start)
	failover  bool
	edits     int
	research  int
	errTools  map[string]bool // tools that failed and have not yet succeeded again
}

func (s *Service) sessLocked(id string) *sessState {
	st := s.sess[id]
	if st != nil {
		return st
	}
	st = &sessState{errTools: map[string]bool{}}
	if s.sessions != nil {
		if m, err := s.sessions.Meta(id); err == nil {
			st.kind = m.Kind
		}
	}
	s.sess[id] = st
	return st
}

// enqueueApply runs fn on the worker goroutine with mu held.
func (s *Service) enqueueApply(fn func() []UnlockEvent) {
	select {
	case s.queue <- queuedItem{apply: fn}:
	default:
	}
}

// festivalDates are the month-days the festival_spirit egg looks for.
var festivalDates = map[string]bool{
	"01-01": true, "02-14": true, "04-01": true, "10-31": true,
	"12-24": true, "12-25": true, "12-31": true,
}

var thanksWords = []string{"thank", "thx", "谢谢", "感谢", "多谢", "辛苦了"}

func isCapsShout(text string) bool {
	letters, upper := 0, 0
	for _, r := range text {
		if unicode.IsLetter(r) && r < unicode.MaxLatin1 {
			letters++
			if unicode.IsUpper(r) {
				upper++
			}
		} else if unicode.IsLower(r) {
			return false
		}
	}
	return letters >= 10 && upper == letters
}

func isResearchTool(name string) bool {
	switch name {
	case "web_search", "web_fetch", "read_url", "library_search", "library_read":
		return true
	}
	return strings.HasPrefix(name, "deepwiki")
}

// fileExtOf pulls a file extension from edit_file/write_file arguments.
func fileExtOf(args json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, k := range []string{"path", "file_path", "file", "filename"} {
		if p, ok := m[k].(string); ok && p != "" {
			ext := strings.ToLower(filepath.Ext(p))
			if len(ext) > 1 && len(ext) <= 10 {
				return ext
			}
		}
	}
	return ""
}

// savedUSD values a reply on a local or subscription model the way the usage
// page does: at the model's list price, else at a reference API price.
func (s *Service) savedUSD(m session.AssistantMessage) float64 {
	if s.llms == nil || m.Model.Provider == "" {
		return 0
	}
	a, ok := s.llms.Get(m.Model.Provider)
	if !ok {
		return 0
	}
	switch a.Kind() {
	case "api", "gateway":
		return 0
	}
	if p := s.llms.PriceOf(m.Model); p != nil {
		return p.Cost(m.Usage)
	}
	return float64(m.Usage.InputTokens)/1e6*4 + float64(m.Usage.OutputTokens)/1e6*20
}

func (s *Service) bumpAutonomyLocked(ok bool, atISO, ag string, silent bool) []UnlockEvent {
	if !ok {
		s.autonomyStreak = 0
		return nil
	}
	s.autonomyStreak++
	return s.setMaxLocked(ScopeGlobal, "autonomy_best_streak", float64(s.autonomyStreak), atISO, ag, silent)
}

// markDayLocked adds day to a per-scope day set and returns the best run of
// consecutive days in it.
func (s *Service) markDayLocked(scope, setKey, day, atISO string) (best int, added bool) {
	c := s.counterLocked(scope, setKey)
	if c.extra == nil {
		c.extra = map[string]any{}
	}
	if _, seen := c.extra[day]; seen {
		return 0, false
	}
	c.extra[day] = true
	c.value = float64(len(c.extra))
	c.updatedAt = atISO
	c.dirty = true
	return computeBestStreak(c.extra), true
}

// commitDayLocked records a day with at least one commit and feeds the best
// run of consecutive commit days (green_squares).
func (s *Service) commitDayLocked(ag string, local time.Time, atISO string, silent bool) []UnlockEvent {
	day := local.Format("2006-01-02")
	var out []UnlockEvent
	for _, scope := range []string{ScopeGlobal, ag} {
		if scope == "" {
			continue
		}
		if best, added := s.markDayLocked(scope, "commit_days_set", day, atISO); added {
			out = append(out, s.setMaxLocked(scope, "commit_streak_days", float64(best), atISO, ag, silent)...)
		}
	}
	return out
}

func (s *Service) applySessionEvent(sessID string, e session.Event, silent bool) []UnlockEvent {
	var unlocks []UnlockEvent
	add := func(u []UnlockEvent) { unlocks = append(unlocks, u...) }
	ts := e.Time
	if ts.IsZero() {
		ts = s.now()
	}
	local := ts.In(time.Local)
	atISO := nowISO(ts)
	day := local.Format("2006-01-02")
	yr, wk := local.ISOWeek()
	week := fmt.Sprintf("%04d-W%02d", yr, wk)
	ag := e.Agent
	inc := func(key string, d float64) { add(s.incBothLocked(ag, key, d, atISO, silent)) }
	incG := func(key string, d float64) { add(s.incLocked(ScopeGlobal, key, d, atISO, ag, silent)) }
	uniq := func(key, member string) { add(s.addUniqueBothLocked(ag, key, member, atISO, silent)) }
	maxB := func(key string, v float64) { add(s.setMaxBothLocked(ag, key, v, atISO, silent)) }
	st := s.sessLocked(sessID)

	switch e.Type {
	case session.TypeCreated:
		var m session.Meta
		if e.Decode(&m) == nil {
			st.kind = m.Kind
			if m.IsBranch() {
				incG("session_forks", 1)
			} else if m.Kind == "" || m.Kind == "agent" || m.Kind == "channel" {
				agent := ag
				if agent == "" && len(m.Agents) == 1 {
					agent = m.Agents[0]
				}
				add(s.incBothLocked(agent, "sessions_started", 1, atISO, silent))
			}
		}

	case session.TypeUserMessage:
		var u session.UserMessage
		if e.Decode(&u) != nil {
			break
		}
		if strings.HasPrefix(u.From, "webhook:") {
			incG("webhook_deliveries", 1)
		}
		if len(u.Use) > 0 {
			inc("slash_uses", 1)
			for _, inv := range u.Use {
				if inv.Kind == session.InvokeSkill && inv.Name != "" {
					uniq("skills_unique", inv.Name)
				}
			}
		}
		if len(u.Attachments) > 0 {
			inc("docs_and_attachments", float64(len(u.Attachments)))
			imgs := 0
			for _, a := range u.Attachments {
				if strings.HasPrefix(a.Mime, "image/") {
					imgs++
				}
			}
			if imgs > 0 {
				inc("images_shared", float64(imgs))
			}
		}
		if u.Reply != nil {
			inc("replies_quoted", 1)
		}
		if len(u.Also) > 0 {
			incG("multi_mentions", 1)
		}
		// Typed by a person (skill instructions are recorded in Text too).
		if len(u.Use) == 0 && !strings.Contains(u.From, ":") {
			low := strings.ToLower(u.Text)
			for _, w := range thanksWords {
				if strings.Contains(low, w) {
					inc("thanks_given", 1)
					break
				}
			}
			if isCapsShout(u.Text) {
				inc("caps_messages", 1)
			}
			if utf8.RuneCountInString(u.Text) >= 2000 {
				inc("essay_messages", 1)
			}
		}

	case session.TypeInputQueued:
		inc("inputs_queued", 1)

	case session.TypeModeChanged:
		inc("mode_changes", 1)

	case session.TypeTurnStart:
		var d struct {
			Tag string `json:"tag"`
		}
		if e.Decode(&d) == nil {
			st.tag = d.Tag
			if strings.HasPrefix(d.Tag, "memory-tidy:") {
				incG("memory_curations", 1)
			}
		}

	case session.TypeTurnEnd:
		var d struct {
			Status string `json:"status"`
		}
		tag := st.tag
		st.tag = ""
		if e.Decode(&d) != nil {
			break
		}
		heartbeat := strings.HasPrefix(tag, "heartbeat")
		if d.Status != "completed" {
			if heartbeat && d.Status == "failed" {
				s.autonomyStreak = 0
			}
			break
		}
		inc("turns_completed", 1)
		add(s.trackActiveDayLocked(ScopeGlobal, day, week, atISO, ag, silent))
		if ag != "" {
			add(s.trackActiveDayLocked(ag, day, week, atISO, ag, silent))
			if tc := s.counterLocked(ag, "turns_completed"); tc.value >= 5 {
				add(s.addUniqueLocked(ScopeGlobal, "active_agents_unique", ag, atISO, ag, silent))
			}
		}
		// Session depth and span
		st.turns++
		maxB("longest_session_turns", float64(st.turns))
		if st.firstTurn.IsZero() {
			st.firstTurn = ts
		} else if h := ts.Sub(st.firstTurn).Hours(); h >= 1 {
			maxB("session_span_hours", float64(int(h)))
		}
		// Time-of-day eggs
		h, mi := local.Hour(), local.Minute()
		uniq("hours_unique", fmt.Sprintf("%02d", h))
		if h < 5 {
			inc("night_turns", 1)
		} else if h < 7 || (h == 7 && mi < 30) {
			inc("dawn_turns", 1)
		}
		if h == mi {
			inc("mirror_turns", 1)
		}
		if wd := local.Weekday(); wd == time.Saturday || wd == time.Sunday {
			inc("weekend_turns", 1)
		}
		if festivalDates[local.Format("01-02")] {
			uniq("festival_days", day)
		}
		if st.failover {
			st.failover = false
			inc("failover_recoveries", 1)
		}
		if st.kind == "channel" {
			inc("channel_actions", 1)
		}
		if heartbeat {
			inc("heartbeat_runs", 1)
			add(s.bumpAutonomyLocked(true, atISO, ag, silent))
		}

	case session.TypeAssistantMessage:
		var m session.AssistantMessage
		if e.Decode(&m) != nil {
			break
		}
		if toks := float64(m.Usage.InputTokens + m.Usage.OutputTokens); toks > 0 {
			inc("tokens_total", toks)
		}
		if m.Usage.OutputTokens > 0 {
			inc("output_tokens", float64(m.Usage.OutputTokens))
		}
		if m.Usage.OutputTokens >= 2000 {
			inc("long_replies", 1)
		}
		if m.Usage.CacheRead > 0 {
			inc("cache_read_tokens", float64(m.Usage.CacheRead))
		}
		if m.Model.Model != "" {
			ref := m.Model.Model
			if m.Model.Provider != "" {
				ref = m.Model.Provider + "/" + m.Model.Model
				uniq("providers_unique", m.Model.Provider)
			}
			uniq("models_unique", ref)
		}
		if v := s.savedUSD(m); v > 0 {
			inc("saved_usd", v)
		}

	case session.TypeToolCall:
		var c session.ToolCallData
		if e.Decode(&c) == nil {
			switch c.Call.Name {
			case "edit_file", "write_file":
				if ext := fileExtOf(c.Call.Args); ext != "" {
					uniq("file_exts_unique", ext)
				}
			}
		}

	case session.TypeToolResult:
		add(s.applyToolResultLocked(sessID, st, e, local, atISO, silent))

	case session.TypeCompaction:
		inc("compactions", 1)

	case session.TypeApprovalDecided:
		var d struct {
			Outcome string `json:"outcome"`
		}
		if e.Decode(&d) == nil && (d.Outcome == "allowed-once" || d.Outcome == "rejected") {
			rej := d.Outcome == "rejected"
			inc("approvals_decided", 1)
			add(s.trackApprovalWeekLocked(ScopeGlobal, week, rej, atISO, ag, silent))
			if ag != "" {
				add(s.trackApprovalWeekLocked(ag, week, rej, atISO, ag, silent))
			}
		}

	case session.TypeReaction:
		incG("reactions_and_pins", 1)

	case session.TypePin:
		incG("reactions_and_pins", 1)
		incG("pins", 1)

	case session.TypeModelSwitched:
		st.failover = true

	case session.TypeRewind:
		inc("rewinds", 1)

	case "arena/started":
		incG("arenas_started", 1)

	case "arena/picked":
		var p struct {
			Agent string `json:"agent"`
		}
		_ = e.Decode(&p)
		add(s.incLocked(ScopeGlobal, "arena_picks", 1, atISO, p.Agent, silent))

	case "media/generated":
		var g struct {
			Kind string `json:"kind"`
		}
		inc("media_generated", 1)
		if e.Decode(&g) == nil && g.Kind == "video" {
			inc("videos_generated", 1)
		}

	case "goal/set":
		inc("goals_set", 1)

	case "goal/status":
		var g struct {
			Status string `json:"status"`
		}
		if e.Decode(&g) == nil {
			switch g.Status {
			case "complete", "completed":
				inc("goals_completed", 1)
			case "blocked":
				inc("goals_blocked", 1)
			}
		}

	case "goal/checkpoint":
		inc("goal_checkpoints", 1)

	case "board/task":
		var bt struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if e.Decode(&bt) != nil || bt.ID == "" {
			break
		}
		k := sessID + "|" + bt.ID
		prev := s.boardStatus[k]
		s.boardStatus[k] = bt.Status
		if (bt.Status == "done" || bt.Status == "completed") && prev != bt.Status {
			seen := s.counterLocked(ScopeGlobal, "tasks_done_seen")
			if _, dup := seen.extra[k]; !dup {
				seen.extra[k] = true
				seen.value = float64(len(seen.extra))
				seen.updatedAt = atISO
				seen.dirty = true
				inc("tasks_completed", 1)
			}
		}

	case "routine/run":
		var r struct {
			Routine string `json:"routine"`
			Key     string `json:"key"`
			Status  string `json:"status"`
		}
		if e.Decode(&r) != nil {
			break
		}
		if r.Status == "running" {
			switch {
			case strings.Contains(r.Key, "#webhook:"):
				incG("webhook_deliveries", 1)
			case strings.Contains(r.Key, "@"):
				incG("schedule_triggers", 1)
			}
			break
		}
		inc("routine_runs", 1)
		if r.Routine != "" {
			add(s.addUniqueLocked(ScopeGlobal, "routines_unique", r.Routine, atISO, ag, silent))
		}
		switch r.Status {
		case "quiet":
			inc("routine_quiet_runs", 1)
		case "attention", "incomplete":
			inc("routine_alerts", 1)
		}
		add(s.bumpAutonomyLocked(r.Status == "quiet" || r.Status == "attention", atISO, ag, silent))

	case "workflow/run":
		var w struct {
			Workflow string `json:"workflow"`
			Status   string `json:"status"`
			Trigger  string `json:"trigger"`
		}
		if e.Decode(&w) != nil {
			break
		}
		if w.Status == "running" || w.Status == "" {
			switch w.Trigger {
			case "schedule":
				incG("schedule_triggers", 1)
			case "webhook":
				incG("webhook_deliveries", 1)
			case "rerun":
				incG("workflow_reruns", 1)
			}
			break
		}
		if w.Status == "waiting" {
			break
		}
		incG("workflow_runs", 1)
		if w.Workflow != "" {
			add(s.addUniqueLocked(ScopeGlobal, "workflows_unique", w.Workflow, atISO, ag, silent))
		}
		add(s.bumpAutonomyLocked(w.Status == "completed", atISO, ag, silent))
	}

	return unlocks
}

func (s *Service) applyToolResultLocked(sessID string, st *sessState, e session.Event, local time.Time, atISO string, silent bool) []UnlockEvent {
	var r llm.ToolResult
	if e.Decode(&r) != nil || r.Name == "" {
		return nil
	}
	var unlocks []UnlockEvent
	ag := e.Agent
	inc := func(key string, d float64) { unlocks = append(unlocks, s.incBothLocked(ag, key, d, atISO, silent)...) }
	uniq := func(key, member string) {
		unlocks = append(unlocks, s.addUniqueBothLocked(ag, key, member, atISO, silent)...)
	}

	if r.IsError {
		s.toolCombo[ScopeGlobal] = 0
		if ag != "" {
			s.toolCombo[ag] = 0
		}
		st.errTools[r.Name] = true
		return nil
	}
	inc("tool_success", 1)
	uniq("tools_unique", r.Name)
	if st.errTools[r.Name] {
		delete(st.errTools, r.Name)
		inc("error_recoveries", 1)
	}
	s.toolCombo[ScopeGlobal]++
	unlocks = append(unlocks, s.setMaxLocked(ScopeGlobal, "best_tool_combo", float64(s.toolCombo[ScopeGlobal]), atISO, ag, silent)...)
	if ag != "" {
		s.toolCombo[ag]++
		unlocks = append(unlocks, s.setMaxLocked(ag, "best_tool_combo", float64(s.toolCombo[ag]), atISO, ag, silent)...)
	}
	if k := classifyWorkKind(r.Name); k != "" {
		uniq("work_kinds_unique", k)
	}
	if server, _, ok := strings.Cut(r.Name, "__"); ok && server != "" {
		inc("mcp_calls", 1)
		uniq("mcp_servers_unique", server)
	}
	if isResearchTool(r.Name) {
		st.research++
		unlocks = append(unlocks, s.setMaxBothLocked(ag, "session_research_best", float64(st.research), atISO, silent)...)
	}

	switch r.Name {
	case "edit_file", "write_file", "apply_patch", "git_hunk_apply":
		inc("code_edits", 1)
		st.edits++
		unlocks = append(unlocks, s.setMaxBothLocked(ag, "session_edits_best", float64(st.edits), atISO, silent)...)
		if r.Name == "write_file" {
			inc("files_written", 1)
		}
		if r.Name == "git_hunk_apply" {
			inc("git_hunks", 1)
		}
	case "delete_file":
		inc("files_deleted", 1)
	case "list_dir":
		inc("dir_listings", 1)
	case "ocr_file":
		inc("ocr_reads", 1)
	case "grep_search", "glob_files", "read_file":
		inc("code_searches", 1)
	case "bash":
		inc("shell_runs", 1)
	case "job_output", "job_list", "job_stop":
		inc("job_ops", 1)
		if r.Name == "job_output" {
			inc("shell_runs", 1)
		}
	case "git_commit":
		inc("git_commits", 1)
		unlocks = append(unlocks, s.commitDayLocked(ag, local, atISO, silent)...)
	case "git_push":
		inc("git_commits", 1)
		inc("git_pushes", 1)
		unlocks = append(unlocks, s.commitDayLocked(ag, local, atISO, silent)...)
		if local.Weekday() == time.Friday && local.Hour() >= 16 {
			inc("friday_pushes", 1)
		}
	case "git_diff", "git_status":
		inc("git_inspections", 1)
	case "git_conflict_resolve":
		inc("git_conflicts", 1)
		inc("git_worktrees", 1)
	case "git_merge":
		inc("git_merges", 1)
	case "git_pr_create", "git_pr_review", "git_pr_merge":
		inc("git_prs", 1)
		if r.Name == "git_pr_review" {
			inc("git_reviews", 1)
		}
		if r.Name == "git_pr_merge" {
			inc("git_merges", 1)
		}
	case "git_review_open", "git_review_submit":
		inc("git_reviews", 1)
	case "git_pr_view", "git_pr_list", "git_pr_checkout":
		inc("git_pr_views", 1)
	case "git_lock":
		inc("git_locks", 1)
	case "git_worktree_spawn":
		inc("git_worktrees", 1)
	case "plan_propose":
		if strings.HasPrefix(r.Content, "Plan approved") {
			inc("plans_approved", 1)
		}
	case "task_plan", "task_add":
		inc("tasks_planned", 1)
	case "followup_set":
		inc("followups_set", 1)
	case "ask_user":
		inc("clarifications", 1)
	case "memory_add":
		inc("memories_added", 1)
	case "memory_search", "history_search", "history_read":
		inc("memory_recalls", 1)
	case "team_memory_add":
		inc("team_memories_added", 1)
	case "library_save":
		inc("library_saved", 1)
	case "library_search", "library_read":
		inc("library_reads", 1)
	case "task_progress", "note_read":
		inc("working_notes", 1)
	case "web_search":
		inc("web_searches", 1)
	case "web_fetch", "read_url":
		inc("web_fetches", 1)
	case "tool_search":
		inc("tool_searches", 1)
	case "delegate":
		inc("subagent_delegations", 1)
	case "handover":
		inc("channel_actions", 1)
	case "lark_cli", "lark_skill":
		inc("im_interactions", 1)
	case "request_secret":
		inc("secrets_requested", 1)
	case "webhook_emit":
		unlocks = append(unlocks, s.incLocked(ScopeGlobal, "webhook_deliveries", 1, atISO, ag, silent)...)
	case "skill_load":
		if name := strings.TrimSpace(r.Content[:min(len(r.Content), 48)]); name != "" {
			uniq("skills_unique", name)
		}
	case "show_page", "preview_open":
		inc("artifacts_created", 1)
	default:
		switch {
		case strings.HasPrefix(r.Name, "deepwiki"):
			inc("wiki_queries", 1)
		case r.Name == "browser" || strings.HasPrefix(r.Name, "browser_"):
			inc("browser_calls", 1)
		case strings.HasPrefix(r.Name, "computer_"):
			inc("computer_calls", 1)
		case strings.HasPrefix(r.Name, "artideck_") || strings.HasPrefix(r.Name, "openartifact_") || strings.HasPrefix(r.Name, "artifact_"):
			inc("artifacts_created", 1)
		case strings.HasPrefix(r.Name, "agentdocs_") || strings.HasPrefix(r.Name, "docs_"):
			inc("docs_and_attachments", 1)
		}
	}
	return unlocks
}
