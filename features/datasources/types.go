package datasources

import (
	"time"

	"github.com/hedeqiang/crewbase/features/brief"
)

const ServiceKey = "datasources"

type DriverKind string

const (
	DriverMySQL         DriverKind = "mysql"
	DriverPostgres      DriverKind = "postgres"
	DriverElasticsearch DriverKind = "elasticsearch"
	DriverClickHouse    DriverKind = "clickhouse"
	DriverSQLite        DriverKind = "sqlite"
	DriverAliyunSLS     DriverKind = "aliyun_sls"
)

type MaskMode string

const (
	MaskNone    MaskMode = "none"
	MaskPartial MaskMode = "mask"
	MaskHash    MaskMode = "hash"
	MaskRedact  MaskMode = "redact"
)

type GlossaryTerm struct {
	ID         string   `json:"id"`
	Term       string   `json:"term"`
	Definition string   `json:"definition"`
	Tables     []string `json:"tables,omitempty"`
	Example    string   `json:"example,omitempty"`
}

type VerifiedQuery struct {
	Alert         *MetricAlert    `json:"alert,omitempty"`
	Metric        *Metric         `json:"metric,omitempty"`
	BriefSchedule *brief.Schedule `json:"briefSchedule,omitempty"`
	Brief         *brief.Target   `json:"brief,omitempty"`
	ID            string          `json:"id"`
	Question      string          `json:"question"`
	Query         string          `json:"query"`
	Database      string          `json:"database,omitempty"`
	Project       string          `json:"project,omitempty"` // SLS only
	Index         string          `json:"index,omitempty"`
	Note          string          `json:"note,omitempty"`
	UpdatedAt     string          `json:"updatedAt,omitempty"`
}

// DataSourceConfig persists one enterprise data source without plaintext secrets.
type DataSourceConfig struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Driver      DriverKind `json:"driver"`
	Env         string     `json:"env,omitempty"` // prod | staging | warehouse | local
	Description string     `json:"description,omitempty"`
	Enabled     bool       `json:"enabled"`

	// Connection parameters (password/key stored via PasswordRef in Vault).
	Host        string `json:"host,omitempty"`
	Port        int    `json:"port,omitempty"`
	Database    string `json:"database,omitempty"`
	Schema      string `json:"schema,omitempty"` // default schema for Postgres
	Username    string `json:"username,omitempty"`
	PasswordRef string `json:"passwordRef,omitempty"`
	TLSMode     string `json:"tlsMode,omitempty"`  // disable | prefer | require | skip-verify | verify-ca / verify-full (PostgreSQL)
	URL         string `json:"url,omitempty"`      // ES / ClickHouse base URL, or SQLite file path
	AuthType    string `json:"authType,omitempty"` // none | basic | apikey | bearer
	CSVPath     string `json:"csvPath,omitempty"`  // local CSV/TSV file auto-imported into SQLite

	// Optional SLS query target. An explicit index still wins.
	DefaultLogstore        string `json:"defaultLogstore,omitempty"`
	AllowAgentTargetSwitch bool   `json:"allowAgentTargetSwitch,omitempty"`

	// Guardrails & access control.
	MaxRows             int                 `json:"maxRows,omitempty"`    // default 500
	TimeoutSec          int                 `json:"timeoutSec,omitempty"` // default 15
	AllowTables         []string            `json:"allowTables,omitempty"`
	DenyTables          []string            `json:"denyTables,omitempty"`
	Agents              []string            `json:"agents,omitempty"` // empty = all agents allowed
	AutoMaskPII         bool                `json:"autoMaskPii"`
	MaskRules           map[string]MaskMode `json:"maskRules,omitempty"` // "table.col" or "col" -> mode
	BlockExternalExport bool                `json:"blockExternalExport,omitempty"`

	// Semantic layer for NL2SQL / NL2DSL accuracy.
	Glossary []GlossaryTerm  `json:"glossary,omitempty"`
	Verified []VerifiedQuery `json:"verified,omitempty"`

	// Runtime status metadata.
	CreatedAt       string `json:"createdAt,omitempty"`
	UpdatedAt       string `json:"updatedAt,omitempty"`
	LastTestedAt    string `json:"lastTestedAt,omitempty"`
	LastStatus      string `json:"lastStatus,omitempty"` // ok | error | ""
	LastError       string `json:"lastError,omitempty"`
	Version         string `json:"version,omitempty"`
	PrivilegeNote   string `json:"privilegeNote,omitempty"` // readonly | writable_guarded | ""
	SchemaSyncedAt  string `json:"schemaSyncedAt,omitempty"`
	TableCount      int    `json:"tableCount,omitempty"`
	TotalTableCount int    `json:"totalTableCount,omitempty"`
}

// DataSourceView is the API-safe representation returned to the web UI.
type DataSourceView struct {
	DataSourceConfig
	HasPassword bool `json:"hasPassword"`
}

// SaveRequest carries create/update payload including optional new secret.
type SaveRequest struct {
	DataSourceConfig
	Password      string `json:"password,omitempty"`
	ClearPassword bool   `json:"clearPassword,omitempty"`
}

type ColumnSchema struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Nullable    bool     `json:"nullable,omitempty"`
	PrimaryKey  bool     `json:"primaryKey,omitempty"`
	Indexed     bool     `json:"indexed,omitempty"`
	ForeignKey  string   `json:"foreignKey,omitempty"` // e.g. "users.id"
	Comment     string   `json:"comment,omitempty"`
	Samples     []string `json:"samples,omitempty"`
	KeywordPath string   `json:"keywordPath,omitempty"` // ES .keyword subfield for aggs
	AutoMask    MaskMode `json:"autoMask,omitempty"`
}

type TableSchema struct {
	Name       string         `json:"name"` // "schema.table" for PG non-public or index name for ES
	Kind       string         `json:"kind"` // table | view | index
	Comment    string         `json:"comment,omitempty"`
	RowCount   int64          `json:"rowCount,omitempty"`
	Columns    []ColumnSchema `json:"columns"`
	PrimaryKey []string       `json:"primaryKey,omitempty"`
}

type SchemaSnapshot struct {
	DatasourceID string        `json:"datasourceId"`
	SyncedAt     string        `json:"syncedAt"`
	Tables       []TableSchema `json:"tables"`
}

type TestResult struct {
	OK            bool   `json:"ok"`
	LatencyMs     int64  `json:"latencyMs"`
	Version       string `json:"version,omitempty"`
	TableCount    int    `json:"tableCount,omitempty"`
	PrivilegeNote string `json:"privilegeNote,omitempty"`
	Error         string `json:"error,omitempty"`
}

type ColumnMeta struct {
	Name   string   `json:"name"`
	Type   string   `json:"type,omitempty"`
	Masked MaskMode `json:"masked,omitempty"`
}

type QueryRequest struct {
	Query      string `json:"query"`
	Database   string `json:"database,omitempty"`
	Project    string `json:"project,omitempty"` // SLS only
	Index      string `json:"index,omitempty"`   // Elasticsearch index or Aliyun SLS logstore
	From       string `json:"from,omitempty"`    // Optional time window start (e.g. "-1h", "-24h", RFC3339, Unix)
	To         string `json:"to,omitempty"`      // Optional time window end (e.g. "now", RFC3339, Unix)
	Limit      int    `json:"limit,omitempty"`
	Explain    bool   `json:"explain,omitempty"`
	ExportFile string `json:"exportFile,omitempty"`
}

type QueryResult struct {
	ResultID       string       `json:"resultId,omitempty"`
	DatasourceID   string       `json:"datasourceId"`
	DatasourceName string       `json:"datasourceName"`
	Driver         DriverKind   `json:"driver"`
	Query          string       `json:"query"`
	Database       string       `json:"database,omitempty"`
	Project        string       `json:"project,omitempty"` // SLS only
	Index          string       `json:"index,omitempty"`
	Columns        []ColumnMeta `json:"columns"`
	Rows           [][]any      `json:"rows"`
	RowCount       int          `json:"rowCount"`
	TotalHits      int64        `json:"totalHits,omitempty"`
	Truncated      bool         `json:"truncated,omitempty"`
	DurationMs     int64        `json:"durationMs"`
	MaskedColumns  []string     `json:"maskedColumns,omitempty"`
	ExportedPath   string       `json:"exportedPath,omitempty"`
	Warnings       []string     `json:"warnings,omitempty"`
	Explain        string       `json:"explain,omitempty"`
}

type SearchHit struct {
	Tables   []TableSchema   `json:"tables"`
	Glossary []GlossaryTerm  `json:"glossary"`
	Verified []VerifiedQuery `json:"verified"`
}

type ResolvedConn struct {
	Config   DataSourceConfig
	Password string
	Timeout  time.Duration
	MaxRows  int
	DataRoot string
}

func (c DataSourceConfig) effectiveMaxRows(reqLimit int) int {
	max := c.MaxRows
	if max <= 0 {
		max = 500
	}
	if max > 5000 {
		max = 5000
	}
	if reqLimit > 0 && reqLimit < max {
		return reqLimit
	}
	return max
}

func (c DataSourceConfig) effectiveTimeout() time.Duration {
	sec := c.TimeoutSec
	if sec <= 0 {
		sec = 15
	}
	if sec > 120 {
		sec = 120
	}
	return time.Duration(sec) * time.Second
}
