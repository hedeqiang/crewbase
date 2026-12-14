import test from "node:test";
import assert from "node:assert/strict";
import type { DataSourceQueryResult } from "../src/api.ts";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { chartMetrics, planChart, chartTicks } = await import("../src/lib/resultCharts.ts");
const { numericColumns } = await import("../src/lib/resultRows.ts");

function result(names: string[], rows: unknown[][], overrides: Partial<DataSourceQueryResult> = {}): DataSourceQueryResult {
  return { datasourceId: "db", datasourceName: "Reporting", driver: "mysql", query: "", durationMs: 1,
    columns: names.map((name) => ({ name })), rows, rowCount: rows.length, ...overrides };
}

function plan(r: DataSourceQueryResult, options = {}, rows = r.rows) {
  return planChart(r, rows, chartMetrics(r, numericColumns(r)), options);
}

test("chronological trend keeps the table order intact and gaps distinct from zero", () => {
  const r = result(["day", "orders"], [["2026-01-10", 2], ["2026-01-02", null], ["2026-01-01", 0]]);
  const chart = plan(r);
  assert.equal(chart.kind, "line");
  assert.deepEqual(chart.points.map((p) => p.value), [0, null, 2]);
  assert.equal(r.rows[0][0], "2026-01-10");
  assert.equal(chart.points[2].time! - chart.points[0].time!, 9 * 86400000);
  const columns = plan(r, { chartKind: "column" });
  assert.equal(columns.kind, "column");
  assert.deepEqual(columns.points, chart.points);
  assert.deepEqual(plan(r, { chartKind: "bar" }).points.map((p) => p.value), [2, null, 0]);
});

test("numeric status is a dimension, not a metric, and completeness gates shares", () => {
  const r = result(["status", "cnt"], [[200, 82], [403, 12], [500, 6]]);
  const p = plan(r);
  assert.equal(p.kind, "pie");
  assert.equal(p.metric, 1);
  assert.equal(p.dimension, 0);
  assert.equal(p.total, 100);
  for (const partial of [{ truncated: true }, { rowCount: 60 }, { totalHits: 90 }]) {
    const chart = plan({ ...r, ...partial }, { chartKind: "pie" });
    assert.equal(chart.canPie, false);
    assert.notEqual(chart.kind, "pie");
  }
  assert.equal(plan(r, {}, r.rows.slice(1)).total, 18);
});

test("a scalar shows its exact value and identifiers or masked columns never become metrics", () => {
  const scalar = result([], [["100000000000000000.0001"]], { columns: [{ name: "amount", type: "DECIMAL(24,4)" }] });
  assert.equal(plan(scalar).kind, "number");
  assert.equal(plan(scalar).points[0].labelValue, "100000000000000000.0001");
  const ids = result([], [[123, 456, 7, 2]], { columns: [{ name: "order_id" }, { name: "traceId" }, { name: "balance", masked: "hash" }, { name: "status" }] });
  assert.deepEqual(chartMetrics(ids, numericColumns(ids)), []);
});

test("comparisons use columns, rankings use bars with a global signed domain", () => {
  const r = result(["source", "amount"], [["A", -105], ["B", 38], ["C", 14]]);
  const p = plan(r);
  assert.equal(p.kind, "column");
  assert.equal(p.canPie, false);
  assert.equal(p.low, -105);
  assert.equal(p.high, 38);
  const many = result(["source", "amount"], Array.from({ length: 42 }, (_, i) => ["Name " + i, i - 4]));
  assert.equal(plan(many).kind, "bar");
  assert.equal(plan(many).high, 37);
  assert.equal(plan(many).low, -4);
});

test("shares require unique, complete, nonnegative and compatible categories", () => {
  for (const r of [
    result(["kind", "cnt"], [["a", 1], ["a", 2]]),
    result(["kind", "cnt"], [["a", 1], ["b", null]]),
    result(["kind", "cnt"], [["a", 0], ["b", 0]]),
    result(["kind", "cnt"], [["a", 1], ["b", -1]]),
    result(["coin", "amount"], [["BTC", 2], ["USD", 5]]),
    result(["channel", "success_rate"], [["A", 0.4], ["B", 0.6]]),
    result(["status", "cnt"], [["a", 1], ["b", 1]], { query: "SELECT status, count(*) cnt FROM t GROUP BY status LIMIT 2" }),
  ]) {
    assert.equal(plan(r, { chartKind: "pie" }).canPie, false, r.query || r.columns[1].name);
  }
});

test("Unix time buckets, SQL order and manual dimensions are respected", () => {
  const r = result(["__time__", "cnt", "amount"], [[1735862400, 8, 71], [1735689600, 2, 1]], { query: "select * from t order by cnt desc" });
  const p = plan(r);
  assert.equal(p.kind, "line");
  assert.equal(p.metric, 1);
  assert.deepEqual(p.points.map((d) => d.value), [2,8]);
  assert.equal(plan(r, { metric: 2, dimension: -1 }).kind, "bar");
  assert.equal(plan(r, { metric: 2, chartKind: "bar" }).kind, "bar");
  assert.equal(plan(result(["day", "cnt"], [["2026-02-30", 1], ["2026-03-02", 2]])).sequential, false);
});

test("a full month supports both lines and columns, repeated dates do not form a trend", () => {
  const month = result(["day", "cnt"], Array.from({ length: 31 }, (_, i) => ["2026-01-" + String(i + 1).padStart(2, "0"), i]));
  assert.equal(plan(month).kind, "line");
  assert.equal(plan(month, { chartKind: "column" }).kind, "column");
  const duplicate = result(["day", "cnt"], [["2026-01-01", 1], ["2026-01-01", 2]]);
  assert.equal(plan(duplicate, { chartKind: "line" }).allowed.line, false);
  const unix = result(["ts", "cnt"], [[1735689600, 2], [1735862400, 5]]);
  assert.equal(plan(unix).points[0].label, "2025-01-01 00:00:00 UTC");
});

test("top queries favour ranking, share charts reject subtotals and distinguish units from amounts", () => {
  const top = result(["channel", "cnt"], [["A", 11], ["B", 4]], { query: "SELECT channel, COUNT(*) cnt FROM t GROUP BY channel ORDER BY cnt DESC LIMIT 2" });
  assert.equal(plan(top).kind, "bar");
  assert.equal(plan(top).allowed.pie, false);
  assert.equal(plan(result(["状态", "笔数"], [["成功", 8], ["合计", 12]])).allowed.pie, false);
  assert.equal(plan(result(["type", "token_amount"], [["A", 15], ["B", 7]])).mixedUnits, false);
  assert.equal(plan(result(["type", "response_time_ms"], [["A", 10], ["B", 9]])).metric, 1);
});

test("chart ticks cover the data, include zero and use readable intervals", () => {
  assert.deepEqual(chartTicks(0, 15238), [0, 4000, 8000, 12000, 16000]);
  assert.deepEqual(chartTicks(0, 3), [0, 1, 2, 3]);
  for (const [low, high] of [[0, 0], [-0.05, 0.01], [-18, -0], [-100, 33], [0, 0.0000004]]) {
    const ticks = chartTicks(low, high);
    assert.ok(ticks[0] <= low && ticks[ticks.length - 1] >= high);
    assert.ok(ticks.includes(0) && ticks.length >= 2 && ticks.length <= 7);
  }
});

test("hour buckets are chronological, identifiers stay categorical and explicit no-mask decimals work", () => {
  const hours = plan(result(["hour", "orders"], [[23, 1], [8, 4], [11, 2]]));
  assert.equal(hours.kind, "line");
  assert.deepEqual(hours.points.map((p) => p.label), ["8", "11", "23"]);
  const decimal = result([], [["10.5000000001"]], { columns: [{ name: "amount", type: "DECIMAL", masked: "none" }] });
  assert.deepEqual(chartMetrics(decimal, numericColumns(decimal)), [0]);
  const hidden = result(["address", "status", "cnt"], [[111, 1, 9], [222, 2, 3]], { maskedColumns: ["address"] });
  assert.deepEqual(plan(hidden).dimensions, [1]);
});

test("automatic selection avoids time or share claims for a detail list with repeated categories", () => {
  const r = result(["order_id", "status", "amount"], [[123, "paid", 10], [456, "paid", 50], [789, "pending", 8]]);
  const p = plan(r);
  assert.equal(p.metric, 2);
  assert.equal(p.allowed.pie, false);
  assert.equal(p.dimension, 0);
  assert.equal(p.kind, "bar");
});

test("localized status and type codes describe counts, never sums of codes", () => {
  for (const name of ["订单状态", "交易类型", "type", "status_code"]) {
    const chart = plan(result([name, "笔数"], [[1, 12], [2, 4]]));
    assert.equal(chart.kind, "pie");
    assert.equal(chart.total, 16);
    assert.equal(chart.metric, 1);
  }
  const r = result(["channel", "成功率(%)"], [["A", 95], ["B", 94]]);
  assert.equal(plan(r, { chartKind: "pie" }).allowed.pie, false);
});
