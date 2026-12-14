import type { DataSourceQueryResult } from "../api";
import { cellText, displayCell, pickDefaultMetricCol, type ResultOptions } from "./resultRows";

export type ChartMode = NonNullable<ResultOptions["chartKind"]>;
type ChartKind = Exclude<ChartMode, "auto"> | "number";
type Selection = Pick<ResultOptions, "chartKind" | "metric" | "dimension">;

export interface ChartPoint {
  label: string;
  time: number | null;
  labelValue: string;
  value: number | null;
}

const identifier = /(?:^|_)(?:id|uuid|hash|order_no|phone|zip|port|address|account|traceid|packid)$|编号|单号|订单号/;
const code = /(?:^|_)(?:status|state|type|category|[a-z]*code)$|(?:状态码?|类型|类别)$/;
const temporal = /(?:^|_)(?:date|day|week|month|hour|minute|year|ts|time|timestamp|datetime|created_at|updated_at|bucket)(?:_|$)|时间|日期|月份|小时|年份/;
const counts = /(?:^|_)(?:cnt|count|orders|requests|hits|users|events|records|num)(?:_|$)|^count\(|数量|笔数|次数|订单数/;
const category = /(?:^|_)(?:status|state|type|category|level|channel|source|network|token|coin|asset|currency|chain|method|result|symbol|region)(?:_|$)|状态|分类|类型|类别|渠道|币种|级别/;
const nonAdditive = /(?:^|_)(?:avg|average|rate|ratio|percent|pct|price|latency|duration|response_time|execution_time|elapsed_time|min|max|p\d+|median|balance|score|margin)(?:_|$|\()|平均|均值|比例|占比|价格|耗时|余额|率|[%％]/;
const currency = /(?:^|_)(?:token|coin|currency|asset|symbol)(?:_symbol|_code|_name)?$|币种$/;
const subtotal = /^(?:total|grand total|subtotal|总计|合计|小计)$/i;

function field(name: string) {
  return name.trim().replace(/([a-z])([A-Z])/g, "$1_$2").toLowerCase();
}

function masked(r: DataSourceQueryResult, index: number) {
  const col = r.columns[index];
  return !!(col.masked && col.masked !== "none") || !!r.maskedColumns?.includes(col.name);
}

// A SQL number can be a category or a key. Keep it sortable in the table,
// but never suggest summing order numbers, timestamps or HTTP statuses.
export function chartMetrics(r: DataSourceQueryResult, numeric: number[]) {
  return numeric.filter((i) => {
    const name = field(r.columns[i].name);
    return !masked(r, i) && !identifier.test(name) && !code.test(name) && !(temporal.test(name) && !counts.test(name) && !nonAdditive.test(name));
  });
}

// Parse only explicit calendar values and named Unix timestamps. Treat
// zone-less SQL dates consistently regardless of the browser's timezone.
function instant(value: unknown, name: string): number | null {
  if (value == null) return null;
  const text = String(value).trim();
  if (temporal.test(name) && /^(?:\d{10}|\d{13})$/.test(text)) return Number(text) * (text.length === 10 ? 1000 : 1);
  if (/^(hour|小时)$/.test(name) && /^(?:[01]?\d|2[0-3])$/.test(text)) return Number(text) * 3600000;
  if (/^(year|年份)$/.test(name) && /^\d{4}$/.test(text)) return Date.parse(text + "-01-01T00:00Z");
  if (/^\d{4}-(?:0[1-9]|1[0-2])$/.test(text)) return Date.parse(text + "-01T00:00Z");
  if (!/^\d{4}-\d\d-\d\d(?:[ T]\d\d:\d\d(?::\d\d(?:\.\d+)?)?(?:Z|[+-]\d\d:?\d\d)?)?$/.test(text)) return null;
  const day = Date.parse(text.slice(0, 10));
  if (!Number.isFinite(day) || new Date(day).toISOString().slice(0, 10) !== text.slice(0, 10)) return null;
  if (text.length === 10) return day;
  const ms = Date.parse(text.replace(" ", "T") + (/(?:Z|[+-]\d\d:?\d\d)$/.test(text) ? "" : "Z"));
  return Number.isFinite(ms) ? ms : null;
}

function chooseDimension(r: DataSourceQueryResult, rows: unknown[][], candidates: number[], metrics: number[]) {
  function rank(i: number) {
    const name = field(r.columns[i].name);
    if (metrics.includes(i)) return 0;
    const time = instant(rows[0]?.[i], name) != null && rows.every((row) => instant(row[i], name) != null);
    const unique = new Set(rows.map((row) => row[i])).size === rows.length;
    // A repeated status does not identify an individual order.
    if (time && unique) return 6;
    if (category.test(name) && unique) return 5;
    if (unique) return identifier.test(name) ? 3 : 4;
    return time || category.test(name) ? 2 : 1;
  }
  let best = -1, score = 0;
  for (const i of candidates) {
    const n = rank(i);
    if (n === 6) return i;
    if (n > score) { best = i; score = n; }
  }
  return best;
}

export const barPageSize = 20;

/** The input domain includes zero. Round outwards to keep every point visible. */
export function chartTicks(low: number, high: number, intervals = 4) {
  if (low === high) return [0, 1];
  const target = high / intervals - low / intervals;
  const power = 10 ** Math.floor(Math.log10(target));
  const multiple = [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10].find((n) => n * power >= target) ?? 10;
  const step = Number.isInteger(low) && Number.isInteger(high) ? Math.ceil(multiple * power) : multiple * power;
  const first = Math.floor(low / step), last = Math.ceil(high / step);
  if (!Number.isFinite(first * step) || !Number.isFinite(last * step)) return [...new Set([low, 0, high])];
  return Array.from({ length: last - first + 1 }, (_, i) => (first + i) * step);
}

// Compute the domain, eligibility and denominator on the full filtered
// selection. Only layout may paginate. Never aggregate duplicate keys or
// mutate the table order, even when a time series must be sorted.
export function planChart(r: DataSourceQueryResult, rows: unknown[][], metrics: number[], options: Selection) {
  const metric = options.metric != null && metrics.includes(options.metric)
    ? options.metric : pickDefaultMetricCol(r.columns, metrics, r.query);
  const dimensions = r.columns.flatMap((_, i) => i !== metric && !masked(r, i) ? [i] : []);
  const dimension = options.dimension === -1 || (options.dimension != null && dimensions.includes(options.dimension))
    ? options.dimension : chooseDimension(r, rows, dimensions, metrics);
  const dimName = field(r.columns[dimension]?.name ?? "");
  const metricName = field(r.columns[metric]?.name ?? "");
  const points: ChartPoint[] = rows.map((row, index) => {
    const raw = row[metric];
    const time = instant(row[dimension], dimName);
    const label = dimension === -1 ? "#" + (index + 1) : cellText(row[dimension]);
    return {
      label: time != null && /^(?:\d{10}|\d{13})$/.test(label)
        ? new Date(time).toISOString().replace("T", " ").replace(/(?:\.000)?Z$/, " UTC") : label,
      time,
      value: raw == null ? null : Number(raw),
      labelValue: raw == null ? "—" : displayCell(raw),
    };
  });
  const isTime = points.length > 1 && points.every((p) => p.time != null);
  const sequential = isTime && new Set(points.map((p) => p.time)).size === points.length;
  const limit = /\b(?:limit|top)\s+(?:\d+\s*,\s*)?(\d+)\b/i.exec(r.query);
  const partial = (limit != null && r.rows.length >= Number(limit[1])) || !!r.truncated || r.rowCount > r.rows.length || (r.totalHits ?? 0) > r.rows.length;
  const total = points.reduce((sum, p) => sum + (p.value ?? 0), 0);
  const isCount = counts.test(metricName);
  const mixedUnits = !isCount && r.columns.some((c, i) => i !== metric && currency.test(field(c.name)) && rows.some((row) => row[i] !== rows[0][i]));
  const canPie = !partial && !mixedUnits && !isTime && dimension >= 0 && !identifier.test(dimName)
    && !nonAdditive.test(metricName) && points.length >= 2 && points.length <= 8
    && Number.isFinite(total) && total > 0 && points.every((p) => p.value != null && p.value >= 0 && p.label.trim() && p.label !== "NULL")
    && !points.some((p) => subtotal.test(p.label.trim())) && new Set(points.map((p) => p.label.trim())).size === points.length;
  const canLine = points.length >= 2 && (!isTime || sequential) && points.filter((p) => p.value != null).length >= 2;
  const canColumn = points.length > 1 && points.length <= 60;
  const ranking = limit && /\border\s+by\b[^;]*\bdesc\b/i.test(r.query);
  const recommend: ChartKind = points.length === 1 ? "number"
    : sequential && canLine ? "line"
    : ranking ? "bar"
    : canPie && category.test(dimName) && isCount && points.length <= 6 ? "pie"
    : points.length > 10 || dimension < 0 || identifier.test(dimName) || points.some((p) => p.label.length > 12) ? "bar" : "column";
  const allowed = { bar: true, column: canColumn, pie: canPie, line: canLine };
  const requested = options.chartKind ?? "auto";
  const kind = requested !== "auto" && allowed[requested] ? requested : recommend;
  if (sequential && (kind === "line" || kind === "column")) points.sort((a, b) => a.time! - b.time!);
  let low = 0, high = 0;
  for (const p of points) {
    if (p.value == null) continue;
    low = Math.min(low, p.value);
    high = Math.max(high, p.value);
  }
  return { dimension, dimensions, metric, kind, recommend, allowed, canPie, partial, points, total, low, high, sequential, mixedUnits };
}

export type ChartPlan = ReturnType<typeof planChart>;
