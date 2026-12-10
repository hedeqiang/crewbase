// Package achievements implements Crewbase's 5-tier upgradeable achievement
// and badge system: 120 distinct badges across 10 categories, 16 constellation
// sets, weekly bounties, equippable titles, 20 commander ranks, dual global +
// per-agent tracking, SQLite persistence, and live SSE unlocks.
package achievements

// Category groups related badges in the Achievements Hall.
type Category string

const (
	CatCore          Category = "core"
	CatEngineering   Category = "engineering"
	CatGit           Category = "git"
	CatPlanning      Category = "planning"
	CatKnowledge     Category = "knowledge"
	CatAutomation    Category = "automation"
	CatCollaboration Category = "collaboration"
	CatCraft         Category = "craft"
	CatLegacy        Category = "legacy"
	CatSecret        Category = "secret"
)

// AllCategories lists categories in display order.
var AllCategories = []Category{
	CatCore,
	CatEngineering,
	CatGit,
	CatPlanning,
	CatKnowledge,
	CatAutomation,
	CatCollaboration,
	CatCraft,
	CatLegacy,
	CatSecret,
}

// ScopeKind defines whether a badge tracks per-agent + global or global only.
type ScopeKind string

const (
	ScopeAgentGlobal ScopeKind = "agent+global"
	ScopeGlobalOnly  ScopeKind = "global"
)

// Rarity is a static difficulty grade shown on each badge.
type Rarity string

const (
	Common    Rarity = "common"
	Rare      Rarity = "rare"
	Epic      Rarity = "epic"
	Legendary Rarity = "legendary"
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

// Ranks defines the 20-step Commander Rank progression curve.
var Ranks = []RankDef{
	{1, 0}, {2, 40}, {3, 130}, {4, 300}, {5, 560},
	{6, 950}, {7, 1500}, {8, 2250}, {9, 3200}, {10, 4400},
	{11, 5900}, {12, 7700}, {13, 9900}, {14, 12500}, {15, 15600},
	{16, 19300}, {17, 23700}, {18, 28800}, {19, 34800}, {20, 42000},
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
		MaxXP:      len(Catalog)*CumTierXP(MaxTier) + len(Sets)*SetXP[MaxTier],
	}
}

// BadgeDef is the declarative specification of one upgradeable badge.
type BadgeDef struct {
	ID          string           `json:"id"`
	Category    Category         `json:"category"`
	Scope       ScopeKind        `json:"scope"`
	Metric      string           `json:"metric"`
	Thresholds  [MaxTier]float64 `json:"thresholds"`
	Unit        string           `json:"unit"` // count | tokens | usd | days | weeks | kinds | hours
	Rarity      Rarity           `json:"rarity"`
	Hidden      bool             `json:"hidden,omitempty"`
	LegacyAlias string           `json:"legacyAlias,omitempty"`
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

type th = [MaxTier]float64

const (
	ag = ScopeAgentGlobal
	gl = ScopeGlobalOnly
)

// Catalog holds all 120 distinct, genuinely trackable Crewbase achievements
// (10 categories × 12 badges, 600 upgradeable tier steps).
var Catalog = []BadgeDef{
	// ---- 1. Core conversation (12) ----
	{ID: "dialogue_marathon", Category: CatCore, Scope: ag, Metric: "turns_completed", Thresholds: th{25, 100, 500, 2000, 10000}, Unit: "count", Rarity: Common, LegacyAlias: "turns-50"},
	{ID: "token_voyager", Category: CatCore, Scope: ag, Metric: "tokens_total", Thresholds: th{500000, 5000000, 25000000, 100000000, 500000000}, Unit: "tokens", Rarity: Rare},
	{ID: "tool_virtuoso", Category: CatCore, Scope: ag, Metric: "tool_success", Thresholds: th{50, 250, 1000, 5000, 20000}, Unit: "count", Rarity: Common, LegacyAlias: "tools-100"},
	{ID: "polymath_agent", Category: CatCore, Scope: ag, Metric: "work_kinds_unique", Thresholds: th{2, 4, 6, 8, 10}, Unit: "kinds", Rarity: Epic, LegacyAlias: "versatile"},
	{ID: "context_compressor", Category: CatCore, Scope: ag, Metric: "compactions", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "branch_explorer", Category: CatCore, Scope: gl, Metric: "session_forks", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Rare},
	{ID: "slash_commander", Category: CatCore, Scope: ag, Metric: "slash_uses", Thresholds: th{5, 25, 100, 300, 1000}, Unit: "count", Rarity: Common},
	{ID: "session_starter", Category: CatCore, Scope: ag, Metric: "sessions_started", Thresholds: th{3, 20, 80, 250, 800}, Unit: "count", Rarity: Common},
	{ID: "wordsmith", Category: CatCore, Scope: ag, Metric: "output_tokens", Thresholds: th{50000, 500000, 2500000, 10000000, 50000000}, Unit: "tokens", Rarity: Rare},
	{ID: "cache_whisperer", Category: CatCore, Scope: ag, Metric: "cache_read_tokens", Thresholds: th{100000, 1000000, 10000000, 50000000, 250000000}, Unit: "tokens", Rarity: Epic},
	{ID: "thread_weaver", Category: CatCore, Scope: ag, Metric: "replies_quoted", Thresholds: th{3, 15, 60, 200, 600}, Unit: "count", Rarity: Common},
	{ID: "toolbox_explorer", Category: CatCore, Scope: ag, Metric: "tools_unique", Thresholds: th{5, 12, 20, 30, 45}, Unit: "kinds", Rarity: Epic},

	// ---- 2. Code & terminal (12) ----
	{ID: "code_sculptor", Category: CatEngineering, Scope: ag, Metric: "code_edits", Thresholds: th{10, 80, 300, 1200, 5000}, Unit: "count", Rarity: Common},
	{ID: "code_detective", Category: CatEngineering, Scope: ag, Metric: "code_searches", Thresholds: th{30, 200, 1000, 4000, 15000}, Unit: "count", Rarity: Common},
	{ID: "shell_smith", Category: CatEngineering, Scope: ag, Metric: "shell_runs", Thresholds: th{20, 150, 600, 2500, 10000}, Unit: "count", Rarity: Common},
	{ID: "pty_pilot", Category: CatEngineering, Scope: ag, Metric: "pty_sessions", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "file_founder", Category: CatEngineering, Scope: ag, Metric: "files_written", Thresholds: th{5, 40, 150, 600, 2000}, Unit: "count", Rarity: Common},
	{ID: "tidy_janitor", Category: CatEngineering, Scope: ag, Metric: "files_deleted", Thresholds: th{1, 10, 40, 120, 400}, Unit: "count", Rarity: Rare},
	{ID: "cartographer", Category: CatEngineering, Scope: ag, Metric: "dir_listings", Thresholds: th{10, 60, 250, 1000, 4000}, Unit: "count", Rarity: Common},
	{ID: "job_wrangler", Category: CatEngineering, Scope: ag, Metric: "job_ops", Thresholds: th{3, 20, 80, 300, 1000}, Unit: "count", Rarity: Rare},
	{ID: "ocr_reader", Category: CatEngineering, Scope: ag, Metric: "ocr_reads", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "bounce_back", Category: CatEngineering, Scope: ag, Metric: "error_recoveries", Thresholds: th{3, 20, 80, 300, 1000}, Unit: "count", Rarity: Rare},
	{ID: "refactor_storm", Category: CatEngineering, Scope: ag, Metric: "session_edits_best", Thresholds: th{10, 30, 80, 200, 500}, Unit: "count", Rarity: Epic},
	{ID: "language_polyglot", Category: CatEngineering, Scope: ag, Metric: "file_exts_unique", Thresholds: th{2, 4, 7, 10, 15}, Unit: "kinds", Rarity: Epic},

	// ---- 3. Git & review (12) ----
	{ID: "git_committer", Category: CatGit, Scope: ag, Metric: "git_commits", Thresholds: th{5, 25, 100, 350, 1000}, Unit: "count", Rarity: Common},
	{ID: "git_pr_merger", Category: CatGit, Scope: ag, Metric: "git_prs", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare, LegacyAlias: "first-pr"},
	{ID: "worktree_architect", Category: CatGit, Scope: ag, Metric: "git_worktrees", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Rare},
	{ID: "launch_control", Category: CatGit, Scope: ag, Metric: "git_pushes", Thresholds: th{1, 10, 50, 200, 600}, Unit: "count", Rarity: Common},
	{ID: "diff_whisperer", Category: CatGit, Scope: ag, Metric: "git_inspections", Thresholds: th{10, 60, 250, 1000, 4000}, Unit: "count", Rarity: Common},
	{ID: "peacemaker", Category: CatGit, Scope: ag, Metric: "git_conflicts", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Epic},
	{ID: "critics_eye", Category: CatGit, Scope: ag, Metric: "git_reviews", Thresholds: th{1, 10, 40, 120, 400}, Unit: "count", Rarity: Rare},
	{ID: "pr_scout", Category: CatGit, Scope: ag, Metric: "git_pr_views", Thresholds: th{3, 20, 80, 250, 800}, Unit: "count", Rarity: Common},
	{ID: "hunk_surgeon", Category: CatGit, Scope: ag, Metric: "git_hunks", Thresholds: th{1, 10, 40, 150, 500}, Unit: "count", Rarity: Rare},
	{ID: "lock_keeper", Category: CatGit, Scope: ag, Metric: "git_locks", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "green_squares", Category: CatGit, Scope: ag, Metric: "commit_streak_days", Thresholds: th{2, 5, 10, 20, 45}, Unit: "days", Rarity: Epic},
	{ID: "merge_captain", Category: CatGit, Scope: ag, Metric: "git_merges", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},

	// ---- 4. Planning & goals (12) ----
	{ID: "plan_strategist", Category: CatPlanning, Scope: ag, Metric: "plans_approved", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Common},
	{ID: "goal_finisher", Category: CatPlanning, Scope: ag, Metric: "goals_completed", Thresholds: th{1, 5, 15, 45, 120}, Unit: "count", Rarity: Rare},
	{ID: "checkpoint_keeper", Category: CatPlanning, Scope: ag, Metric: "goal_checkpoints", Thresholds: th{3, 15, 50, 150, 400}, Unit: "count", Rarity: Common},
	{ID: "taskboard_cleared", Category: CatPlanning, Scope: ag, Metric: "tasks_completed", Thresholds: th{5, 25, 100, 350, 1000}, Unit: "count", Rarity: Common},
	{ID: "precision_planner", Category: CatPlanning, Scope: ag, Metric: "tasks_planned", Thresholds: th{5, 30, 120, 400, 1200}, Unit: "count", Rarity: Common},
	{ID: "clarification_pro", Category: CatPlanning, Scope: ag, Metric: "clarifications", Thresholds: th{3, 15, 50, 150, 400}, Unit: "count", Rarity: Common},
	{ID: "rewind_master", Category: CatPlanning, Scope: ag, Metric: "rewinds", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "north_star", Category: CatPlanning, Scope: ag, Metric: "goals_set", Thresholds: th{1, 5, 15, 45, 120}, Unit: "count", Rarity: Common},
	{ID: "honest_signal", Category: CatPlanning, Scope: ag, Metric: "goals_blocked", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Rare},
	{ID: "promise_keeper", Category: CatPlanning, Scope: ag, Metric: "followups_set", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Rare},
	{ID: "gear_shifter", Category: CatPlanning, Scope: ag, Metric: "mode_changes", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Common},
	{ID: "line_up", Category: CatPlanning, Scope: ag, Metric: "inputs_queued", Thresholds: th{3, 20, 80, 250, 800}, Unit: "count", Rarity: Common},

	// ---- 5. Knowledge, memory & research (12) ----
	{ID: "memory_keeper", Category: CatKnowledge, Scope: ag, Metric: "memories_added", Thresholds: th{1, 15, 60, 200, 600}, Unit: "count", Rarity: Common, LegacyAlias: "first-memory"},
	{ID: "memory_recaller", Category: CatKnowledge, Scope: ag, Metric: "memory_recalls", Thresholds: th{5, 30, 150, 500, 1500}, Unit: "count", Rarity: Common},
	{ID: "team_chronicler", Category: CatKnowledge, Scope: ag, Metric: "team_memories_added", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Rare},
	{ID: "library_curator", Category: CatKnowledge, Scope: ag, Metric: "library_saved", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Rare},
	{ID: "library_scholar", Category: CatKnowledge, Scope: ag, Metric: "library_reads", Thresholds: th{5, 30, 120, 400, 1200}, Unit: "count", Rarity: Common},
	{ID: "working_note_scribe", Category: CatKnowledge, Scope: ag, Metric: "working_notes", Thresholds: th{5, 30, 120, 400, 1200}, Unit: "count", Rarity: Common},
	{ID: "memory_gardener", Category: CatKnowledge, Scope: gl, Metric: "memory_curations", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Epic},
	{ID: "web_scout", Category: CatKnowledge, Scope: ag, Metric: "web_searches", Thresholds: th{5, 30, 150, 600, 2000}, Unit: "count", Rarity: Common},
	{ID: "web_reader", Category: CatKnowledge, Scope: ag, Metric: "web_fetches", Thresholds: th{5, 30, 150, 600, 2000}, Unit: "count", Rarity: Common},
	{ID: "wiki_diver", Category: CatKnowledge, Scope: ag, Metric: "wiki_queries", Thresholds: th{1, 10, 40, 150, 500}, Unit: "count", Rarity: Rare},
	{ID: "tool_scout", Category: CatKnowledge, Scope: ag, Metric: "tool_searches", Thresholds: th{1, 10, 40, 150, 500}, Unit: "count", Rarity: Rare},
	{ID: "rabbit_hole", Category: CatKnowledge, Scope: ag, Metric: "session_research_best", Thresholds: th{5, 15, 40, 100, 250}, Unit: "count", Rarity: Epic},

	// ---- 6. Automation & autonomy (12) ----
	{ID: "routine_runner", Category: CatAutomation, Scope: ag, Metric: "routine_runs", Thresholds: th{1, 10, 50, 200, 800}, Unit: "count", Rarity: Common},
	{ID: "workflow_conductor", Category: CatAutomation, Scope: gl, Metric: "workflow_runs", Thresholds: th{1, 5, 25, 100, 350}, Unit: "count", Rarity: Rare},
	{ID: "cron_clockmaker", Category: CatAutomation, Scope: gl, Metric: "schedule_triggers", Thresholds: th{3, 20, 100, 400, 1500}, Unit: "count", Rarity: Rare},
	{ID: "hook_guardian", Category: CatAutomation, Scope: gl, Metric: "hook_executions", Thresholds: th{5, 30, 150, 600, 2000}, Unit: "count", Rarity: Rare},
	{ID: "heartbeat_watcher", Category: CatAutomation, Scope: ag, Metric: "heartbeat_runs", Thresholds: th{3, 20, 80, 300, 1000}, Unit: "count", Rarity: Common},
	{ID: "webhook_weaver", Category: CatAutomation, Scope: gl, Metric: "webhook_deliveries", Thresholds: th{1, 10, 50, 200, 800}, Unit: "count", Rarity: Rare},
	{ID: "zero_intervention_ops", Category: CatAutomation, Scope: gl, Metric: "autonomy_best_streak", Thresholds: th{5, 20, 60, 180, 500}, Unit: "count", Rarity: Legendary},
	{ID: "all_quiet", Category: CatAutomation, Scope: ag, Metric: "routine_quiet_runs", Thresholds: th{3, 20, 80, 300, 1000}, Unit: "count", Rarity: Common},
	{ID: "watchful_eye", Category: CatAutomation, Scope: ag, Metric: "routine_alerts", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "second_wind", Category: CatAutomation, Scope: gl, Metric: "workflow_reruns", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Rare},
	{ID: "orchestra", Category: CatAutomation, Scope: gl, Metric: "workflows_unique", Thresholds: th{1, 3, 6, 10, 20}, Unit: "kinds", Rarity: Epic},
	{ID: "clockwork_menagerie", Category: CatAutomation, Scope: gl, Metric: "routines_unique", Thresholds: th{1, 3, 6, 10, 20}, Unit: "kinds", Rarity: Epic},

	// ---- 7. Crew & connectors (12) ----
	{ID: "crew_builder", Category: CatCollaboration, Scope: gl, Metric: "active_agents_unique", Thresholds: th{2, 4, 8, 15, 30}, Unit: "count", Rarity: Rare},
	{ID: "subagent_delegator", Category: CatCollaboration, Scope: ag, Metric: "subagent_delegations", Thresholds: th{1, 10, 40, 150, 500}, Unit: "count", Rarity: Rare},
	{ID: "channel_maestro", Category: CatCollaboration, Scope: ag, Metric: "channel_actions", Thresholds: th{5, 25, 100, 350, 1000}, Unit: "count", Rarity: Common},
	{ID: "arena_gladiator", Category: CatCollaboration, Scope: gl, Metric: "arena_picks", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "im_bridge_envoy", Category: CatCollaboration, Scope: ag, Metric: "im_interactions", Thresholds: th{5, 30, 150, 600, 2000}, Unit: "count", Rarity: Rare},
	{ID: "mcp_integrator", Category: CatCollaboration, Scope: ag, Metric: "mcp_calls", Thresholds: th{10, 60, 250, 1000, 4000}, Unit: "count", Rarity: Common},
	{ID: "skill_collector", Category: CatCollaboration, Scope: ag, Metric: "skills_unique", Thresholds: th{2, 5, 12, 25, 50}, Unit: "kinds", Rarity: Epic},
	{ID: "connector_collector", Category: CatCollaboration, Scope: ag, Metric: "mcp_servers_unique", Thresholds: th{1, 3, 6, 10, 16}, Unit: "kinds", Rarity: Epic},
	{ID: "town_crier", Category: CatCollaboration, Scope: gl, Metric: "multi_mentions", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Rare},
	{ID: "arena_host", Category: CatCollaboration, Scope: gl, Metric: "arenas_started", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Rare},
	{ID: "keymaster", Category: CatCollaboration, Scope: ag, Metric: "secrets_requested", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Rare},
	{ID: "full_house", Category: CatCollaboration, Scope: gl, Metric: "day_agents_best", Thresholds: th{2, 3, 5, 8, 12}, Unit: "count", Rarity: Legendary},

	// ---- 8. Craft, browser & media (12) ----
	{ID: "browser_navigator", Category: CatCraft, Scope: ag, Metric: "browser_calls", Thresholds: th{5, 30, 150, 600, 2000}, Unit: "count", Rarity: Common},
	{ID: "desktop_operator", Category: CatCraft, Scope: ag, Metric: "computer_calls", Thresholds: th{5, 25, 100, 400, 1500}, Unit: "count", Rarity: Rare},
	{ID: "artifact_artisan", Category: CatCraft, Scope: ag, Metric: "artifacts_created", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Common},
	{ID: "media_alchemist", Category: CatCraft, Scope: ag, Metric: "media_generated", Thresholds: th{1, 10, 40, 150, 500}, Unit: "count", Rarity: Rare},
	{ID: "doc_architect", Category: CatCraft, Scope: ag, Metric: "docs_and_attachments", Thresholds: th{3, 20, 80, 250, 800}, Unit: "count", Rarity: Common},
	{ID: "reaction_curator", Category: CatCraft, Scope: gl, Metric: "reactions_and_pins", Thresholds: th{3, 15, 60, 200, 600}, Unit: "count", Rarity: Common},
	{ID: "multi_device_nomad", Category: CatCraft, Scope: gl, Metric: "remote_active_days", Thresholds: th{1, 7, 30, 90, 240}, Unit: "days", Rarity: Epic},
	{ID: "film_director", Category: CatCraft, Scope: ag, Metric: "videos_generated", Thresholds: th{1, 5, 20, 60, 150}, Unit: "count", Rarity: Epic},
	{ID: "show_dont_tell", Category: CatCraft, Scope: ag, Metric: "images_shared", Thresholds: th{1, 10, 40, 150, 500}, Unit: "count", Rarity: Common},
	{ID: "co_pilot", Category: CatCraft, Scope: ag, Metric: "browser_takeovers", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Rare},
	{ID: "hall_of_fame", Category: CatCraft, Scope: gl, Metric: "pins", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Rare},
	{ID: "grand_opus", Category: CatCraft, Scope: ag, Metric: "long_replies", Thresholds: th{1, 10, 50, 200, 600}, Unit: "count", Rarity: Rare},

	// ---- 9. Habits & economy (12) ----
	{ID: "streak_flame", Category: CatLegacy, Scope: ag, Metric: "best_streak_days", Thresholds: th{3, 7, 21, 60, 180}, Unit: "days", Rarity: Epic, LegacyAlias: "streak-7"},
	{ID: "clean_approval_streak", Category: CatLegacy, Scope: ag, Metric: "clean_approval_weeks", Thresholds: th{1, 3, 8, 20, 52}, Unit: "weeks", Rarity: Epic, LegacyAlias: "clean-week"},
	{ID: "frugal_local_hero", Category: CatLegacy, Scope: ag, Metric: "saved_usd", Thresholds: th{1, 10, 50, 200, 1000}, Unit: "usd", Rarity: Rare},
	{ID: "model_polyglot", Category: CatLegacy, Scope: ag, Metric: "models_unique", Thresholds: th{2, 5, 10, 20, 35}, Unit: "kinds", Rarity: Rare},
	{ID: "deep_diver", Category: CatLegacy, Scope: ag, Metric: "longest_session_turns", Thresholds: th{15, 40, 100, 250, 500}, Unit: "count", Rarity: Rare},
	{ID: "daily_sprint", Category: CatLegacy, Scope: ag, Metric: "best_day_turns", Thresholds: th{10, 25, 60, 150, 300}, Unit: "count", Rarity: Rare},
	{ID: "old_hand", Category: CatLegacy, Scope: ag, Metric: "active_days_total", Thresholds: th{3, 14, 45, 120, 300}, Unit: "days", Rarity: Common},
	{ID: "around_the_clock", Category: CatLegacy, Scope: ag, Metric: "hours_unique", Thresholds: th{4, 8, 12, 18, 24}, Unit: "kinds", Rarity: Legendary},
	{ID: "globetrotter", Category: CatLegacy, Scope: ag, Metric: "providers_unique", Thresholds: th{2, 3, 5, 7, 10}, Unit: "kinds", Rarity: Epic},
	{ID: "gatekeeper", Category: CatLegacy, Scope: ag, Metric: "approvals_decided", Thresholds: th{5, 30, 120, 400, 1200}, Unit: "count", Rarity: Common},
	{ID: "seasoned", Category: CatLegacy, Scope: ag, Metric: "best_streak_weeks", Thresholds: th{2, 4, 8, 16, 40}, Unit: "weeks", Rarity: Epic},
	{ID: "bounty_hunter", Category: CatLegacy, Scope: gl, Metric: "quests_claimed", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Epic},

	// ---- 10. Secrets & easter eggs (12) ----
	{ID: "night_owl", Category: CatSecret, Scope: ag, Metric: "night_turns", Thresholds: th{3, 15, 60, 200, 600}, Unit: "count", Rarity: Epic, Hidden: true},
	{ID: "early_bird", Category: CatSecret, Scope: ag, Metric: "dawn_turns", Thresholds: th{3, 15, 60, 200, 600}, Unit: "count", Rarity: Epic, Hidden: true},
	{ID: "weekend_hacker", Category: CatSecret, Scope: ag, Metric: "weekend_turns", Thresholds: th{5, 25, 100, 300, 800}, Unit: "count", Rarity: Rare, Hidden: true},
	{ID: "phoenix_failover", Category: CatSecret, Scope: ag, Metric: "failover_recoveries", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Legendary, Hidden: true},
	{ID: "zero_error_combo", Category: CatSecret, Scope: ag, Metric: "best_tool_combo", Thresholds: th{15, 50, 150, 400, 1000}, Unit: "count", Rarity: Legendary, Hidden: true},
	{ID: "friday_daredevil", Category: CatSecret, Scope: ag, Metric: "friday_pushes", Thresholds: th{1, 3, 8, 20, 50}, Unit: "count", Rarity: Epic, Hidden: true},
	{ID: "festival_spirit", Category: CatSecret, Scope: ag, Metric: "festival_days", Thresholds: th{1, 2, 3, 5, 8}, Unit: "days", Rarity: Legendary, Hidden: true},
	{ID: "good_manners", Category: CatSecret, Scope: ag, Metric: "thanks_given", Thresholds: th{3, 15, 60, 200, 600}, Unit: "count", Rarity: Rare, Hidden: true},
	{ID: "mirror_hour", Category: CatSecret, Scope: ag, Metric: "mirror_turns", Thresholds: th{1, 3, 8, 20, 50}, Unit: "count", Rarity: Legendary, Hidden: true},
	{ID: "iron_session", Category: CatSecret, Scope: ag, Metric: "session_span_hours", Thresholds: th{2, 4, 8, 12, 24}, Unit: "hours", Rarity: Epic, Hidden: true},
	{ID: "caps_lock_fury", Category: CatSecret, Scope: ag, Metric: "caps_messages", Thresholds: th{1, 5, 15, 40, 100}, Unit: "count", Rarity: Rare, Hidden: true},
	{ID: "the_essayist", Category: CatSecret, Scope: ag, Metric: "essay_messages", Thresholds: th{1, 10, 40, 120, 350}, Unit: "count", Rarity: Epic, Hidden: true},
}

// SetXP is the cumulative bonus XP a constellation grants at level 0..5.
var SetXP = [MaxTier + 1]int{0, 50, 120, 250, 500, 1000}

// SetDef is a constellation: a themed group of badges. Its level is the
// lowest tier among its members, so it climbs Lv.1..Lv.5 with them.
type SetDef struct {
	ID      string   `json:"id"`
	Members []string `json:"members"`
}

// Sets lists the 16 constellations in display order.
var Sets = []SetDef{
	{ID: "full_stack", Members: []string{"code_sculptor", "shell_smith", "code_detective", "file_founder", "git_committer"}},
	{ID: "ship_it", Members: []string{"git_pr_merger", "launch_control", "critics_eye", "merge_captain", "green_squares"}},
	{ID: "grand_architect", Members: []string{"plan_strategist", "precision_planner", "north_star", "goal_finisher", "checkpoint_keeper"}},
	{ID: "grand_library", Members: []string{"library_curator", "library_scholar", "memory_keeper", "team_chronicler", "working_note_scribe"}},
	{ID: "field_researcher", Members: []string{"web_scout", "web_reader", "wiki_diver", "tool_scout", "rabbit_hole"}},
	{ID: "autopilot", Members: []string{"routine_runner", "workflow_conductor", "cron_clockmaker", "heartbeat_watcher", "zero_intervention_ops"}},
	{ID: "fleet_admiral", Members: []string{"crew_builder", "subagent_delegator", "channel_maestro", "town_crier", "full_house"}},
	{ID: "switchboard", Members: []string{"mcp_integrator", "connector_collector", "skill_collector", "im_bridge_envoy", "webhook_weaver"}},
	{ID: "atelier", Members: []string{"artifact_artisan", "media_alchemist", "film_director", "show_dont_tell", "grand_opus"}},
	{ID: "connoisseur", Members: []string{"model_polyglot", "globetrotter", "arena_gladiator", "arena_host", "token_voyager"}},
	{ID: "iron_will", Members: []string{"streak_flame", "old_hand", "seasoned", "daily_sprint", "deep_diver"}},
	{ID: "remote_hands", Members: []string{"browser_navigator", "desktop_operator", "co_pilot", "pty_pilot", "job_wrangler"}},
	{ID: "guardian", Members: []string{"clean_approval_streak", "gatekeeper", "hook_guardian", "keymaster", "clarification_pro"}},
	{ID: "time_lord", Members: []string{"rewind_master", "branch_explorer", "context_compressor", "session_starter", "cache_whisperer"}},
	{ID: "night_shift", Members: []string{"night_owl", "early_bird", "weekend_hacker", "around_the_clock", "mirror_hour"}},
	{ID: "trickster", Members: []string{"friday_daredevil", "festival_spirit", "good_manners", "caps_lock_fury", "the_essayist"}},
}

var (
	catalogByID    map[string]BadgeDef
	metricToBadges map[string][]BadgeDef
	legacyToNew    map[string]string
	badgeToSets    map[string][]string
	setByID        map[string]SetDef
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
	badgeToSets = map[string][]string{}
	setByID = make(map[string]SetDef, len(Sets))
	for _, s := range Sets {
		setByID[s.ID] = s
		for _, m := range s.Members {
			badgeToSets[m] = append(badgeToSets[m], s.ID)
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
