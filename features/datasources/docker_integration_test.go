package datasources

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
)

func newTestService(t *testing.T) (*Service, string) {
	t.Helper()
	root := t.TempDir()
	creds := credentials.New()
	v, err := credentials.OpenVault(root)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	creds.UseVault(v)
	svc, err := NewService(root, creds, nil)
	if err != nil {
		t.Fatal(err)
	}
	return svc, root
}

func requireDockerTests(t *testing.T) {
	t.Helper()
	if os.Getenv("CREWBASE_DOCKER_TESTS") != "1" {
		t.Skip("set CREWBASE_DOCKER_TESTS=1 to run real Docker container integration tests")
	}
}

func waitUntil(t *testing.T, name string, timeout time.Duration, fn func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := fn(); err == nil {
			return
		} else {
			lastErr = err
		}
		time.Sleep(1 * time.Second)
	}
	t.Fatalf("%s did not become ready within %s: %v", name, timeout, lastErr)
}

// Verify the active database on the server, including after a round trip
// through the pool. A matching label on the response alone is insufficient.
func checkDatabaseSwitch(t *testing.T, svc *Service, ds DataSourceView, other, query string) {
	t.Helper()
	opts := svc.QueryTargets(t.Context(), ds.ID)
	if !slices.Contains(opts.Names, other) || !slices.Contains(opts.Names, ds.Database) {
		t.Fatalf("missing database options: %+v", opts)
	}
	for _, target := range []string{"", other, ""} {
		want := target
		if want == "" {
			want = ds.Database
		}
		result, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Database: target, Query: query}, "user", "", "", "")
		if err != nil || result.Database != want || len(result.Rows) != 1 || result.Rows[0][0] != want {
			t.Fatalf("expected database %q, got %+v, %v", want, result, err)
		}
	}
}

func checkCatalogTable(t *testing.T, svc *Service, ds DataSourceView, name, column string) {
	t.Helper()
	q := CatalogRequest{Datasource: ds.ID, Kind: "tables", Query: name}
	if ds.Driver == DriverPostgres {
		p, err := svc.ListTargets(t.Context(), "reader", CatalogRequest{Datasource: ds.ID, Kind: "schemas"})
		if err != nil || !slices.Contains(p.Names, "billing") || !slices.Contains(p.Names, "support") {
			t.Fatal(p, err)
		}
		q.Schema = "billing"
	}
	p, err := svc.ListTargets(t.Context(), "reader", q)
	if err != nil || p.Total != 1 || p.Names[0] != name {
		t.Fatal(p, err)
	}
	res := catalogCall(t, svc, "ds_describe", "reader", map[string]any{"datasource": ds.ID, "targets": []string{name}})
	if res.IsError || !strings.Contains(res.Content, column) {
		t.Fatalf("missing column %s in %s", column, res.Content)
	}
}

func TestDockerMySQL84(t *testing.T) {
	requireDockerTests(t)
	ctx := context.Background()

	// Wait for MySQL 8.4 container on 127.0.0.1:13306 and seed realistic enterprise e-commerce data.
	var adminDB *sql.DB
	waitUntil(t, "mysql:8.4", 45*time.Second, func() error {
		db, err := sql.Open("mysql", "root:rootpass@tcp(127.0.0.1:13306)/shop?multiStatements=true&parseTime=true")
		if err != nil {
			return err
		}
		if err := db.PingContext(ctx); err != nil {
			_ = db.Close()
			return err
		}
		adminDB = db
		return nil
	})
	defer adminDB.Close()

	seedSQL := `
		DROP TABLE IF EXISTS refunds;
		DROP TABLE IF EXISTS orders;
		DROP TABLE IF EXISTS users;

		CREATE TABLE users (
			id BIGINT PRIMARY KEY,
			name VARCHAR(64) NOT NULL COMMENT '客户姓名',
			phone VARCHAR(32) NOT NULL COMMENT '手机号',
			email VARCHAR(128) NOT NULL COMMENT '邮箱',
			is_test TINYINT NOT NULL DEFAULT 0 COMMENT '是否测试账号'
		) COMMENT='企业客户主表';

		CREATE TABLE orders (
			id BIGINT PRIMARY KEY,
			user_id BIGINT NOT NULL COMMENT '下单客户ID',
			channel VARCHAR(32) NOT NULL COMMENT '成交渠道',
			status VARCHAR(32) NOT NULL COMMENT '订单状态',
			pay_amount DECIMAL(12,2) NOT NULL COMMENT '实付金额(元)',
			is_test TINYINT NOT NULL DEFAULT 0 COMMENT '是否测试单',
			created_at DATETIME NOT NULL COMMENT '下单时间',
			CONSTRAINT fk_orders_user FOREIGN KEY (user_id) REFERENCES users(id)
		) COMMENT='电商订单明细表';

		CREATE TABLE refunds (
			id BIGINT PRIMARY KEY,
			order_id BIGINT NOT NULL,
			refund_amount DECIMAL(12,2) NOT NULL,
			CONSTRAINT fk_refunds_order FOREIGN KEY (order_id) REFERENCES orders(id)
		) COMMENT='退款记录表';

		INSERT INTO users VALUES
			(1, '张伟', '13812345678', 'zhangwei@acme.com', 0),
			(2, '李敏', '13987654321', 'limin@acme.com', 0),
			(3, 'QA测试', '13000000000', 'qa@acme.com', 1);

		INSERT INTO orders VALUES
			(101, 1, 'web', 'paid', 1200.50, 0, '2026-12-01 10:00:00'),
			(102, 1, 'app', 'completed', 800.25, 0, '2026-12-02 14:30:00'),
			(103, 2, 'web', 'paid', 500.00, 0, '2026-12-03 09:15:00'),
			(104, 2, 'miniapp', 'cancelled', 999.00, 0, '2026-12-04 11:00:00'),
			(105, 3, 'web', 'paid', 9999.99, 1, '2026-12-05 16:00:00');

		INSERT INTO refunds VALUES (1, 101, 200.50);

		CREATE USER IF NOT EXISTS 'ro_analyst'@'%' IDENTIFIED BY 'ropass';
		GRANT SELECT ON shop.* TO 'ro_analyst'@'%';
		FLUSH PRIVILEGES;
	`
	if _, err := adminDB.ExecContext(ctx, seedSQL); err != nil {
		t.Fatalf("seed MySQL failed: %v", err)
	}

	svc, root := newTestService(t)

	// 1. Test privilege detection on root (writable_guarded) vs ro_analyst (readonly)
	rootTest := svc.Test(ctx, SaveRequest{
		DataSourceConfig: DataSourceConfig{Name: "Root", Driver: DriverMySQL, Host: "127.0.0.1", Port: 13306, Database: "shop", Username: "root"},
		Password:         "rootpass",
	})
	if !rootTest.OK || rootTest.PrivilegeNote != "writable_guarded" {
		t.Fatalf("expected root OK + writable_guarded, got %+v", rootTest)
	}

	// 2. Create production read-only source with Vault password + business glossary + verified query
	ds, err := svc.Create(SaveRequest{
		DataSourceConfig: DataSourceConfig{
			Name:        "电商订单生产从库",
			Driver:      DriverMySQL,
			Env:         "prod",
			Description: "电商客户、订单与退款明细",
			Host:        "127.0.0.1",
			Port:        13306,
			Database:    "shop",
			Username:    "ro_analyst",
			AutoMaskPII: true,
			MaxRows:     500,
			TimeoutSec:  15,
			Glossary: []GlossaryTerm{
				{Term: "有效GMV", Definition: "orders 表中 status IN ('paid','completed') AND is_test = 0 的 SUM(pay_amount)", Tables: []string{"orders"}},
				{Term: "净GMV", Definition: "有效GMV 减去关联 refunds 表的 SUM(refund_amount)", Tables: []string{"orders", "refunds"}},
			},
			Verified: []VerifiedQuery{
				{
					Question: "按渠道统计有效GMV和订单数",
					Query:    "SELECT channel, COUNT(*) AS order_cnt, SUM(pay_amount) AS gmv FROM orders WHERE status IN ('paid','completed') AND is_test = 0 GROUP BY channel ORDER BY gmv DESC",
					Note:     "严格剔除 is_test=1 与 cancelled 订单",
				},
			},
		},
		Password: "ropass",
	})
	if err != nil {
		t.Fatalf("create mysql ds failed: %v", err)
	}

	checkCatalogTable(t, svc, ds, "orders", "pay_amount")
	checkDatabaseSwitch(t, svc, ds, "information_schema", "SELECT DATABASE() AS db_name")
	roTest := svc.Test(ctx, SaveRequest{DataSourceConfig: ds.DataSourceConfig})
	if !roTest.OK || roTest.PrivilegeNote != "readonly" || roTest.TableCount != 3 {
		t.Fatalf("expected ro_analyst OK + readonly + 3 tables, got %+v", roTest)
	}

	// 3. Schema sync: verify FK, Chinese comments, enum samples, auto-PII
	snap, err := svc.SyncSchema(ctx, ds.ID)
	if err != nil || len(snap.Tables) != 3 {
		t.Fatalf("sync schema failed: err=%v tables=%d", err, len(snap.Tables))
	}
	var ordersTbl, usersTbl *TableSchema
	for i := range snap.Tables {
		if snap.Tables[i].Name == "orders" {
			ordersTbl = &snap.Tables[i]
		}
		if snap.Tables[i].Name == "users" {
			usersTbl = &snap.Tables[i]
		}
	}
	if ordersTbl == nil || usersTbl == nil {
		t.Fatalf("missing expected tables in %+v", snap.Tables)
	}
	if !strings.Contains(ordersTbl.Comment, "电商订单") {
		t.Fatalf("expected Chinese table comment, got %q", ordersTbl.Comment)
	}
	foundFK, foundSamples := false, false
	for _, c := range ordersTbl.Columns {
		if c.Name == "user_id" && c.ForeignKey == "users.id" {
			foundFK = true
		}
		if c.Name == "channel" && len(c.Samples) == 3 {
			foundSamples = true
		}
	}
	if !foundFK || !foundSamples {
		t.Fatalf("expected FK and 3 channel samples, got fk=%v samples=%v cols=%+v", foundFK, foundSamples, ordersTbl.Columns)
	}

	// 4. Data accuracy: DECIMAL(12,2) net GMV by channel (web: 1200.50+500-200.50 = 1500.00, app: 800.25)
	gmvRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Query: `SELECT o.channel,
		               COUNT(DISTINCT o.id) AS orders_cnt,
		               SUM(o.pay_amount) AS gross_gmv,
		               SUM(o.pay_amount) - COALESCE(SUM(r.refund_amount), 0) AS net_gmv
		        FROM orders o
		        LEFT JOIN refunds r ON r.order_id = o.id
		        WHERE o.status IN ('paid', 'completed') AND o.is_test = 0
		        GROUP BY o.channel
		        ORDER BY net_gmv DESC`,
		Explain: true,
	}, "agent:analyst", "analyst", "s1", root)
	if err != nil {
		t.Fatalf("MySQL GMV query failed: %v", err)
	}
	if gmvRes.RowCount != 2 || gmvRes.Explain == "" {
		t.Fatalf("expected 2 rows + EXPLAIN, got %+v", gmvRes)
	}
	// Check exact numeric float values (NOT string/base64!)
	if gmvRes.Rows[0][0] != "web" || math.Abs(gmvRes.Rows[0][2].(float64)-1700.50) > 1e-6 || math.Abs(gmvRes.Rows[0][3].(float64)-1500.00) > 1e-6 {
		t.Fatalf("web GMV mismatch: %+v", gmvRes.Rows[0])
	}
	if gmvRes.Rows[1][0] != "app" || math.Abs(gmvRes.Rows[1][3].(float64)-800.25) > 1e-6 {
		t.Fatalf("app GMV mismatch: %+v", gmvRes.Rows[1])
	}

	// 5. PII masking verification
	userRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Query: "SELECT id, name, phone, email FROM users WHERE is_test = 0 ORDER BY id",
	}, "agent:analyst", "analyst", "s1", root)
	if err != nil {
		t.Fatalf("users query failed: %v", err)
	}
	if userRes.Rows[0][2] != "138****5678" || userRes.Rows[0][3] != "z***@acme.com" {
		t.Fatalf("expected masked phone & email, got %+v", userRes.Rows[0])
	}

	// 6. Truncation & read-only guardrails
	truncRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT id FROM orders ORDER BY id", Limit: 2}, "user:test", "", "", "")
	if err != nil || truncRes.RowCount != 2 || !truncRes.Truncated {
		t.Fatalf("expected truncated 2 rows, got err=%v res=%+v", err, truncRes)
	}
	for _, bad := range []string{"DELETE FROM orders", "DROP TABLE users", "SELECT 1; DROP TABLE orders", "SELECT * FROM orders FOR UPDATE", "SELECT SLEEP(3)"} {
		if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: bad}, "agent:a", "", "", ""); err == nil {
			t.Fatalf("expected %q to be blocked", bad)
		}
	}

	// 7. Semantic search accuracy (Chinese business question)
	hit := SearchSchema(ds.DataSourceConfig, snap, "渠道 有效GMV 退款", 5)
	if len(hit.Tables) == 0 || len(hit.Glossary) == 0 || len(hit.Verified) == 0 {
		t.Fatalf("expected semantic recall of tables + glossary + verified query, got %+v", hit)
	}
}

func TestDockerPostgres17(t *testing.T) {
	requireDockerTests(t)
	ctx := context.Background()

	var adminDB *sql.DB
	waitUntil(t, "postgres:17", 45*time.Second, func() error {
		db, err := sql.Open("pgx", "postgres://postgres:pgpass@127.0.0.1:15432/saas?sslmode=disable")
		if err != nil {
			return err
		}
		if err := db.PingContext(ctx); err != nil {
			_ = db.Close()
			return err
		}
		adminDB = db
		return nil
	})
	defer adminDB.Close()

	seedSQL := `
		DROP SCHEMA IF EXISTS support CASCADE;
		DROP SCHEMA IF EXISTS billing CASCADE;
		CREATE SCHEMA billing;
		CREATE SCHEMA support;

		CREATE TABLE billing.subscriptions (
			id SERIAL PRIMARY KEY,
			org_name TEXT NOT NULL,
			plan_tier TEXT NOT NULL,
			status TEXT NOT NULL,
			mrr NUMERIC(10,2) NOT NULL,
			metadata JSONB NOT NULL
		);
		COMMENT ON TABLE billing.subscriptions IS '企业SaaS订阅合同表';
		COMMENT ON COLUMN billing.subscriptions.mrr IS '月度经常性收入(美元)';

		CREATE TABLE support.tickets (
			id SERIAL PRIMARY KEY,
			sub_id INT REFERENCES billing.subscriptions(id),
			priority TEXT NOT NULL,
			requester_email TEXT NOT NULL,
			resolved BOOLEAN NOT NULL
		);
		COMMENT ON TABLE support.tickets IS '企业客户工单表';

		INSERT INTO billing.subscriptions (org_name, plan_tier, status, mrr, metadata) VALUES
			('Acme Corp', 'enterprise', 'active', 4500.00, '{"region":"APAC","seats":120}'),
			('Globex', 'pro', 'active', 1200.50, '{"region":"APAC","seats":35}'),
			('Initech', 'enterprise', 'churned', 3000.00, '{"region":"US","seats":80}'),
			('Umbrella', 'pro', 'active', 950.25, '{"region":"US","seats":25}');

		INSERT INTO support.tickets (sub_id, priority, requester_email, resolved) VALUES
			(1, 'p0', 'cto@acme.com', true),
			(1, 'p1', 'ops@acme.com', false),
			(2, 'p2', 'admin@globex.io', true);
	`
	if _, err := adminDB.ExecContext(ctx, seedSQL); err != nil {
		t.Fatalf("seed PG failed: %v", err)
	}

	svc, _ := newTestService(t)
	ds, err := svc.Create(SaveRequest{
		DataSourceConfig: DataSourceConfig{
			Name:        "SaaS 订阅与工单库",
			Driver:      DriverPostgres,
			Env:         "prod",
			Host:        "127.0.0.1",
			Port:        15432,
			Database:    "saas",
			Username:    "postgres",
			AutoMaskPII: true,
		},
		Password: "pgpass",
	})
	if err != nil {
		t.Fatal(err)
	}

	checkCatalogTable(t, svc, ds, "billing.subscriptions", "plan_tier")
	checkDatabaseSwitch(t, svc, ds, "postgres", "SELECT current_database() AS db_name")
	snap, err := svc.SyncSchema(ctx, ds.ID)
	if err != nil || len(snap.Tables) != 2 {
		t.Fatalf("PG sync failed: err=%v tables=%+v", err, snap)
	}

	// Verify multi-schema enum sampling did NOT truncate to 1 char (CAST AS TEXT!)
	foundFullEnum := false
	foundFK := false
	for _, tb := range snap.Tables {
		if tb.Name == "billing.subscriptions" {
			for _, c := range tb.Columns {
				if c.Name == "plan_tier" {
					for _, sv := range c.Samples {
						if sv == "enterprise" {
							foundFullEnum = true
						}
					}
				}
			}
		}
		if tb.Name == "support.tickets" {
			for _, c := range tb.Columns {
				if c.Name == "sub_id" && c.ForeignKey == "billing.subscriptions.id" {
					foundFK = true
				}
			}
		}
	}
	if !foundFullEnum || !foundFK {
		t.Fatalf("PG introspection missing full enum (%v) or cross-schema FK (%v): %+v", foundFullEnum, foundFK, snap.Tables)
	}

	// Verify JSONB extraction + exact NUMERIC MRR aggregation by region
	res, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Query: `SELECT metadata->>'region' AS region,
		               COUNT(*) AS active_orgs,
		               SUM(mrr) AS active_mrr
		        FROM billing.subscriptions
		        WHERE status = 'active'
		        GROUP BY 1
		        ORDER BY active_mrr DESC`,
	}, "agent:analyst", "", "", "")
	if err != nil {
		t.Fatalf("PG JSONB query failed: %v", err)
	}
	// APAC: 4500 + 1200.50 = 5700.50, US: 950.25
	if res.RowCount != 2 || res.Rows[0][0] != "APAC" || math.Abs(res.Rows[0][2].(float64)-5700.50) > 1e-6 || math.Abs(res.Rows[1][2].(float64)-950.25) > 1e-6 {
		t.Fatalf("PG MRR mismatch: %+v", res.Rows)
	}

	// Verify CTE write injection blocked!
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Query: "WITH d AS (DELETE FROM billing.subscriptions RETURNING *) SELECT * FROM d",
	}, "agent:a", "", "", ""); err == nil {
		t.Fatal("expected PG CTE DELETE to be blocked")
	}

	// Verify cross-schema PII masking on support.tickets
	tRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Query: "SELECT t.priority, t.requester_email, s.org_name FROM support.tickets t JOIN billing.subscriptions s ON s.id = t.sub_id ORDER BY t.id LIMIT 1",
	}, "agent:a", "", "", "")
	if err != nil {
		t.Fatalf("PG join failed: %v", err)
	}
	if tRes.Rows[0][1] != "c***@acme.com" {
		t.Fatalf("expected masked email c***@acme.com, got %+v", tRes.Rows[0])
	}
}

func TestDockerElasticsearch717(t *testing.T) {
	requireDockerTests(t)
	ctx := context.Background()

	esURL := "http://127.0.0.1:19200"
	waitUntil(t, "elasticsearch:7.17", 60*time.Second, func() error {
		resp, err := http.Get(esURL + "/_cluster/health")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		return nil
	})

	// Seed api-logs-2026.12 with explicit text+keyword mapping and real latency docs
	esReq := func(method, path, body string) {
		req, _ := http.NewRequest(method, esURL+path, bytes.NewBufferString(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("ES %s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 300 && method != "DELETE" {
			t.Fatalf("ES %s %s HTTP %d: %s", method, path, resp.StatusCode, string(b))
		}
	}

	esReq("DELETE", "/api-logs-2026.12", "")
	esReq("PUT", "/api-logs-2026.12", `{
		"mappings": {
			"properties": {
				"@timestamp": { "type": "date" },
				"service": { "type": "text", "fields": { "keyword": { "type": "keyword" } } },
				"status_code": { "type": "integer" },
				"latency_ms": { "type": "double" },
				"user_phone": { "type": "keyword" },
				"env": { "type": "keyword" }
			}
		}
	}`)
	bulk := strings.Join([]string{
		`{"index":{"_index":"api-logs-2026.12","_id":"1"}}`,
		`{"@timestamp":"2026-12-10T10:00:00Z","service":"checkout","status_code":200,"latency_ms":120.0,"user_phone":"13811112222","env":"prod"}`,
		`{"index":{"_index":"api-logs-2026.12","_id":"2"}}`,
		`{"@timestamp":"2026-12-10T10:05:00Z","service":"checkout","status_code":502,"latency_ms":480.0,"user_phone":"13922223333","env":"prod"}`,
		`{"index":{"_index":"api-logs-2026.12","_id":"3"}}`,
		`{"@timestamp":"2026-12-10T10:10:00Z","service":"search","status_code":200,"latency_ms":25.0,"user_phone":"13733334444","env":"prod"}`,
		`{"index":{"_index":"api-logs-2026.12","_id":"4"}}`,
		`{"@timestamp":"2026-12-10T10:15:00Z","service":"search","status_code":200,"latency_ms":35.0,"user_phone":"13644445555","env":"prod"}`,
		"",
	}, "\n")
	esReq("POST", "/_bulk?refresh=true", bulk)

	svc, _ := newTestService(t)
	ds, err := svc.Create(SaveRequest{
		DataSourceConfig: DataSourceConfig{
			Name:        "线上接口日志 ES",
			DenyTables:  []string{"internal-*"},
			Driver:      DriverElasticsearch,
			Env:         "prod",
			URL:         esURL,
			AuthType:    "none",
			AutoMaskPII: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	esReq("POST", "/_aliases", `{"actions":[{"add":{"index":"api-logs-2026.12","alias":"payment-live"}}]}`)
	page, err := svc.ListTargets(ctx, "reader", CatalogRequest{Datasource: ds.ID, Kind: "aliases", Query: "payment"})
	if err != nil || !slices.Contains(page.Names, "payment-live") {
		t.Fatalf("missing ES alias: %+v %v", page, err)
	}
	aliasResult, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Index: "payment-live", Query: `{"size":1}`}, "agent", "reader", "", "")
	if err != nil || aliasResult.RowCount != 1 {
		t.Fatalf("expected one result through a permitted ES alias: %v", err)
	}
	if opts := svc.QueryTargets(t.Context(), ds.ID); !slices.Contains(opts.Names, "api-logs-2026.12") {
		t.Fatalf("missing live index: %+v", opts)
	}
	tr := svc.Test(ctx, SaveRequest{DataSourceConfig: ds.DataSourceConfig})
	if !tr.OK || tr.TableCount < 1 {
		t.Fatalf("ES test failed: %+v", tr)
	}

	snap, err := svc.SyncSchema(ctx, ds.ID)
	if err != nil {
		t.Fatalf("ES sync failed: %v", err)
	}
	foundKw := false
	foundPhoneMask := false
	for _, idx := range snap.Tables {
		if idx.Name == "api-logs-2026.12" {
			for _, c := range idx.Columns {
				if c.Name == "service" && c.KeywordPath == "service.keyword" {
					foundKw = true
				}
				if c.Name == "user_phone" && c.AutoMask == MaskPartial {
					foundPhoneMask = true
				}
			}
		}
	}
	if !foundKw || !foundPhoneMask {
		t.Fatalf("ES schema missing service.keyword (%v) or phone mask (%v): %+v", foundKw, foundPhoneMask, snap.Tables)
	}

	// Verify ES terms + avg(latency_ms) aggregation tabular accuracy:
	// checkout avg = (120+480)/2 = 300, search avg = (25+35)/2 = 30
	aggDSL := `{
		"size": 0,
		"aggs": {
			"by_service": {
				"terms": { "field": "service.keyword", "order": { "avg_latency": "desc" } },
				"aggs": {
					"avg_latency": { "avg": { "field": "latency_ms" } }
				}
			}
		}
	}`
	aggRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Index: "api-logs-2026.12", Query: aggDSL}, "agent:a", "", "", "")
	if err != nil {
		t.Fatalf("ES agg query failed: %v", err)
	}
	if aggRes.RowCount != 2 {
		t.Fatalf("expected 2 agg buckets, got %+v", aggRes)
	}
	colIdx := map[string]int{}
	for i, c := range aggRes.Columns {
		colIdx[c.Name] = i
	}
	if aggRes.Rows[0][colIdx["by_service"]] != "checkout" || math.Abs(aggRes.Rows[0][colIdx["avg_latency"]].(float64)-300.0) > 1e-6 {
		t.Fatalf("ES checkout avg mismatch: %+v (cols=%+v)", aggRes.Rows[0], aggRes.Columns)
	}
	if aggRes.Rows[1][colIdx["by_service"]] != "search" || math.Abs(aggRes.Rows[1][colIdx["avg_latency"]].(float64)-30.0) > 1e-6 {
		t.Fatalf("ES search avg mismatch: %+v", aggRes.Rows[1])
	}

	// Verify ES hits query masks user_phone!
	hitsRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Index: "api-logs-2026.12",
		Query: `{"size": 5, "query": {"term": {"status_code": 502}}}`,
	}, "agent:a", "", "", "")
	if err != nil || hitsRes.RowCount != 1 {
		t.Fatalf("ES hits query failed: err=%v res=%+v", err, hitsRes)
	}
	hIdx := map[string]int{}
	for i, c := range hitsRes.Columns {
		hIdx[c.Name] = i
	}
	if hitsRes.Rows[0][hIdx["user_phone"]] != "139****3333" {
		t.Fatalf("expected masked ES user_phone 139****3333, got %v", hitsRes.Rows[0][hIdx["user_phone"]])
	}
}

func TestDockerClickHouse24(t *testing.T) {
	requireDockerTests(t)
	ctx := context.Background()

	chURL := "http://127.0.0.1:18123"
	chExec := func(q string) error {
		req, _ := http.NewRequest("POST", chURL+"/?database=analytics", bytes.NewBufferString(q))
		req.Header.Set("X-ClickHouse-User", "analyst")
		req.Header.Set("X-ClickHouse-Key", "chpass")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 300 {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
		}
		return nil
	}

	waitUntil(t, "clickhouse:24.8", 45*time.Second, func() error {
		return chExec("SELECT 1")
	})

	for _, stmt := range []string{
		`DROP TABLE IF EXISTS analytics.page_views`,
		`CREATE TABLE analytics.page_views (
			ts DateTime,
			channel String,
			revenue Decimal(12, 2),
			user_email String
		) ENGINE = MergeTree ORDER BY ts COMMENT '实时流量与收入宽表'`,
		`INSERT INTO analytics.page_views VALUES
			('2026-12-10 09:00:00', 'organic', 320.50, 'u1@corp.com'),
			('2026-12-10 10:00:00', 'organic', 179.50, 'u2@corp.com'),
			('2026-12-10 11:00:00', 'paid_ads', 1050.25, 'u3@corp.com')`,
	} {
		if err := chExec(stmt); err != nil {
			t.Fatalf("seed ClickHouse failed (%s): %v", stmt, err)
		}
	}

	svc, _ := newTestService(t)
	ds, err := svc.Create(SaveRequest{
		DataSourceConfig: DataSourceConfig{
			Name:        "ClickHouse 实时数仓",
			Driver:      DriverClickHouse,
			Env:         "warehouse",
			Host:        "127.0.0.1",
			Port:        18123,
			Database:    "analytics",
			Username:    "analyst",
			AutoMaskPII: true,
		},
		Password: "chpass",
	})
	if err != nil {
		t.Fatal(err)
	}

	checkCatalogTable(t, svc, ds, "page_views", "revenue")
	checkDatabaseSwitch(t, svc, ds, "system", "SELECT currentDatabase() AS db_name")
	tr := svc.Test(ctx, SaveRequest{DataSourceConfig: ds.DataSourceConfig})
	if !tr.OK || tr.TableCount != 1 {
		t.Fatalf("ClickHouse test failed: %+v", tr)
	}
	snap, err := svc.SyncSchema(ctx, ds.ID)
	if err != nil || len(snap.Tables) != 1 {
		t.Fatalf("ClickHouse sync failed: err=%v snap=%+v", err, snap)
	}

	res, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Query: "SELECT channel, count() AS pv, sum(revenue) AS rev FROM page_views GROUP BY channel ORDER BY rev DESC",
	}, "agent:a", "", "", "")
	if err != nil {
		t.Fatalf("ClickHouse query failed: %v", err)
	}
	rawJSON, _ := json.Marshal(res.Rows)
	// paid_ads = 1050.25 (pv=1), organic = 500.00 (pv=2)
	if res.RowCount != 2 || res.Rows[0][0] != "paid_ads" || math.Abs(res.Rows[0][2].(float64)-1050.25) > 1e-6 || math.Abs(res.Rows[1][2].(float64)-500.00) > 1e-6 {
		t.Fatalf("ClickHouse revenue mismatch: %s", string(rawJSON))
	}

	// Verify PII masking & write blocking
	mRes, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "SELECT channel, user_email FROM page_views ORDER BY ts LIMIT 1"}, "agent:a", "", "", "")
	if err != nil || mRes.Rows[0][1] != "u***@corp.com" {
		t.Fatalf("ClickHouse masking failed: err=%v res=%+v", err, mRes)
	}
	if _, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{Query: "DROP TABLE page_views"}, "agent:a", "", "", ""); err == nil {
		t.Fatal("expected ClickHouse DROP TABLE to be blocked")
	}
}
