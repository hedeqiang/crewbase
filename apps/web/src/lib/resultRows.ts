import type { DataSourceQueryResult } from "../api";
import { uiLocale } from "../i18n";

export function isNumVal(v: unknown): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

function csvEscape(v: unknown): string {
  if (v === null || v === undefined) return "";
  const s = typeof v === "object" ? JSON.stringify(v) : String(v);
  if (/[",\n\r]/.test(s)) return `"${s.replace(/"/g, '""')}"`;
  return s;
}

export function pickDefaultMetricCol(columns: DataSourceQueryResult["columns"], numericCols: number[], query?: string): number {
  if (numericCols.length === 0) return -1;
  if (numericCols.length === 1) return numericCols[0];

  // 1. Prefer column referenced in SQL ORDER BY clause
  if (query) {
    const m = query.match(/order\s+by\s+[`"[]?([a-zA-Z0-9_.\u4e00-\u9fa5]+)[`"\]]?/i);
    if (m) {
      const target = m[1].toLowerCase().split(".").pop() ?? "";
      const hit = numericCols.find((i) => columns[i]?.name.toLowerCase() === target);
      if (hit !== undefined) return hit;
    }
  }

  // 2. Prefer primary business metrics over plain counts/ids
  const metricRe = /(gmv|aov|amount|revenue|sales|total|sum|avg|rate|ratio|price|profit|cost|margin|budget|latency|duration|score|value|pay)/i;
  const preferred = numericCols.find((i) => metricRe.test(columns[i]?.name ?? ""));
  if (preferred !== undefined) return preferred;

  // 3. Avoid pure ID columns when another numeric column exists
  const nonId = numericCols.find((i) => !/(^|_)id$/i.test(columns[i]?.name ?? ""));
  return nonId ?? numericCols[0];
}

type Columns = DataSourceQueryResult["columns"];
export type ResultView = "logs" | "table" | "chart" | "json" | "explain";
export interface ResultOptions {
  view: ResultView;
  filter: string;
  level: string;
  httpClass: 4 | 5 | null;
  issuesOnly?: boolean;
  trace?: { key: string; value: string };
  sortCol: number;
  ascending: boolean;
  expanded: boolean;
  dimension?: number;
  metric?: number;
  chartKind?: "auto" | "line" | "column" | "bar" | "pie";
  chartPage: number;
  jsonPage: number;
  includeMetadata?: boolean;
}

export const clearFilters = { filter: "", level: "", httpClass: null, issuesOnly: false, trace: undefined };

export function hasResultFilters(options: ResultOptions) {
  return !!(options.filter.trim() || options.level || options.httpClass || options.issuesOnly || options.trace);
}

export const initialOptions: ResultOptions = {
  ...clearFilters, view: "table", sortCol: -1, ascending: true, expanded: false,
  chartPage: 0, jsonPage: 0,
};

export function cellText(value: unknown): string {
  if (value == null) return "NULL";
  return typeof value === "object" ? JSON.stringify(value) : String(value);
}

// SQL drivers may return exact amounts and large integers as strings.
// Column metadata keeps identifiers in VARCHAR columns textual.
const exactType = /^(?:UNSIGNED )?(?:DECIMAL|NEWDECIMAL|NUMERIC|MONEY|(?:TINY|SMALL|MEDIUM|BIG)?INT(?:EGER|[248])?)\b/i;
const decimal = /^([+-]?)(\d+)(?:\.(\d+))?(?:e([+-]?\d+))?$/i;

function magnitude(value: unknown) {
  const [, sign, whole, fraction = "", exponent = "0"] = decimal.exec(String(value))!;
  const raw = whole + fraction;
  const digits = raw.replace(/^0+/, "");
  return { sign: !digits ? 0 : sign === "-" ? -1 : 1, digits: digits.replace(/0+$/, ""),
    power: whole.length + Number(exponent) - (raw.length - digits.length) };
}

// Use exact decimal digits to break ties such as two adjacent 64-bit IDs
// that round to the same float. Comparing strings directly would put 10 before 2.
function compareNumbers(x: unknown, y: unknown) {
  const a = Number(x);
  const b = Number(y);
  if (a !== b) return a < b ? -1 : 1;
  if (x === y) return 0;
  const left = magnitude(x);
  const right = magnitude(y);
  if (left.sign !== right.sign) return left.sign - right.sign;
  const order = left.power - right.power || (left.digits === right.digits ? 0 : left.digits < right.digits ? -1 : 1);
  return left.sign * order;
}

// Reuse the formatter when searching or painting large numeric columns.
let numbers: { locale: string; format: (n: number) => string } | undefined;
export function displayCell(value: unknown) {
  if (!isNumVal(value)) return cellText(value);
  const locale = uiLocale();
  if (numbers?.locale !== locale) numbers = { locale, format: new Intl.NumberFormat(locale, { maximumSignificantDigits: 17 }).format };
  return numbers.format(value);
}

/** All views and downloads use this ordering. Never sort the cached source in place. */
export function selectRows(rows: unknown[][], { filter, sortCol, ascending }: Pick<ResultOptions, "filter" | "sortCol" | "ascending">, numeric: number[] = []): unknown[][] {
  const q = filter.trim().toLowerCase();
  const matches = q ? rows.filter((row) => row.some((v) => cellText(v).toLowerCase().includes(q)
    || (isNumVal(v) && displayCell(v).includes(q)))) : rows;
  if (sortCol < 0) return matches;
  return [...matches].sort((a, b) => {
    const x = a[sortCol];
    const y = b[sortCol];
    if (x == null || y == null) return Number(x == null) - Number(y == null);
    const cmp = isNumVal(x) && isNumVal(y) ? x - y
      : numeric.includes(sortCol) ? compareNumbers(x, y) : cellText(x).localeCompare(cellText(y));
    return ascending ? cmp : -cmp;
  });
}

export function resultCSV(columns: Columns, rows: unknown[][]): string {
  return [
    columns.map((c) => csvEscape(c.name)).join(","),
    ...rows.map((r) => columns.map((_, i) => csvEscape(r[i])).join(",")),
  ].join("\r\n");
}

/** Page after filtering. A page boundary must never affect a CSV download. */
export function resultPage<T>(rows: T[], index: number, size: number) {
  const page = Math.max(0, Math.min(index, Math.ceil(rows.length / size) - 1));
  const start = page * size;
  return { page, start, rows: rows.slice(start, start + size) };
}

export function numericColumns(res: DataSourceQueryResult): number[] {
  return res.columns.flatMap((column, col) => {
    const exact = exactType.test(column.type ?? "");
    let found = false;
    for (const row of res.rows) {
      if (row[col] == null) continue;
      const value = row[col];
      if (!isNumVal(value) && !(exact && typeof value === "string" && decimal.test(value) && Number.isFinite(Number(value)))) return [];
      found = true;
    }
    return found ? [col] : [];
  });
}
