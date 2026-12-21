import assert from "node:assert/strict";
import test from "node:test";
import { checkState, checkSummary } from "../src/lib/prChecks.ts";

test("a failing CI matrix keeps pending checks visible and refreshable", () => {
  const runs = ["success", "cancelled", "skipped", "pending", "failure", "action_required", "pending", "error", "success"]
    .map((conclusion, i) => ({ name: "job-" + i, conclusion, status: conclusion === "pending" ? "in_progress" : "completed" }));
  const { ordered, limit, failed, pending, neutral } = checkSummary(runs);
  assert.deepEqual([failed, pending, neutral], [4, 2, 1]);
  assert.deepEqual(ordered.slice(0, limit).map((r) => r.name), ["job-1", "job-4", "job-5", "job-7", "job-3", "job-6"]);
  assert.deepEqual(ordered.slice(limit).map(checkState), ["success", "success", "neutral"]);
  assert.equal(runs[0].name, "job-0");
});

test("the compact view limits completed checks and distinguishes skipped runs", () => {
  const skipped = { name: "build", status: "completed", conclusion: "skipped" };
  const s = checkSummary(Array(8).fill(skipped));
  assert.equal(s.neutral, 8);
  assert.equal(s.limit, 5);
  assert.equal(checkState({ ...skipped, conclusion: "timed_out" }), "failure");
  assert.equal(checkState({ ...skipped, status: "queued", conclusion: "" }), "pending");
});
