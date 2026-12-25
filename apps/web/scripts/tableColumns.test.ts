import test from "node:test";
import assert from "node:assert/strict";
import { columnOffset, columnPage, tableAlignment } from "../src/lib/tableColumns.ts";

test("infer numeric columns without overriding Markdown or changing mixed values", () => {
  const cols = tableAlignment([undefined, undefined, undefined, undefined, undefined, undefined, "left", "center", "right"], [
    ["订单", "**12,000**", "99.8%", "85 ms", "¥1,236.00", "12", "23", "12%", "a"],
    ["支付", "—", "-3.4%", "235 ms", "￥82.16", "未知", "56", "40%", "b"],
  ]);
  assert.deepEqual(cols, [undefined, "right", "right", "right", "right", undefined, "left", "center", "right"]);
  assert.deepEqual(tableAlignment([undefined, undefined], [["", "-"], ["—", "–"]]), [undefined, undefined]);
});

test("paging aligns clipped columns to the visible edge and respects the last page", () => {
  const widths = [58, 64, 60, 73, 60, 73, 76, 286, 286, 60, 84];
  assert.equal(columnPage(widths, 0, 594, 1), 464);
  assert.equal(columnPage(widths, 464, 594, 1), 586);
  assert.equal(columnPage(widths, 464, 594, -1), 0);
  assert.equal(columnPage(widths, 0, 235, 1), 182);
  assert.equal(columnPage(widths, 182, 235, 1), 388);
  assert.equal(columnPage(widths, 388, 235, -1), 182);
});

test("wide fields cannot trap or skip a page, including at fractional widths", () => {
  assert.equal(columnPage([790, 110], 0, 240, 1), 240);
  assert.equal(columnPage([790, 110], 490, 240, -1), 250);
  assert.equal(columnPage([70.5, 78.2, 114, 120], 0, 148.6, 1), 148.7);
  assert.equal(columnPage([50, 50], 0, 420, 1), 0);
});

test("dialog reflow keeps the visible column or partial column, excluding the pinned key", () => {
  const normal = [48, 60, 120, 85], big = [54, 130, 180, 110];
  assert.equal(columnOffset(normal, big, 60, true), 130);
  assert.equal(columnOffset(normal, big, 120, true), 220);
  assert.equal(columnOffset(big, normal, 220, true), 120);
  assert.equal(columnOffset(normal, big, 108, false), 184);
  assert.equal(columnOffset(normal, big, 0, false), 0);
});
