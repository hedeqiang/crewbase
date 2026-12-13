//go:build live

package live

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	capsub "github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/datasources"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/runmode"
	"github.com/hedeqiang/crewbase/features/subagent"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/features/workitems"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

var northPercent = regexp.MustCompile(`(^|[^0-9.+-])50(\.0+)?\s*%`)
var northScalar = regexp.MustCompile(`^50(\.0+)?$`)

func TestAssistantRateFormat(t *testing.T) {
	for answer, want := range map[string]bool{"50": true, "50.00": true, "17/34 = 50%": true, "50.000 %": true, "150%": false, "50.01%": false, "-50%": false, "50.0 orders": false, "0.50%": false} {
		if got := northPercent.MatchString(answer) || northScalar.MatchString(answer); got != want {
			t.Fatal(answer)
		}
	}
}

// TestMagpieAssistantWork runs an actual model-driven query and delegation.
// Only synthetic data, isolated configuration and simulated reviewers.
func TestMagpieAssistantWork(t *testing.T) {
	models := strings.Split(os.Getenv("CREWBASE_MAGPIE_TEST_MODELS"), ",")
	if len(models) < 2 {
		t.Skip("provide primary and coding gateway model IDs")
	}
	e := imtest.New(t)
	root := e.Host.Root()
	for _, p := range []kernel.Spec{llm.Plugin, magpie.Plugin, router.Plugin, agentloop.Plugin, gateway.Plugin, runmode.Plugin, usage.Plugin, capsub.Plugin, subagent.RunnerPlugin, subagent.LocalPlugin, subagent.DelegatePlugin, taskboard.Plugin, taskboard.APIPlugin, workitems.Plugin, datasources.Plugin} {
		if _, err := e.Host.Load(p, kernel.LoadOptions{Config: map[string]any{"dir": t.TempDir(), "addr": "127.0.0.1:0", "token": "test"}}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := e.Agents.Create(agent.Spec{Kind: agent.KindAssistant, Name: "Mine", Mode: agent.ModeAsk, Models: []llm.ModelRef{{Provider: "magpie", Model: models[0]}}})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	kernel.Use[*router.Router](root, agentloop.RouterKey).SetRoutes([]router.Route{{Task: router.TaskCode, Model: "magpie/" + models[1]}})
	file := filepath.Join(t.TempDir(), "orders.csv")
	if err := os.WriteFile(file, []byte("region,paid,total\nNorth,17,34\nSouth,4,5\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ds := kernel.Use[*datasources.Service](root, datasources.ServiceKey)
	created, err := ds.Create(datasources.SaveRequest{DataSourceConfig: datasources.DataSourceConfig{Name: "SalesFixture", Driver: datasources.DriverSQLite, Enabled: true, Env: "local", CSVPath: file, Agents: []string{a.ID()}, AutoMaskPII: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ds.SyncSchema(t.Context(), created.ID); err != nil {
		t.Fatal(err)
	}
	allowed := func(name string) bool { return name == "ds_query" || name == "task_plan" || name == "work_parallel" }
	e.Tools.Restrict(root, allowed)
	done := make(chan agentloop.TurnEndEvent, 1)
	agentloop.TurnEnded.Listen(root, func(ev agentloop.TurnEndEvent) {
		if ev.Agent == a.ID() {
			done <- ev
		}
	})
	start := time.Now()
	_, err = a.Enqueue(agent.Input{Text: `Use task_plan to track two independent deliverables: North conversion analysis and a Go helper. Query the SalesFixture data source with ds_query to get paid and total for North from orders. Then call work_parallel ONCE with two jobs, linking their task IDs. Ask one to calculate the percentage from the exact paid and total values you found (include both in its brief). Start the other brief with "Implement" and request only a single Go function Double(x int) int returning x multiplied by 2, no package, markdown or commentary. Check both answers, update the plan and cite the data source and percentage. Do not claim code was run.`})
	if err != nil {
		t.Fatal(err)
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(180 * time.Second)
finished:
	for {
		select {
		case <-tick.C:
			for _, p := range e.Inbox.Pending() {
				if p.Agent != a.ID() || p.Session != ss.ID() || !allowed(p.Tool) {
					t.Fatal(p.Tool)
				}
				e.Inbox.Decide(p.CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
			}
		case ev := <-done:
			t.Logf("parent %s elapsed %v: %s", models[0], time.Since(start), ev.Text)
			if ev.Status != "completed" || !northPercent.MatchString(ev.Text) || !strings.Contains(ev.Text, "SalesFixture") {
				t.Fatal(ev.Error, "missing verified answer or source")
			}
			break finished
		case <-timeout:
			t.Fatal("timeout")
		}
	}
	used := map[string]bool{}
	for _, ev := range ss.View() {
		if ev.Type != session.TypeToolResult {
			continue
		}
		var res llm.ToolResult
		if ev.Decode(&res) != nil || res.IsError {
			t.Fatal(res.Name, res.Content)
		}
		if res.Name == "ds_query" {
			var report struct{ Rows [][]any }
			if err := json.Unmarshal([]byte(res.Content), &report); err != nil {
				t.Fatal(err)
			}
			for _, row := range report.Rows {
				var paid, total bool
				for _, x := range row {
					paid = paid || x == float64(17) || x == "17"
					total = total || x == float64(34) || x == "34"
				}
				if paid && total {
					used["north"] = true
				}
			}
		}
		used[res.Name] = true
	}
	if !used["north"] || !used["ds_query"] || !used["task_plan"] || !used["work_parallel"] {
		t.Fatal(used)
	}
	service := kernel.Use[*workitems.Service](root, workitems.ServiceKey)
	items, err := service.List(a)
	if err != nil {
		t.Fatal(err)
	}
	reviews := map[string]string{}
	for _, i := range items {
		if i.Kind != "delegation" {
			continue
		}
		if i.Status != "review" || i.Receipt == nil || i.Receipt.Calls != 1 || i.Receipt.ToolCalls != 0 || i.Receipt.Tokens == 0 || i.Receipt.ElapsedMS <= 0 {
			t.Fatal(i, i.Receipt)
		}
		css, err := e.Agents.Sessions().Get(i.Child)
		if err != nil {
			t.Fatal(err)
		}
		msg, ok := css.Last(session.TypeAssistantMessage)
		var ans session.AssistantMessage
		if !ok || msg.Decode(&ans) != nil {
			t.Fatal(i)
		}
		output := strings.TrimSpace(ans.Message.Text())
		t.Logf("worker %+v %s", i.Receipt, output)
		switch i.Receipt.Model {
		case "magpie/" + models[1]:
			if _, body, ok := strings.Cut(output, "\x60\x60\x60go"); ok {
				output, _, _ = strings.Cut(body, "\x60\x60\x60")
			}
			checkDouble(t, output)
			reviews[i.Child] = "accepted"
		case "magpie/" + models[0]:
			// A numeric-only answer is valid for a percentage subtask.
			// The parent must still supply the unit and cite the source.
			if !northScalar.MatchString(output) && !northPercent.MatchString(output) {
				t.Fatal(output)
			}
			reviews[i.Child] = "returned"
		default:
			t.Fatal(i.Receipt.Model)
		}
		data, _ := json.Marshal(map[string]string{"childSession": i.Child, "decision": reviews[i.Child]})
		r := httptest.NewRequest("POST", "/api/board/reviews?session="+ss.ID(), bytes.NewReader(data))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		kernel.Use[*gateway.Gateway](root, gateway.ServiceKey).ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	items, err = service.List(a)
	if err != nil || len(reviews) != 2 {
		t.Fatal(err, reviews)
	}
	seen := map[string]bool{}
	for _, i := range items {
		if d, ok := reviews[i.Child]; ok && i.Status == d {
			seen[d] = true
		}
	}
	if !seen["accepted"] || !seen["returned"] {
		t.Fatal(seen)
	}
}
