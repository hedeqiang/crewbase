package primary

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

func TestOwnerRequirementsAndStaleSubmission(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	ss, err := s.a.Session()
	if err != nil {
		t.Fatal(err)
	}
	s.current = agent.Input{ID: "current", Text: "请生成统计报告，先别推送。", Agent: s.a.ID(), Session: ss.ID(), Personal: s.a.PersonalAudience("desktop", "owner")}
	s.a.SetCurrent(s.current.ID, func() {})
	defer s.a.SetCurrent("", nil)
	s.data.Settings = Settings{Parallel: 2, Review: true}
	dir := t.TempDir()
	file := filepath.Join(dir, "report.json")
	if err := os.WriteFile(file, []byte(`{"n":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	s.children = subagent.NewService(subagent.Limits{})
	var requests []subagent.Request
	if err := s.children.Register(s.c, &scriptedWorker{run: func(r subagent.Request) subagent.Result {
		requests = append(requests, r)
		if len(requests) == 1 {
			return subagent.Result{Output: "saved", Workspace: dir}
		}
		if err := os.WriteFile(file, []byte(`{"n":2}`), 0600); err != nil {
			panic(err)
		}
		return subagent.Result{Output: "PASS"}
	}}); err != nil {
		t.Fatal(err)
	}
	r, err := s.coordinate(t.Context(), tools.Call{Agent: s.a.ID(), Session: ss, Args: []byte(`{"tasks":[{"id":"report","task":"write summary","agent":"temporary","write":true,"checks":["file:report.json"]}]}`)})
	if err != nil || !r.IsError || len(requests) != 2 || !strings.Contains(r.Content, "changed during review") {
		t.Fatalf("stale delivery: %+v %v", r, err)
	}
	for _, req := range requests {
		if !strings.Contains(req.RevisionContextText, s.current.Text) || !strings.Contains(req.RevisionContextText, "file:report.json") {
			t.Fatalf("requirements missing: %+v", req)
		}
		if strings.Contains(req.Task, "先别推送") {
			t.Fatal("leaked into title")
		}
	}
	j := s.snapshot().Jobs[0]
	if j.Status != "blocked" || j.Matter == "" || j.Version != 1 || !j.Hold || len(j.Artifacts) != 1 {
		t.Fatal(j)
	}
	raw, _ := os.ReadFile(s.path)
	if strings.Contains(string(raw), s.current.Text) {
		t.Fatal("private words in overview storage")
	}
}
func TestCorrectionSources(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	ss, _ := s.a.Session()
	for i, text := range []string{"最初要求", "无关任务", "修改要求", "先别推送"} {
		_, err := ss.Append(session.TypeUserMessage, "", session.UserMessage{InputID: []string{"a", "b", "c", "d"}[i], To: s.a.ID(), Text: text, Joined: i == 3})
		if err != nil {
			t.Fatal(err)
		}
	}
	s.current = agent.Input{ID: "c", Text: "修改要求"}
	d := state{Jobs: []Job{{Matter: "old", Version: 2, Sources: []string{"a"}, Session: ss.ID()}}}
	c, err := s.contract(ss, d, "old", false)
	if err != nil || c.Version != 3 || strings.Join(c.Words, "|") != "最初要求|修改要求|先别推送" || !c.Hold {
		t.Fatal(c, err)
	}
	if _, err = s.contract(ss, d, "old", true); err == nil {
		t.Fatal("group accessed private matter")
	}
	brief := assignment{contract: c}
	if text := brief.instructions(false, ""); strings.Contains(text, "最初要求") || !strings.Contains(text, "holdPublication") {
		t.Fatal(text)
	}
	for _, tc := range []struct {
		category, command string
		deny              bool
	}{{tools.CategoryPush, "", true}, {tools.CategoryPublish, "", true}, {tools.CategoryExec, "git push origin main", true}, {tools.CategoryExec, "go test ./...", false}} {
		if blockedPublication(&tools.Decision{Call: &tools.Call{Args: []byte(`{"command":"` + tc.command + `"}`)}, Category: tc.category}) != tc.deny {
			t.Fatal(tc)
		}
	}
}
func TestArtifactContents(t *testing.T) {
	d := t.TempDir()
	for _, name := range []string{"broken.json", "image.png", "empty.txt"} {
		data := []byte("bad")
		if name == "empty.txt" {
			data = nil
		}
		if err := os.WriteFile(filepath.Join(d, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := inspectFiles(t.Context(), d, []string{"file:" + name}); err == nil {
			t.Fatal(name)
		}
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("optional FFmpeg unavailable")
	}
	if b, _ := exec.Command("ffmpeg", "-protocols").Output(); !strings.Contains(string(b), "  fd\n") {
		t.Skip("ffmpeg lacks fd protocol")
	}
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size=64x48", "-frames:v", "1", "-c:v", "mpeg4", filepath.Join(d, "frame.mp4")).CombinedOutput(); err != nil {
		t.Skipf("optional fixture encoder: %s", out)
	}
	a, err := inspect(t.Context(), d, "frame.mp4")
	if err != nil || a.Width != 64 || a.Height != 48 {
		t.Fatal(a, err)
	}
}
