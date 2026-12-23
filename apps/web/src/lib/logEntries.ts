import type { DataSourceQueryResult } from "../api";
import { formatLogJSON } from "./logJSON";
import { cellText, type ResultOptions } from "./resultRows";

type Columns = DataSourceQueryResult["columns"];
export interface LogEntry {
  time: string;
  level: string;
  message: string;
  raw: string;
  body: number;
  http?: HTTPEvent;
  json?: boolean;
  traceId?: string;
}

interface HTTPEvent {
  method: string;
  path: string;
  status: number;
  error?: string;
}

// HTTP paths are application data, unlike the SLS collector's file path.
// Keep query strings, client details and request payloads out of the list.
function httpEvent(obj: Record<string, unknown>): HTTPEvent | undefined {
  const method = typeof obj.method === "string" ? obj.method.toUpperCase() : "";
  const path = typeof obj.path === "string" ? obj.path.split(/[?#]/, 1)[0] : "";
  const status = obj.status ?? obj.status_code ?? obj.statusCode;
  if (!/^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|CONNECT|TRACE)$/.test(method) || !path.startsWith("/")) return;
  if ((typeof status !== "number" && typeof status !== "string") || !/^[1-5]\d\d$/.test(String(status))) return;
  const error = [obj.error_message, obj.errorMessage, obj.error].find((v): v is string => typeof v === "string" && !!v.trim());
  return { method, path, status: Number(status), error };
}

const bodyKeys = ["message", "msg", "content", "log", "body", "text", "event", "error"];
const levelKeys = ["level", "severity", "loglevel", "log_level", "levelname", "severity_text"];
const levels = ["FATAL", "CRITICAL", "ERROR", "WARN", "NOTICE", "INFO", "SUCCESS", "DEBUG", "TRACE"];

/** Do not hide application fields such as HTTP path, source, or request ID. */
export function isCollectionField(name: string) {
  return name.startsWith("__tag__:") || /^__(source|topic|receive_time|pack_id|hostname|path)__$/.test(name)
    || /^_(container_ip|container_name|image_name|namespace|pod_name|pod_uid|source|time|cluster_id|node_ip|node_name)_$/.test(name);
}

function severity(value: unknown): string {
  if (typeof value !== "string") return "";
  const name = value.trim().toUpperCase();
  if (name === "WARNING") return "WARN";
  if (name === "ERR") return "ERROR";
  return levels.includes(name) ? name : "";
}

function parseBody(raw: string): Pick<LogEntry, "level" | "message" | "http" | "json" | "traceId"> {
  const line = raw.trim();
  if (line.startsWith("{") && line.endsWith("}")) {
    try {
      const obj: Record<string, unknown> = JSON.parse(line);
      const level = levelKeys.map((key) => severity(obj[key])).find(Boolean) ?? "";
      const message = bodyKeys.map((key) => obj[key]).find((v): v is string => typeof v === "string" && !!v.trim());
      const http = httpEvent(obj);
      return { level, message: message ?? raw, http, json: true };
    } catch {
      // A partial JSON log is still useful as text.
    }
  }
  // Only classify a level in the header. "error" in a stack frame or a
  // successful message must not turn that record into an error.
  const header = line.replace(/^\[?\d{4}-\d\d-\d\d[ T]\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?\]?\s+(?:\|\s*)?/, "");
  // A timestamped Java log can put MDC, service and thread before the
  // level. Require a logger and separator, so bracketed prose is left alone.
  if (header !== line && header.startsWith("[")) {
    const java = /^(?:\[[^\]\r\n]{0,160}\][ \t]+){1,4}([A-Z]+)[ \t]+[\w.$]+[ \t]+-[ \t]+(.+)$/s.exec(header);
    const level = severity(java?.[1]);
    if (java && level) {
      const trace = /^traceId:\s*([\w.-]{1,128})\s+spanId:\s*[\w.-]{1,128}\s+(.+)$/s.exec(java[2]);
      if (trace && !/^(?:-|null|0+)$/i.test(trace[1])) return { level, traceId: trace[1], message: trace[2] };
      return { level, message: java[2] };
    }
  }
  const head = header.match(/^(?:\[([a-z]+)\]|level=([a-z]+)|([a-z]+)(?=[\s|:]))(?:\s*[|:]\s*|\s+)/i);
  if (!head) return { level: "", message: raw };
  const rest = header.slice(head[0].length);
  // Traceback locals such as "error = ..." and "error rate ..." are not
  // headers. A bare level needs uppercase or an explicit separator.
  const bare = head[3];
  if (bare && (rest.startsWith("=") || (bare !== bare.toUpperCase() && !/[|:]/.test(head[0]))))
    return { level: "", message: raw };
  const level = severity(head[1] ?? head[2] ?? bare);
  if (!level) return { level: "", message: raw };
  // Loguru and similar formatters append the message after module:method:line.
  // Keep the complete header (including trace IDs) in the original entry.
  const location = /(?:^|\|)\s*[\w.<>-]+:[\w.<>-]+:\d+\s+-\s+/.exec(rest);
  const message = location ? rest.slice(location.index + location[0].length) : rest;
  return { level, message: message || raw };
}

function indices(names: string[], keys: string[]) {
  return keys.map((k) => names.indexOf(k)).filter((i) => i >= 0);
}

/** Project the returned rows once. Keep original row identity for
 *  filters, sorting, CSV, the raw table and the details dialog. */
export function projectLogs(columns: Columns, rows: unknown[][]) {
  const names = columns.map((c) => c.name.toLowerCase());
  const bodies = indices(names, bodyKeys);
  const levelCols = indices(names, levelKeys);
  const timeCol = names.indexOf("__time__");
  // Results saved before the column named its zone were in UTC.
  const zone = (columns[timeCol]?.type?.match(/UTC[+-]\d\d:\d\d$/)?.[0] ?? "UTC").replace("+00:00", "");
  const fields = names.flatMap((name, i) => i === timeCol || isCollectionField(name) ? [] : [i]);
  const byRow = new Map<unknown[], LogEntry>();
  const counts = new Map<string, number>();
  const httpCounts = { 4: 0, 5: 0 };
  let labelled = 0;
  let day: string | undefined;
  for (const row of rows) {
    const body = bodies.find((i) => row[i] != null && row[i] !== "") ?? -1;
    const raw = body >= 0 ? cellText(row[body]) : fields.filter((i) => row[i] != null && row[i] !== "")
      .map((i) => columns[i].name + "=" + cellText(row[i])).join("  ");
    const parsed = parseBody(raw);
    const level = levelCols.map((i) => severity(row[i])).find(Boolean) || parsed.level;
    const time = row[timeCol] == null ? "" : String(row[timeCol]);
    byRow.set(row, { ...parsed, time, level, body, raw });
    if (parsed.http && parsed.http.status >= 400) httpCounts[parsed.http.status >= 500 ? 5 : 4]++;
    const date = /^(\d{4}-\d\d-\d\d) \d\d:\d\d:\d\d$/.exec(time)?.[1] ?? "";
    if (day === undefined) day = date;
    else if (day !== date) day = "";
    if (level) {
      labelled++;
      counts.set(level, (counts.get(level) ?? 0) + 1);
    }
  }
  const available = levels.filter((level) => counts.has(level)).map((level) => ({ level, count: counts.get(level)! }));
  return { byRow, levels: available, labelled, day, zone, httpCounts };
}

export type LogProjection = ReturnType<typeof projectLogs>;

// Restrict the lookup to the selected top-level field. A substring in a
// payload, a collector tag or a different ID must not link unrelated requests.
function matchesID(entry: LogEntry, trace: NonNullable<ResultOptions["trace"]>) {
  if (!entry.json) return trace.key === "traceId" && entry.traceId === trace.value;
  const id: unknown = JSON.parse(entry.raw)[trace.key];
  if (typeof id === "string") return id === trace.value;
  if (typeof id !== "number") return false;
  return formatLogJSON(entry.raw)?.fields.some((f) => f.key === trace.key && f.source === trace.value);
}

export function filterLogs(rows: unknown[][], logs: LogProjection, selected: string, httpClass?: 4 | 5 | null,
  issuesOnly = false, trace?: ResultOptions["trace"]) {
  if (!selected && !httpClass && !issuesOnly && !trace) return rows;
  return rows.filter((row) => {
    const entry = logs.byRow.get(row);
    if (!entry) return false;
    if (trace && !matchesID(entry, trace)) return false;
    if (issuesOnly && (entry.http?.status ?? 0) < 400 && !["ERROR", "FATAL", "CRITICAL"].includes(entry.level)) return false;
    if (httpClass && (!entry.http || Math.floor(entry.http.status / 100) !== httpClass)) return false;
    if (!selected) return true;
    const level = entry.level;
    if (selected === "labelled") return !!level;
    if (selected === "unlabelled") return !level;
    return level === selected;
  });
}
