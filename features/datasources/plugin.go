package datasources

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/audit"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/lark"
	"github.com/hedeqiang/crewbase/kernel"
)

type Config struct {
	Dir string `json:"dir"`
}

var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/datasources",
	Inject:      []string{tools.ServiceKey},
	Optional:    []string{notify.ServiceKey, gateway.ServiceKey, credentials.ServiceKey, audit.ServiceKey, prompt.ServiceKey, lark.ServiceKey},
	Description: "Enterprise read-only data sources (MySQL, PostgreSQL, Elasticsearch, ClickHouse, Aliyun SLS, SQLite/CSV) with PII masking, schema indexing, business glossary, verified queries, NL2SQL/NL2DSL tools, and Feishu/Lark export.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		creds, _ := kernel.Lookup[*credentials.Service](c, credentials.ServiceKey)
		aud, _ := kernel.Lookup[*audit.Service](c, audit.ServiceKey)
		svc, err := NewService(cfg.Dir, creds, aud)
		if err != nil {
			return err
		}
		c.Defer(svc.Close)
		if larkSvc, ok := kernel.Lookup[*lark.Service](c, lark.ServiceKey); ok {
			svc.SetLarkRunner(larkSvc)
		}
		if err := c.Provide(ServiceKey, svc); err != nil {
			return err
		}

		c.Go(func(ctx context.Context) { svc.watchMetrics(ctx, c) })
		// Register dynamic prompt fragment (emits nothing unless agent has enabled data sources).
		if pa, ok := kernel.Lookup[*prompt.Assembler](c, prompt.ServiceKey); ok {
			pa.Register(c, &prompt.Fragment{
				Name:   "datasources",
				Order:  32,
				Render: svc.RenderPrompt,
			})
		}

		// Register Agent NL2SQL / NL2DSL tools.
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		for _, tl := range svc.agentTools() {
			reg.Register(c, tl)
		}

		// Register Gateway REST API for Settings › Connect › Data Sources.
		if gw, ok := kernel.Lookup[*gateway.Gateway](c, gateway.ServiceKey); ok {
			svc.registerRoutes(c, gw)
			svc.registerMetricRoute(c, gw)
		}
		return nil
	},
})

func (s *Service) registerRoutes(c *kernel.Context, gw *gateway.Gateway) {
	gw.Handle(c, gateway.Route{
		Method: "GET",
		Path:   "/api/datasources",
		Handle: func(_ context.Context, _ *gateway.Request) (any, error) {
			return map[string]any{"datasources": s.List()}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			var req SaveRequest
			if err := r.Decode(&req); err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			v, err := s.Create(req)
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return map[string]any{"datasource": v}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "GET",
		Path:   "/api/datasources/{id}",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			v, snap, ok := s.Get(r.Params["id"])
			if !ok {
				return nil, gateway.NotFound()
			}
			return map[string]any{"datasource": v, "schema": snap}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "PUT",
		Path:   "/api/datasources/{id}",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			var req SaveRequest
			if err := r.Decode(&req); err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			v, err := s.Update(r.Params["id"], req)
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return map[string]any{"datasource": v}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "DELETE",
		Path:   "/api/datasources/{id}",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			if err := s.Delete(r.Params["id"]); err != nil {
				return nil, gateway.NotFound()
			}
			return map[string]any{"ok": true}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/test",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var req SaveRequest
			if err := r.Decode(&req); err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return s.Test(ctx, req), nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/sls/discover",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var req SLSDiscoveryRequest
			if err := r.Decode(&req); err != nil {
				return nil, gateway.BadRequest("invalid SLS discovery request")
			}
			return s.DiscoverSLS(ctx, req), nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "GET", Path: "/api/datasources/{id}/targets",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			return s.QueryTargets(ctx, r.Params["id"]), nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/parse-uri",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			var req struct {
				URI string `json:"uri"`
			}
			if err := r.Decode(&req); err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			parsed, err := ParseConnectionURI(req.URI)
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return parsed, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/upload-file",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			if err := r.HTTP.ParseMultipartForm(100 << 20); err != nil {
				return nil, gateway.BadRequest("multipart form required: %v", err)
			}
			file, hdr, err := r.HTTP.FormFile("file")
			if err != nil {
				return nil, gateway.BadRequest("missing file field: %v", err)
			}
			defer file.Close()
			savedPath, err := s.SaveUpload(hdr.Filename, file)
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return map[string]any{"path": savedPath, "name": hdr.Filename}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/{id}/sync",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			snap, err := s.SyncSchema(ctx, r.Params["id"])
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			v, _, _ := s.Get(r.Params["id"])
			return map[string]any{"datasource": v, "schema": snap}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/{id}/query",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var req QueryRequest
			if err := r.Decode(&req); err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			res, err := s.ExecuteQuery(ctx, r.Params["id"], req, "user:desktop", "", "", "")
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return res, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/{id}/verified",
		Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			var vq VerifiedQuery
			if err := r.Decode(&vq); err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			v, err := s.AddVerified(r.Params["id"], vq)
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return map[string]any{"datasource": v}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "GET",
		Path:   "/api/datasources/lark/status",
		Handle: func(_ context.Context, _ *gateway.Request) (any, error) {
			return s.LarkStatus(), nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "GET",
		Path:   "/api/datasources/lark/chats",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			q := r.HTTP.URL.Query().Get("q")
			as := r.HTTP.URL.Query().Get("as")
			chats, err := s.ListLarkChats(ctx, q, as)
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return map[string]any{"chats": chats}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "GET",
		Path:   "/api/datasources/lark/bitable/tables",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			appRef := r.HTTP.URL.Query().Get("app")
			as := r.HTTP.URL.Query().Get("as")
			tok, tables, err := s.ListLarkBitableTables(ctx, appRef, as)
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return map[string]any{"appToken": tok, "tables": tables}, nil
		},
	})
	gw.Handle(c, gateway.Route{
		Method: "POST",
		Path:   "/api/datasources/lark/send",
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var req LarkSendRequest
			if err := r.Decode(&req); err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			res, err := s.SendToLark(ctx, req, "user:desktop", "", "")
			if err != nil {
				return nil, gateway.BadRequest("%s", err.Error())
			}
			return res, nil
		},
	})
}

func (s *Service) agentTools() []*tools.Tool {
	return []*tools.Tool{
		{
			Name:        "ds_list",
			Description: "List enterprise data sources (MySQL, PostgreSQL, Elasticsearch, ClickHouse, Aliyun SLS, SQLite/CSV) available to you, with engine type, environment, description, table count, and glossary summary.",
			Params:      tools.Schema(map[string]any{}),
			Category:    tools.CategoryRead,
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				list := s.AccessibleByAgent(call.Agent)
				if len(list) == 0 {
					return tools.Text("No enterprise data sources are configured or authorized for this agent. Ask the user to add one in Settings › Connect › Data Sources."), nil
				}
				type item struct {
					Database               string     `json:"database,omitempty"`
					Project                string     `json:"project,omitempty"`
					AllowAgentTargetSwitch bool       `json:"allowAgentTargetSwitch,omitempty"`
					ID                     string     `json:"id"`
					Name                   string     `json:"name"`
					Driver                 DriverKind `json:"driver"`
					Env                    string     `json:"env"`
					Description            string     `json:"description,omitempty"`
					TableCount             int        `json:"tableCount"`
					Glossary               int        `json:"glossaryTerms"`
					Verified               int        `json:"verifiedQueries"`
					Metrics                []string   `json:"metrics,omitempty"`
				}
				out := make([]item, 0, len(list))
				for _, ds := range list {
					var project, database string
					if ds.Driver.usesDatabase() {
						database = ds.Database
					}
					if ds.Driver == DriverAliyunSLS {
						project = ds.Database
					}
					out = append(out, item{
						Database: database, Project: project, AllowAgentTargetSwitch: ds.AllowAgentTargetSwitch,
						ID: ds.ID, Name: ds.Name, Driver: ds.Driver, Env: ds.Env,
						Description: ds.Description, TableCount: ds.TableCount,
						Glossary: len(ds.Glossary), Verified: len(ds.Verified), Metrics: metricNames(ds),
					})
				}
				b, _ := json.MarshalIndent(out, "", "  ")
				return tools.Text(string(b)), nil
			},
		},
		{
			Name: "ds_metric", Description: "Prefer for business metrics listed by ds_list. Uses the reviewed definition and returns complete Beijing calendar days, daily change and evidence. No SQL input.",
			Params:   tools.Schema(map[string]any{"datasource": tools.Prop("string", "Exact source ID"), "question": tools.Prop("string", "Exact metric name or alias and optional window, e.g. 近7天支付成功率")}, "datasource", "question"),
			Category: tools.CategoryRead, Execute: s.metricTool,
		},
		{
			Name:        "ds_search_schema",
			Description: "Search a data source's tables/indices, columns, comments, business glossary definitions, and verified reference queries by keyword or business intent. Always call this before writing SQL or Elasticsearch DSL.",
			Params: tools.Schema(map[string]any{
				"datasource": tools.Prop("string", "Data source ID or name (from ds_list)."),
				"query":      tools.Prop("string", "Keywords or business question (e.g. 'GMV orders refund', 'api latency 5xx'). Leave empty to list top tables & glossary."),
			}, "datasource"),
			Category: tools.CategoryRead,
			Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Datasource string `json:"datasource"`
					Query      string `json:"query"`
				}
				if err := call.Decode(&a); err != nil {
					return tools.Errorf("invalid args: %v", err), nil
				}
				cfg, err := s.resolveByIDOrName(call.Agent, a.Datasource)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				_, snap, _ := s.Get(cfg.ID)
				if snap == nil {
					if synced, syncErr := s.SyncSchema(ctx, cfg.ID); syncErr == nil {
						snap = synced
					}
				}
				hit := SearchSchema(cfg, snap, a.Query, 8)
				// Compact view for LLM context efficiency
				var b strings.Builder
				fmt.Fprintf(&b, "Data source: %s (%s)\n", cfg.Name, cfg.Driver)
				if cfg.Driver.usesDatabase() && cfg.Database != "" {
					fmt.Fprintf(&b, "Schema database: %s\n", cfg.Database)
				}
				if cfg.Driver == DriverAliyunSLS {
					fmt.Fprintf(&b, "Schema project: %s\n", cfg.Database)
				}
				if len(hit.Glossary) > 0 {
					b.WriteString("\n[Business Glossary / Definitions]\n")
					for _, g := range hit.Glossary {
						fmt.Fprintf(&b, "- %s: %s", g.Term, g.Definition)
						if len(g.Tables) > 0 {
							fmt.Fprintf(&b, " (tables: %s)", strings.Join(g.Tables, ", "))
						}
						b.WriteByte('\n')
					}
				}
				if len(hit.Verified) > 0 {
					b.WriteString("\n[Verified Reference Queries]\n")
					for _, v := range hit.Verified {
						fmt.Fprintf(&b, "- Q: %s\n", v.Question)
						if v.Database != "" {
							fmt.Fprintf(&b, "  Database: %s\n", v.Database)
						}
						if v.Project != "" {
							fmt.Fprintf(&b, "  Project: %s\n", v.Project)
						}
						if v.Index != "" {
							fmt.Fprintf(&b, "  Index: %s\n", v.Index)
						}
						fmt.Fprintf(&b, "  Query: %s\n", v.Query)
						if v.Note != "" {
							fmt.Fprintf(&b, "  Note: %s\n", v.Note)
						}
					}
				}
				b.WriteString("\n[Matching Tables / Indices]\n")
				if len(hit.Tables) == 0 {
					b.WriteString("(no schema cached; check connection or sync schema)\n")
				}
				for _, t := range hit.Tables {
					fmt.Fprintf(&b, "- %s (%s, ~%d rows)", t.Name, t.Kind, t.RowCount)
					if t.Comment != "" {
						fmt.Fprintf(&b, " — %s", t.Comment)
					}
					b.WriteByte('\n')
					cols := make([]string, 0, len(t.Columns))
					for _, c := range t.Columns {
						sCol := c.Name + ":" + c.Type
						if c.PrimaryKey {
							sCol += "[PK]"
						}
						if c.ForeignKey != "" {
							sCol += "[FK->" + c.ForeignKey + "]"
						}
						if c.KeywordPath != "" && c.KeywordPath != c.Name {
							sCol += "[agg:" + c.KeywordPath + "]"
						}
						if len(c.Samples) > 0 {
							sCol += "{" + strings.Join(c.Samples, "|") + "}"
						}
						if c.AutoMask != MaskNone {
							sCol += "[masked:" + string(c.AutoMask) + "]"
						}
						cols = append(cols, sCol)
					}
					b.WriteString("  columns: " + strings.Join(cols, ", ") + "\n")
				}
				return tools.Text(b.String()), nil
			},
		},
		{
			Name:        "ds_describe",
			Description: "Inspect full column types, comments, foreign keys, low-cardinality enum sample values, and PII masking rules for specific tables or Elasticsearch indices.",
			Params: tools.Schema(map[string]any{
				"datasource": tools.Prop("string", "Data source ID or name."),
				"targets": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Table or index names to describe (1 to 6).",
				},
			}, "datasource", "targets"),
			Category: tools.CategoryRead,
			Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Datasource string   `json:"datasource"`
					Targets    []string `json:"targets"`
				}
				if err := call.Decode(&a); err != nil {
					return tools.Errorf("invalid args: %v", err), nil
				}
				cfg, err := s.resolveByIDOrName(call.Agent, a.Datasource)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				_, snap, _ := s.Get(cfg.ID)
				if snap == nil {
					if synced, syncErr := s.SyncSchema(ctx, cfg.ID); syncErr == nil {
						snap = synced
					}
				}
				if snap == nil {
					return tools.Errorf("schema unavailable for %q", cfg.Name), nil
				}
				want := map[string]bool{}
				for _, t := range a.Targets {
					want[strings.ToLower(strings.TrimSpace(t))] = true
				}
				var matched []TableSchema
				for _, t := range snap.Tables {
					low := strings.ToLower(t.Name)
					short := low
					if dot := strings.LastIndex(low, "."); dot >= 0 {
						short = low[dot+1:]
					}
					if want[low] || want[short] {
						if CheckTableAccess(t.Name, cfg.AllowTables, cfg.DenyTables) == nil {
							matched = append(matched, t)
						}
					}
				}
				if len(matched) == 0 {
					return tools.Errorf("none of %v found in %q", a.Targets, cfg.Name), nil
				}
				raw, _ := json.MarshalIndent(matched, "", "  ")
				return tools.Text(string(raw)), nil
			},
		},
		{
			Name:        "ds_query",
			Description: "Execute a strictly read-only SQL query (MySQL, PostgreSQL, ClickHouse, SQLite/CSV), Elasticsearch JSON Query DSL, or Aliyun SLS log search / SQL analytics (`* | SELECT ...`). PII columns are automatically masked. Optionally set export_file to save the full masked result as a CSV in your workspace.",
			Params: tools.Schema(map[string]any{
				"datasource": tools.Prop("string", "Data source ID or name."),
				"title":      tools.Prop("string", "Short user-facing title for this result in the user's language. Describe the metric or records and what distinguishes this query. Omit sensitive values. Display only, never part of the query."),
				"query":      tools.Prop("string", "Read-only SQL statement, Elasticsearch JSON Query DSL, or Aliyun SLS query (e.g. 'status >= 500 | SELECT service, count(*) AS cnt GROUP BY service')."),

				"database":    tools.Prop("string", "MySQL, PostgreSQL and ClickHouse only. Defaults to the saved database. Switching requires allowAgentTargetSwitch."),
				"project":     tools.Prop("string", "SLS only. Defaults to the configured Project. Another project requires allowAgentTargetSwitch and an explicit Logstore in index."),
				"index":       tools.Prop("string", "Elasticsearch index/pattern OR Aliyun SLS Logstore name (required for Elasticsearch and for SLS without a default Logstore)."),
				"from":        tools.Prop("string", "Optional start time for Aliyun SLS (e.g. '-15m', '-1h', '-24h', '-7d', RFC3339, or Unix seconds; defaults to '-1h')."),
				"to":          tools.Prop("string", "Optional end time for Aliyun SLS (e.g. 'now', RFC3339, or Unix seconds; defaults to 'now')."),
				"limit":       tools.Prop("integer", "Optional row cap (default 500)."),
				"explain":     tools.Prop("boolean", "Include EXPLAIN query plan for SQL sources."),
				"export_file": tools.Prop("string", "Optional relative CSV file path inside workspace (e.g. 'analysis/orders.csv') to save query results for Python/chart analysis."),
			}, "datasource", "query"),
			Category: tools.CategoryRead,
			Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Datasource string `json:"datasource"`
					Query      string `json:"query"`
					Database   string `json:"database"`
					Project    string `json:"project"`
					Index      string `json:"index"`
					From       string `json:"from"`
					To         string `json:"to"`
					Limit      int    `json:"limit"`
					Explain    bool   `json:"explain"`
					ExportFile string `json:"export_file"`
				}
				if err := call.Decode(&a); err != nil {
					return tools.Errorf("invalid args: %v", err), nil
				}
				cfg, err := s.resolveByIDOrName(call.Agent, a.Datasource)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				sid := ""
				if call.Session != nil {
					sid = call.Session.ID()
				}
				res, err := s.ExecuteQuery(ctx, cfg.ID, QueryRequest{
					Query:      a.Query,
					Database:   a.Database,
					Project:    a.Project,
					Index:      a.Index,
					From:       a.From,
					To:         a.To,
					Limit:      a.Limit,
					Explain:    a.Explain,
					ExportFile: a.ExportFile,
				}, "agent:"+call.Agent, call.Agent, sid, call.Workspace)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				raw, err := json.Marshal(res)
				if err != nil {
					return tools.Errorf("encode result: %v", err), nil
				}
				// Guard against overly huge single JSON payload in LLM context
				if len(raw) > 48000 && len(res.Rows) > 60 {
					trimmed := *res
					trimmed.Rows = res.Rows[:60]
					trimmed.Truncated = true
					trimmed.Warnings = append(trimmed.Warnings, fmt.Sprintf("Inline JSON preview trimmed to 60 of %d rows; use aggregation or export_file for full rows.", len(res.Rows)))
					raw, _ = json.Marshal(&trimmed)
				}
				return tools.Result{Content: string(raw), Data: res}, nil
			},
		},
		{
			Name:        "ds_save_verified",
			Description: "Save a verified natural-language question and its proven SQL/Elasticsearch query to the data source's semantic library so future queries reuse the exact business definition.",
			Params: tools.Schema(map[string]any{
				"datasource": tools.Prop("string", "Data source ID or name."),
				"question":   tools.Prop("string", "Clear natural-language business question this query answers."),
				"query":      tools.Prop("string", "Verified read-only SQL or Elasticsearch JSON DSL."),

				"database": tools.Prop("string", "MySQL, PostgreSQL and ClickHouse only. Defaults to the saved database. Switching requires allowAgentTargetSwitch."),
				"project":  tools.Prop("string", "SLS only. Defaults to the configured Project. Another project requires allowAgentTargetSwitch and an explicit Logstore in index."),
				"index":    tools.Prop("string", "Elasticsearch index name or SLS Logstore."),
				"note":     tools.Prop("string", "Short explanation of metric definition or filter caveats."),
			}, "datasource", "question", "query"),
			Category: tools.CategoryWrite,
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Datasource string `json:"datasource"`
					Question   string `json:"question"`
					Query      string `json:"query"`
					Database   string `json:"database"`
					Project    string `json:"project"`
					Index      string `json:"index"`
					Note       string `json:"note"`
				}
				if err := call.Decode(&a); err != nil {
					return tools.Errorf("invalid args: %v", err), nil
				}
				cfg, err := s.resolveByIDOrName(call.Agent, a.Datasource)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				target, err := resolveQueryTarget(cfg, QueryRequest{Project: a.Project, Database: a.Database, Index: a.Index}, call.Agent)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				a.Database, a.Project, a.Index = target.Database, target.Project, target.Index
				if _, err := s.AddVerified(cfg.ID, VerifiedQuery{
					Question: a.Question,
					Query:    a.Query,
					Database: a.Database,
					Project:  a.Project,
					Index:    a.Index,
					Note:     a.Note,
				}); err != nil {
					return tools.Errorf("%v", err), nil
				}
				return tools.Text(fmt.Sprintf("Saved verified query to %q.", cfg.Name)), nil
			},
		},
		{
			Name:        "ds_send_lark",
			Description: "Deliver masked data source query results directly to Feishu / Lark via host lark-cli: send an interactive IM card to a group/user (`target='im'`), export/append/idempotent-upsert into a Bitable (`target='bitable'`), or create a Cloud Doc report (`target='doc'`). Pass `result_id` from a recent `ds_query` to avoid re-querying, or pass `datasource` + `query` directly.",
			Params: tools.Schema(map[string]any{
				"target":     tools.Prop("string", "Delivery target: 'im' (group/DM interactive card), 'bitable' (multi-dimensional table), or 'doc' (cloud document)."),
				"result_id":  tools.Prop("string", "Optional resultId (qr_...) from a recent ds_query call in this session."),
				"datasource": tools.Prop("string", "Data source ID or name (required if result_id is omitted)."),
				"query":      tools.Prop("string", "Read-only SQL, ES DSL, or SLS query (required if result_id is omitted)."),

				"database":      tools.Prop("string", "MySQL, PostgreSQL and ClickHouse only. Defaults to the saved database. Switching requires allowAgentTargetSwitch."),
				"project":       tools.Prop("string", "SLS only. Defaults to the configured Project. Another project requires allowAgentTargetSwitch and an explicit Logstore in index."),
				"index":         tools.Prop("string", "Optional ES index or Aliyun SLS Logstore name."),
				"from":          tools.Prop("string", "Optional start time for Aliyun SLS (e.g. '-24h')."),
				"to":            tools.Prop("string", "Optional end time for Aliyun SLS (e.g. 'now')."),
				"title":         tools.Prop("string", "Title for the IM card, Bitable app, or Cloud Doc."),
				"summary":       tools.Prop("string", "Concise analytical conclusion / key takeaways shown above the table."),
				"receive_id":    tools.Prop("string", "For target='im': Feishu chat_id (oc_...), open_id (ou_...), or email."),
				"bitable_mode":  tools.Prop("string", "For target='bitable': 'create_app' (new Bitable), 'create_table' (new snapshot sub-table), 'append' (add rows), or 'upsert' (idempotent update-or-insert by key_column; never clears existing rows)."),
				"bitable_app":   tools.Prop("string", "For create_table/append/upsert: existing Feishu Bitable URL or app_token."),
				"bitable_table": tools.Prop("string", "For append/upsert: target table_id (tbl...); for create_app/create_table: new table name."),
				"key_column":    tools.Prop("string", "Required for bitable_mode='upsert': primary key column name used to match existing records."),
				"as":            tools.Prop("string", "Optional lark-cli identity override: 'user' or 'bot'."),
			}, "target"),
			Category: tools.CategoryWrite,
			Classify: func(call tools.Call) (string, string) {
				target := strings.TrimSpace(call.String("target"))
				title := strings.TrimSpace(call.String("title"))
				mode := strings.TrimSpace(call.String("bitable_mode"))
				desc := fmt.Sprintf("ds_send_lark target=%s", target)
				if mode != "" {
					desc += " mode=" + mode
				}
				if title != "" {
					desc += " " + title
				}
				return tools.CategoryWrite, desc
			},
			Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
				var a struct {
					Target       string `json:"target"`
					ResultID     string `json:"result_id"`
					Datasource   string `json:"datasource"`
					Query        string `json:"query"`
					Database     string `json:"database"`
					Project      string `json:"project"`
					Index        string `json:"index"`
					From         string `json:"from"`
					To           string `json:"to"`
					Title        string `json:"title"`
					Summary      string `json:"summary"`
					ReceiveID    string `json:"receive_id"`
					BitableMode  string `json:"bitable_mode"`
					BitableApp   string `json:"bitable_app"`
					BitableTable string `json:"bitable_table"`
					KeyColumn    string `json:"key_column"`
					As           string `json:"as"`
				}
				if err := call.Decode(&a); err != nil {
					return tools.Errorf("invalid args: %v", err), nil
				}
				sid := ""
				if call.Session != nil {
					sid = call.Session.ID()
				}
				res, err := s.SendToLark(ctx, LarkSendRequest{
					Target:       a.Target,
					ResultID:     a.ResultID,
					Datasource:   a.Datasource,
					Query:        a.Query,
					Database:     a.Database,
					Project:      a.Project,
					Index:        a.Index,
					From:         a.From,
					To:           a.To,
					Title:        a.Title,
					Summary:      a.Summary,
					ReceiveID:    a.ReceiveID,
					BitableMode:  a.BitableMode,
					BitableApp:   a.BitableApp,
					BitableTable: a.BitableTable,
					KeyColumn:    a.KeyColumn,
					As:           a.As,
				}, "agent:"+call.Agent, call.Agent, sid)
				if err != nil {
					return tools.Errorf("%v", err), nil
				}
				raw, _ := json.MarshalIndent(res, "", "  ")
				return tools.Result{Content: string(raw), Data: res}, nil
			},
		},
	}
}
