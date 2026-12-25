package datasources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSLSDiscoveryScope(t *testing.T) {
	const region = "cn-hongkong.log.aliyuncs.com"
	for _, input := range []string{region, "https://" + region + "/", "logs." + region, "https://old-project." + region} {
		if got := slsRegionHost(input); got != region {
			t.Errorf("region for %q: %q", input, got)
		}
		base, host, err := slsEndpoint(DataSourceConfig{URL: input, Database: "new-project", TLSMode: "disable"})
		if err != nil || host != "new-project."+region || base != "https://"+host {
			t.Errorf("project URL %q %q %v", base, host, err)
		}
	}
	for _, input := range []string{"https://localhost", "http://" + region, region + ".example.com", "https://example.com@" + region, region + "/foo", region + ":8080"} {
		if slsRegionHost(input) != "" {
			t.Errorf("unexpected discovery to %s", input)
		}
	}
	svc, _ := newTestService(t)
	if _, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Driver: DriverAliyunSLS, Name: "missing project", URL: region}}); err == nil {
		t.Fatal("project must be required")
	}
	other, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Driver: DriverMySQL, Name: "other"}, Password: "not-sls"})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []SLSDiscoveryRequest{
		{ID: other.ID, Endpoint: region, Username: "ak"},
		{Endpoint: region, Username: "ak", Password: "s", Project: "bad/part"},
		{Endpoint: "https://example.com", Username: "ak", Password: "s"},
	} {
		if res := svc.DiscoverSLS(t.Context(), req); res.Issue == "" || len(res.Names) > 0 {
			t.Errorf("invalid request succeeded: %+v", res)
		}
	}
}

func TestSLSListsProjectsAndLogstores(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "LOG test:") || r.Header.Get("x-acs-security-token") != "session" {
			t.Error("missing SLS auth")
		}
		if r.Method != "GET" || r.URL.Query().Get("size") == "" {
			t.Error("expected paginated GET")
		}
		switch r.URL.Path + "?" + r.URL.Query().Get("offset") {
		case "/?": // the SDK omits offset=0 for ListProject
			w.Write([]byte(`{"total":3,"projects":[{"projectName":"two"},{"projectName":"one"}]}`))
		case "/?2":
			w.Write([]byte(`{"total":3,"projects":[{"projectName":"three"}]}`))
		case "/logstores?0":
			w.Write([]byte(`{"total":4,"logstores":["z","secret"]}`))
		case "/logstores?2":
			w.Write([]byte(`{"total":4,"logstores":["a","z"]}`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	conn := ResolvedConn{Config: DataSourceConfig{Username: "test", Schema: "session", DenyTables: []string{"secret"}}, Password: "sk", Timeout: 2 * time.Second}
	for project, want := range map[string][]string{"": {"one", "three", "two"}, "one": {"a", "z"}} {
		conn.Config.Database = project
		got := slsListNames(t.Context(), conn, srv.URL)
		if got.Issue != "" || !reflect.DeepEqual(got.Names, want) {
			t.Errorf("list %q: %+v", project, got)
		}
	}
}

func TestSLSDiscoveryFailureIsSafe(t *testing.T) {
	for code, issue := range map[int]string{403: "denied", 401: "credentials", 500: "failed", 200: "failed"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			w.Write([]byte("sensitive response"))
		}))
		conn := ResolvedConn{Config: DataSourceConfig{Username: "test"}, Password: "sk", Timeout: 2 * time.Second}
		got := slsListNames(context.Background(), conn, srv.URL)
		srv.Close()
		raw, _ := json.Marshal(got)
		if got.Issue != issue || strings.Contains(string(raw), "sensitive") {
			t.Errorf("unexpected response %s", raw)
		}
	}
}

func TestSLSManualLogstoreWithoutListPermission(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/logstores":
			w.WriteHeader(http.StatusForbidden)
		case "/logstores/app/index":
			w.Write([]byte(`{"keys":{"status":{"type":"long"}}}`))
		case "/logstores/app/logs", "/logstores/other/logs":
			w.Write([]byte(`{"meta":{"progress":"Complete","hasSQL":true,"keys":["n"]},"data":[{"n":"2"}]}`))
		default:
			t.Errorf("unexpected SLS target %s", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	svc, _ := newTestService(t)
	cfg := DataSourceConfig{Driver: DriverAliyunSLS, Name: "manual", Username: "ak", URL: srv.URL, Database: "my-proj", DefaultLogstore: "app", DenyTables: []string{"private"}}
	ds, err := svc.Create(SaveRequest{DataSourceConfig: cfg, Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if r := svc.Test(t.Context(), SaveRequest{DataSourceConfig: ds.DataSourceConfig}); !r.OK {
		t.Fatalf("direct test failed: %+v", r)
	}
	snap, err := svc.SyncSchema(t.Context(), ds.ID)
	if err != nil || len(snap.Tables) != 1 || snap.Tables[0].Name != "app" {
		t.Fatalf("schema fallback: %v %+v", err, snap)
	}
	for _, target := range []string{"", "other"} {
		r, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Index: target, Query: "* | SELECT count(*) AS n"}, "test", "", "", "")
		if target == "" {
			target = "app"
		}
		if err != nil || r.Index != target {
			t.Fatalf("want %s, got %+v %v", target, r, err)
		}
	}
	cfg.DefaultLogstore = "private"
	if _, err = svc.Update(ds.ID, SaveRequest{DataSourceConfig: cfg}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{}, "test", "", "", ""); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("default must respect policy: %v", err)
	}
	cfg.Database = "another-project"
	cfg.DefaultLogstore = ""
	updated, err := svc.Update(ds.ID, SaveRequest{DataSourceConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if _, snap, _ = svc.Get(ds.ID); snap != nil || updated.TableCount != 0 || updated.SchemaSyncedAt != "" {
		t.Fatal("old project schema retained")
	}
	if _, err = svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{}, "test", "", "", ""); err == nil || !strings.Contains(err.Error(), "logstore") {
		t.Fatal("a target is required at query time")
	}
}

func TestSLSProjectChangeDuringSync(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/logstores" {
			close(entered)
			<-release
			w.Write([]byte(`{"logstores":["old"]}`))
			return
		}
		w.Write([]byte(`{"keys":{}}`))
	}))
	defer srv.Close()
	svc, root := newTestService(t)
	cfg := DataSourceConfig{Name: "SLS", Driver: DriverAliyunSLS, URL: srv.URL, Database: "one", Username: "ak"}
	ds, err := svc.Create(SaveRequest{DataSourceConfig: cfg, Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := svc.SyncSchema(t.Context(), ds.ID); done <- err }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("schema sync never started")
	}
	cfg.Database = "two"
	_, err = svc.Update(ds.ID, SaveRequest{DataSourceConfig: cfg})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("stale sync succeeded")
	}
	restarted, err := NewService(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	for _, service := range []*Service{svc, restarted} {
		if view, snap, ok := service.Get(ds.ID); !ok || view.Database != "two" || snap != nil {
			t.Error("previous project leaked into current schema")
		}
	}
}

func TestSLSManualStoreMustRespectGuardrails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/logstores" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	conn := ResolvedConn{Config: DataSourceConfig{URL: srv.URL, Database: "manual", Username: "ak", DenyTables: []string{"secret"}}, Password: "sk", Timeout: time.Second}
	for _, store := range []string{"", "secret", "../other"} {
		conn.Config.DefaultLogstore = store
		if testAliyunSLS(t.Context(), conn).OK {
			t.Error("connection should not pass without an allowed store")
		}
		if _, err := syncAliyunSLSSchema(t.Context(), conn); err == nil {
			t.Error("unexpected schema fallback")
		}
	}
}

func TestSLSBadCredentialsDoNotProduceSyntheticSchema(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"errorCode":"SignatureNotMatch"}`))
	}))
	defer srv.Close()
	conn := ResolvedConn{Config: DataSourceConfig{URL: srv.URL, Database: "manual", DefaultLogstore: "app", Username: "ak"}, Password: "sk", Timeout: time.Second}
	if _, err := syncAliyunSLSSchema(t.Context(), conn); err == nil {
		t.Fatal("invalid credentials reported as a successful sync")
	}
}
