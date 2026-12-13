import { test } from "node:test";
import assert from "node:assert/strict";
import { missedItems, triggerTime, needsRemoval } from "../src/components/missed.ts";

test("missed decisions exclude handled or disabled jobs and retain original scope", () => {
  const miss = { at: "2026-12-01T10:00:00Z", state: "pending", token: "t" } as const;
  const r = { id: "r", name: "R", prompt: "check", agent: "a", session: "rs", mode: "sandbox", enabled: true, schedule: "daily 10:00", miss };
  const f = { id: "f", agent: "a", session: "one", note: "check CI", due: miss.at, set: "", miss: { ...miss, at: "2026-12-01T11:00:00Z" } };
  const items = missedItems([r, { ...r, enabled: false }, { ...r, miss: { at: miss.at, state: "expired" } }], [], [f]);
  assert.deepEqual(items.map((x) => [x.id, x.session]), [["f", "one"], ["r", "rs"]]);
  assert.deepEqual(missedItems([], [], [{ ...f, miss: undefined, scheduleError: "offline" }]).map((x) => x.id), ["f"]);
});

test("parallel owners and approval text stay visible in the review", () => {
  const w = { id: "w", trigger: "every 1h", name: "review", scheduleError: "failed", steps: [
    { id: "p", kind: "parallel", parallel: [{ id: "s", agent: "a", prompt: "build" }, { id: "t", agent: "b", prompt: "test" }] },
    { id: "g", kind: "approval", approval: { summary: "publish?" } },
  ] };
  const [item] = missedItems([], [w], []);
  assert.deepEqual(item.agents, ["a", "b"]);
  assert.deepEqual(item.instructions, ["s · a · build", "t · b · test", "g · publish?"]);
});

test("failed follow-ups keep their due date and can only be removed after a decision", () => {
  const f = { id: "f", agent: "a", session: "s", note: "check", due: "2026-12-01T10:00:00Z", set: "", scheduleError: "interrupted" };
  const [item] = missedItems([], [], [f]);
  assert.equal(triggerTime(item), f.due);
  assert.equal(needsRemoval(item), true);
  assert.equal(needsRemoval({ ...item, kind: "routines" }), false);
  assert.equal(needsRemoval({ ...item, miss: { at: f.due, state: "pending", token: "pending" } }), false);
});
