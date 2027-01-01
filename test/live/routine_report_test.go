//go:build live

package live

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/datasources"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/kernel"
)

// Only the model is live. Use an isolated profile, local SLS fixtures and a
// recording gateway. No production credentials, logs or chat are involved.
func TestLiveRoutineReport(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_MAGPIE") != "1" {
		t.Skip("requires Magpie")
	}
	e := start(t)
	root := e.h.Root()
	if _, err := e.h.Load(datasources.Plugin, kernel.LoadOptions{Config: map[string]any{"dir": e.root}}); err != nil {
		t.Fatal(err)
	}
	ds := kernel.Use[*datasources.Service](root, datasources.ServiceKey)
	f := imtest.NewFake()
	if _, err := e.h.Load(imtest.Plugin("reports", f), kernel.LoadOptions{Config: map[string]any{"channel": "offline", "allowUsers": []string{"operator"}}}); err != nil {
		t.Fatal(err)
	}
	f.Events(t)
	model := os.Getenv("CREWBASE_REPORT_MODEL")
	if model == "" {
		model = toolModel
	}
	a := e.newAgent(t, "Monitor", "SLS analyst", model)
	kernel.Use[*tools.Registry](root, tools.ServiceKey).Restrict(a.Ctx(), func(name string) bool {
		switch name {
		case "ds_query", "ds_describe", "ds_list", "tool_search", "task_plan":
			return true
		}
		return false
	})
	for _, name := range []string{"frontend", "jobs"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/index") {
				fmt.Fprint(w, `{"keys":{"level":{"type":"text","doc_value":true}}}`)
				return
			}
			n := map[string]string{"/logstores/api-prod/logs": "137", "/logstores/scheduler-prod/logs": "218", "/logstores/job-prod/logs": "319"}[r.URL.Path]
			if n == "" || (name == "jobs") != (n == "319") {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"meta":{"progress":"Complete","hasSQL":true,"keys":["n"]},"data":[{"n":"%s"}]}`, n)
		}))
		t.Cleanup(server.Close)
		cfg := datasources.DataSourceConfig{Name: name, Driver: datasources.DriverAliyunSLS, Database: name, URL: server.URL, Username: "sample", Agents: []string{a.ID()}}
		if _, err := ds.Create(datasources.SaveRequest{DataSourceConfig: cfg, Password: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	svc := kernel.Use[*routines.Service](root, routines.ServiceKey)
	rt, err := svc.Create(routines.Routine{Agent: a.ID(), Mode: agent.ModeReadOnly, Name: "生产错误巡检", Schedule: "daily 09:00", Prompt: "只读检查最近一小时三个生产日志库的 ERROR 数量。先确认索引，再逐库用 level: ERROR | SELECT count(*) AS n 统计。frontend 连接有 api-prod 和 scheduler-prod，jobs 连接有 job-prod。不要跨项目。任一库超过 100 条就用中文输出告警，含三项结果、数据覆盖、风险与建议，建议放最后。不要自行发消息。"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RunNow(t.Context(), rt.ID); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 3*time.Minute) {
		t.Fatal("timeout")
	}
	runs, err := svc.Runs(rt.ID)
	if err != nil || len(runs) != 1 {
		t.Fatal(err, len(runs))
	}
	run := runs[0]
	t.Logf("model %s, status %s, report %d bytes, receipts %+v", model, run.Status, len(run.Summary), run.Deliveries)
	if run.Status != routines.StatusAttention || len(run.Deliveries) != 1 || run.Deliveries[0].Status != "sent" {
		t.Fatal(run.Summary)
	}
	var received strings.Builder
	for _, post := range f.Posts() {
		received.WriteString(post.Msg.Body)
	}
	for _, part := range []string{"137", "218", "319", "建议"} {
		if !strings.Contains(run.Summary, part) || !strings.Contains(received.String(), part) {
			t.Fatalf("missing %s: %s", part, run.Summary)
		}
	}
}
