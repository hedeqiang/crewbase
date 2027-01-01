package datasources

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hedeqiang/crewbase/core/tools"
)

func catalogCall(t *testing.T, svc *Service, name, agent string, args map[string]any) tools.Result {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range svc.agentTools() {
		if tool.Name != name {
			continue
		}
		res, err := tool.Execute(t.Context(), tools.Call{Agent: agent, Args: raw})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	t.Fatalf("missing agent tool %s", name)
	return tools.Result{}
}

func TestCatalogIndexPaginationAndPolicy(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/_cat/indices" {
			t.Error("unexpected document or mapping read")
			http.Error(w, "not allowed", 403)
			return
		}
		w.Write([]byte(`[{"index":"payment-b"},{"index":"payment-private"},{"index":"payment-a"},{"index":"other"}]`))
	}))
	defer srv.Close()
	svc, _ := newTestService(t)
	defer svc.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "logs", Driver: DriverElasticsearch, URL: srv.URL, DenyTables: []string{"payment-private"}, Agents: []string{"reader"}}})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"datasource": ds.ID, "kind": "indices", "query": "PAYMENT", "limit": 1}
	call := func(agent string) tools.Result { return catalogCall(t, svc, "ds_list_targets", agent, args) }
	if !call("other").IsError || hits.Load() != 0 {
		t.Fatal("unauthorized agent reached cluster")
	}
	first := call("reader")
	if first.IsError || !strings.Contains(first.Content, "payment-a") || !strings.Contains(first.Content, `"nextOffset":1`) || strings.Contains(first.Content, "private") {
		t.Fatal(first.Content)
	}
	args["offset"] = 1
	second := call("reader")
	if second.IsError || !strings.Contains(second.Content, "payment-b") || strings.Contains(second.Content, "nextOffset") || hits.Load() != 1 {
		t.Fatal(second.Content, hits.Load())
	}
	args["refresh"] = true
	if call("reader").IsError || hits.Load() != 2 {
		t.Fatal("missing refresh")
	}
	ds.DenyTables = append(ds.DenyTables, "payment-b")
	if _, err := svc.Update(ds.ID, SaveRequest{DataSourceConfig: ds.DataSourceConfig}); err != nil {
		t.Fatal(err)
	}
	delete(args, "refresh")
	delete(args, "offset")
	if res := call("reader"); res.IsError || strings.Contains(res.Content, "nextOffset") || hits.Load() != 3 {
		t.Fatal("cached stale permissions", res.Content)
	}
}

func TestCatalogProjectAuthorizationAndPartialPermissions(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/logstores" {
			t.Error("unexpected read")
		}
		w.Write([]byte(`{"total":2,"logstores":["api","private"]}`))
	}))
	defer srv.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "logs", Driver: DriverAliyunSLS, Database: "prod", Username: "test", URL: srv.URL, DenyTables: []string{"private"}}, Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	projects, err := svc.ListTargets(t.Context(), "bot", CatalogRequest{Datasource: ds.ID, Kind: "projects"})
	if err != nil || !projects.Restricted || projects.Total != 1 || projects.Names[0] != "prod" {
		t.Fatal(projects, err)
	}
	q := CatalogRequest{Datasource: ds.ID, Kind: "logstores"}
	stores, err := svc.ListTargets(t.Context(), "bot", q)
	if err != nil || stores.Total != 1 || stores.Names[0] != "api" || stores.Project != "prod" {
		t.Fatal(stores, err)
	}
	q.Project = "another"
	if _, err := svc.ListTargets(t.Context(), "bot", q); err == nil {
		t.Fatal("unexpected cross project discovery")
	}
}

func TestCatalogSQLScopeAndCacheIsolation(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	srv, _ := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		db := r.URL.Query().Get("database")
		if db != "ledger" {
			t.Errorf("unexpected db %s", db)
		}
		if r.URL.Query().Get("readonly") != "1" {
			t.Error("expected read-only")
		}
		_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{
			{"table", "String"},
			{"engine", "String"},
			{"tcomment", "String"},
			{"name", "String"},
			{"type", "String"},
			{"comment", "String"},
		}, [][]any{
			{"ledger_entries", "table", "资金流水", "external_id", "String", "外部订单号"},
			{"restricted", "table", "", "secret", "String", ""},
		}))
	})
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "warehouse", Driver: DriverClickHouse, Database: "shop", URL: srv.URL, DenyTables: []string{"restricted"}}})
	if err != nil {
		t.Fatal(err)
	}
	q := CatalogRequest{Datasource: ds.ID, Kind: "tables", Database: "ledger"}
	p, err := svc.ListTargets(t.Context(), "", q)
	if err != nil || p.Total != 1 || p.Names[0] != "ledger_entries" {
		t.Fatal(p, err)
	}
	if _, err := svc.ListTargets(t.Context(), "bot", q); err == nil {
		t.Fatal("cached admin scope leaked")
	}
	page, err := svc.ListTargets(t.Context(), "bot", CatalogRequest{Datasource: ds.Name, Kind: "databases"})
	if err != nil || page.Total != 1 || page.Names[0] != "shop" || !page.Restricted {
		t.Fatal(page, err)
	}
	cfg, snap, _ := svc.Get(ds.ID)
	if cfg.Database != "shop" || snap != nil {
		t.Fatal("default schema mutated")
	}
}

func TestChatCatalogSearchAndDescribeAcrossDatabases(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	catalogCols := []chTestCol{
		{"table", "String"},
		{"engine", "String"},
		{"tcomment", "String"},
		{"name", "String"},
		{"type", "String"},
		{"comment", "String"},
	}
	srv, _ := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		switch {
		case query == "SHOW DATABASES":
			_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{{"name", "String"}}, [][]any{{"store"}, {"ledger"}}))
		case !strings.Contains(query, "system.columns"):
			t.Error("discovery read business rows")
		case r.URL.Query().Get("database") == "ledger":
			_, _ = w.Write(encodeCHNativeBlock(t, catalogCols, [][]any{
				{"entries", "table", "账务流水", "order_id", "String", "关联订单"},
				{"secrets", "table", "账务流水", "password", "String", ""},
			}))
		default:
			_, _ = w.Write(encodeCHNativeBlock(t, catalogCols, [][]any{
				{"accounts", "table", "账户", "user_id", "String", ""},
			}))
		}
	})
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "warehouse", Driver: DriverClickHouse, Database: "store", URL: srv.URL, DenyTables: []string{"secrets"}, AllowAgentTargetSwitch: true}})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"datasource": ds.ID, "query": "查找账务流水", "all_scopes": true}
	found := catalogCall(t, svc, "ds_search_schema", "bot", args)
	if found.IsError || !strings.Contains(found.Content, "ledger") || !strings.Contains(found.Content, "entries") || strings.Contains(found.Content, "secrets") || strings.Contains(found.Content, "accounts") {
		t.Fatal(found.Content)
	}
	request := map[string]any{"datasource": ds.ID, "database": "ledger", "targets": []string{"entries"}}
	result := catalogCall(t, svc, "ds_describe", "bot", request)
	if result.IsError || !strings.Contains(result.Content, "order_id") {
		t.Fatal(result.Content)
	}
	if _, snap, _ := svc.Get(ds.ID); snap != nil {
		t.Fatal("metadata search overwrote the default schema")
	}
	ds.AllowAgentTargetSwitch = false
	_, err = svc.Update(ds.ID, SaveRequest{DataSourceConfig: ds.DataSourceConfig})
	if err != nil {
		t.Fatal(err)
	}
	if !catalogCall(t, svc, "ds_describe", "bot", request).IsError {
		t.Fatal("unauthorized describe")
	}
	if res := catalogCall(t, svc, "ds_search_schema", "bot", args); strings.Contains(res.Content, "entries") {
		t.Fatal("revoked scope still searchable")
	}
}

func TestCatalogAliasesRespectAllBackingIndices(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_cat/aliases" {
			t.Error("unexpected path")
		}
		w.Write([]byte(`[{"alias":"payments","index":"public"},{"alias":"mixed","index":"public"},{"alias":"mixed","index":"private"}]`))
	}))
	defer srv.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "es", Driver: DriverElasticsearch, URL: srv.URL, DenyTables: []string{"private"}}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := svc.ListTargets(t.Context(), "bot", CatalogRequest{Datasource: ds.ID, Kind: "aliases"})
	if err != nil || page.Total != 1 || page.Names[0] != "payments" {
		t.Fatal(page, err)
	}
}

func TestCatalogGuidanceAndSemanticRecall(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "payments", Driver: DriverMySQL, Database: "orders", DenyTables: []string{"secret"}, Glossary: []GlossaryTerm{{Term: "内部流水", Definition: "hidden", Tables: []string{"secret"}}}, Verified: []VerifiedQuery{{Question: "对账流水", Database: "ledger", Query: "SELECT id FROM entries"}}}})
	if err != nil {
		t.Fatal(err)
	}
	prompt := svc.RenderPrompt("bot")
	if !strings.Contains(prompt, "ds_list_targets") || !strings.Contains(prompt, "all_scopes") || strings.Contains(prompt, "hidden") {
		t.Fatal("missing discovery instructions or unfiltered prompt")
	}
	if !strings.Contains(prompt, "desktop") || !strings.Contains(prompt, "IM") || strings.Contains(prompt, "unless the user explicitly asks for a Markdown table") {
		t.Fatal("data presentation guidance must distinguish desktop results from IM replies")
	}
	hit := SearchSchema(ds.DataSourceConfig, nil, "流水", 8)
	if len(hit.Verified) > 0 || len(hit.Glossary) > 0 {
		t.Fatal("hidden sources recalled")
	}
}

func TestCatalogSQLiteDoesNotSampleRows(t *testing.T) {
	svc, root := newTestService(t)
	defer svc.Close()
	path := filepath.Join(root, "records.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE transfers (id INTEGER PRIMARY KEY, order_id TEXT); INSERT INTO transfers VALUES (1,'not-for-discovery')"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "local", Driver: DriverSQLite, URL: path}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.ListTargets(t.Context(), "bot", CatalogRequest{Datasource: ds.ID})
	if err != nil || p.Total != 1 || p.Names[0] != "transfers" || p.Database != "" {
		t.Fatal(p, err)
	}
	res := catalogCall(t, svc, "ds_describe", "bot", map[string]any{"datasource": ds.ID, "targets": []string{"transfers"}})
	found := catalogCall(t, svc, "ds_search_schema", "bot", map[string]any{"datasource": ds.ID, "query": "转账"})
	if found.IsError || !strings.Contains(found.Content, "transfers") {
		t.Fatal(found.Content)
	}
	page, err := svc.ListTargets(t.Context(), "", CatalogRequest{Datasource: ds.ID})
	if err != nil || !strings.Contains(strings.Join(page.Keywords["transfers"], ","), "转账") {
		t.Fatal(page, err)
	}
	if res.IsError || !strings.Contains(res.Content, `"primaryKey":["id"]`) || !strings.Contains(res.Content, "order_id") || strings.Contains(res.Content, "not-for-discovery") {
		t.Fatal(res.Content)
	}
}

func TestCatalogExplicitESAliasCannotExposeDeniedBackingIndex(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mixed/_mapping":
			io.WriteString(w, `{"private":{"mappings":{"properties":{"secret":{"type":"text"}}}}}`)
		case "/mixed/_alias":
			io.WriteString(w, `{"public":{"aliases":{"mixed":{}}},"private":{"aliases":{"mixed":{}}}}`)
		default:
			t.Error("should not perform search")
		}
	}))
	defer srv.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "es", Driver: DriverElasticsearch, URL: srv.URL, DenyTables: []string{"private"}}})
	if err != nil {
		t.Fatal(err)
	}
	res := catalogCall(t, svc, "ds_describe", "bot", map[string]any{"datasource": ds.ID, "targets": []string{"mixed"}})
	if !res.IsError || strings.Contains(res.Content, "secret") {
		t.Fatal(res.Content)
	}
	if _, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Index: "mixed", Query: "{}"}, "agent", "bot", "", ""); err == nil {
		t.Fatal("alias over blocked index was queried")
	}
}

func TestCatalogBoundedSearchContinuation(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	var reads atomic.Int32
	catalogCols := []chTestCol{
		{"table", "String"},
		{"engine", "String"},
		{"tcomment", "String"},
		{"name", "String"},
		{"type", "String"},
		{"comment", "String"},
	}
	srv, _ := newCHMockServer(t, func(w http.ResponseWriter, r *http.Request, query string) {
		if query == "SHOW DATABASES" {
			_, _ = w.Write(encodeCHNativeBlock(t, []chTestCol{{"name", "String"}}, [][]any{
				{"store"}, {"a"}, {"b"}, {"c"}, {"d"}, {"e"}, {"f"}, {"g"}, {"h"}, {"ledger"},
			}))
			return
		}
		reads.Add(1)
		_, _ = w.Write(encodeCHNativeBlock(t, catalogCols, [][]any{
			{"transfers", "table", "", "order_id", "String", ""},
		}))
	})
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "warehouse", Driver: DriverClickHouse, Database: "store", URL: srv.URL, AllowAgentTargetSwitch: true}})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"datasource": ds.ID, "query": "ledger 转账", "all_scopes": true}
	seen := map[string]bool{}
	for _, offset := range []int{0, 8} {
		args["offset"] = offset
		res := catalogCall(t, svc, "ds_search_schema", "bot", args)
		var page schemaMatches
		if res.IsError || json.Unmarshal([]byte(res.Content), &page) != nil {
			t.Fatal(res.Content)
		}
		if offset == 0 && (reads.Load() != 8 || page.NextOffset != 8 || len(page.Scopes) != 8 || page.Scopes[0] != "store" || page.Scopes[1] != "ledger") {
			t.Fatal("wrong initial scope window", page, reads.Load())
		}
		if offset == 8 && page.NextOffset != 0 {
			t.Fatal("unbounded continuation")
		}
		for _, m := range page.Matches {
			if seen[m.Database] {
				t.Fatal("searched the same scope twice", m.Database)
			}
			seen[m.Database] = true
		}
	}
	if len(seen) != 10 || reads.Load() != 10 {
		t.Fatal("missing scopes", seen)
	}
}

func TestCatalogRevocationWhileListing(t *testing.T) {
	svc, _ := newTestService(t)
	defer svc.Close()
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		io.WriteString(w, `[{"index":"removed"}]`)
	}))
	defer srv.Close()
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "revocation", Driver: DriverElasticsearch, URL: srv.URL, Agents: []string{"bot"}}})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan bool, 1)
	go func() {
		p, err := svc.ListTargets(t.Context(), "bot", CatalogRequest{Datasource: ds.ID})
		result <- err != nil && len(p.Names) == 0
	}()
	select {
	case <-started:
	case <-result:
		t.Fatal("lookup failed before reading metadata")
	}
	ds.Agents = []string{"other"}
	_, err = svc.Update(ds.ID, SaveRequest{DataSourceConfig: ds.DataSourceConfig})
	close(release)
	if err != nil || !<-result {
		t.Fatal("revoked access returned stale metadata", err)
	}
}

func TestSourceAvailabilityTracksAgentAndRevocation(t *testing.T) {
	s := &Service{sources: map[string]DataSourceConfig{}}
	if s.hasSource("ava") {
		t.Fatal("offered unconfigured query tools")
	}
	s.sources["test"] = DataSourceConfig{Enabled: true, Agents: []string{"ava"}}
	if !s.hasSource("ava") || s.hasSource("max") {
		t.Fatal("scope mismatch")
	}
	s.sources["test"] = DataSourceConfig{Enabled: false}
	if s.hasSource("ava") {
		t.Fatal("still offering revoked query tools")
	}
}
