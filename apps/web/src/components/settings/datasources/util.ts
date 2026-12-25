import type { DataSourceDriver, DataSourceView, SchemaSnapshot } from "../../../api";
import { t, type Key } from "../../../i18n";

export const DRIVERS: DataSourceDriver[] = ["mysql", "postgres", "elasticsearch", "clickhouse", "aliyun_sls", "sqlite"];
export const ENVS = ["prod", "staging", "warehouse", "local"] as const;
export const DEFAULT_PORT: Record<DataSourceDriver, number> = {
  mysql: 3306,
  postgres: 5432,
  elasticsearch: 9200,
  clickhouse: 8123,
  aliyun_sls: 0,
  sqlite: 0,
};

export type StudioTab = "metrics" | "schema" | "semantics" | "playground" | "security";

export function accessLabel(ds: DataSourceView) {
  if (ds.disableAgentAccess) return t("ds.ac.manual");
  if (ds.excludedAgents?.length) return t("ds.ac.except", { n: ds.excludedAgents.length });
  if (ds.agents?.length) return t("ds.ac.authorizedCount", { n: ds.agents.length });
  return t("ds.ac.everyone");
}

/** ES and SLS address an index / logstore instead of a SQL table. */
export const usesDatabase = (d: DataSourceDriver) => d === "mysql" || d === "postgres" || d === "clickhouse";
export const usesIndex = (d: DataSourceDriver) => d === "elasticsearch" || d === "aliyun_sls";

export function formatQueryError(raw: string): { message: string; action?: "schema" | "security" } {
  const s = raw.trim();
  const denyMatch = s.match(/access to "([^"]+)" is denied by data source policy/i);
  if (denyMatch) return { message: t("ds.err.tableDenied", { name: denyMatch[1] }), action: "schema" };
  const allowMatch = s.match(/access to "([^"]+)" is not in this data source's allowed/i);
  if (allowMatch) return { message: t("ds.err.tableNotAllowed", { name: allowMatch[1] }), action: "security" };
  const stmtMatch = s.match(/statement starting with "([^"]+)" is blocked/i);
  if (stmtMatch) return { message: t("ds.err.readOnlyStmt", { kw: stmtMatch[1] }) };
  if (/multiple SQL statements are not (?:permitted|allowed)/i.test(s)) return { message: t("ds.err.multiStmt") };
  const fnMatch = s.match(/function ([a-z0-9_]+)\(\) is blocked in read-only mode/i);
  if (fnMatch) return { message: t("ds.err.blockedFn", { fn: fnMatch[1] }) };
  const kwMatch = s.match(/keyword "([^"]+)" is blocked in read-only mode/i);
  if (kwMatch) return { message: t("ds.err.keyword", { kw: kwMatch[1] }) };
  if (/cannot be verified against this data source's table access policy/i.test(s)) return { message: t("ds.err.unverified"), action: "security" };
  if (/LogStoreNotExist/.test(s)) {
    const names = s.match(/Logstores with a similar name in this Project: (.+)$/)?.[1];
    return { message: names ? t("ds.err.noStoreLike", { names }) : t("ds.err.noStore") };
  }
  const indexMatch = s.match(/"([^"]+)" has no field index in Logstore "([^"]+)"/);
  if (indexMatch) return { message: t("ds.err.noFieldIndex", { key: indexMatch[1], store: indexMatch[2] }) };
  if (/row-locking FOR UPDATE\/SHARE/i.test(s)) return { message: t("ds.err.rowLock") };
  if (/INTO clause is blocked in read-only mode/i.test(s)) return { message: t("ds.err.intoBlocked") };
  if (/write\/admin endpoints are blocked/i.test(s)) return { message: t("ds.err.esWriteBlocked") };
  return { message: s };
}

export function matchTablePattern(pattern: string, name: string): boolean {
  const p = pattern.trim().toLowerCase();
  if (!p) return false;
  if (p === name) return true;
  const esc = p.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\*/g, ".*").replace(/\?/g, ".");
  return new RegExp(`^${esc}$`).test(name);
}

const isWildcard = (p: string) => p.includes("*") || p.includes("?");

function normNames(tableName: string): { norm: string; short: string } {
  const norm = tableName.trim().toLowerCase();
  const dot = norm.lastIndexOf(".");
  return { norm, short: dot >= 0 ? norm.slice(dot + 1) : norm };
}

export interface TableBlockState {
  blocked: boolean;
  byDenyRule?: string;
  notInAllow?: boolean;
}

export function getTableBlockState(tableName: string, allowTables?: string[], denyTables?: string[]): TableBlockState {
  const { norm, short } = normNames(tableName);
  for (const d of denyTables ?? []) {
    if (matchTablePattern(d, norm) || matchTablePattern(d, short)) return { blocked: true, byDenyRule: d };
  }
  const allow = (allowTables ?? []).filter((x) => x.trim().length > 0);
  if (allow.length > 0 && !allow.some((a) => matchTablePattern(a, norm) || matchTablePattern(a, short))) {
    return { blocked: true, notInAllow: true };
  }
  return { blocked: false };
}

/** True when a deny rule with a wildcard (not the table's own entry) blocks it. */
export function isWildcardBlock(b: TableBlockState): boolean {
  return !!b.byDenyRule && isWildcard(b.byDenyRule);
}

/** The allow/deny lists after enabling or disabling the given tables. A table
 *  blocked by a wildcard deny rule can't be enabled here; the rule is
 *  returned as `wildSkipped` so the caller can point at Security. */
export function applyTableToggle(
  ds: Pick<DataSourceView, "allowTables" | "denyTables">,
  tableNames: string[],
  enable: boolean,
): { allowTables: string[]; denyTables: string[]; wildSkipped: string } {
  let deny = [...(ds.denyTables ?? [])];
  let allow = [...(ds.allowTables ?? [])];
  let wildSkipped = "";
  for (const name of tableNames) {
    const { norm, short } = normNames(name);
    const hits = (p: string) => matchTablePattern(p, norm) || matchTablePattern(p, short);
    if (!enable) {
      if (!deny.some(hits)) deny.push(name);
      continue;
    }
    const wild = deny.find((d) => isWildcard(d) && hits(d));
    if (wild) {
      wildSkipped = wild;
      continue;
    }
    deny = deny.filter((d) => {
      const dl = d.trim().toLowerCase();
      return dl !== norm && dl !== short;
    });
    const cleanAllow = allow.filter((a) => a.trim().length > 0);
    if (cleanAllow.length > 0 && !cleanAllow.some(hits)) allow = [...cleanAllow, name];
  }
  return { allowTables: allow, denyTables: deny, wildSkipped };
}

function sqlIdent(driver: DataSourceDriver, tbl: string) {
  const quote = driver === "mysql" ? "`" : '"';
  const parts = driver === "postgres" ? tbl.split(".") : [tbl];
  return parts.map((part) => quote + part.replaceAll(quote, quote + quote) + quote).join(".");
}

const ES_SAMPLE = JSON.stringify({ size: 10, query: { match_all: {} } }, null, 2);

/** A first query to try: the first enabled table, else something harmless. */
export function sampleQueryFor(ds: DataSourceView, schema?: SchemaSnapshot | null): { query: string; index: string; table?: string } {
  const all = schema?.tables ?? [];
  const firstEnabled = all.find((tb) => !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked);
  const firstTbl = firstEnabled?.name ?? "";
  if (ds.driver === "elasticsearch") return { index: firstTbl, query: ES_SAMPLE };
  if (ds.driver === "aliyun_sls") {
    const store = ds.defaultLogstore;
    const allowed = store && !getTableBlockState(store, ds.allowTables, ds.denyTables).blocked;
    return { index: allowed ? store : firstTbl, query: "*" };
  }
  if (firstTbl) return { ...inspectQueryFor(ds, firstTbl), table: firstTbl };
  return { query: ds.driver === "mysql" ? "SHOW TABLES" : "SELECT 1 AS ok", index: "" };
}

/** The query that previews one table / index / logstore. */
export function inspectQueryFor(ds: DataSourceView, tbl: string): { query: string; index: string } {
  if (ds.driver === "elasticsearch") return { query: ES_SAMPLE, index: tbl };
  if (ds.driver === "aliyun_sls") return { query: "*", index: tbl };
  return { query: `SELECT *\nFROM ${sqlIdent(ds.driver, tbl)}\nLIMIT 20`, index: "" };
}

/** Schema picks replace generated previews only. Keep a hand-written query
 *  intact and offer the selected table as an explicit insert action. */
export function sqlTablePick(ds: DataSourceView, draft: { query: string; table?: string }, name: string, schema?: SchemaSnapshot | null) {
  const current = draft.query.trim();
  const previous = draft.table ? inspectQueryFor(ds, draft.table) : sampleQueryFor(ds, schema);
  const generated = !current || current === previous.query;
  return { table: name, query: generated ? inspectQueryFor(ds, name).query : draft.query };
}

export interface QueryInputs {
  database?: string;
  project?: string;
  query: string;
  index: string;
  from: string;
  explain: boolean;
}

/** Compare only the inputs actually sent to this driver, including the
 *  time window selected when a request starts, not when it finishes. */
export function queryInputs(driver: DataSourceDriver, draft: QueryInputs): QueryInputs {
  return {
    ...(usesDatabase(driver) && draft.database !== undefined ? { database: draft.database.trim() } : {}),
    ...(driver === "aliyun_sls" && draft.project !== undefined ? { project: draft.project.trim() } : {}),
    query: draft.query.trim(),
    index: usesIndex(driver) ? draft.index.trim() : "",
    from: driver === "aliyun_sls" ? draft.from : "",
    explain: !usesIndex(driver) && draft.explain,
  };
}

export function inputsChanged(a: QueryInputs, b: QueryInputs) {
  return a.query !== b.query || a.database !== b.database || a.project !== b.project || a.index !== b.index || a.from !== b.from || a.explain !== b.explain;
}

// What the daemon writes in the comments of SLS fields. It stays English
// there (the model reads it); people see it in their language.
const SLS_COMMENTS: Record<string, Key> = {
  "Log timestamp (Unix seconds)": "ds.sls.time",
  "Log source IP / host": "ds.sls.source",
  "Log topic": "ds.sls.topic",
  "SQL analytics enabled (doc_value)": "ds.sls.sql",
  "SQL analytics enabled": "ds.sls.sql",
  "full-text search only": "ds.sls.search",
  "search only": "ds.sls.search",
};

/** A column's comment, with the daemon's own remarks translated. An alias
 *  can stand in front of one ("Order no. · search only"). */
export function columnComment(comment: string): string {
  const at = comment.lastIndexOf(" · ") + 1;
  const [alias, remark] = at ? [comment.slice(0, at + 2), comment.slice(at + 2)] : ["", comment];
  const key = SLS_COMMENTS[remark];
  return key ? alias + t(key) : comment;
}
