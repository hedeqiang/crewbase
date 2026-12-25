package datasources

import (
	"strings"
	"testing"
)

func TestAgentAccessRevocation(t *testing.T) {
	s, source, _ := newSQLiteFixture(t)
	cfg := source.DataSourceConfig
	check := func(agent string, allowed bool) {
		t.Helper()
		list := catalogCall(t, s, "ds_list", agent, nil)
		if strings.Contains(list.Content, cfg.ID) != allowed || s.hasSource(agent) != allowed {
			t.Fatalf("unexpected visibility for %s: %s", agent, list.Content)
		}
		result := catalogCall(t, s, "ds_query", agent, map[string]any{"datasource": cfg.Name, "query": "SELECT id FROM items"})
		if allowed {
			rows, ok := result.Data.(*QueryResult)
			if result.IsError || !ok || len(rows.Rows) != 2 {
				t.Fatalf("query failed for %s: %s", agent, result.Content)
			}
		} else if !result.IsError || !strings.Contains(result.Content, "not authorized") {
			t.Fatalf("query should be denied for %s: %s", agent, result.Content)
		}
	}
	save := func() {
		t.Helper()
		if _, err := s.Update(cfg.ID, SaveRequest{DataSourceConfig: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	check("primary", true)
	check("ops", true)
	previous := cfg
	query := QueryRequest{Query: "SELECT id FROM items"}
	result, err := s.ExecuteQuery(t.Context(), cfg.ID, query, "agent:ops", "ops", "", "")
	if err != nil {
		t.Fatal(err)
	}

	cfg.ExcludedAgents = []string{"ops"}
	save()
	if cached, _ := s.cachedResult(result.ResultID); cached != nil || s.cacheResult(previous, result) == nil {
		t.Fatal("old result survived agent revocation")
	}
	if _, err := s.ExecuteQuery(t.Context(), cfg.ID, query, "agent:ops", "ops", "", ""); err == nil {
		t.Fatal("direct query ignored exclusion")
	}
	s, err = NewService(s.root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	check("ops", false)
	check("primary", true)
	check("new-agent", true)

	cfg.ExcludedAgents = nil
	cfg.DisableAgentAccess = true
	save()
	check("primary", false)
	check("new-agent", false)
	if _, err := s.ExecuteQuery(t.Context(), cfg.ID, query, "user:desktop", "", "", ""); err != nil {
		t.Fatal("agent restriction affected manual query", err)
	}

	cfg.DisableAgentAccess = false
	cfg.Agents = []string{"ops"}
	save()
	check("ops", true)
	check("new-agent", false)
	cfg.ExcludedAgents = []string{"ops"}
	if _, err := s.Update(cfg.ID, SaveRequest{DataSourceConfig: cfg}); err == nil {
		t.Fatal("accepted conflicting agent lists")
	}
	check("ops", true)
}
