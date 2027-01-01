package datasources

import (
	"net/url"
	"strings"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func TestParseConnectionURIFields(t *testing.T) {
	for _, tc := range []struct {
		uri    string
		fields map[string]any
	}{
		{"mysql://alice:p%40ss%2F1@db:3307/orders?tls=true", map[string]any{"driver": DriverMySQL, "host": "db", "port": 3307, "username": "alice", "password": "p@ss/1", "database": "orders", "tlsMode": "require"}},
		{"postgresql://[::1]/finance?sslmode=verify-full&search_path=ledger", map[string]any{"driver": DriverPostgres, "host": "::1", "port": 5432, "tlsMode": "verify-full", "schema": "ledger"}},
		{"https://user:demo@search.example:9200/base", map[string]any{"driver": DriverElasticsearch, "url": "https://search.example:9200/base", "username": "user", "password": "demo", "tlsMode": "require"}},
		{"clickhouse://db/logs", map[string]any{"driver": DriverClickHouse, "database": "logs", "port": 8123}},
		{"https://user:demo@ch:8443/?database=logs", map[string]any{"driver": DriverClickHouse, "host": "ch", "port": 8443, "database": "logs", "tlsMode": "require", "url": nil}},
		{"sqlite:///tmp/local%20data.db", map[string]any{"driver": DriverSQLite, "url": "/tmp/local data.db"}},
	} {
		got, err := ParseConnectionURI(tc.uri)
		if err != nil {
			t.Errorf("unexpected parse error: %v", err)
			continue
		}
		for key, want := range tc.fields {
			if got[key] != want {
				t.Errorf("%v: %s = %v, want %v", got["driver"], key, got[key], want)
			}
		}
	}
}

func TestParseConnectionURIRejectsInvalidInputWithoutEcho(t *testing.T) {
	for _, uri := range []string{
		"",
		"mysql://",
		"mysql:///orders",
		"https://",
		"postgres://db:0/orders",
		"postgres://db:99999/orders",
		"postgres://db:/orders",
		"mysql://user:private%XX@db/orders",
		"mysql://user:private@db:oops/orders",
		"mysql://db/orders?tls=private",
		"https://es:9200?token=private",
		"mysql://user:private@db/orders#private",
		"sqlite://",
		"private://db",
	} {
		got, err := ParseConnectionURI(uri)
		if err == nil || got != nil {
			t.Errorf("accepted invalid URI %q", uri)
			continue
		}
		if strings.Contains(err.Error(), "private") {
			t.Errorf("error exposed connection details: %v", err)
		}
	}
}

func TestParsedTLSModesReachDrivers(t *testing.T) {
	mysqlFields, err := ParseConnectionURI("mysql://db/orders?tls=true")
	if err != nil {
		t.Fatal(err)
	}
	mode, _ := mysqlFields["tlsMode"].(string)
	mysqlDSN, err := buildMySQLDSN(ResolvedConn{Config: DataSourceConfig{Host: "db", TLSMode: mode}})
	if err != nil || !strings.Contains(mysqlDSN, "tls=true") {
		t.Error("MySQL TLS setting lost")
	}
	for _, mode := range []string{"verify-ca", "verify-full"} {
		dsn, err := buildPostgresDSN(ResolvedConn{Config: DataSourceConfig{Host: "db", TLSMode: mode}})
		u, parseErr := url.Parse(dsn)
		if err != nil || parseErr != nil || u.Query().Get("sslmode") != mode {
			t.Errorf("PostgreSQL lost %s", mode)
		}
	}
}

func TestClickHouseURIUsesEditableAddress(t *testing.T) {
	fields, err := ParseConnectionURI("https://[::1]:8443")
	if err != nil {
		t.Fatal(err)
	}
	cfg := DataSourceConfig{Host: fields["host"].(string), Port: fields["port"].(int), TLSMode: fields["tlsMode"].(string)}
	opts, _, err := buildClickHouseOptions(ResolvedConn{Config: cfg})
	if err != nil || opts.Protocol != clickhouse.HTTP || len(opts.Addr) != 1 || opts.Addr[0] != "[::1]:8443" || opts.TLS == nil {
		t.Fatalf("unexpected options %+v: %v", opts, err)
	}
}
