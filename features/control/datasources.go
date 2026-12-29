package control

import (
	"context"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/datasources"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
	"github.com/hedeqiang/crewbase/kernel"
)

func (s *Service) datasourcesTool() *tools.Tool {
	strList := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	return &tools.Tool{
		Name:        "crew_datasources",
		Category:    tools.CategoryWrite,
		Description: "Create, test, modify, sync schema, manage glossary/metrics, configure agent access, or delete enterprise data sources (MySQL, PostgreSQL, ClickHouse, Elasticsearch, Aliyun SLS, SQLite/CSV). Pass database passwords safely via password_ref (from request_secret) or password_env without plaintext in chat.",
		Params: tools.Schema(map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{"list", "get", "test", "create", "update", "delete", "sync_schema", "discover_sls", "upsert_glossary", "upsert_verified", "set_agent_access"},
			},
			"id":                        tools.Prop("string", "Data source ID or exact name."),
			"name":                      tools.Prop("string", "Display name of the data source."),
			"driver":                    map[string]any{"type": "string", "enum": []string{"mysql", "postgres", "clickhouse", "elasticsearch", "aliyun_sls", "sqlite"}},
			"env":                       map[string]any{"type": "string", "enum": []string{"prod", "staging", "warehouse", "local"}},
			"description":               tools.Prop("string", "Business purpose description."),
			"enabled":                   tools.Prop("boolean", "Whether the data source is enabled."),
			"host":                      tools.Prop("string", "Database host (or Aliyun SLS region endpoint)."),
			"port":                      tools.Prop("integer", "Database port."),
			"database":                  tools.Prop("string", "Database name (or Aliyun SLS project)."),
			"schema":                    tools.Prop("string", "Default PostgreSQL schema."),
			"username":                  tools.Prop("string", "Username or AccessKey ID."),
			"password_ref":              tools.Prop("string", "Vault or env credential reference, e.g. 'vault:crewbase/prod_db_pw' returned by request_secret."),
			"password_env":              tools.Prop("string", "Host environment variable holding the password/secret, e.g. 'PROD_DB_PASSWORD'."),
			"clear_password":            tools.Prop("boolean", "Remove stored password on update."),
			"tls_mode":                  tools.Prop("string", "TLS mode: disable | prefer | require | skip-verify | verify-ca | verify-full."),
			"url":                       tools.Prop("string", "Elasticsearch / ClickHouse base URL, or SQLite file path (~ supported)."),
			"csv_path":                  tools.Prop("string", "Local CSV/TSV file path to auto-import into SQLite (~ supported)."),
			"auth_type":                 tools.Prop("string", "Auth type: none | basic | apikey | bearer."),
			"default_logstore":          tools.Prop("string", "Default Aliyun SLS logstore."),
			"allow_agent_target_switch": tools.Prop("boolean", "Allow agents to query other logstores/databases on this connection."),
			"max_rows":                  tools.Prop("integer", "Max rows per query (default 500)."),
			"timeout_sec":               tools.Prop("integer", "Query timeout in seconds (default 15)."),
			"allow_tables":              strList,
			"deny_tables":               strList,
			"agents":                    strList,
			"excluded_agents":           strList,
			"disable_agent_access":      tools.Prop("boolean", "Disable agent query access completely."),
			"auto_sync_schema":          tools.Prop("boolean", "Automatically sync table/column schema right after create/update (default true)."),
			"glossary_term": tools.Schema(map[string]any{
				"id":         tools.Prop("string", "Optional glossary term ID (updates matching ID or Term)."),
				"term":       tools.Prop("string", "Business term name."),
				"definition": tools.Prop("string", "Authoritative business definition / calculation rule."),
				"tables":     strList,
				"example":    tools.Prop("string", "Optional SQL/DSL snippet or example."),
			}, "term", "definition"),
			"verified_query": tools.Schema(map[string]any{
				"id":       tools.Prop("string", "Optional verified query ID (updates matching ID or Question)."),
				"question": tools.Prop("string", "Natural-language question or metric label."),
				"query":    tools.Prop("string", "Verified SQL / DSL query."),
				"database": tools.Prop("string", "Optional target database."),
				"project":  tools.Prop("string", "Optional SLS project."),
				"index":    tools.Prop("string", "Optional ES index or SLS logstore."),
				"note":     tools.Prop("string", "Optional usage note."),
			}, "question", "query"),
		}, "action"),
		Execute: s.execDatasources,
	}
}

func (s *Service) execDatasources(ctx context.Context, call tools.Call) (tools.Result, error) {
	if err := s.authorize(call); err != nil {
		return tools.Errorf("%v", err), nil
	}
	svc, ok := kernel.Lookup[*datasources.Service](s.c, datasources.ServiceKey)
	if !ok {
		return tools.Errorf("datasources service is not loaded in this profile"), nil
	}

	var args struct {
		Action                 string                     `json:"action"`
		ID                     string                     `json:"id"`
		Name                   *string                    `json:"name"`
		Driver                 *string                    `json:"driver"`
		Env                    *string                    `json:"env"`
		Description            *string                    `json:"description"`
		Enabled                *bool                      `json:"enabled"`
		Host                   *string                    `json:"host"`
		Port                   *int                       `json:"port"`
		Database               *string                    `json:"database"`
		Schema                 *string                    `json:"schema"`
		Username               *string                    `json:"username"`
		PasswordRef            string                     `json:"password_ref"`
		PasswordEnv            string                     `json:"password_env"`
		ClearPassword          bool                       `json:"clear_password"`
		TLSMode                *string                    `json:"tls_mode"`
		URL                    *string                    `json:"url"`
		CSVPath                *string                    `json:"csv_path"`
		AuthType               *string                    `json:"auth_type"`
		DefaultLogstore        *string                    `json:"default_logstore"`
		AllowAgentTargetSwitch *bool                      `json:"allow_agent_target_switch"`
		MaxRows                *int                       `json:"max_rows"`
		TimeoutSec             *int                       `json:"timeout_sec"`
		AllowTables            *[]string                  `json:"allow_tables"`
		DenyTables             *[]string                  `json:"deny_tables"`
		Agents                 *[]string                  `json:"agents"`
		ExcludedAgents         *[]string                  `json:"excluded_agents"`
		DisableAgentAccess     *bool                      `json:"disable_agent_access"`
		AutoSyncSchema         *bool                      `json:"auto_sync_schema"`
		GlossaryTerm           *datasources.GlossaryTerm  `json:"glossary_term"`
		VerifiedQuery          *datasources.VerifiedQuery `json:"verified_query"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}

	findDS := func(ref string) (datasources.DataSourceView, *datasources.SchemaSnapshot, bool) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return datasources.DataSourceView{}, nil, false
		}
		if v, snap, ok := svc.Get(ref); ok {
			return v, snap, true
		}
		for _, item := range svc.List() {
			if strings.EqualFold(item.Name, ref) {
				return svc.Get(item.ID)
			}
		}
		return datasources.DataSourceView{}, nil, false
	}

	applyOverrides := func(cfg *datasources.DataSourceConfig) {
		if args.Name != nil {
			cfg.Name = strings.TrimSpace(*args.Name)
		}
		if args.Driver != nil {
			cfg.Driver = datasources.DriverKind(strings.TrimSpace(*args.Driver))
		}
		if args.Env != nil {
			cfg.Env = strings.TrimSpace(*args.Env)
		}
		if args.Description != nil {
			cfg.Description = *args.Description
		}
		if args.Enabled != nil {
			cfg.Enabled = *args.Enabled
		}
		if args.Host != nil {
			cfg.Host = strings.TrimSpace(*args.Host)
		}
		if args.Port != nil {
			cfg.Port = *args.Port
		}
		if args.Database != nil {
			cfg.Database = strings.TrimSpace(*args.Database)
		}
		if args.Schema != nil {
			cfg.Schema = strings.TrimSpace(*args.Schema)
		}
		if args.Username != nil {
			cfg.Username = strings.TrimSpace(*args.Username)
		}
		if args.TLSMode != nil {
			cfg.TLSMode = strings.TrimSpace(*args.TLSMode)
		}
		if args.URL != nil {
			u := strings.TrimSpace(*args.URL)
			if !strings.Contains(u, "://") && u != "" {
				u = toolsbasic.ExpandHome(u)
			}
			cfg.URL = u
		}
		if args.CSVPath != nil {
			p := strings.TrimSpace(*args.CSVPath)
			if p != "" {
				p = toolsbasic.ExpandHome(p)
			}
			cfg.CSVPath = p
		}
		if args.AuthType != nil {
			cfg.AuthType = strings.TrimSpace(*args.AuthType)
		}
		if args.DefaultLogstore != nil {
			cfg.DefaultLogstore = strings.TrimSpace(*args.DefaultLogstore)
		}
		if args.AllowAgentTargetSwitch != nil {
			cfg.AllowAgentTargetSwitch = *args.AllowAgentTargetSwitch
		}
		if args.MaxRows != nil {
			cfg.MaxRows = *args.MaxRows
		}
		if args.TimeoutSec != nil {
			cfg.TimeoutSec = *args.TimeoutSec
		}
		if args.AllowTables != nil {
			cfg.AllowTables = slices.Clone(*args.AllowTables)
		}
		if args.DenyTables != nil {
			cfg.DenyTables = slices.Clone(*args.DenyTables)
		}
		if args.Agents != nil {
			cfg.Agents = slices.Clone(*args.Agents)
		}
		if args.ExcludedAgents != nil {
			cfg.ExcludedAgents = slices.Clone(*args.ExcludedAgents)
		}
		if args.DisableAgentAccess != nil {
			cfg.DisableAgentAccess = *args.DisableAgentAccess
		}
	}

	switch args.Action {
	case "list":
		list := svc.List()
		return jsonResult(map[string]any{"count": len(list), "datasources": list}), nil

	case "get":
		v, snap, found := findDS(args.ID)
		if !found {
			return tools.Errorf("data source %q not found", args.ID), nil
		}
		var tables []string
		if snap != nil {
			for _, tb := range snap.Tables {
				tables = append(tables, tb.Name)
				if len(tables) >= 100 {
					break
				}
			}
		}
		return jsonResult(map[string]any{"datasource": v, "tablesPreview": tables}), nil

	case "test":
		var cfg datasources.DataSourceConfig
		if args.ID != "" {
			if existing, _, found := findDS(args.ID); found {
				cfg = existing.DataSourceConfig
			} else {
				cfg.ID = strings.TrimSpace(args.ID)
			}
		}
		applyOverrides(&cfg)
		pwRef, err := normalizeSecretRef(args.PasswordRef, args.PasswordEnv)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		if pwRef != "" {
			cfg.PasswordRef = pwRef
		}
		return jsonResult(svc.Test(ctx, datasources.SaveRequest{DataSourceConfig: cfg, ClearPassword: args.ClearPassword})), nil

	case "create":
		var cfg datasources.DataSourceConfig
		cfg.ID = strings.TrimSpace(args.ID)
		cfg.Enabled = true
		applyOverrides(&cfg)
		pwRef, err := normalizeSecretRef(args.PasswordRef, args.PasswordEnv)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		if pwRef != "" {
			cfg.PasswordRef = pwRef
		}
		v, err := svc.Create(datasources.SaveRequest{DataSourceConfig: cfg})
		if err != nil {
			return tools.Errorf("create data source: %v", err), nil
		}
		var syncNote string
		if args.AutoSyncSchema == nil || *args.AutoSyncSchema {
			if snap, serr := svc.SyncSchema(ctx, v.ID); serr != nil {
				syncNote = serr.Error()
			} else if snap != nil {
				v, _, _ = svc.Get(v.ID)
			}
		}
		s.recordAudit("control/datasource.create", map[string]any{"id": v.ID, "name": v.Name, "driver": v.Driver})
		return jsonResult(map[string]any{"created": true, "datasource": v, "syncWarning": syncNote}), nil

	case "update":
		existing, _, found := findDS(args.ID)
		if !found {
			return tools.Errorf("data source %q not found", args.ID), nil
		}
		cfg := existing.DataSourceConfig
		applyOverrides(&cfg)
		pwRef, err := normalizeSecretRef(args.PasswordRef, args.PasswordEnv)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		if pwRef != "" {
			cfg.PasswordRef = pwRef
		}
		v, err := svc.Update(existing.ID, datasources.SaveRequest{DataSourceConfig: cfg, ClearPassword: args.ClearPassword})
		if err != nil {
			return tools.Errorf("update data source: %v", err), nil
		}
		var syncNote string
		if args.AutoSyncSchema != nil && *args.AutoSyncSchema {
			if _, serr := svc.SyncSchema(ctx, v.ID); serr != nil {
				syncNote = serr.Error()
			} else {
				v, _, _ = svc.Get(v.ID)
			}
		}
		s.recordAudit("control/datasource.update", map[string]any{"id": v.ID, "name": v.Name})
		return jsonResult(map[string]any{"updated": true, "datasource": v, "syncWarning": syncNote}), nil

	case "sync_schema":
		existing, _, found := findDS(args.ID)
		if !found {
			return tools.Errorf("data source %q not found", args.ID), nil
		}
		snap, err := svc.SyncSchema(ctx, existing.ID)
		if err != nil {
			return tools.Errorf("sync schema: %v", err), nil
		}
		count := 0
		if snap != nil {
			count = len(snap.Tables)
		}
		return jsonResult(map[string]any{"ok": true, "id": existing.ID, "tables": count}), nil

	case "discover_sls":
		pwRef, err := normalizeSecretRef(args.PasswordRef, args.PasswordEnv)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		req := datasources.SLSDiscoveryRequest{ID: strings.TrimSpace(args.ID)}
		if args.Host != nil {
			req.Endpoint = strings.TrimSpace(*args.Host)
		}
		if args.Database != nil {
			req.Project = strings.TrimSpace(*args.Database)
		}
		if args.Username != nil {
			req.Username = strings.TrimSpace(*args.Username)
		}
		if pwRef != "" {
			cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
			if !ok {
				return tools.Errorf("credentials vault unavailable"), nil
			}
			pw, err := cs.Resolve(ctx, pwRef)
			if err != nil {
				return tools.Errorf("resolve %s: %v", pwRef, err), nil
			}
			req.Password = pw
		}
		return jsonResult(svc.DiscoverSLS(ctx, req)), nil

	case "upsert_glossary":
		existing, _, found := findDS(args.ID)
		if !found {
			return tools.Errorf("data source %q not found", args.ID), nil
		}
		if args.GlossaryTerm == nil || strings.TrimSpace(args.GlossaryTerm.Term) == "" {
			return tools.Errorf("glossary_term with term and definition is required"), nil
		}
		cfg := existing.DataSourceConfig
		term := *args.GlossaryTerm
		replaced := false
		for i := range cfg.Glossary {
			if (term.ID != "" && cfg.Glossary[i].ID == term.ID) || strings.EqualFold(cfg.Glossary[i].Term, term.Term) {
				term.ID = cfg.Glossary[i].ID
				cfg.Glossary[i] = term
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Glossary = append(cfg.Glossary, term)
		}
		v, err := svc.Update(existing.ID, datasources.SaveRequest{DataSourceConfig: cfg})
		if err != nil {
			return tools.Errorf("upsert glossary: %v", err), nil
		}
		return jsonResult(map[string]any{"ok": true, "datasource": v.ID, "glossaryCount": len(v.Glossary)}), nil

	case "upsert_verified":
		existing, _, found := findDS(args.ID)
		if !found {
			return tools.Errorf("data source %q not found", args.ID), nil
		}
		if args.VerifiedQuery == nil || strings.TrimSpace(args.VerifiedQuery.Question) == "" || strings.TrimSpace(args.VerifiedQuery.Query) == "" {
			return tools.Errorf("verified_query with question and query is required"), nil
		}
		cfg := existing.DataSourceConfig
		vq := *args.VerifiedQuery
		replaced := false
		for i := range cfg.Verified {
			if (vq.ID != "" && cfg.Verified[i].ID == vq.ID) || strings.EqualFold(cfg.Verified[i].Question, vq.Question) {
				vq.ID = cfg.Verified[i].ID
				cfg.Verified[i] = vq
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Verified = append(cfg.Verified, vq)
		}
		v, err := svc.Update(existing.ID, datasources.SaveRequest{DataSourceConfig: cfg})
		if err != nil {
			return tools.Errorf("upsert verified query: %v", err), nil
		}
		return jsonResult(map[string]any{"ok": true, "datasource": v.ID, "verifiedCount": len(v.Verified)}), nil

	case "set_agent_access":
		existing, _, found := findDS(args.ID)
		if !found {
			return tools.Errorf("data source %q not found", args.ID), nil
		}
		cfg := existing.DataSourceConfig
		if args.DisableAgentAccess != nil && *args.DisableAgentAccess {
			cfg.DisableAgentAccess = true
			cfg.Agents, cfg.ExcludedAgents = nil, nil
		} else if args.Agents != nil {
			cfg.DisableAgentAccess = false
			cfg.Agents = slices.Clone(*args.Agents)
			cfg.ExcludedAgents = nil
		} else if args.ExcludedAgents != nil {
			cfg.DisableAgentAccess = false
			cfg.ExcludedAgents = slices.Clone(*args.ExcludedAgents)
			cfg.Agents = nil
		} else {
			cfg.DisableAgentAccess = false
			cfg.Agents, cfg.ExcludedAgents = nil, nil
		}
		v, err := svc.Update(existing.ID, datasources.SaveRequest{DataSourceConfig: cfg})
		if err != nil {
			return tools.Errorf("set agent access: %v", err), nil
		}
		return jsonResult(map[string]any{"ok": true, "datasource": v}), nil

	case "delete":
		existing, _, found := findDS(args.ID)
		if !found {
			return tools.Errorf("data source %q not found", args.ID), nil
		}
		snapID, err := s.deleteWithSnapshot(ctx, "datasource", existing.ID, func() error { return svc.Delete(existing.ID) })
		if err != nil {
			return tools.Errorf("delete data source: %v", err), nil
		}
		s.recordAudit("control/datasource.delete", map[string]any{"id": existing.ID, "name": existing.Name, "snapshot": snapID})
		return jsonResult(map[string]any{"deleted": true, "id": existing.ID, "snapshot": snapID}), nil

	default:
		return tools.Errorf("unknown action %q", args.Action), nil
	}
}
