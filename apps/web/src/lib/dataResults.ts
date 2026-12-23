import type { DataSourceQueryResult } from "../api";
import { t } from "../i18n";
import type { Step, TurnPart } from "../projection";

export interface QueryCard {
  id: string;
  res: DataSourceQueryResult;
  title?: string;
}

// A title is presentation metadata on the original tool call. It does not
// change the SQL, the result cache, or the payload sent back to the model.
export function queryCard(step: Step, res: DataSourceQueryResult): QueryCard {
  let args = step.call.args;
  if (typeof args === "string") {
    try {
      args = JSON.parse(args);
    } catch {
      args = null;
    }
  }
  const title = args && typeof args === "object" && "title" in args ? args.title : undefined;
  return { id: step.call.id, res, title: typeof title === "string" ? title.trim().replace(/\s+/g, " ").slice(0, 100) : undefined };
}

// Match the SLS driver's separator. A quoted pipe can be part of a search,
// and an explicit SELECT (even of internal fields) must retain its columns.
function slsSeparator(query: string): number {
  let quote = "";
  for (let i = 0; i < query.length; i++) {
    const c = query[i];
    if (quote) {
      if (c === "\\") i++;
      else if (c === quote) quote = "";
    } else if (c === '"' || c === "'") quote = c;
    else if (c === "|") return i;
  }
  return -1;
}

export function isLogResult(res: DataSourceQueryResult): boolean {
  return res.driver === "aliyun_sls" && res.columns.some((c) => c.name === "__time__") && slsSeparator(res.query ?? "") < 0;
}

/** Old sessions have no title. Prefer concrete column names and the SLS
 *  search expression over inventing a business interpretation. */
export function queryTitle({ title, res }: QueryCard): string {
  if (title) return title;
  const query = res.query?.trim() ?? "";
  const sls = res.driver === "aliyun_sls";
  const separator = sls ? slsSeparator(query) : -1;
  const search = sls ? query.slice(0, separator < 0 ? undefined : separator).trim() : "";
  const fields = res.columns.map((c) => c.name);
  const count = fields.findIndex((name) => /^(cnt|count|count\(\*\))$/i.test(name));
  const dimensions = fields.filter((_, i) => i !== count);
  let label = fields.slice(0, 3).join(" · ") || t("ds.res.single");
  if (isLogResult(res)) label = t("ds.res.logs");
  else if (count >= 0 && !dimensions.length) label = t("ds.res.count");
  else if (count >= 0 && /\bgroup\s+by\b/i.test(query)) label = t("ds.res.groupBy", { fields: dimensions.slice(0, 2).join(", ") });
  return search && search !== "*" ? label + " · " + search.slice(0, 70) : label;
}

export function matchesQuery(card: QueryCard, term: string): boolean {
  const q = term.trim().toLowerCase();
  const { res } = card;
  return !q || [queryTitle(card), res.datasourceName, res.database, res.project, res.index, res.query, ...res.columns.map((c) => c.name)]
    .some((value) => value?.toLowerCase().includes(q));
}

// Older empty SQL results used null rows. An ES query with no documents
// may also have no inferred columns, including in saved chat history.
export function normalizeRows(res: DataSourceQueryResult): DataSourceQueryResult {
  if (res.rowCount !== 0) return res;
  const rows = res.rows === null ? [] : res.rows;
  if (res.driver === "elasticsearch" && res.columns === null) return { ...res, columns: [], rows };
  return rows === res.rows ? res : { ...res, rows };
}

export function extractDsResult(s: Step): DataSourceQueryResult | null {
  if (s.call.name !== "ds_query" || !s.result || s.result.isError) return null;
  try {
    const p = normalizeRows(JSON.parse(s.result.content));
    return Array.isArray(p.columns) && Array.isArray(p.rows) ? p : null;
  } catch {
    return null;
  }
}

/** Keep call order and identity even when the same SQL ran several times. */
export function turnDataResults(parts: TurnPart[]): QueryCard[] {
  const cards: QueryCard[] = [];
  for (const p of parts) {
    if (p.k !== "steps") continue;
    for (const step of p.steps) {
      const res = extractDsResult(step);
      if (res) cards.push(queryCard(step, res));
    }
  }
  return cards;
}

// The tool can keep only the first 60 rows of a large payload. Filtering
// and browser CSV downloads can operate only on the rows in this message.
export function resultRowsLabel(res: DataSourceQueryResult): string {
  if (res.rows.length < res.rowCount) return t("ds.res.previewRows", { shown: res.rows.length, n: res.rowCount });
  return res.rowCount === 1 ? t("ds.res.oneRow") : t("ds.res.rows", { n: res.rowCount });
}

// Tool warnings are saved in English in the session. Keep unfamiliar messages
// intact (in particular, never hide a partial scan behind a row-limit hint).
export function resultWarning(message: string): string {
  const trimmed = message.match(/^Inline JSON preview trimmed to (\d+) of (\d+) rows; use aggregation or export_file for full rows\.$/);
  if (trimmed) return t("ds.res.trimmed", { shown: trimmed[1], n: trimmed[2] });
  const latest = message.match(/^Showing latest (\d+) logs\. Append '\| SELECT \.\.\.' for exact SLS SQL aggregation\.$/);
  if (latest) return t("ds.res.slsLatest", { n: latest[1] });
  const cap = message.match(/^SLS returns at most (\d+) rows for SQL without a LIMIT clause; add LIMIT n to get more\.$/);
  if (cap) return t("ds.res.slsLimit", { n: cap[1] });
  if (message === "SLS reported progress Incomplete (partial shard scan). Narrow the time window or re-run for complete results.")
    return t("ds.res.slsIncomplete");
  const empty = message.match(/^(No logs matched|The statistics are empty or zero:).*? between (\S+ \S+) and (\S+ \S+) \(UTC[^)]*\) in Logstore "([^"]+)"/);
  if (empty) return t(empty[1] === "No logs matched" ? "ds.res.slsNoLogs" : "ds.res.slsNoStats", { from: empty[2], to: empty[3], store: empty[4] });
  const cut = message.match(/^Result truncated at (\d+) (?:of \d+ )?rows\. /);
  if (cut) return t("ds.res.cut", { n: cut[1] });
  if (message === "Long cell values are cut in this preview; export_file saves them whole.") return t("ds.res.longCells");
  return message;
}

/** The picker, shortcuts and previous/next controls all use this sequence.
 * Original ordinals stay visible even when matches are non-contiguous. */
export function querySelection(cards: QueryCard[], selected: string, term: string) {
  const matches = cards.map((card, index) => ({ card, index })).filter(({ card }) => matchesQuery(card, term));
  const position = matches.length ? Math.max(0, matches.findIndex(({ card }) => card.id === selected)) : -1;
  return { matches, position, current: matches[position] };
}
