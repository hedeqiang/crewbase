package datasources

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/tools"
)

func TestSLSQueryTargetPerRequest(t *testing.T) {
	cfg := DataSourceConfig{Driver: DriverAliyunSLS, Database: "primary", DefaultLogstore: "events", URL: "https://primary.cn-hongkong.log.aliyuncs.com", DenyTables: []string{"private"}}
	for _, tc := range []struct {
		name, project, store, agent, wantProject, wantStore, fail string
	}{
		{"legacy", "", "", "", "primary", "events", ""},
		{"same project", "primary", "other", "", "primary", "other", ""},
		{"same logstore name in another project", " other ", " events ", "", "other", "events", ""},
		{"missing store outside default", "other", "", "", "", "", "logstore"},
		{"invalid host", "bad.example", "events", "", "", "", "project"},
		{"unauthorized agent", "other", "events", "bot", "", "", "authorized"},
		{"agent on original scope", "", "", "bot", "primary", "events", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := slsQueryTarget(cfg, QueryRequest{Project: tc.project, Index: tc.store}, tc.agent)
			if tc.fail != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fail) {
					t.Fatalf("wanted %s, got %v", tc.fail, err)
				}
				return
			}
			if err != nil || got.Project != tc.wantProject || got.Index != tc.wantStore {
				t.Fatalf("got %+v %v", got, err)
			}
			if cfg.Database != "primary" || cfg.DefaultLogstore != "events" {
				t.Fatal("saved config changed")
			}
		})
	}
	cfg.AllowAgentTargetSwitch = true
	got, err := slsQueryTarget(cfg, QueryRequest{Project: "other", Index: "app"}, "bot")
	if err != nil || got.Project != "other" {
		t.Fatalf("opt-in failed: %v", err)
	}
	cfg.URL = "https://custom.example"
	if _, err := slsQueryTarget(cfg, QueryRequest{Project: "other", Index: "app"}, ""); err == nil {
		t.Fatal("custom endpoint silently routed to the wrong host")
	}
}

func TestSLSOverrideRespectsGuardsAndDefault(t *testing.T) {
	svc, _ := newTestService(t)
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "SLS", Driver: DriverAliyunSLS, URL: "cn-hongkong.log.aliyuncs.com", Database: "one", DefaultLogstore: "events", DenyTables: []string{"restricted"}, Agents: []string{"allowed"}, AllowAgentTargetSwitch: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"", "allowed", "other"} {
		_, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Project: "two", Index: "restricted", Query: "*"}, "test", agent, "", "")
		want := "denied"
		if agent == "other" {
			want = "authorized"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("guard failed: %v", err)
		}
	}
	v, _, _ := svc.Get(ds.ID)
	if v.Database != "one" || v.DefaultLogstore != "events" {
		t.Fatal("connection changed")
	}
}

func TestSLSResultAndBookmarkRememberTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/logstores/events/logs" {
			t.Errorf("wrong path: %s", r.URL.Path)
		}
		w.Write([]byte(`{"meta":{"progress":"Complete"},"data":[]}`))
	}))
	defer srv.Close()
	svc, _ := newTestService(t)
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "SLS", Driver: DriverAliyunSLS, URL: srv.URL, Database: "one", Username: "test", DefaultLogstore: "events"}, Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Query: "*"}, "user:desktop", "", "", "")
	if err != nil || r.Project != "one" || r.Index != "events" {
		t.Fatalf("missing result scope: %+v %v", r, err)
	}
	v, err := svc.AddVerified(ds.ID, VerifiedQuery{Question: "events", Query: r.Query, Project: r.Project, Index: r.Index})
	if err != nil || v.Verified[0].Project != "one" {
		t.Fatalf("missing bookmark scope: %v", err)
	}
}

func TestAgentSLSProjectArgumentIsNotSilentlyIgnored(t *testing.T) {
	svc, _ := newTestService(t)
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "SLS", Driver: DriverAliyunSLS, URL: "cn-hongkong.log.aliyuncs.com", Database: "one", DefaultLogstore: "logs", DenyTables: []string{"blocked"}}})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"datasource": ds.ID, "project": "two", "index": "blocked", "query": "*"})
	for _, tool := range svc.agentTools() {
		if tool.Name != "ds_query" {
			continue
		}
		result, err := tool.Execute(t.Context(), tools.Call{Agent: "bot", Args: args})
		if err != nil || !result.IsError || !strings.Contains(result.Content, "authorized to switch") {
			t.Fatalf("tool ignored project: %v %+v", err, result)
		}
		ds.AllowAgentTargetSwitch = true
		if _, err := svc.Update(ds.ID, SaveRequest{DataSourceConfig: ds.DataSourceConfig}); err != nil {
			t.Fatal(err)
		}
		result, err = tool.Execute(t.Context(), tools.Call{Agent: "bot", Args: args})
		if err != nil || !result.IsError || !strings.Contains(result.Content, "denied") {
			t.Fatalf("tool skipped Logstore policy: %v %+v", err, result)
		}
		return
	}
	t.Fatal("ds_query missing")
}
