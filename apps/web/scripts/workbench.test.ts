import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";
import type { WorkItem } from "../src/api.ts";

enableTsResolve();
const { overview, workGroup, workTone } = await import("../src/lib/workbench.ts");
function item(status: string, kind = "task", extra?: Partial<WorkItem>): WorkItem {
  return { id: "task:1", title: "Test", session: "a", updated: "", kind, status, ...extra };
}

test("Workbench groups by board, counts explicit task completions and sorts steps by number", () => {
  const items = [
    item("doing", "task", { id: "task:10" }), item("accepted", "request"), item("review", "delegation"),
    item("done"), item("done", "task", { session: "b" }), item("blocked", "task", { id: "task:2" }),
  ];
  const { active, buckets } = overview(items);
  assert.deepEqual(active.map((b) => b.session), ["a"]);
  assert.deepEqual(active[0].progress, { state: "partial", done: 1, total: 3, blocked: 1 });
  assert.deepEqual(active[0].rows.map((i) => i.status), ["done", "blocked", "doing"]);
  assert.equal(buckets.focus.length, 2);
  assert.equal(buckets.history.length, 3);
  assert.equal(buckets.open.length, 1);
  assert.equal(items[0].id, "task:10");
});

test("Schedule excludes missed, paused and invalid entries and orders by actual instant", () => {
  const due = "2026-12-12T10:00:00+08:00";
  const later = "2026-12-12T03:00:00Z";
  const { schedule } = overview([
    item("quiet", "routine", { due: later }), item("scheduled", "followup", { due }),
    item("paused", "routine", { due }), item("blocked", "followup", { due }),
    item("scheduled", "followup", { due: "unknown" }), item("done", "task", { due }),
  ]);
  assert.deepEqual(schedule.map((i) => i.due), [due, later]);
  assert.equal(workGroup(item("reported", "goal")), "focus");
  assert.equal(workTone("approval"), "waiting");
  assert.equal(workTone("failed"), "danger");
  assert.equal(workTone("doing"), "running");
  assert.notEqual(workTone("replied"), "done");
});
