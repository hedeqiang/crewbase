package achievements

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- Constellations (badge sets) ----

// SetView is one constellation's state in a scope.
type SetView struct {
	ID      string   `json:"id"`
	Members []string `json:"members"`
	Level   int      `json:"level"` // lowest member tier, 0..5
	XP      int      `json:"xp"`
	// Lagging lists the members holding the set back (tier == Level), so the
	// UI can point at what to level next.
	Lagging []string `json:"lagging,omitempty"`
}

func (s *Service) tierLocked(scope, id string) int {
	if b := s.badges[scope][id]; b != nil {
		return b.tier
	}
	return 0
}

// setMembersFor drops members that cannot be earned in scope (global-only
// badges inside an agent scope).
func setMembersFor(scope string, set SetDef) []string {
	if scope == ScopeGlobal {
		return set.Members
	}
	out := make([]string, 0, len(set.Members))
	for _, m := range set.Members {
		if d, ok := catalogByID[m]; ok && d.Scope != ScopeGlobalOnly {
			out = append(out, m)
		}
	}
	return out
}

func (s *Service) setLevelLocked(scope string, set SetDef) int {
	members := setMembersFor(scope, set)
	if len(members) < 2 {
		return 0
	}
	lv := MaxTier
	for _, m := range members {
		if t := s.tierLocked(scope, m); t < lv {
			lv = t
		}
	}
	return lv
}

func (s *Service) setViewsLocked(scope string) []SetView {
	out := make([]SetView, 0, len(Sets))
	for _, set := range Sets {
		members := setMembersFor(scope, set)
		if len(members) < 2 {
			continue
		}
		lv := s.setLevelLocked(scope, set)
		v := SetView{ID: set.ID, Members: members, Level: lv, XP: SetXP[lv]}
		if lv < MaxTier {
			for _, m := range members {
				if s.tierLocked(scope, m) == lv {
					v.Lagging = append(v.Lagging, m)
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func setViewsFromTiers(tiers map[string]int) []SetView {
	out := make([]SetView, 0, len(Sets))
	for _, set := range Sets {
		members := setMembersFor("agent", set)
		if len(members) < 2 {
			continue
		}
		lv := MaxTier
		for _, m := range members {
			if t := tiers[m]; t < lv {
				lv = t
			}
		}
		v := SetView{ID: set.ID, Members: members, Level: lv, XP: SetXP[lv]}
		if lv < MaxTier {
			for _, m := range members {
				if tiers[m] == lv {
					v.Lagging = append(v.Lagging, m)
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func (s *Service) setXPLocked(scope string) int {
	total := 0
	for _, set := range Sets {
		total += SetXP[s.setLevelLocked(scope, set)]
	}
	return total
}

// ---- Weekly bounties ----

// QuestTemplate is one kind of weekly bounty. Target is per difficulty
// (easy, medium, hard); progress is the growth of a global counter since
// the week began.
type QuestTemplate struct {
	ID     string
	Metric string
	Target [3]float64
}

// QuestXP is the bonus XP for claiming an easy, medium and hard bounty.
var QuestXP = [3]int{60, 120, 240}

// QuestsPerWeek is the number of bounty slots (one per difficulty).
const QuestsPerWeek = 3

// RerollsPerWeek is how many bounties a person may swap each week.
const RerollsPerWeek = 1

// QuestPool lists every bounty template.
var QuestPool = []QuestTemplate{
	{"turns", "turns_completed", [3]float64{15, 50, 150}},
	{"tools", "tool_success", [3]float64{60, 250, 700}},
	{"edits", "code_edits", [3]float64{10, 40, 120}},
	{"shell", "shell_runs", [3]float64{10, 40, 120}},
	{"commits", "git_commits", [3]float64{2, 8, 20}},
	{"memory", "memories_added", [3]float64{2, 6, 15}},
	{"web", "web_searches", [3]float64{5, 20, 60}},
	{"tasks", "tasks_completed", [3]float64{3, 12, 30}},
	{"goals", "goals_completed", [3]float64{1, 2, 5}},
	{"delegate", "subagent_delegations", [3]float64{1, 5, 15}},
	{"library", "library_saved", [3]float64{1, 3, 8}},
	{"routines", "routine_runs", [3]float64{2, 8, 25}},
	{"days", "active_days_total", [3]float64{2, 4, 6}},
	{"browser", "browser_calls", [3]float64{10, 30, 90}},
	{"artifacts", "artifacts_created", [3]float64{1, 3, 8}},
	{"plans", "plans_approved", [3]float64{1, 3, 6}},
	{"clarify", "clarifications", [3]float64{2, 5, 12}},
	{"checkpoints", "goal_checkpoints", [3]float64{2, 6, 15}},
	{"reviews", "git_reviews", [3]float64{1, 3, 8}},
	{"sessions", "sessions_started", [3]float64{2, 6, 15}},
}

var questByID = func() map[string]QuestTemplate {
	m := make(map[string]QuestTemplate, len(QuestPool))
	for _, q := range QuestPool {
		m[q.ID] = q
	}
	return m
}()

type questSlot struct {
	Tpl      string  `json:"tpl"`
	Base     float64 `json:"base"`
	Claimed  bool    `json:"claimed,omitempty"`
	Notified bool    `json:"notified,omitempty"`
}

type questState struct {
	Week    string      `json:"week"`
	Slots   []questSlot `json:"slots"`
	Rerolls int         `json:"rerolls"`
}

// QuestView is one bounty as shown in the hall.
type QuestView struct {
	Slot       int     `json:"slot"`
	ID         string  `json:"id"`
	Metric     string  `json:"metric"`
	Difficulty int     `json:"difficulty"` // 0 easy · 1 medium · 2 hard
	Target     float64 `json:"target"`
	Progress   float64 `json:"progress"`
	Reward     int     `json:"reward"`
	Done       bool    `json:"done"`
	Claimed    bool    `json:"claimed"`
}

// QuestBoard is the week's bounty board.
type QuestBoard struct {
	Week        string      `json:"week"`
	EndsAt      string      `json:"endsAt"`
	RerollsLeft int         `json:"rerollsLeft"`
	Quests      []QuestView `json:"quests"`
	ClaimedXP   int         `json:"claimedXp"`
}

func isoWeek(t time.Time) string {
	yr, wk := t.In(time.Local).ISOWeek()
	return fmt.Sprintf("%04d-W%02d", yr, wk)
}

func weekEnd(t time.Time) time.Time {
	l := t.In(time.Local)
	wd := int(l.Weekday())
	if wd == 0 {
		wd = 7
	}
	day := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.Local)
	return day.AddDate(0, 0, 8-wd)
}

func hashPick(seed string, n int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return int(h.Sum32() % uint32(n))
}

func (s *Service) counterValueLocked(scope, key string) float64 {
	if c := s.counters[scope][key]; c != nil {
		return c.value
	}
	return 0
}

// questCandidatesLocked prefers bounties for features this workspace has
// used, so nobody is asked to open a pull request in a repo-less setup.
func (s *Service) questCandidatesLocked(exclude map[string]bool) []QuestTemplate {
	var used, all []QuestTemplate
	for _, q := range QuestPool {
		if exclude[q.ID] {
			continue
		}
		all = append(all, q)
		if s.counterValueLocked(ScopeGlobal, q.Metric) > 0 {
			used = append(used, q)
		}
	}
	if len(used) >= 1 {
		return used
	}
	return all
}

func (s *Service) loadQuestsLocked() questState {
	var st questState
	if raw := s.prefs["quests"]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &st)
	}
	return st
}

func (s *Service) saveQuestsLocked(st questState) {
	raw, _ := json.Marshal(st)
	s.prefs["quests"] = string(raw)
	s.dirtyPrefs["quests"] = true
}

// ensureQuestsLocked rolls the bounty board over when a new week starts.
func (s *Service) ensureQuestsLocked(now time.Time) questState {
	st := s.loadQuestsLocked()
	week := isoWeek(now)
	if st.Week == week && len(st.Slots) == QuestsPerWeek {
		return st
	}
	st = questState{Week: week}
	taken := map[string]bool{}
	for i := 0; i < QuestsPerWeek; i++ {
		cands := s.questCandidatesLocked(taken)
		if len(cands) == 0 {
			break
		}
		q := cands[hashPick(week+"#"+strconv.Itoa(i), len(cands))]
		taken[q.ID] = true
		st.Slots = append(st.Slots, questSlot{Tpl: q.ID, Base: s.counterValueLocked(ScopeGlobal, q.Metric)})
	}
	s.saveQuestsLocked(st)
	return st
}

func (s *Service) questViewLocked(i int, slot questSlot) (QuestView, bool) {
	q, ok := questByID[slot.Tpl]
	if !ok || i >= 3 {
		return QuestView{}, false
	}
	target := q.Target[i]
	prog := s.counterValueLocked(ScopeGlobal, q.Metric) - slot.Base
	if prog < 0 {
		prog = 0
	}
	if prog > target {
		prog = target
	}
	return QuestView{
		Slot:       i,
		ID:         q.ID,
		Metric:     q.Metric,
		Difficulty: i,
		Target:     target,
		Progress:   prog,
		Reward:     QuestXP[i],
		Done:       prog >= target,
		Claimed:    slot.Claimed,
	}, true
}

func (s *Service) questXPLocked() int {
	n, _ := strconv.Atoi(s.prefs["quest_xp"])
	return n
}

func (s *Service) questBoardLocked() QuestBoard {
	now := s.now()
	st := s.ensureQuestsLocked(now)
	board := QuestBoard{
		Week:        st.Week,
		EndsAt:      weekEnd(now).UTC().Format(time.RFC3339),
		RerollsLeft: max(0, RerollsPerWeek-st.Rerolls),
		Quests:      []QuestView{},
		ClaimedXP:   s.questXPLocked(),
	}
	for i, slot := range st.Slots {
		if v, ok := s.questViewLocked(i, slot); ok {
			board.Quests = append(board.Quests, v)
		}
	}
	return board
}

// checkQuestsLocked announces bounties that just became claimable.
func (s *Service) checkQuestsLocked(silent bool) []UnlockEvent {
	st := s.ensureQuestsLocked(s.now())
	var out []UnlockEvent
	changed := false
	for i, slot := range st.Slots {
		v, ok := s.questViewLocked(i, slot)
		if !ok || !v.Done || slot.Notified {
			continue
		}
		st.Slots[i].Notified = true
		changed = true
		if silent {
			continue
		}
		out = append(out, UnlockEvent{
			Kind:    KindQuest,
			Scope:   ScopeGlobal,
			QuestID: v.ID,
			Goal:    v.Target,
			NewTier: i + 1,
			XPDelta: v.Reward,
			TotalXP: s.totalXPLocked(ScopeGlobal),
			At:      nowISO(s.now()),
		})
	}
	if changed {
		s.saveQuestsLocked(st)
	}
	return out
}

// ErrQuest explains why a bounty action was refused.
type ErrQuest string

func (e ErrQuest) Error() string { return string(e) }

// ClaimQuest turns a finished bounty into XP.
func (s *Service) ClaimQuest(slot int) (QuestBoard, []UnlockEvent, error) {
	s.mu.Lock()
	st := s.ensureQuestsLocked(s.now())
	if slot < 0 || slot >= len(st.Slots) {
		s.mu.Unlock()
		return QuestBoard{}, nil, ErrQuest("no such bounty")
	}
	v, ok := s.questViewLocked(slot, st.Slots[slot])
	switch {
	case !ok:
		s.mu.Unlock()
		return QuestBoard{}, nil, ErrQuest("no such bounty")
	case v.Claimed:
		s.mu.Unlock()
		return QuestBoard{}, nil, ErrQuest("already claimed")
	case !v.Done:
		s.mu.Unlock()
		return QuestBoard{}, nil, ErrQuest("not finished yet")
	}
	prevRank := RankForXP(s.totalXPLocked(ScopeGlobal)).Level
	st.Slots[slot].Claimed = true
	st.Slots[slot].Notified = true
	s.saveQuestsLocked(st)
	s.prefs["quest_xp"] = strconv.Itoa(s.questXPLocked() + v.Reward)
	s.dirtyPrefs["quest_xp"] = true
	atISO := nowISO(s.now())
	unlocks := s.incLocked(ScopeGlobal, "quests_claimed", 1, atISO, "", false)
	announced := false
	for _, u := range unlocks {
		announced = announced || u.RankUp != nil
	}
	if next := RankForXP(s.totalXPLocked(ScopeGlobal)).Level; next > prevRank && !announced {
		unlocks = append(unlocks, UnlockEvent{
			Kind:    KindRank,
			Scope:   ScopeGlobal,
			NewTier: next,
			TotalXP: s.totalXPLocked(ScopeGlobal),
			RankUp:  &RankUpInfo{Prev: prevRank, Next: next},
			At:      atISO,
		})
	}
	board := s.questBoardLocked()
	s.mu.Unlock()
	s.flushNow()
	s.publishUnlocks(unlocks)
	return board, unlocks, nil
}

// RerollQuest swaps an unclaimed bounty for another of the same difficulty.
func (s *Service) RerollQuest(slot int) (QuestBoard, error) {
	s.mu.Lock()
	defer func() {
		s.mu.Unlock()
		s.flushNow()
	}()
	st := s.ensureQuestsLocked(s.now())
	if slot < 0 || slot >= len(st.Slots) {
		return QuestBoard{}, ErrQuest("no such bounty")
	}
	if st.Rerolls >= RerollsPerWeek {
		return QuestBoard{}, ErrQuest("no rerolls left this week")
	}
	if st.Slots[slot].Claimed {
		return QuestBoard{}, ErrQuest("already claimed")
	}
	taken := map[string]bool{}
	for _, sl := range st.Slots {
		taken[sl.Tpl] = true
	}
	cands := s.questCandidatesLocked(taken)
	if len(cands) == 0 {
		return QuestBoard{}, ErrQuest("nothing to swap in")
	}
	q := cands[hashPick(st.Week+"#reroll#"+strconv.Itoa(slot)+"#"+strconv.Itoa(st.Rerolls), len(cands))]
	st.Slots[slot] = questSlot{Tpl: q.ID, Base: s.counterValueLocked(ScopeGlobal, q.Metric)}
	st.Rerolls++
	s.saveQuestsLocked(st)
	return s.questBoardLocked(), nil
}

// ---- Titles ----

// TitleView is a title a person can wear next to their rank.
type TitleView struct {
	ID    string `json:"id"`    // rank:N | set:ID
	Tier  int    `json:"tier"`  // colour grade, 1..5
	Owned bool   `json:"owned"` // unlocked and wearable
}

func rankTitleTier(level int) int {
	return min(MaxTier, 1+(level-1)/4)
}

func (s *Service) titlesLocked() []TitleView {
	rank := RankForXP(s.totalXPLocked(ScopeGlobal)).Level
	out := make([]TitleView, 0, len(Ranks)+len(Sets))
	for _, r := range Ranks {
		out = append(out, TitleView{ID: "rank:" + strconv.Itoa(r.Level), Tier: rankTitleTier(r.Level), Owned: r.Level <= rank})
	}
	for _, set := range Sets {
		lv := s.setLevelLocked(ScopeGlobal, set)
		out = append(out, TitleView{ID: "set:" + set.ID, Tier: max(1, lv), Owned: lv > 0})
	}
	return out
}

func (s *Service) titleOwnedLocked(id string) bool {
	if id == "" {
		return true
	}
	kind, rest, ok := strings.Cut(id, ":")
	if !ok {
		return false
	}
	switch kind {
	case "rank":
		n, err := strconv.Atoi(rest)
		return err == nil && n >= 1 && n <= RankForXP(s.totalXPLocked(ScopeGlobal)).Level
	case "set":
		set, ok := setByID[rest]
		return ok && s.setLevelLocked(ScopeGlobal, set) > 0
	}
	return false
}

// SetTitle equips an owned title ("" clears it).
func (s *Service) SetTitle(id string) (string, error) {
	s.mu.Lock()
	if !s.titleOwnedLocked(id) {
		s.mu.Unlock()
		return "", ErrQuest("title not unlocked")
	}
	s.prefs["title"] = id
	s.dirtyPrefs["title"] = true
	s.mu.Unlock()
	s.flushNow()
	return id, nil
}

// ---- Journal ----

// JournalEntry is one tier unlock in the scope's history.
type JournalEntry struct {
	BadgeID string `json:"badgeId"`
	Tier    int    `json:"tier"`
	At      string `json:"at"`
	Agent   string `json:"agent,omitempty"`
}

// JournalLimit caps how many entries the snapshot carries.
const JournalLimit = 60

func (s *Service) journalLocked(scope string) []JournalEntry {
	var out []JournalEntry
	for id, b := range s.badges[scope] {
		if _, ok := catalogByID[id]; !ok {
			continue
		}
		for k, u := range b.unlocked {
			lv, err := strconv.Atoi(k)
			if err != nil || u.At == "" {
				continue
			}
			out = append(out, JournalEntry{BadgeID: id, Tier: lv, At: u.At, Agent: u.Agent})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		if out[i].BadgeID != out[j].BadgeID {
			return out[i].BadgeID < out[j].BadgeID
		}
		return out[i].Tier > out[j].Tier
	})
	if len(out) > JournalLimit {
		out = out[:JournalLimit]
	}
	if out == nil {
		out = []JournalEntry{}
	}
	return out
}

func (s *Service) journalForScopesLocked(scopes []string) []JournalEntry {
	var out []JournalEntry
	for _, sc := range scopes {
		for id, b := range s.badges[sc] {
			d, ok := catalogByID[id]
			if !ok || d.Scope == ScopeGlobalOnly {
				continue
			}
			for k, u := range b.unlocked {
				lv, err := strconv.Atoi(k)
				if err != nil || u.At == "" {
					continue
				}
				ag := u.Agent
				if ag == "" {
					ag = sc
				}
				out = append(out, JournalEntry{BadgeID: id, Tier: lv, At: u.At, Agent: ag})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		if out[i].BadgeID != out[j].BadgeID {
			return out[i].BadgeID < out[j].BadgeID
		}
		return out[i].Tier > out[j].Tier
	})
	if len(out) > JournalLimit {
		out = out[:JournalLimit]
	}
	if out == nil {
		out = []JournalEntry{}
	}
	return out
}
