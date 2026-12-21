package skills

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestBoundedCatalogAndDiscovery(t *testing.T) {
	root := t.TempDir()
	for i := range 300 {
		name := fmt.Sprintf("team-%03d", i)
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		desc := strings.Repeat("检查项目配置、变更和自动化测试，生成简报。", 2)
		if i == 299 {
			desc = "Draft an invoice for legal services."
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\ndescription: "+desc+"\n---\nnever resident\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, s := range []kernel.Spec{session.Plugin, prompt.Plugin, agent.Plugin} {
		if _, err := h.Load(s, kernel.LoadOptions{Config: map[string]any{"root": t.TempDir()}}); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{dirs: []string{root}, agents: kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey), cache: map[string]cached{}}
	before := s.render("")
	if got := llm.EstimateTokens(before); got > defaultCatalogTokens || !strings.Contains(before, "team-299") || !strings.Contains(before, "query") || strings.Contains(before, "never resident") {
		t.Fatalf("bad directory: %d tokens", got)
	}
	hit := s.discover("", "invoice", 1)
	if !strings.Contains(hit.Content, "team-299") || strings.Contains(hit.Content, "never resident") {
		t.Fatal(hit)
	}
	list := s.List("")
	for _, budget := range []int{1, 20, 60, 200, 1024} {
		out := boundedCatalog(list, budget)
		if got := llm.EstimateTokens(out); got > budget {
			t.Errorf("directory %d > %d", got, budget)
		}
	}
	s.noteUse("", list[299])
	if got := s.render(""); got != before {
		t.Fatal("skill use invalidated warm prefix")
	}
	s.usage[""].last = time.Now().Add(-10 * time.Minute)
	if got := s.render(""); !strings.Contains(got, "team-299: Draft an invoice") {
		t.Fatal("frequent skill never promoted")
	}
	s.pinned = []string{"team-288"}
	if got := s.render(""); strings.Index(got, "team-288:") >= strings.Index(got, "team-299:") || !strings.Contains(got, "team-288:") {
		t.Fatal("explicit pin lost")
	}
}

func TestSkillRevisionPagingAndDedup(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, s := range []kernel.Spec{session.Plugin, prompt.Plugin, tools.Plugin, agent.Plugin, Plugin} {
		if _, err := h.Load(s, kernel.LoadOptions{Config: map[string]any{"root": root, "dirs": []string{filepath.Join(root, "skills")}}}); err != nil {
			t.Fatal(err)
		}
	}
	s := kernel.Use[*Service](h.Root(), ServiceKey)
	a, err := s.agents.Create(agent.Spec{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	data := map[string][]byte{"SKILL.md": []byte("---\nname: check\ndescription: verify\n---\n" + strings.Repeat("标题", 2200) + "最后一条")}
	if _, err := s.Install("", "check", data); err != nil {
		t.Fatal(err)
	}
	in := &agentloop.UseRequest{Agent: a.ID(), Text: "/check"}
	if err := s.resolve(in); err != nil {
		t.Fatal(err)
	}
	first := in.Use[0].Text
	rev := Revision(first)
	if rev == "" || strings.Contains(first, "最后一条") || !strings.Contains(first, "page=2") || !utf8.ValidString(first) {
		t.Fatal("missing revision or incorrect page")
	}
	if text, ok := s.ResolveActive(a.ID(), "check", rev); !ok || text != first {
		t.Fatal("active skill was not restored")
	}
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{To: a.ID(), InputID: "demo-input", Use: in.Use})
	ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: "demo-input"})
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	run := func(page int, rev string) tools.Result {
		args, _ := json.Marshal(map[string]any{"name": "check", "page": page, "revision": rev})
		return reg.Run(t.Context(), h.Root(), tools.Call{ID: fmt.Sprint(ss.LastSeq()), Agent: a.ID(), Session: ss, Name: "skill_load", Args: args}).Result
	}
	if x := run(1, ""); !strings.Contains(x.Content, "Already loaded") {
		t.Fatal("duplicated slash pick", x.IsError)
	}
	if x := run(2, rev); x.IsError || !strings.Contains(x.Content, "最后一条") {
		t.Fatal("missing last page", x.IsError)
	}
	ss.MustAppend(session.TypeCompaction, a.ID(), session.CompactionData{Summary: "old skill removed"})
	if x := run(1, ""); x.IsError || Revision(x.Content) != rev {
		t.Fatal("blocked reload after compaction")
	}
	if x := run(1, ""); !strings.Contains(x.Content, "Already loaded") {
		t.Fatal("tool duplicate was reloaded")
	}
	if _, err := s.Install(a.ID(), "check", data); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.ResolveActive(a.ID(), "check", rev); ok {
		t.Fatal("cross-source replay")
	}
	if x := run(2, rev); !x.IsError {
		t.Fatal("stale continuation accepted")
	}
	if x := run(1, ""); x.IsError || Revision(x.Content) == rev {
		t.Fatal("shadowing did not change revision")
	}
}
