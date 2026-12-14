package datasources

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestQueryDatabaseScope(t *testing.T) {
	for _, driver := range []DriverKind{DriverMySQL, DriverPostgres, DriverClickHouse} {
		t.Run(string(driver), func(t *testing.T) {
			cfg := DataSourceConfig{Driver: driver, Database: "primary"}
			req := QueryRequest{Database: " ledger-2 ", Query: "SELECT 1"}
			if _, err := resolveQueryTarget(cfg, req, "bot"); err == nil {
				t.Fatal("agent could switch without opt-in")
			}
			for _, agent := range []string{"", "bot"} {
				cfg.AllowAgentTargetSwitch = agent != ""
				alt, err := resolveQueryTarget(cfg, req, agent)
				if err != nil || alt.Database != "ledger-2" {
					t.Fatalf("switch: %+v %v", alt, err)
				}
				regular, err := resolveQueryTarget(cfg, QueryRequest{}, agent)
				if err != nil || regular.Database != "primary" {
					t.Fatalf("default: %+v %v", regular, err)
				}
			}
			for _, name := range []string{"bad\x00name", "other/db", "  "} {
				if _, err := resolveQueryTarget(cfg, QueryRequest{Database: name}, ""); err == nil {
					t.Errorf("invalid name accepted %q", name)
				}
			}
		})
	}
	for _, d := range []DriverKind{DriverSQLite, DriverElasticsearch, DriverAliyunSLS} {
		if _, err := resolveQueryTarget(DataSourceConfig{Driver: d, Database: "primary"}, QueryRequest{Database: "ledger"}, ""); err == nil {
			t.Errorf("%s accepted database", d)
		}
	}
}

func TestTargetDiscoveryAndReplay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("readonly") != "1" {
			t.Error("not read-only")
		}
		db := r.URL.Query().Get("database")
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "SHOW DATABASES") {
			if db != "primary" {
				t.Error("unexpected discovery target")
			}
			w.Write([]byte(`{"data":[["primary"],["ledger"]]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"meta": []any{map[string]string{"name": "db", "type": "String"}}, "data": [][]any{{db}}, "rows": 1})
	}))
	defer srv.Close()
	svc, _ := newTestService(t)
	defer svc.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "warehouse", Driver: DriverClickHouse, Database: "primary", URL: srv.URL, DenyTables: []string{"restricted"}}})
	if err != nil {
		t.Fatal(err)
	}
	if opts := svc.QueryTargets(t.Context(), ds.ID); !slices.Equal(opts.Names, []string{"ledger", "primary"}) {
		t.Fatal(opts)
	}
	if _, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Database: "ledger", Query: "SELECT * FROM restricted"}, "", "", "", ""); err == nil {
		t.Fatal("missed policy")
	}
	for _, name := range []string{"ledger", ""} {
		want := name
		if name == "" {
			want = "primary"
		}
		res, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Database: name, Query: "SELECT currentDatabase() AS db"}, "", "", "", "")
		if err != nil || res.Database != want || len(res.Rows) != 1 || res.Rows[0][0] != want {
			t.Fatalf("query returned %+v, %v", res, err)
		}
	}
	cfg, _, _ := svc.Get(ds.ID)
	if cfg.Database != "primary" {
		t.Fatal("default changed")
	}
}

func TestEmptyIndexIsAValidTable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events/_search" {
			t.Error("wrong target")
		}
		w.Write([]byte(`{"hits":{"total":{"value":0},"hits":[]}}`))
	}))
	defer srv.Close()
	svc, _ := newTestService(t)
	defer svc.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "logs", Driver: DriverElasticsearch, URL: srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Index: "events", Query: "{}"}, "user", "", "", "")
	if err != nil || r.Index != "events" || r.Columns == nil || r.Rows == nil || r.RowCount != 0 {
		t.Fatalf("invalid empty result %+v %v", r, err)
	}
}

func TestIndexDiscoveryUsesOnlyVisibleNames(t *testing.T) {
	denied := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/_cat/indices" || r.URL.Query().Get("h") != "index" {
			t.Error("expected a names-only request")
		}
		if denied {
			http.Error(w, "internal detail", 403)
			return
		}
		w.Write([]byte(`[{"index":"logs-b"},{"index":"logs-a"},{"index":"private"},{ "index":".internal"}]`))
	}))
	defer srv.Close()
	svc, _ := newTestService(t)
	defer svc.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "logs", Driver: DriverElasticsearch, URL: srv.URL, DenyTables: []string{"private"}}})
	if err != nil {
		t.Fatal(err)
	}
	if opts := svc.QueryTargets(t.Context(), ds.ID); !slices.Equal(opts.Names, []string{"logs-a", "logs-b"}) {
		t.Fatal(opts)
	}
	denied = true
	if opts := svc.QueryTargets(t.Context(), ds.ID); opts.Issue != "denied" || len(opts.Names) != 0 {
		t.Fatal(opts)
	}
}
