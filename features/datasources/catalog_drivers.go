package datasources

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// Discovery is independent of full schema sync. No COUNT(*) scans, enum
// sampling, document reads, or GetIndex calls across a whole SLS project.
func (r catalogReader) read(ctx context.Context, k catalogKey) catalogData {
	cfg := r.cfg
	if k.kind == "indices" || k.kind == "databases" {
		return catalogData{TargetOptions: r.svc.readTargets(ctx, cfg)}
	}
	if cfg.Driver.usesDatabase() {
		cfg.Database = k.database
	}
	if k.kind == "logstores" {
		cfg.Database = k.project
	}
	conn := r.svc.resolveConn(ctx, cfg, "")
	switch k.kind {
	case "projects":
		region := slsConfigRegion(cfg)
		if region == "" {
			return catalogData{TargetOptions: TargetOptions{Issue: "endpoint"}}
		}
		conn.Config.Database = ""
		return catalogData{TargetOptions: slsListNames(ctx, conn, "https://"+region)}
	case "logstores":
		base, _, err := slsEndpoint(cfg)
		if err != nil {
			return catalogFailure()
		}
		opts := slsListNames(ctx, conn, base)
		if opts.Issue != "" && k.project == r.cfg.Database && cfg.DefaultLogstore != "" && CheckTableAccess(cfg.DefaultLogstore, cfg.AllowTables, cfg.DenyTables) == nil {
			opts.Names = append(opts.Names, cfg.DefaultLogstore)
		}
		return catalogData{TargetOptions: opts}
	case "aliases":
		return catalogAliases(ctx, r.svc.es, conn)
	default:
		return r.sqlCatalog(ctx, k, conn)
	}
}

func catalogAliases(ctx context.Context, clients *esClientCache, conn ResolvedConn) catalogData {
	body, status, err := esDo(ctx, clients, conn, http.MethodGet, "/_cat/aliases?format=json&h=alias,index", nil)
	if status == http.StatusForbidden {
		return catalogData{TargetOptions: TargetOptions{Issue: "denied"}}
	}
	var rows []struct {
		Alias string `json:"alias"`
		Index string `json:"index"`
	}
	if err != nil || status != http.StatusOK || json.Unmarshal(body, &rows) != nil {
		return catalogFailure()
	}
	cfg := conn.Config
	visible := func(name string) bool {
		return name != "" && (!strings.HasPrefix(name, ".") || len(cfg.AllowTables) > 0) && CheckTableAccess(name, cfg.AllowTables, cfg.DenyTables) == nil
	}
	blocked := map[string]bool{}
	for _, row := range rows {
		if !visible(row.Index) || !visible(row.Alias) {
			blocked[row.Alias] = true
		}
	}
	var out catalogData
	for _, row := range rows {
		if !blocked[row.Alias] {
			out.Names = append(out.Names, row.Alias)
		}
	}
	return out
}

const mysqlCatalog = `SELECT t.table_name,t.table_type,COALESCE(t.table_comment,''),c.column_name,c.column_type,COALESCE(c.column_comment,''),c.column_key='PRI'
 FROM information_schema.tables t JOIN information_schema.columns c
 ON c.table_schema=t.table_schema AND c.table_name=t.table_name
 WHERE t.table_schema=DATABASE() ORDER BY t.table_name,c.ordinal_position LIMIT 20001`

const pgCatalog = `SELECT n.nspname || '.' || c.relname, c.relkind, COALESCE(obj_description(c.oid,'pg_class'),''),a.attname,
 pg_catalog.format_type(a.atttypid,a.atttypmod),COALESCE(col_description(c.oid,a.attnum),''),
 EXISTS (SELECT 1 FROM pg_catalog.pg_constraint pk WHERE pk.conrelid=c.oid AND pk.contype='p' AND a.attnum=ANY(pk.conkey))
 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON c.relnamespace=n.oid
 JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
 WHERE c.relkind IN ('r','v','p','m','f') AND n.nspname NOT IN ('pg_catalog','information_schema','pg_toast')
 AND has_schema_privilege(n.oid,'USAGE') AND has_column_privilege(c.oid,a.attnum,'SELECT')
 AND ($1::text='' OR n.nspname=$1) ORDER BY n.nspname,c.relname,a.attnum LIMIT 20001`

const sqliteCatalog = `SELECT t.name,t.type,'',c.name,c.type,'',c.pk>0
 FROM sqlite_master t JOIN pragma_table_info(t.name) c
 WHERE t.type IN ('table','view') AND t.name NOT LIKE 'sqlite_%' ORDER BY t.name,c.cid LIMIT 20001`

const chCatalog = `SELECT c.table,t.engine,t.comment,c.name,c.type,c.comment
 FROM system.columns AS c INNER JOIN system.tables AS t ON t.database=c.database AND t.name=c.table
 WHERE c.database=currentDatabase() ORDER BY c.table,c.position LIMIT 20001`

func (r catalogReader) sqlCatalog(ctx context.Context, k catalogKey, conn ResolvedConn) catalogData {
	cfg := conn.Config
	var d catalogData
	add := func(name, kind, comment, col, typ, description string, primary bool) {
		if CheckTableAccess(name, cfg.AllowTables, cfg.DenyTables) != nil {
			return
		}
		if len(d.tables) == 0 || d.tables[len(d.tables)-1].Name != name {
			if strings.Contains(strings.ToLower(kind), "view") || kind == "v" || kind == "m" {
				kind = "view"
			} else {
				kind = "table"
			}
			d.tables = append(d.tables, TableSchema{Name: name, Kind: kind, Comment: comment})
			d.Names = append(d.Names, name)
		}
		tbl := &d.tables[len(d.tables)-1]
		if primary {
			tbl.PrimaryKey = append(tbl.PrimaryKey, col)
		}
		tbl.Columns = append(tbl.Columns, ColumnSchema{Name: col, PrimaryKey: primary, Type: typ, Comment: description})
	}
	db, release, err := r.svc.pools.acquire(ctx, conn)
	if err != nil {
		return catalogFailure()
	}
	defer release()
	if cfg.Driver == DriverClickHouse {
		rows, err := db.QueryContext(ctx, chCatalog)
		if err != nil {
			return catalogFailure()
		}
		defer rows.Close()
		for n := 0; rows.Next(); n++ {
			if n == 20000 {
				d.Issue = "partial"
				break
			}
			var name, kind, comment, col, typ, desc any
			if rows.Scan(&name, &kind, &comment, &col, &typ, &desc) != nil {
				return catalogFailure()
			}
			add(chAnyString(name), chAnyString(kind), chAnyString(comment), chAnyString(col), chAnyString(typ), chAnyString(desc), false)
		}
		if rows.Err() != nil {
			return catalogFailure()
		}
		return d
	}
	query := mysqlCatalog
	var args []any
	switch cfg.Driver {
	case DriverSQLite:
		query = sqliteCatalog
	case DriverPostgres:
		if k.kind == "schemas" {
			query = `SELECT nspname FROM pg_catalog.pg_namespace WHERE nspname NOT IN ('information_schema','pg_catalog')
    AND nspname NOT LIKE 'pg_%' AND has_schema_privilege(oid,'USAGE') ORDER BY nspname LIMIT 20001`
		} else {
			query = pgCatalog
			args = []any{k.schema}
		}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return catalogFailure()
	}
	defer rows.Close()
	for n := 0; rows.Next(); n++ {
		if n == 20000 {
			d.Issue = "partial"
			break
		}
		var name, kind, comment, col, typ, desc string
		if k.kind == "schemas" {
			if rows.Scan(&name) != nil {
				return catalogFailure()
			}
			d.Names = append(d.Names, name)
		} else {
			var primary bool
			if rows.Scan(&name, &kind, &comment, &col, &typ, &desc, &primary) != nil {
				return catalogFailure()
			}
			add(name, kind, comment, col, typ, desc, primary)
		}
	}
	if rows.Err() != nil {
		return catalogFailure()
	}
	return d
}
