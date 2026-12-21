package datasources

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type recordedLarkCall struct {
	Args  []string
	Stdin string
}

type mockLarkRunner struct {
	mu        sync.Mutex
	enabled   bool
	installed bool
	brand     string
	identity  string
	calls     []recordedLarkCall
	handler   func(args []string, stdin string) (stdout, stderr string, exitCode int, err error)
}

func (m *mockLarkRunner) Ready() (bool, bool, string, string) {
	return m.enabled, m.installed, m.brand, m.identity
}

func (m *mockLarkRunner) Exec(_ context.Context, args []string, stdin string) (string, string, int, error) {
	m.mu.Lock()
	cp := append([]string(nil), args...)
	m.calls = append(m.calls, recordedLarkCall{Args: cp, Stdin: stdin})
	fn := m.handler
	m.mu.Unlock()
	if fn != nil {
		return fn(cp, stdin)
	}
	return `{"ok":true,"data":{}}`, "", 0, nil
}

func argFlag(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func TestLarkParseBitableRef(t *testing.T) {
	cases := []struct {
		in    string
		app   string
		table string
	}{
		{"https://acme.feishu.cn/base/bascnAbCd123?table=tblXYZ&view=vew1", "bascnAbCd123", "tblXYZ"},
		{"https://acme.larksuite.com/base/bascnLark999", "bascnLark999", ""},
		{"bascnRawToken88", "bascnRawToken88", ""},
		{"", "", ""},
	}
	for _, tc := range cases {
		a, tb := ParseBitableRef(tc.in)
		if a != tc.app || tb != tc.table {
			t.Fatalf("ParseBitableRef(%q) = (%q,%q), want (%q,%q)", tc.in, a, tb, tc.app, tc.table)
		}
	}
}

func TestLarkBridgeEndToEnd(t *testing.T) {
	root := t.TempDir()
	sqFile := filepath.Join(root, "biz.sqlite")
	db, err := sql.Open("sqlite", sqFile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE deals (
			order_no TEXT PRIMARY KEY,
			channel TEXT,
			gmv REAL,
			owner_email TEXT,
			deal_date TEXT
		);
		INSERT INTO deals VALUES
			('ORD-001', '官网直销', 12800.5, 'alice@acme.cn', '2026-12-01'),
			('ORD-002', '飞书市场', 25600.0, 'bob@acme.cn', '2026-12-02'),
			('ORD-003', '渠道代理', 9900.0, 'carol@acme.cn', '2026-12-03');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	svc, err := NewService(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{
		Name:   "企业成交库",
		Driver: DriverSQLite,
		URL:    sqFile,
	}})
	if err != nil {
		t.Fatal(err)
	}

	var batchCreateSizes []int
	var batchUpdateSizes []int
	var createdFields []string
	var lastIMContent string
	var lastDocContent string

	mock := &mockLarkRunner{
		enabled:   true,
		installed: true,
		brand:     "feishu",
		identity:  "user",
		handler: func(args []string, _ string) (string, string, int, error) {
			if len(args) >= 2 && args[0] == "docs" && args[1] == "+create" {
				lastDocContent = argFlag(args, "--content")
				return `{"ok":true,"data":{"document_id":"doxcnDoc123","url":"https://acme.feishu.cn/docx/doxcnDoc123"}}`, "", 0, nil
			}
			if len(args) < 3 || args[0] != "api" {
				return `{"ok":true,"data":{}}`, "", 0, nil
			}
			method, path := args[1], args[2]
			body := argFlag(args, "--data")
			switch {
			case method == "POST" && path == "/open-apis/im/v1/messages":
				lastIMContent = body
				return `{"ok":true,"data":{"code":0,"data":{"message_id":"om_msg_001"}}}`, "", 0, nil
			case method == "POST" && path == "/open-apis/bitable/v1/apps":
				return `{"ok":true,"data":{"code":0,"data":{"app":{"app_token":"bascnNew001","url":"https://acme.feishu.cn/base/bascnNew001"}}}}`, "", 0, nil
			case method == "POST" && strings.HasSuffix(path, "/tables"):
				return `{"ok":true,"data":{"code":0,"data":{"table_id":"tblNew001"}}}`, "", 0, nil
			case method == "GET" && strings.HasSuffix(path, "/fields"):
				return `{"ok":true,"data":{"code":0,"data":{"items":[{"field_name":"order_no","type":1},{"field_name":"gmv","type":2}]}}}`, "", 0, nil
			case method == "POST" && strings.HasSuffix(path, "/fields"):
				var f struct {
					FieldName string `json:"field_name"`
				}
				_ = json.Unmarshal([]byte(body), &f)
				createdFields = append(createdFields, f.FieldName)
				return `{"ok":true,"data":{"code":0,"data":{"field":{"field_id":"fld_x"}}}}`, "", 0, nil
			case method == "GET" && strings.HasSuffix(path, "/records"):
				// Simulate ORD-001 (rich-text segment) and ORD-002 (plain string) already existing!
				return `{"ok":true,"data":{"code":0,"data":{"has_more":false,"items":[` +
					`{"record_id":"rec_1","fields":{"order_no":[{"type":"text","text":"ORD-001"}]}},` +
					`{"record_id":"rec_2","fields":{"order_no":"ORD-002"}}` +
					`]}}}`, "", 0, nil
			case method == "POST" && strings.HasSuffix(path, "/records/batch_create"):
				var p struct {
					Records []any `json:"records"`
				}
				_ = json.Unmarshal([]byte(body), &p)
				batchCreateSizes = append(batchCreateSizes, len(p.Records))
				return `{"ok":true,"data":{"code":0,"data":{"records":[]}}}`, "", 0, nil
			case method == "POST" && strings.HasSuffix(path, "/records/batch_update"):
				var p struct {
					Records []any `json:"records"`
				}
				_ = json.Unmarshal([]byte(body), &p)
				batchUpdateSizes = append(batchUpdateSizes, len(p.Records))
				return `{"ok":true,"data":{"code":0,"data":{"records":[]}}}`, "", 0, nil
			}
			return `{"ok":true,"data":{}}`, "", 0, nil
		},
	}
	svc.SetLarkRunner(mock)

	ctx := context.Background()
	qr, err := svc.ExecuteQuery(ctx, ds.ID, QueryRequest{
		Query: "SELECT order_no, channel, gmv, owner_email, deal_date FROM deals ORDER BY order_no",
	}, "agent:analyst", "analyst", "s1", "")
	if err != nil || qr.ResultID == "" {
		t.Fatalf("ExecuteQuery failed: err=%v res=%+v", err, qr)
	}

	// 1. Send IM interactive card using cached ResultID with the original values.
	imRes, err := svc.SendToLark(ctx, LarkSendRequest{
		Target:    "im",
		ResultID:  qr.ResultID,
		ReceiveID: "oc_group_sales",
		Title:     "本周成交速报",
		Summary:   "共 3 笔成交，飞书市场领跑。",
	}, "user:desktop", "", "")
	if err != nil || !imRes.OK || imRes.MessageID != "om_msg_001" {
		t.Fatalf("IM send failed: err=%v res=%+v", err, imRes)
	}
	if !strings.Contains(lastIMContent, "alice@acme.cn") {
		t.Fatalf("IM card missing original email: %s", lastIMContent)
	}

	// 2. Bitable create_app: creates app + typed table + inserts 3 rows
	btNew, err := svc.SendToLark(ctx, LarkSendRequest{
		Target:      "bitable",
		ResultID:    qr.ResultID,
		BitableMode: "create_app",
		Title:       "成交明细表",
	}, "user:desktop", "", "")
	if err != nil || btNew.Created != 3 || btNew.AppToken != "bascnNew001" || !strings.Contains(btNew.URL, "table=tblNew001") {
		t.Fatalf("Bitable create_app failed: err=%v res=%+v", err, btNew)
	}

	// 3. Bitable idempotent upsert: updates ORD-001 & ORD-002 (2 updated), inserts ORD-003 (1 created), auto-creates missing fields!
	batchCreateSizes = nil
	batchUpdateSizes = nil
	createdFields = nil
	btUpsert, err := svc.SendToLark(ctx, LarkSendRequest{
		Target:      "bitable",
		ResultID:    qr.ResultID,
		BitableMode: "upsert",
		BitableApp:  "https://acme.feishu.cn/base/bascnExist99?table=tblMain",
		KeyColumn:   "order_no",
	}, "agent:analyst", "analyst", "s1")
	if err != nil || btUpsert.Updated != 2 || btUpsert.Created != 1 {
		t.Fatalf("Bitable upsert failed: err=%v res=%+v", err, btUpsert)
	}
	if len(createdFields) != 3 {
		t.Fatalf("expected 3 missing fields auto-created (channel, owner_email, deal_date), got %v", createdFields)
	}

	// 4. Cloud Doc creation: includes original emails, Markdown table & reference SQL
	docRes, err := svc.SendToLark(ctx, LarkSendRequest{
		Target:   "doc",
		ResultID: qr.ResultID,
		Title:    "周报汇总",
		Summary:  "业绩稳步增长",
	}, "user:desktop", "", "")
	if err != nil || docRes.DocID != "doxcnDoc123" || !strings.Contains(docRes.URL, "doxcnDoc123") {
		t.Fatalf("Doc send failed: err=%v res=%+v", err, docRes)
	}
	if !strings.Contains(lastDocContent, "bob@acme.cn") {
		t.Fatalf("Doc missing original email: %s", lastDocContent)
	}

	// 5. Batch chunking (> 500 rows -> 2 calls: 500 + 120)
	bigQR := &QueryResult{
		ResultID:       "qr_big_test",
		DatasourceID:   ds.ID,
		DatasourceName: ds.Name,
		Columns:        []ColumnMeta{{Name: "id"}, {Name: "val"}},
		RowCount:       620,
	}
	for i := 0; i < 620; i++ {
		bigQR.Rows = append(bigQR.Rows, []any{i + 1, fmt.Sprintf("v_%d", i)})
	}
	if err := svc.cacheResult(ds.DataSourceConfig, bigQR); err != nil {
		t.Fatal(err)
	}
	batchCreateSizes = nil
	if _, err := svc.SendToLark(ctx, LarkSendRequest{
		Target:       "bitable",
		ResultID:     bigQR.ResultID,
		BitableMode:  "append",
		BitableApp:   "bascnExist99",
		BitableTable: "tblMain",
	}, "user:desktop", "", ""); err != nil {
		t.Fatalf("big append failed: %v", err)
	}
	if len(batchCreateSizes) != 2 || batchCreateSizes[0] != 500 || batchCreateSizes[1] != 120 {
		t.Fatalf("expected [500, 120] batch chunking, got %v", batchCreateSizes)
	}

	// 6. Security policy: BlockExternalExport strictly blocks export!
	if _, err := svc.Update(ds.ID, SaveRequest{DataSourceConfig: DataSourceConfig{
		Name:                ds.Name,
		Driver:              ds.Driver,
		URL:                 ds.URL,
		Enabled:             true,
		BlockExternalExport: true,
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendToLark(ctx, LarkSendRequest{
		Target:    "im",
		ResultID:  qr.ResultID,
		ReceiveID: "oc_group_sales",
	}, "user:desktop", "", ""); err == nil || !strings.Contains(err.Error(), "disabled by security policy") {
		t.Fatalf("expected BlockExternalExport to reject send, got %v", err)
	}
}

func TestLarkRejectsCachedResultsOutsideCurrentScope(t *testing.T) {
	for _, change := range []string{"deny", "allow", "agent", "delete", "disable"} {
		t.Run(change, func(t *testing.T) {
			svc, ds, _ := newSQLiteFixture(t)
			runner := &mockLarkRunner{enabled: true, installed: true}
			svc.SetLarkRunner(runner)
			res, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Query: "SELECT phone FROM items"}, "agent:a", "a", "", "")
			if err != nil {
				t.Fatal(err)
			}
			cfg := ds.DataSourceConfig
			switch change {
			case "deny":
				cfg.DenyTables = []string{"items"}
			case "allow":
				cfg.AllowTables = []string{"other"}
			case "agent":
				cfg.Agents = []string{"other"}
			case "disable":
				cfg.Enabled = false
			}
			if change == "delete" {
				err = svc.Delete(ds.ID)
			} else {
				_, err = svc.Update(ds.ID, SaveRequest{DataSourceConfig: cfg})
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.cacheResult(ds.DataSourceConfig, res); err == nil {
				t.Fatal("a late response from the previous scope was accepted")
			}
			// The desktop may supply SQL to re-run on a cache miss.
			for _, query := range []string{"", "SELECT phone FROM items"} {
				req := LarkSendRequest{Target: "im", ResultID: res.ResultID, ReceiveID: "oc_test", DatasourceID: ds.ID, Query: query}
				if _, err := svc.SendToLark(t.Context(), req, "agent:a", "a", ""); err == nil || len(runner.calls) > 0 {
					t.Fatalf("export reached Lark after %s with fallback %q: %v", change, query, err)
				}
			}
		})
	}
}
