package datasources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/audit"
)

// LarkRunner abstracts @crewbase/lark's host-managed lark-cli execution
// so @crewbase/datasources can push masked results directly without copying
// large row batches through LLM context.
type LarkRunner interface {
	Ready() (enabled, installed bool, brand, identity string)
	Exec(ctx context.Context, args []string, stdin string) (stdout, stderr string, exitCode int, err error)
}

type LarkStatusInfo struct {
	Ready     bool   `json:"ready"`
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Brand     string `json:"brand,omitempty"`
	Identity  string `json:"identity,omitempty"`
}

type LarkChatItem struct {
	ChatID      string `json:"chatId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ChatMode    string `json:"chatMode,omitempty"`
}

type LarkBitableTable struct {
	TableID  string `json:"tableId"`
	Name     string `json:"name"`
	Revision int    `json:"revision,omitempty"`
}

type LarkSendRequest struct {
	Target string `json:"target"` // "im" | "bitable" | "doc"

	// Source data: either reference a cached masked resultId OR execute a read-only query live.
	ResultID     string `json:"resultId,omitempty"`
	DatasourceID string `json:"datasourceId,omitempty"`
	Datasource   string `json:"datasource,omitempty"`
	Query        string `json:"query,omitempty"`
	Database     string `json:"database,omitempty"`
	Project      string `json:"project,omitempty"`
	Index        string `json:"index,omitempty"`
	From         string `json:"from,omitempty"`
	To           string `json:"to,omitempty"`
	Limit        int    `json:"limit,omitempty"`

	// Presentation metadata.
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`

	// IM target options.
	ReceiveID string `json:"receiveId,omitempty"` // oc_* (chat_id) | ou_* (open_id) | email

	// Bitable target options.
	BitableMode  string `json:"bitableMode,omitempty"`  // "create_app" | "create_table" | "append" | "upsert"
	BitableApp   string `json:"bitableApp,omitempty"`   // full Bitable URL or app_token
	BitableTable string `json:"bitableTable,omitempty"` // existing table_id or new sub-table name
	KeyColumn    string `json:"keyColumn,omitempty"`    // primary key column for idempotent upsert

	// Optional identity override ("user" | "bot").
	As string `json:"as,omitempty"`
}

type LarkSendResult struct {
	OK             bool     `json:"ok"`
	Target         string   `json:"target"`
	URL            string   `json:"url,omitempty"`
	MessageID      string   `json:"messageId,omitempty"`
	AppToken       string   `json:"appToken,omitempty"`
	TableID        string   `json:"tableId,omitempty"`
	TableName      string   `json:"tableName,omitempty"`
	DocID          string   `json:"docId,omitempty"`
	RowsTotal      int      `json:"rowsTotal"`
	Created        int      `json:"created,omitempty"`
	Updated        int      `json:"updated,omitempty"`
	MaskedColumns  []string `json:"maskedColumns,omitempty"`
	DatasourceName string   `json:"datasourceName,omitempty"`
}

func (s *Service) getLark() LarkRunner {
	s.mu.RLock()
	r := s.lark
	s.mu.RUnlock()
	return r
}

func (s *Service) LarkStatus() LarkStatusInfo {
	r := s.getLark()
	if r == nil {
		return LarkStatusInfo{}
	}
	enabled, installed, brand, identity := r.Ready()
	return LarkStatusInfo{
		Ready:     enabled && installed,
		Installed: installed,
		Enabled:   enabled,
		Brand:     brand,
		Identity:  identity,
	}
}

// ListLarkChats lists group chats visible to the authenticated lark-cli identity.
func (s *Service) ListLarkChats(ctx context.Context, query, as string) ([]LarkChatItem, error) {
	r := s.getLark()
	if r == nil {
		return nil, errors.New("lark-cli plugin is not available")
	}
	args := []string{"api", "GET", "/open-apis/im/v1/chats", "--params", `{"page_size":50}`}
	if a := normalizeLarkAs(as); a != "" {
		args = append(args, "--as", a)
	}
	data, err := execLarkJSON(ctx, r, args, "")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Items []struct {
			ChatID      string `json:"chat_id"`
			Name        string `json:"name"`
			Description string `json:"description"`
			ChatMode    string `json:"chat_mode"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parse lark chats: %w", err)
	}
	ql := strings.ToLower(strings.TrimSpace(query))
	out := make([]LarkChatItem, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it.ChatID == "" {
			continue
		}
		if ql != "" && !strings.Contains(strings.ToLower(it.Name+" "+it.Description+" "+it.ChatID), ql) {
			continue
		}
		out = append(out, LarkChatItem{
			ChatID:      it.ChatID,
			Name:        it.Name,
			Description: it.Description,
			ChatMode:    it.ChatMode,
		})
	}
	return out, nil
}

// ListLarkBitableTables inspects an existing Bitable (from URL or app_token) and returns its sub-tables.
func (s *Service) ListLarkBitableTables(ctx context.Context, appRef, as string) (appToken string, tables []LarkBitableTable, err error) {
	r := s.getLark()
	if r == nil {
		return "", nil, errors.New("lark-cli plugin is not available")
	}
	appToken, _ = ParseBitableRef(appRef)
	if appToken == "" {
		return "", nil, errors.New("valid Bitable URL or app_token is required")
	}
	args := []string{
		"api", "GET",
		fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables", url.PathEscape(appToken)),
		"--params", `{"page_size":100}`,
	}
	if a := normalizeLarkAs(as); a != "" {
		args = append(args, "--as", a)
	}
	data, err := execLarkJSON(ctx, r, args, "")
	if err != nil {
		return appToken, nil, err
	}
	var resp struct {
		Items []struct {
			TableID  string `json:"table_id"`
			Name     string `json:"name"`
			Revision int    `json:"revision"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return appToken, nil, fmt.Errorf("parse bitable tables: %w", err)
	}
	tables = make([]LarkBitableTable, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it.TableID == "" {
			continue
		}
		tables = append(tables, LarkBitableTable{
			TableID:  it.TableID,
			Name:     it.Name,
			Revision: it.Revision,
		})
	}
	return appToken, tables, nil
}

// SendToLark executes (or reuses a cached masked) query result and delivers it directly
// to Feishu/Lark IM interactive card, Bitable (create/append/idempotent upsert), or Cloud Doc.
func (s *Service) SendToLark(ctx context.Context, req LarkSendRequest, actor, agentID, sessionID string) (*LarkSendResult, error) {
	r := s.getLark()
	if r == nil {
		return nil, errors.New("lark-cli plugin is not installed or enabled in Settings › Extensions")
	}
	enabled, installed, brand, _ := r.Ready()
	if !installed || !enabled {
		return nil, errors.New("lark-cli is not installed or enabled; please enable it in Settings › Extensions")
	}

	// 1. Resolve masked QueryResult + verify data source policy (including BlockExternalExport!)
	var qr *QueryResult
	var cfg DataSourceConfig
	if rid := strings.TrimSpace(req.ResultID); rid != "" {
		cached, ok := s.cachedResult(rid)
		if ok {
			qr = cached
			s.mu.RLock()
			if c, exists := s.sources[qr.DatasourceID]; exists {
				cfg = c
			}
			s.mu.RUnlock()
			if agentID != "" && !cfg.agentTargetAllowed(qr.Project, qr.Database) {
				return nil, errors.New("agent is not authorized to export this query target")
			}
			if cfg.ID != "" && agentID != "" && !s.CanAgentAccess(agentID, cfg) {
				return nil, fmt.Errorf("agent %q is not authorized to access data source %q", agentID, cfg.Name)
			}
		}
	}
	if qr == nil {
		dsRef := strings.TrimSpace(req.DatasourceID)
		if dsRef == "" {
			dsRef = strings.TrimSpace(req.Datasource)
		}
		if dsRef == "" || strings.TrimSpace(req.Query) == "" {
			if req.ResultID != "" {
				return nil, errors.New("cached query result expired; please re-run the query or provide datasource and query")
			}
			return nil, errors.New("either resultId or (datasource + query) is required")
		}
		var err error
		cfg, err = s.resolveByIDOrName(agentID, dsRef)
		if err != nil {
			return nil, err
		}
		if cfg.BlockExternalExport {
			return nil, fmt.Errorf("external export to Lark/Feishu is disabled by security policy for data source %q", cfg.Name)
		}
		qr, err = s.ExecuteQuery(ctx, cfg.ID, QueryRequest{
			Query:    req.Query,
			Database: req.Database,
			Project:  req.Project,
			Index:    req.Index,
			From:     req.From,
			To:       req.To,
			Limit:    req.Limit,
		}, actor, agentID, sessionID, "")
		if err != nil {
			return nil, err
		}
	} else if cfg.BlockExternalExport {
		return nil, fmt.Errorf("external export to Lark/Feishu is disabled by security policy for data source %q", cfg.Name)
	}

	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		return nil, errors.New("target is required: 'im', 'bitable', or 'doc'")
	}

	var out *LarkSendResult
	var err error
	switch target {
	case "im":
		out, err = sendLarkIMCard(ctx, r, qr, req)
	case "bitable", "base":
		out, err = sendLarkBitable(ctx, r, qr, req, brand)
	case "doc", "docs":
		out, err = sendLarkDoc(ctx, r, qr, req, brand)
	default:
		err = fmt.Errorf("unsupported Lark target %q (expected 'im', 'bitable', or 'doc')", req.Target)
	}

	s.recordLarkAudit(actor, agentID, sessionID, cfg, qr, req, out, err)
	if err != nil {
		return nil, err
	}
	out.DatasourceName = qr.DatasourceName
	out.MaskedColumns = qr.MaskedColumns
	return out, nil
}

func (s *Service) recordLarkAudit(actor, agentID, sessionID string, cfg DataSourceConfig, qr *QueryResult, req LarkSendRequest, out *LarkSendResult, err error) {
	if s.audit == nil {
		return
	}
	data := map[string]any{
		"datasourceId":   qr.DatasourceID,
		"datasourceName": qr.DatasourceName,
		"database":       qr.Database,
		"project":        qr.Project,
		"index":          qr.Index,
		"driver":         qr.Driver,
		"target":         req.Target,
		"bitableMode":    req.BitableMode,
		"receiveId":      req.ReceiveID,
		"rowsTotal":      qr.RowCount,
		"maskedColumns":  qr.MaskedColumns,
		"ok":             err == nil,
	}
	if out != nil {
		data["url"] = out.URL
		data["created"] = out.Created
		data["updated"] = out.Updated
		data["messageId"] = out.MessageID
		data["appToken"] = out.AppToken
		data["tableId"] = out.TableID
		data["docId"] = out.DocID
	}
	if err != nil {
		data["error"] = err.Error()
	}
	_, _ = s.audit.Record(audit.Entry{
		Type:    "datasource/lark_export",
		Actor:   actor,
		Agent:   agentID,
		Session: sessionID,
		Data:    data,
	})
}

// ---------------------------------------------------------------------------
// Target 1: Feishu / Lark IM Interactive Card
// ---------------------------------------------------------------------------

func sendLarkIMCard(ctx context.Context, r LarkRunner, qr *QueryResult, req LarkSendRequest) (*LarkSendResult, error) {
	recv := strings.TrimSpace(req.ReceiveID)
	if recv == "" {
		return nil, errors.New("receiveId (chat_id oc_..., open_id ou_..., or email) is required for IM delivery")
	}
	recvType := detectReceiveIDType(recv)
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = fmt.Sprintf("%s · 数据查询结果", qr.DatasourceName)
	}

	card := buildIMCardPayload(title, strings.TrimSpace(req.Summary), qr)
	cardJSON, err := json.Marshal(card)
	if err != nil {
		return nil, err
	}
	bodyMap := map[string]any{
		"receive_id": recv,
		"msg_type":   "interactive",
		"content":    string(cardJSON),
	}
	bodyBytes, _ := json.Marshal(bodyMap)
	paramsBytes, _ := json.Marshal(map[string]string{"receive_id_type": recvType})

	args := []string{
		"api", "POST", "/open-apis/im/v1/messages",
		"--params", string(paramsBytes),
		"--data", string(bodyBytes),
	}
	if a := normalizeLarkAs(req.As); a != "" {
		args = append(args, "--as", a)
	}
	data, err := execLarkJSON(ctx, r, args, "")
	if err != nil {
		return nil, err
	}
	var resp struct {
		MessageID string `json:"message_id"`
	}
	_ = json.Unmarshal(data, &resp)
	return &LarkSendResult{
		OK:        true,
		Target:    "im",
		MessageID: resp.MessageID,
		RowsTotal: qr.RowCount,
	}, nil
}

func detectReceiveIDType(id string) string {
	switch {
	case strings.HasPrefix(id, "oc_"):
		return "chat_id"
	case strings.HasPrefix(id, "ou_"):
		return "open_id"
	case strings.HasPrefix(id, "on_"):
		return "union_id"
	case strings.Contains(id, "@"):
		return "email"
	default:
		return "chat_id"
	}
}

func buildIMCardPayload(title, summary string, qr *QueryResult) map[string]any {
	elements := []any{}
	if summary != "" {
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "lark_md",
				"content": summary,
			},
		})
	}
	// Compact metadata banner
	metaParts := []string{
		fmt.Sprintf("**数据源**：%s (`%s`)", qr.DatasourceName, qr.Driver),
		fmt.Sprintf("**返回**：%d 行", qr.RowCount),
	}
	if len(qr.MaskedColumns) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("**隐私脱敏**：已自动脱敏 %d 列", len(qr.MaskedColumns)))
	}
	elements = append(elements, map[string]any{
		"tag": "note",
		"elements": []any{
			map[string]any{"tag": "lark_md", "content": strings.Join(metaParts, "  ·  ")},
		},
	})

	// Compact preview table (top 15 rows, max 6 columns to stay readable inside Feishu cards)
	if len(qr.Columns) > 0 && len(qr.Rows) > 0 {
		elements = append(elements, map[string]any{"tag": "hr"})
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "lark_md",
				"content": formatCardMarkdownPreview(qr, 15, 6),
			},
		})
	}

	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": "blue",
			"title": map[string]any{
				"tag":     "plain_text",
				"content": title,
			},
		},
		"elements": elements,
	}
}

func formatCardMarkdownPreview(qr *QueryResult, maxRows, maxCols int) string {
	cols := qr.Columns
	moreCols := 0
	if len(cols) > maxCols {
		moreCols = len(cols) - maxCols
		cols = cols[:maxCols]
	}
	rows := qr.Rows
	moreRows := 0
	if len(rows) > maxRows {
		moreRows = len(rows) - maxRows
		rows = rows[:maxRows]
	}

	var b strings.Builder
	for i, row := range rows {
		parts := make([]string, 0, len(cols))
		for c, col := range cols {
			var v any
			if c < len(row) {
				v = row[c]
			}
			parts = append(parts, fmt.Sprintf("%s: **%s**", col.Name, compactCell(v, 36)))
		}
		fmt.Fprintf(&b, "%d. %s\n", i+1, strings.Join(parts, " | "))
	}
	if moreRows > 0 || moreCols > 0 {
		b.WriteString("\n")
		if moreRows > 0 && moreCols > 0 {
			fmt.Fprintf(&b, "_…还有 %d 行、%d 列未展开，可导出至飞书多维表格查看全量数据。_", moreRows, moreCols)
		} else if moreRows > 0 {
			fmt.Fprintf(&b, "_…共 %d 行，已展示前 %d 行；如需全量明细请导出至飞书多维表格。_", qr.RowCount, maxRows)
		} else {
			fmt.Fprintf(&b, "_…还有 %d 列未展开。_", moreCols)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// ---------------------------------------------------------------------------
// Target 2: Feishu / Lark Bitable (Safe Create / Append / Idempotent Upsert)
// ---------------------------------------------------------------------------

const (
	bitableFieldText   = 1
	bitableFieldNumber = 2
	bitableFieldDate   = 5
	bitableBatchLimit  = 500
)

func sendLarkBitable(ctx context.Context, r LarkRunner, qr *QueryResult, req LarkSendRequest, brand string) (*LarkSendResult, error) {
	if len(qr.Columns) == 0 {
		return nil, errors.New("query result has no columns to export")
	}
	mode := strings.ToLower(strings.TrimSpace(req.BitableMode))
	if mode == "" {
		if strings.TrimSpace(req.BitableApp) == "" {
			mode = "create_app"
		} else if strings.TrimSpace(req.KeyColumn) != "" {
			mode = "upsert"
		} else {
			mode = "append"
		}
	}

	asFlag := normalizeLarkAs(req.As)
	inferredTypes := inferBitableFieldTypes(qr)

	var appToken, appURL, tableID, tableName string
	var fieldTypes map[string]int

	switch mode {
	case "create_app":
		appName := strings.TrimSpace(req.Title)
		if appName == "" {
			appName = fmt.Sprintf("%s %s", qr.DatasourceName, time.Now().Format("2006-01-02"))
		}
		createBody, _ := json.Marshal(map[string]any{"name": appName})
		args := appendAs([]string{"api", "POST", "/open-apis/bitable/v1/apps", "--data", string(createBody)}, asFlag)
		data, err := execLarkJSON(ctx, r, args, "")
		if err != nil {
			return nil, fmt.Errorf("create bitable app: %w", err)
		}
		var resp struct {
			App struct {
				AppToken       string `json:"app_token"`
				DefaultTableID string `json:"default_table_id"`
				URL            string `json:"url"`
			} `json:"app"`
		}
		if err := json.Unmarshal(data, &resp); err != nil || resp.App.AppToken == "" {
			return nil, fmt.Errorf("unexpected create bitable app response")
		}
		appToken = resp.App.AppToken
		appURL = resp.App.URL
		tableName = strings.TrimSpace(req.BitableTable)
		if tableName == "" {
			tableName = "查询结果"
		}
		var err2 error
		tableID, fieldTypes, err2 = createBitableTable(ctx, r, appToken, tableName, qr.Columns, inferredTypes, asFlag)
		if err2 != nil {
			return nil, err2
		}

	case "create_table":
		var parsedTable string
		appToken, parsedTable = ParseBitableRef(req.BitableApp)
		_ = parsedTable
		if appToken == "" {
			return nil, errors.New("bitableApp (URL or app_token) is required for create_table mode")
		}
		tableName = strings.TrimSpace(req.BitableTable)
		if tableName == "" {
			tableName = fmt.Sprintf("%s_%s", sanitizeTableTitle(qr.DatasourceName), time.Now().Format("0102_1504"))
		}
		var err error
		tableID, fieldTypes, err = createBitableTable(ctx, r, appToken, tableName, qr.Columns, inferredTypes, asFlag)
		if err != nil {
			return nil, err
		}

	case "append", "upsert":
		var parsedTable string
		appToken, parsedTable = ParseBitableRef(req.BitableApp)
		if appToken == "" {
			return nil, errors.New("bitableApp (URL or app_token) is required for append/upsert mode")
		}
		tableID = strings.TrimSpace(req.BitableTable)
		if tableID == "" {
			tableID = parsedTable
		}
		if tableID == "" {
			// Auto-pick first table in the Bitable if caller only gave the app URL
			_, tbls, err := (&Service{lark: r}).ListLarkBitableTables(ctx, appToken, asFlag)
			if err != nil {
				return nil, fmt.Errorf("list bitable tables: %w", err)
			}
			if len(tbls) == 0 {
				return nil, errors.New("target Bitable has no tables")
			}
			tableID = tbls[0].TableID
			tableName = tbls[0].Name
		}
		var err error
		fieldTypes, err = ensureBitableFields(ctx, r, appToken, tableID, qr.Columns, inferredTypes, asFlag)
		if err != nil {
			return nil, err
		}

	default:
		return nil, fmt.Errorf("unsupported bitableMode %q (expected create_app, create_table, append, or upsert)", mode)
	}

	// Build typed record payloads
	records := make([]map[string]any, 0, len(qr.Rows))
	for _, row := range qr.Rows {
		fields := make(map[string]any, len(qr.Columns))
		for ci, col := range qr.Columns {
			var v any
			if ci < len(row) {
				v = row[ci]
			}
			if v == nil {
				continue
			}
			ft := fieldTypes[col.Name]
			if ft == 0 {
				ft = bitableFieldText
			}
			if coerced, ok := coerceBitableValue(v, ft); ok {
				fields[col.Name] = coerced
			}
		}
		records = append(records, fields)
	}

	var created, updated int
	if mode == "upsert" {
		keyCol := strings.TrimSpace(req.KeyColumn)
		if keyCol == "" {
			return nil, errors.New("keyColumn is required for idempotent upsert mode")
		}
		keyIdx := -1
		for i, c := range qr.Columns {
			if strings.EqualFold(c.Name, keyCol) {
				keyIdx = i
				keyCol = c.Name
				break
			}
		}
		if keyIdx < 0 {
			return nil, fmt.Errorf("keyColumn %q not found in query result columns", req.KeyColumn)
		}

		existingIndex, err := fetchExistingBitableKeys(ctx, r, appToken, tableID, keyCol, asFlag)
		if err != nil {
			return nil, fmt.Errorf("read existing records for upsert: %w", err)
		}

		var toCreate []map[string]any
		var toUpdate []map[string]any
		for ri, fields := range records {
			var rawKey any
			if keyIdx < len(qr.Rows[ri]) {
				rawKey = qr.Rows[ri][keyIdx]
			}
			k := normalizeUpsertKey(rawKey)
			if k != "" {
				if recID, found := existingIndex[k]; found {
					toUpdate = append(toUpdate, map[string]any{
						"record_id": recID,
						"fields":    fields,
					})
					continue
				}
			}
			toCreate = append(toCreate, map[string]any{"fields": fields})
		}
		if len(toUpdate) > 0 {
			if err := batchWriteBitableRecords(ctx, r, appToken, tableID, "batch_update", toUpdate, asFlag); err != nil {
				return nil, err
			}
			updated = len(toUpdate)
		}
		if len(toCreate) > 0 {
			if err := batchWriteBitableRecords(ctx, r, appToken, tableID, "batch_create", toCreate, asFlag); err != nil {
				return nil, err
			}
			created = len(toCreate)
		}
	} else if len(records) > 0 {
		wrapped := make([]map[string]any, len(records))
		for i, f := range records {
			wrapped[i] = map[string]any{"fields": f}
		}
		if err := batchWriteBitableRecords(ctx, r, appToken, tableID, "batch_create", wrapped, asFlag); err != nil {
			return nil, err
		}
		created = len(wrapped)
	}

	if appURL == "" {
		host := "feishu.cn"
		if strings.EqualFold(brand, "lark") {
			host = "larksuite.com"
		}
		if u, err := url.Parse(strings.TrimSpace(req.BitableApp)); err == nil && u.Host != "" {
			host = u.Host
		}
		appURL = fmt.Sprintf("https://%s/base/%s?table=%s", host, appToken, tableID)
	} else if tableID != "" && !strings.Contains(appURL, "table=") {
		sep := "?"
		if strings.Contains(appURL, "?") {
			sep = "&"
		}
		appURL = appURL + sep + "table=" + tableID
	}

	return &LarkSendResult{
		OK:        true,
		Target:    "bitable",
		URL:       appURL,
		AppToken:  appToken,
		TableID:   tableID,
		TableName: tableName,
		RowsTotal: qr.RowCount,
		Created:   created,
		Updated:   updated,
	}, nil
}

func createBitableTable(ctx context.Context, r LarkRunner, appToken, name string, cols []ColumnMeta, inferred []int, asFlag string) (string, map[string]int, error) {
	fields := make([]map[string]any, 0, len(cols))
	ftMap := make(map[string]int, len(cols))
	for i, col := range cols {
		ft := bitableFieldText
		if i < len(inferred) {
			ft = inferred[i]
		}
		ftMap[col.Name] = ft
		fields = append(fields, map[string]any{
			"field_name": col.Name,
			"type":       ft,
		})
	}
	payload := map[string]any{
		"table": map[string]any{
			"name":   name,
			"fields": fields,
		},
	}
	body, _ := json.Marshal(payload)
	args := appendAs([]string{
		"api", "POST",
		fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables", url.PathEscape(appToken)),
		"--data", string(body),
	}, asFlag)
	data, err := execLarkJSON(ctx, r, args, "")
	if err != nil {
		return "", nil, fmt.Errorf("create bitable table %q: %w", name, err)
	}
	var resp struct {
		TableID string `json:"table_id"`
	}
	if err := json.Unmarshal(data, &resp); err != nil || resp.TableID == "" {
		return "", nil, errors.New("unexpected create bitable table response")
	}
	return resp.TableID, ftMap, nil
}

func ensureBitableFields(ctx context.Context, r LarkRunner, appToken, tableID string, cols []ColumnMeta, inferred []int, asFlag string) (map[string]int, error) {
	args := appendAs([]string{
		"api", "GET",
		fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/fields", url.PathEscape(appToken), url.PathEscape(tableID)),
		"--params", `{"page_size":100}`,
	}, asFlag)
	data, err := execLarkJSON(ctx, r, args, "")
	if err != nil {
		return nil, fmt.Errorf("list bitable fields: %w", err)
	}
	var resp struct {
		Items []struct {
			FieldName string `json:"field_name"`
			Type      int    `json:"type"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parse bitable fields: %w", err)
	}
	existing := make(map[string]int, len(resp.Items))
	for _, it := range resp.Items {
		existing[it.FieldName] = it.Type
	}
	for i, col := range cols {
		if _, ok := existing[col.Name]; ok {
			continue
		}
		ft := bitableFieldText
		if i < len(inferred) {
			ft = inferred[i]
		}
		fBody, _ := json.Marshal(map[string]any{
			"field_name": col.Name,
			"type":       ft,
		})
		cArgs := appendAs([]string{
			"api", "POST",
			fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/fields", url.PathEscape(appToken), url.PathEscape(tableID)),
			"--data", string(fBody),
		}, asFlag)
		if _, err := execLarkJSON(ctx, r, cArgs, ""); err != nil {
			return nil, fmt.Errorf("create missing field %q: %w", col.Name, err)
		}
		existing[col.Name] = ft
	}
	return existing, nil
}

func fetchExistingBitableKeys(ctx context.Context, r LarkRunner, appToken, tableID, keyCol, asFlag string) (map[string]string, error) {
	index := map[string]string{}
	pageToken := ""
	for page := 0; page < 40; page++ { // cap at 20,000 existing records for safety
		params := map[string]any{
			"page_size":   500,
			"field_names": fmt.Sprintf(`[%q]`, keyCol),
		}
		if pageToken != "" {
			params["page_token"] = pageToken
		}
		pBytes, _ := json.Marshal(params)
		args := appendAs([]string{
			"api", "GET",
			fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records", url.PathEscape(appToken), url.PathEscape(tableID)),
			"--params", string(pBytes),
		}, asFlag)
		data, err := execLarkJSON(ctx, r, args, "")
		if err != nil {
			return nil, err
		}
		var resp struct {
			HasMore   bool   `json:"has_more"`
			PageToken string `json:"page_token"`
			Items     []struct {
				RecordID string         `json:"record_id"`
				Fields   map[string]any `json:"fields"`
			} `json:"items"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, fmt.Errorf("parse existing bitable records: %w", err)
		}
		for _, it := range resp.Items {
			if it.RecordID == "" {
				continue
			}
			if k := normalizeUpsertKey(it.Fields[keyCol]); k != "" {
				index[k] = it.RecordID
			}
		}
		if !resp.HasMore || resp.PageToken == "" {
			break
		}
		pageToken = resp.PageToken
	}
	return index, nil
}

func batchWriteBitableRecords(ctx context.Context, r LarkRunner, appToken, tableID, action string, records []map[string]any, asFlag string) error {
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/%s", url.PathEscape(appToken), url.PathEscape(tableID), action)
	for start := 0; start < len(records); start += bitableBatchLimit {
		end := start + bitableBatchLimit
		if end > len(records) {
			end = len(records)
		}
		body, _ := json.Marshal(map[string]any{"records": records[start:end]})
		args := appendAs([]string{"api", "POST", path, "--data", string(body)}, asFlag)
		if _, err := execLarkJSON(ctx, r, args, ""); err != nil {
			return fmt.Errorf("bitable %s batch [%d:%d]: %w", action, start, end, err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Target 3: Feishu / Lark Cloud Doc (Markdown Report + Table)
// ---------------------------------------------------------------------------

func sendLarkDoc(ctx context.Context, r LarkRunner, qr *QueryResult, req LarkSendRequest, brand string) (*LarkSendResult, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = fmt.Sprintf("%s 数据分析报告 (%s)", qr.DatasourceName, time.Now().Format("2006-01-02"))
	}
	md := buildDocMarkdown(title, strings.TrimSpace(req.Summary), qr)
	args := []string{
		"docs", "+create",
		"--title", title,
		"--doc-format", "markdown",
		"--content", md,
	}
	if a := normalizeLarkAs(req.As); a != "" {
		args = append(args, "--as", a)
	}
	data, err := execLarkJSON(ctx, r, args, "")
	if err != nil {
		return nil, fmt.Errorf("create lark doc: %w", err)
	}
	var resp struct {
		DocumentID string `json:"document_id"`
		DocID      string `json:"doc_id"`
		URL        string `json:"url"`
		Document   struct {
			DocumentID string `json:"document_id"`
			URL        string `json:"url"`
		} `json:"document"`
	}
	_ = json.Unmarshal(data, &resp)
	docID := firstNonEmpty(resp.DocumentID, resp.DocID, resp.Document.DocumentID)
	docURL := firstNonEmpty(resp.URL, resp.Document.URL)
	if docURL == "" && docID != "" {
		host := "feishu.cn"
		if strings.EqualFold(brand, "lark") {
			host = "larksuite.com"
		}
		docURL = fmt.Sprintf("https://%s/docx/%s", host, docID)
	}
	return &LarkSendResult{
		OK:        true,
		Target:    "doc",
		DocID:     docID,
		URL:       docURL,
		RowsTotal: qr.RowCount,
	}, nil
}

func buildDocMarkdown(title, summary string, qr *QueryResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "> **数据源**：%s（`%s`） · **导出时间**：%s · **总行数**：%d", qr.DatasourceName, qr.Driver, time.Now().Format("2006-01-02 15:04"), qr.RowCount)
	if len(qr.MaskedColumns) > 0 {
		fmt.Fprintf(&b, " · **隐私脱敏**：%s", strings.Join(qr.MaskedColumns, ", "))
	}
	b.WriteString("\n\n")
	if summary != "" {
		b.WriteString("## 核心结论\n\n")
		b.WriteString(summary + "\n\n")
	}
	b.WriteString("## 查询结果明细\n\n")
	if len(qr.Columns) > 0 {
		hdr := make([]string, len(qr.Columns))
		sep := make([]string, len(qr.Columns))
		for i, c := range qr.Columns {
			hdr[i] = escapeMDCell(c.Name)
			sep[i] = "---"
		}
		b.WriteString("| " + strings.Join(hdr, " | ") + " |\n")
		b.WriteString("| " + strings.Join(sep, " | ") + " |\n")
		limit := len(qr.Rows)
		if limit > 200 {
			limit = 200
		}
		for _, row := range qr.Rows[:limit] {
			cells := make([]string, len(qr.Columns))
			for i := range qr.Columns {
				if i < len(row) {
					cells[i] = escapeMDCell(compactCell(row[i], 120))
				}
			}
			b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		}
		if len(qr.Rows) > limit {
			fmt.Fprintf(&b, "\n_注：云文档正文已展示前 %d 行（总计 %d 行），全量明细建议使用「飞书多维表格」导出。_\n", limit, len(qr.Rows))
		}
	}
	if strings.TrimSpace(qr.Query) != "" {
		b.WriteString("\n## 参考查询语句\n\n```sql\n")
		b.WriteString(strings.TrimSpace(qr.Query))
		b.WriteString("\n```\n")
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Helpers: URL Parsing, Field Type Inference, Value Coercion, Envelope Parsing
// ---------------------------------------------------------------------------

var reBitableBasePath = regexp.MustCompile(`/(?:base|bitable)/([A-Za-z0-9_-]+)`)

// ParseBitableRef extracts (app_token, optional table_id) from a Feishu/Lark Bitable URL or raw token.
func ParseBitableRef(raw string) (appToken, tableID string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	if u, err := url.Parse(s); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if m := reBitableBasePath.FindStringSubmatch(u.Path); len(m) == 2 {
			appToken = m[1]
		}
		tableID = strings.TrimSpace(u.Query().Get("table"))
		return appToken, tableID
	}
	// Bare app_token (no whitespace or slashes)
	if !strings.ContainsAny(s, " /\t\n?") {
		return s, ""
	}
	return "", ""
}

func inferBitableFieldTypes(qr *QueryResult) []int {
	types := make([]int, len(qr.Columns))
	for ci, col := range qr.Columns {
		if col.Masked != MaskNone && col.Masked != "" {
			types[ci] = bitableFieldText
			continue
		}
		nonNull := 0
		allNum := true
		allDate := true
		limit := len(qr.Rows)
		if limit > 50 {
			limit = 50
		}
		for ri := 0; ri < limit; ri++ {
			if ci >= len(qr.Rows[ri]) || qr.Rows[ri][ci] == nil {
				continue
			}
			v := qr.Rows[ri][ci]
			s := strings.TrimSpace(fmt.Sprint(v))
			if s == "" {
				continue
			}
			nonNull++
			if !isNumericAny(v) {
				allNum = false
			}
			if _, ok := parseDateMillis(v); !ok {
				allDate = false
			}
		}
		if nonNull > 0 && allNum {
			types[ci] = bitableFieldNumber
		} else if nonNull > 0 && allDate {
			types[ci] = bitableFieldDate
		} else {
			types[ci] = bitableFieldText
		}
	}
	return types
}

func isNumericAny(v any) bool {
	switch x := v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case float32:
		return !math.IsNaN(float64(x)) && !math.IsInf(float64(x), 0)
	case float64:
		return !math.IsNaN(x) && !math.IsInf(x, 0)
	case json.Number:
		_, err := x.Float64()
		return err == nil
	default:
		return false
	}
}

func parseDateMillis(v any) (int64, bool) {
	s, ok := v.(string)
	if !ok {
		return 0, false
	}
	s = strings.TrimSpace(s)
	if len(s) < 10 {
		return 0, false
	}
	for _, layout := range []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}

func coerceBitableValue(v any, fieldType int) (any, bool) {
	if v == nil {
		return nil, false
	}
	switch fieldType {
	case bitableFieldNumber:
		switch x := v.(type) {
		case int:
			return float64(x), true
		case int64:
			return float64(x), true
		case float64:
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return nil, false
			}
			return x, true
		case json.Number:
			if f, err := x.Float64(); err == nil {
				return f, true
			}
		default:
			if f, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(v)), 64); err == nil {
				return f, true
			}
		}
		return nil, false
	case bitableFieldDate:
		if ms, ok := parseDateMillis(v); ok {
			return ms, true
		}
		return nil, false
	default:
		switch x := v.(type) {
		case string:
			return x, true
		case map[string]any, []any:
			b, _ := json.Marshal(x)
			return string(b), true
		default:
			return fmt.Sprint(v), true
		}
	}
}

func normalizeUpsertKey(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x == math.Trunc(x) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		// Bitable text fields sometimes return rich-text segments: [{"text":"...","type":"text"}]
		var b strings.Builder
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if txt, ok := m["text"].(string); ok {
					b.WriteString(txt)
				}
			}
		}
		return strings.TrimSpace(b.String())
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func execLarkJSON(ctx context.Context, r LarkRunner, args []string, stdin string) (json.RawMessage, error) {
	tctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	stdout, stderr, exitCode, err := r.Exec(tctx, args, stdin)
	if err != nil {
		return nil, err
	}
	out := strings.TrimSpace(stdout)
	if out == "" {
		if exitCode != 0 {
			return nil, fmt.Errorf("lark-cli failed (exit %d): %s", exitCode, strings.TrimSpace(stderr))
		}
		return json.RawMessage(`{}`), nil
	}
	var env struct {
		OK    *bool           `json:"ok"`
		Code  *int            `json:"code"`
		Msg   string          `json:"msg"`
		Error any             `json:"error"`
		Hint  string          `json:"hint"`
		Data  json.RawMessage `json:"data"`
	}
	if json.Unmarshal([]byte(out), &env) == nil {
		if env.OK != nil && !*env.OK {
			errMsg := firstNonEmpty(env.Msg, formatAnyErr(env.Error), strings.TrimSpace(stderr), out)
			if env.Hint != "" {
				errMsg += " (" + env.Hint + ")"
			}
			return nil, errors.New(errMsg)
		}
		if env.Code != nil && *env.Code != 0 {
			errMsg := firstNonEmpty(env.Msg, fmt.Sprintf("Feishu API code %d", *env.Code))
			if *env.Code == 99991672 || *env.Code == 99991679 {
				errMsg += "（缺少飞书应用权限 Scope，请在设置 › 插件与技能 › Lark CLI 中补充授权）"
			}
			return nil, errors.New(errMsg)
		}
		if len(env.Data) > 0 && string(env.Data) != "null" {
			// Unwrap nested {"code":0,"data":{...}} returned by `lark-cli api`
			var inner struct {
				Code *int            `json:"code"`
				Msg  string          `json:"msg"`
				Data json.RawMessage `json:"data"`
			}
			if json.Unmarshal(env.Data, &inner) == nil && inner.Code != nil {
				if *inner.Code != 0 {
					errMsg := firstNonEmpty(inner.Msg, fmt.Sprintf("Feishu API code %d", *inner.Code))
					if *inner.Code == 99991672 || *inner.Code == 99991679 {
						errMsg += "（缺少飞书应用权限 Scope，请在设置 › 插件与技能 › Lark CLI 中补充授权）"
					}
					return nil, errors.New(errMsg)
				}
				if len(inner.Data) > 0 && string(inner.Data) != "null" {
					return inner.Data, nil
				}
			}
			return env.Data, nil
		}
	}
	if exitCode != 0 {
		return nil, fmt.Errorf("lark-cli exit %d: %s", exitCode, firstNonEmpty(strings.TrimSpace(stderr), out))
	}
	return json.RawMessage(out), nil
}

func formatAnyErr(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		if m, ok := x["message"].(string); ok && m != "" {
			return m
		}
		if m, ok := x["msg"].(string); ok && m != "" {
			return m
		}
		b, _ := json.Marshal(x)
		return string(b)
	default:
		return fmt.Sprint(v)
	}
}

func appendAs(args []string, asFlag string) []string {
	if asFlag != "" {
		return append(args, "--as", asFlag)
	}
	return args
}

func normalizeLarkAs(as string) string {
	switch strings.ToLower(strings.TrimSpace(as)) {
	case "user":
		return "user"
	case "bot":
		return "bot"
	default:
		return ""
	}
}

func compactCell(v any, maxRunes int) string {
	if v == nil {
		return "—"
	}
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case float64:
		if x == math.Trunc(x) {
			s = strconv.FormatInt(int64(x), 10)
		} else {
			s = strconv.FormatFloat(x, 'f', 2, 64)
		}
	case map[string]any, []any:
		b, _ := json.Marshal(x)
		s = string(b)
	default:
		s = fmt.Sprint(v)
	}
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes-1]) + "…"
	}
	return s
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func sanitizeTableTitle(s string) string {
	s = strings.TrimSpace(s)
	s = strings.NewReplacer("/", "_", "\\", "_", ":", "_", "?", "_", "*", "_", "[", "_", "]", "_").Replace(s)
	r := []rune(s)
	if len(r) > 20 {
		return string(r[:20])
	}
	if len(r) == 0 {
		return "数据快照"
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
