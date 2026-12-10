// Package achievements implements Crewbase's 5-tier upgradeable achievement
// and badge system (56 distinct badges across 8 categories, 10 commander ranks,
// dual global + per-agent tracking, SQLite persistence, and live SSE unlocks).
package achievements

// Category groups related badges in the Achievements Hall.
type Category string

const (
	CatCore          Category = "core"
	CatEngineering   Category = "engineering"
	CatPlanning      Category = "planning"
	CatKnowledge     Category = "knowledge"
	CatAutomation    Category = "automation"
	CatCollaboration Category = "collaboration"
	CatCraft         Category = "craft"
	CatLegacy        Category = "legacy"
)

// AllCategories lists categories in display order.
var AllCategories = []Category{
	CatCore,
	CatEngineering,
	CatPlanning,
	CatKnowledge,
	CatAutomation,
	CatCollaboration,
	CatCraft,
	CatLegacy,
}

// ScopeKind defines whether a badge tracks per-agent + global or global only.
type ScopeKind string

const (
	ScopeAgentGlobal ScopeKind = "agent+global"
	ScopeGlobalOnly  ScopeKind = "global"
)

// MaxTier is the top tier every upgradeable badge can reach (Lv.1..Lv.5).
const MaxTier = 5

// TierXP is the incremental XP granted upon reaching each tier (index 1..5).
var TierXP = [MaxTier + 1]int{0, 10, 25, 60, 120, 250}

// CumTierXP returns total XP accumulated for a badge at tier 0..5.
func CumTierXP(tier int) int {
	if tier < 0 {
		tier = 0
	}
	if tier > MaxTier {
		tier = MaxTier
	}
	sum := 0
	for i := 1; i <= tier; i++ {
		sum += TierXP[i]
	}
	return sum
}

// RankDef describes one global commander rank along the XP curve.
type RankDef struct {
	Level int `json:"level"`
	MinXP int `json:"minXp"`
}

// Ranks defines the 10-tier Commander Rank progression curve.
var Ranks = []RankDef{
	{Level: 1, MinXP: 0},
	{Level: 2, MinXP: 50},
	{Level: 3, MinXP: 180},
	{Level: 4, MinXP: 450},
	{Level: 5, MinXP: 950},
	{Level: 6, MinXP: 1800},
	{Level: 7, MinXP: 3200},
	{Level: 8, MinXP: 5500},
	{Level: 9, MinXP: 9000},
	{Level: 10, MinXP: 14000},
}

// RankState summarizes current rank progress for a given total XP.
type RankState struct {
	Level      int `json:"level"`
	XP         int `json:"xp"`
	FloorXP    int `json:"floorXp"`
	NextRankXP int `json:"nextRankXp"` // 0 when at max rank
	MaxXP      int `json:"maxXp"`
}

// RankForXP computes the current commander rank and next-rank target.
func RankForXP(xp int) RankState {
	cur := Ranks[0]
	nextXP := 0
	for i, r := range Ranks {
		if xp >= r.MinXP {
			cur = r
			if i+1 < len(Ranks) {
				nextXP = Ranks[i+1].MinXP
			} else {
				nextXP = 0
			}
		}
	}
	return RankState{
		Level:      cur.Level,
		XP:         xp,
		FloorXP:    cur.MinXP,
		NextRankXP: nextXP,
		MaxXP:      len(Catalog) * CumTierXP(MaxTier),
	}
}

// BadgeDef is the declarative specification of one upgradeable badge.
type BadgeDef struct {
	ID          string            `json:"id"`
	Category    Category          `json:"category"`
	Scope       ScopeKind         `json:"scope"`
	Metric      string            `json:"metric"`
	Thresholds  [MaxTier]float64  `json:"thresholds"`
	Unit        string            `json:"unit"` // count | tokens | usd | days | weeks | kinds
	Hidden      bool              `json:"hidden,omitempty"`
	LegacyAlias string            `json:"legacyAlias,omitempty"`
}

// TierFor evaluates the earned tier (0..5) for a metric value.
func (d BadgeDef) TierFor(v float64) int {
	tier := 0
	for i, th := range d.Thresholds {
		if v >= th {
			tier = i + 1
		}
	}
	return tier
}

// NextGoal returns the threshold for the next tier, or the Lv.5 threshold when maxed.
func (d BadgeDef) NextGoal(tier int) float64 {
	if tier < 0 {
		tier = 0
	}
	if tier >= MaxTier {
		return d.Thresholds[MaxTier-1]
	}
	return d.Thresholds[tier]
}

// Catalog holds all 56 distinct, genuinely trackable Crewbase achievements
// (8 categories × 7 badges = 56 badges, 280 upgradeable tier steps).
var Catalog = []BadgeDef{
	// ---- 1. Core Dialogue & Productivity (7) ----
	{ID: "dialogue_marathon", Category: CatCore, Scope: ScopeAgentGlobal, Metric: "turns_completed", Thresholds: [5]float64{25, 100, 500, 2000, 10000}, Unit: "count", LegacyAlias: "turns-50"},
	{ID: "token_voyager", Category: CatCore, Scope: ScopeAgentGlobal, Metric: "tokens_total", Thresholds: [5]float64{500000, 5000000, 25000000, 100000000, 500000000}, Unit: "tokens"},
	{ID: "tool_virtuoso", Category: CatCore, Scope: ScopeAgentGlobal, Metric: "tool_success", Thresholds: [5]float64{50, 250, 1000, 5000, 20000}, Unit: "count", LegacyAlias: "tools-100"},
	{ID: "polymath_agent", Category: CatCore, Scope: ScopeAgentGlobal, Metric: "work_kinds_unique", Thresholds: [5]float64{2, 4, 6, 8, 10}, Unit: "kinds", LegacyAlias: "versatile"},
	{ID: "context_compressor", Category: CatCore, Scope: ScopeAgentGlobal, Metric: "compactions", Thresholds: [5]float64{1, 5, 20, 60, 150}, Unit: "count"},
	{ID: "branch_explorer", Category: CatCore, Scope: ScopeGlobalOnly, Metric: "session_forks", Thresholds: [5]float64{1, 5, 15, 40, 100}, Unit: "count"},
	{ID: "slash_commander", Category: CatCore, Scope: ScopeAgentGlobal, Metric: "slash_uses", Thresholds: [5]float64{5, 25, 100, 300, 1000}, Unit: "count"},

	// ---- 2. Engineering, Code, Git & Terminal (7) ----
	{ID: "code_sculptor", Category: CatEngineering, Scope: ScopeAgentGlobal, Metric: "code_edits", Thresholds: [5]float64{10, 80, 300, 1200, 5000}, Unit: "count"},
	{ID: "code_detective", Category: CatEngineering, Scope: ScopeAgentGlobal, Metric: "code_searches", Thresholds: [5]float64{30, 200, 1000, 4000, 15000}, Unit: "count"},
	{ID: "shell_smith", Category: CatEngineering, Scope: ScopeAgentGlobal, Metric: "shell_runs", Thresholds: [5]float64{20, 150, 600, 2500, 10000}, Unit: "count"},
	{ID: "pty_pilot", Category: CatEngineering, Scope: ScopeAgentGlobal, Metric: "pty_sessions", Thresholds: [5]float64{1, 5, 20, 60, 150}, Unit: "count"},
	{ID: "git_committer", Category: CatEngineering, Scope: ScopeAgentGlobal, Metric: "git_commits", Thresholds: [5]float64{5, 25, 100, 350, 1000}, Unit: "count"},
	{ID: "git_pr_merger", Category: CatEngineering, Scope: ScopeAgentGlobal, Metric: "git_prs", Thresholds: [5]float64{1, 5, 20, 60, 150}, Unit: "count", LegacyAlias: "first-pr"},
	{ID: "worktree_architect", Category: CatEngineering, Scope: ScopeAgentGlobal, Metric: "git_worktrees", Thresholds: [5]float64{1, 5, 15, 40, 100}, Unit: "count"},

	// ---- 3. Planning, Goals & Taskboard (7) ----
	{ID: "plan_strategist", Category: CatPlanning, Scope: ScopeAgentGlobal, Metric: "plans_approved", Thresholds: [5]float64{1, 5, 20, 60, 150}, Unit: "count"},
	{ID: "goal_finisher", Category: CatPlanning, Scope: ScopeAgentGlobal, Metric: "goals_completed", Thresholds: [5]float64{1, 5, 15, 45, 120}, Unit: "count"},
	{ID: "checkpoint_keeper", Category: CatPlanning, Scope: ScopeAgentGlobal, Metric: "goal_checkpoints", Thresholds: [5]float64{3, 15, 50, 150, 400}, Unit: "count"},
	{ID: "taskboard_cleared", Category: CatPlanning, Scope: ScopeAgentGlobal, Metric: "tasks_completed", Thresholds: [5]float64{5, 25, 100, 350, 1000}, Unit: "count"},
	{ID: "precision_planner", Category: CatPlanning, Scope: ScopeAgentGlobal, Metric: "tasks_planned", Thresholds: [5]float64{5, 30, 120, 400, 1200}, Unit: "count"},
	{ID: "clarification_pro", Category: CatPlanning, Scope: ScopeAgentGlobal, Metric: "clarifications", Thresholds: [5]float64{3, 15, 50, 150, 400}, Unit: "count"},
	{ID: "rewind_master", Category: CatPlanning, Scope: ScopeAgentGlobal, Metric: "rewinds", Thresholds: [5]float64{1, 5, 20, 60, 150}, Unit: "count"},

	// ---- 4. Knowledge, Memory & Library (7) ----
	{ID: "memory_keeper", Category: CatKnowledge, Scope: ScopeAgentGlobal, Metric: "memories_added", Thresholds: [5]float64{1, 15, 60, 200, 600}, Unit: "count", LegacyAlias: "first-memory"},
	{ID: "memory_recaller", Category: CatKnowledge, Scope: ScopeAgentGlobal, Metric: "memory_recalls", Thresholds: [5]float64{5, 30, 150, 500, 1500}, Unit: "count"},
	{ID: "team_chronicler", Category: CatKnowledge, Scope: ScopeAgentGlobal, Metric: "team_memories_added", Thresholds: [5]float64{1, 10, 40, 120, 350}, Unit: "count"},
	{ID: "library_curator", Category: CatKnowledge, Scope: ScopeAgentGlobal, Metric: "library_saved", Thresholds: [5]float64{1, 10, 40, 120, 350}, Unit: "count"},
	{ID: "library_scholar", Category: CatKnowledge, Scope: ScopeAgentGlobal, Metric: "library_reads", Thresholds: [5]float64{5, 30, 120, 400, 1200}, Unit: "count"},
	{ID: "working_note_scribe", Category: CatKnowledge, Scope: ScopeAgentGlobal, Metric: "working_notes", Thresholds: [5]float64{5, 30, 120, 400, 1200}, Unit: "count"},
	{ID: "memory_gardener", Category: CatKnowledge, Scope: ScopeGlobalOnly, Metric: "memory_curations", Thresholds: [5]float64{1, 5, 20, 60, 150}, Unit: "count"},

	// ---- 5. Automation, Hooks & Autonomy (7) ----
	{ID: "routine_runner", Category: CatAutomation, Scope: ScopeAgentGlobal, Metric: "routine_runs", Thresholds: [5]float64{1, 10, 50, 200, 800}, Unit: "count"},
	{ID: "workflow_conductor", Category: CatAutomation, Scope: ScopeGlobalOnly, Metric: "workflow_runs", Thresholds: [5]float64{1, 5, 25, 100, 350}, Unit: "count"},
	{ID: "cron_clockmaker", Category: CatAutomation, Scope: ScopeGlobalOnly, Metric: "schedule_triggers", Thresholds: [5]float64{3, 20, 100, 400, 1500}, Unit: "count"},
	{ID: "hook_guardian", Category: CatAutomation, Scope: ScopeGlobalOnly, Metric: "hook_executions", Thresholds: [5]float64{5, 30, 150, 600, 2000}, Unit: "count"},
	{ID: "heartbeat_watcher", Category: CatAutomation, Scope: ScopeAgentGlobal, Metric: "heartbeat_runs", Thresholds: [5]float64{3, 20, 80, 300, 1000}, Unit: "count"},
	{ID: "webhook_weaver", Category: CatAutomation, Scope: ScopeGlobalOnly, Metric: "webhook_deliveries", Thresholds: [5]float64{1, 10, 50, 200, 800}, Unit: "count"},
	{ID: "zero_intervention_ops", Category: CatAutomation, Scope: ScopeGlobalOnly, Metric: "autonomy_best_streak", Thresholds: [5]float64{5, 20, 60, 180, 500}, Unit: "count"},

	// ---- 6. Multi-Agent Collaboration & Connectivity (7) ----
	{ID: "crew_builder", Category: CatCollaboration, Scope: ScopeGlobalOnly, Metric: "active_agents_unique", Thresholds: [5]float64{2, 4, 8, 15, 30}, Unit: "count"},
	{ID: "subagent_delegator", Category: CatCollaboration, Scope: ScopeAgentGlobal, Metric: "subagent_delegations", Thresholds: [5]float64{1, 10, 40, 150, 500}, Unit: "count"},
	{ID: "channel_maestro", Category: CatCollaboration, Scope: ScopeAgentGlobal, Metric: "channel_actions", Thresholds: [5]float64{5, 25, 100, 350, 1000}, Unit: "count"},
	{ID: "arena_gladiator", Category: CatCollaboration, Scope: ScopeGlobalOnly, Metric: "arena_picks", Thresholds: [5]float64{1, 5, 20, 60, 150}, Unit: "count"},
	{ID: "im_bridge_envoy", Category: CatCollaboration, Scope: ScopeAgentGlobal, Metric: "im_interactions", Thresholds: [5]float64{5, 30, 150, 600, 2000}, Unit: "count"},
	{ID: "mcp_integrator", Category: CatCollaboration, Scope: ScopeAgentGlobal, Metric: "mcp_calls", Thresholds: [5]float64{10, 60, 250, 1000, 4000}, Unit: "count"},
	{ID: "skill_collector", Category: CatCollaboration, Scope: ScopeAgentGlobal, Metric: "skills_unique", Thresholds: [5]float64{2, 5, 12, 25, 50}, Unit: "count"},

	// ---- 7. Multimodal, Browser & Craft (7) ----
	{ID: "browser_navigator", Category: CatCraft, Scope: ScopeAgentGlobal, Metric: "browser_calls", Thresholds: [5]float64{5, 30, 150, 600, 2000}, Unit: "count"},
	{ID: "desktop_operator", Category: CatCraft, Scope: ScopeAgentGlobal, Metric: "computer_calls", Thresholds: [5]float64{5, 25, 100, 400, 1500}, Unit: "count"},
	{ID: "artifact_artisan", Category: CatCraft, Scope: ScopeAgentGlobal, Metric: "artifacts_created", Thresholds: [5]float64{1, 10, 40, 120, 350}, Unit: "count"},
	{ID: "media_alchemist", Category: CatCraft, Scope: ScopeAgentGlobal, Metric: "media_generated", Thresholds: [5]float64{1, 10, 40, 150, 500}, Unit: "count"},
	{ID: "doc_architect", Category: CatCraft, Scope: ScopeAgentGlobal, Metric: "docs_and_attachments", Thresholds: [5]float64{3, 20, 80, 250, 800}, Unit: "count"},
	{ID: "reaction_curator", Category: CatCraft, Scope: ScopeGlobalOnly, Metric: "reactions_and_pins", Thresholds: [5]float64{3, 15, 60, 200, 600}, Unit: "count"},
	{ID: "multi_device_nomad", Category: CatCraft, Scope: ScopeGlobalOnly, Metric: "remote_active_days", Thresholds: [5]float64{1, 7, 30, 90, 240}, Unit: "days"},

	// ---- 8. Habits, Economy & Secret Easter Eggs (11) ----
	{ID: "streak_flame", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "best_streak_days", Thresholds: [5]float64{3, 7, 21, 60, 180}, Unit: "days", LegacyAlias: "streak-7"},
	{ID: "clean_approval_streak", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "clean_approval_weeks", Thresholds: [5]float64{1, 3, 8, 20, 52}, Unit: "weeks", LegacyAlias: "clean-week"},
	{ID: "frugal_local_hero", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "saved_usd", Thresholds: [5]float64{1, 10, 50, 200, 1000}, Unit: "usd"},
	{ID: "model_polyglot", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "models_unique", Thresholds: [5]float64{2, 5, 10, 20, 35}, Unit: "count"},
	{ID: "deep_diver", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "longest_session_turns", Thresholds: [5]float64{15, 40, 100, 250, 500}, Unit: "count"},
	{ID: "daily_sprint", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "best_day_turns", Thresholds: [5]float64{10, 25, 60, 150, 300}, Unit: "count"},
	{ID: "night_owl", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "night_turns", Thresholds: [5]float64{3, 15, 60, 200, 600}, Unit: "count", Hidden: true},
	{ID: "early_bird", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "dawn_turns", Thresholds: [5]float64{3, 15, 60, 200, 600}, Unit: "count", Hidden: true},
	{ID: "weekend_hacker", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "weekend_turns", Thresholds: [5]float64{5, 25, 100, 300, 800}, Unit: "count", Hidden: true},
	{ID: "phoenix_failover", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "failover_recoveries", Thresholds: [5]float64{1, 5, 15, 40, 100}, Unit: "count", Hidden: true},
	{ID: "zero_error_combo", Category: CatLegacy, Scope: ScopeAgentGlobal, Metric: "best_tool_combo", Thresholds: [5]float64{15, 50, 150, 400, 1000}, Unit: "count", Hidden: true},
}

var (
	catalogByID    map[string]BadgeDef
	metricToBadges map[string][]BadgeDef
	legacyToNew    map[string]string
)

func init() {
	catalogByID = make(map[string]BadgeDef, len(Catalog))
	metricToBadges = make(map[string][]BadgeDef, len(Catalog))
	legacyToNew = make(map[string]string, 8)
	for _, d := range Catalog {
		catalogByID[d.ID] = d
		metricToBadges[d.Metric] = append(metricToBadges[d.Metric], d)
		if d.LegacyAlias != "" {
			legacyToNew[d.LegacyAlias] = d.ID
		}
	}
}

// LookupBadge returns a badge definition by canonical ID or legacy apf alias.
func LookupBadge(id string) (BadgeDef, bool) {
	if d, ok := catalogByID[id]; ok {
		return d, true
	}
	if mapped, ok := legacyToNew[id]; ok {
		return catalogByID[mapped], true
	}
	return BadgeDef{}, false
}
