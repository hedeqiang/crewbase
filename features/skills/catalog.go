package skills

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/textutil"
)

// Keep the stable directory small even when hundreds of skills are installed.
// The / menu and skill_load lookup always use the full, current visible list.
const defaultCatalogTokens = 1024

type popularity struct {
	count, frozen map[string]int
	last          time.Time
}

func (s *Service) noteUse(agent string, sk Skill) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usage == nil {
		s.usage = map[string]*popularity{}
	}
	p := s.usage[agent]
	if p == nil {
		p = &popularity{count: map[string]int{}, last: time.Now()}
		s.usage[agent] = p
	}
	p.count[sk.Dir]++
}

// Freeze popularity while the agent is active. A skill call shouldn't
// change the beginning of every subsequent request in a warm conversation.
func (s *Service) render(agent string) string {
	list := s.List(agent)
	var counts map[string]int
	s.mu.Lock()
	if p := s.usage[agent]; p != nil {
		if time.Since(p.last) > 5*time.Minute {
			p.frozen = maps.Clone(p.count)
		}
		p.last = time.Now()
		counts = p.frozen
	}
	s.mu.Unlock()
	slices.SortStableFunc(list, func(a, b Skill) int {
		if pa, pb := slices.Contains(s.pinned, a.Name), slices.Contains(s.pinned, b.Name); pa != pb {
			if pa {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(counts[b.Dir], counts[a.Dir]); c != 0 {
			return c
		}
		if a.Source != b.Source {
			if a.Source == "workspace" {
				return -1
			}
			if b.Source == "workspace" {
				return 1
			}
		}
		return 0
	})
	return boundedCatalog(list, s.catalogTokens)
}

func catalog(list []Skill) string { return boundedCatalog(list, defaultCatalogTokens) }

func boundedCatalog(list []Skill, budget int) string {
	if len(list) == 0 {
		return ""
	}
	if budget <= 0 {
		budget = defaultCatalogTokens
	}
	const intro = "Local skills (load matching instructions with skill_load by name before acting):\n"
	const more = "Other skills (partial index; use skill_load query=<keywords> for full discovery or query=\"\" to browse):\n"
	// Give full descriptions up to a quarter of the budget when names alone overflow.
	// Otherwise include all names and spend the remainder on descriptions.
	names := make([]string, len(list))
	lines := make([]string, len(list))
	total := llm.EstimateTokens(intro)
	for i, sk := range list {
		names[i] = strings.Join(strings.Fields(sk.Name), " ")
		lines[i] = "- " + names[i] + ": " + textutil.TruncateRunes(sk.Description, 240) + "\n"
		total += llm.EstimateTokens(lines[i])
	}
	if total <= budget {
		return intro + strings.Join(lines, "")
	}
	if budget < llm.EstimateTokens(intro+more)+2 {
		hint, _, _ := tools.TextPage("Local skills: use skill_load query to find available skills.", 1, budget)
		return hint
	}
	var b strings.Builder
	b.WriteString(intro)
	nameCost := llm.EstimateTokens(strings.Join(names, " "))
	room := budget - llm.EstimateTokens(intro+more) - 2
	n := 0
	for ; n < len(lines); n++ {
		next := llm.EstimateTokens(lines[n])
		left := nameCost - llm.EstimateTokens(names[n]+" ") + 1 // allow for shared ASCII rounding
		if next+min(left, budget*3/4) > room {
			break
		}
		b.WriteString(lines[n])
		room -= next
		nameCost = left
	}
	b.WriteString(more)
	part, truncated, _ := tools.TextPage(strings.Join(names[n:], " "), 1, room)
	if truncated {
		if last := strings.LastIndexByte(strings.TrimSpace(part), ' '); last >= 0 {
			part = part[:last]
		} else {
			part = ""
		}
		part += " …"
	}
	b.WriteString(part)
	return strings.TrimSpace(b.String())
}

// Discovery returns metadata only. Exact names still resolve directly,
// regardless of rank, and search cannot cross workspace shadowing.
func (s *Service) discover(agent, query string, page int) tools.Result {
	list := s.List(agent)
	if query = strings.TrimSpace(query); query != "" {
		ts := make([]*tools.Tool, len(list))
		for i, sk := range list {
			ts[i] = &tools.Tool{Name: sk.Name, Description: sk.Description}
		}
		hits := tools.NewIndex(ts).Search(query, 0)
		list = nil
		for _, hit := range hits {
			list = append(list, Skill{Name: hit.Tool.Name, Description: hit.Tool.Description})
		}
	}
	const perPage = 8
	if page < 1 || page > max(1, (len(list)+perPage-1)/perPage) {
		return tools.Errorf("no such skill results page")
	}
	if len(list) == 0 {
		return tools.Text("No matching local skills. Try other keywords or an empty query.")
	}
	start := (page - 1) * perPage
	end := min(start+perPage, len(list))
	var b strings.Builder
	b.WriteString("Local skills. Load by exact name with skill_load before use.\n")
	for _, sk := range list[start:end] {
		fmt.Fprintf(&b, "- %s: %s\n", sk.Name, textutil.TruncateRunes(sk.Description, 160))
	}
	if end < len(list) {
		fmt.Fprintf(&b, "More matches: repeat query with page=%d.", page+1)
	}
	return tools.Text(b.String())
}

func (s *Service) skillTool() *tools.Tool {
	return &tools.Tool{
		Name:        "skill_load",
		Description: "Load local instructions by name before a matching task. With query instead, search names and descriptions (empty lists all).",
		Params: tools.Schema(map[string]any{
			"name":     tools.Prop("string", "Exact local skill name"),
			"query":    tools.Prop("string", "Search only"),
			"page":     tools.Prop("integer", "1-based"),
			"revision": tools.Prop("string", "Required for continuation"),
		}),
		Category: tools.CategoryRead,
		Relevant: func(ss *session.Session) bool {
			m := ss.Meta()
			return len(m.Agents) != 1 || len(s.visible(m.Agents[0])) > 0
		},
		Execute: s.execute,
	}
}

func (s *Service) execute(_ context.Context, call tools.Call) (tools.Result, error) {
	var args struct {
		Name, Revision string
		Query          *string
		Page           int
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid skill arguments: %v", err), nil
	}
	if args.Page == 0 {
		args.Page = 1
	}
	if args.Name == "" && args.Query != nil {
		return s.discover(call.Agent, *args.Query, args.Page), nil
	}
	sk, body, files, err := s.Load(call.Agent, args.Name)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	text, err := instructionPage(sk, body, files, args.Page)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	rev := Revision(text)
	if (args.Page > 1 || args.Revision != "") && args.Revision != rev {
		return tools.Errorf("skill revision changed or missing; reload page 1 before continuing"), nil
	}
	if args.Page == 1 {
		if alreadyLoaded(call, sk.Name, text) {
			return tools.Text("Already loaded this exact skill revision in this turn. Follow its instructions above."), nil
		}
		s.noteUse(call.Agent, sk)
	}
	return tools.Result{Content: "# Skill: " + sk.Name + "\n" + text, Data: sk}, nil
}

// Only suppress a verbatim copy still present in this turn. A summary,
// rollback or pruned tool output may have removed the original.
func alreadyLoaded(call tools.Call, name, text string) bool {
	if call.Session == nil {
		return false
	}
	var input string
	for e := range call.Session.Backward() {
		if e.Agent != "" && e.Agent != call.Agent {
			continue
		}
		switch e.Type {
		case session.TypeTurnStart:
			// The initiating user message is recorded before turn/start.
			// Only its exact input may be used across that boundary.
			var start struct{ Input string }
			if input != "" || e.Decode(&start) != nil || start.Input == "" {
				return false
			}
			input = start.Input
		case session.TypeTurnEnd, session.TypeCompaction, session.TypeToolPruned, session.TypeRewind:
			return false
		case session.TypeToolResult:
			if input != "" {
				return false
			}
			var r session.ToolResultData
			if e.Decode(&r) == nil && !r.External && !r.IsError && !r.Denied && r.Name == "skill_load" && r.Content == "# Skill: "+name+"\n"+text {
				return true
			}
		case session.TypeUserMessage:
			var m session.UserMessage
			if e.Decode(&m) != nil || m.Thread != call.Thread || (m.To != call.Agent && !slices.Contains(m.Also, call.Agent)) {
				continue
			}
			if input != "" && m.InputID != input && m.Inputs[call.Agent] != input {
				continue
			}
			for _, u := range m.Use {
				if u.Kind == session.InvokeSkill && u.Name == name && u.Text == text {
					return true
				}
			}
		}
	}
	return false
}
