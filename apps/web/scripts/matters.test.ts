import test from "node:test";
import assert from "node:assert/strict";
import { groupMatters } from "../src/lib/matters.ts";

test("only current steps count, priority beats recency, sessions are isolated", () => {
  const row = { id: "one", title: "Step 1", session: "a", matter: "work", status: "completed", version: 2 };
  const groups = groupMatters([
    { ...row, id: "later", title: "Step 2" }, { ...row, goal: "Release" },
    { ...row, version: 1, status: "failed" },
    { ...row, session: "b", status: "running", background: true, hold: true },
    { ...row, session: "c", status: "interrupted" },
    { ...row, matter: undefined, status: "cancelled" },
  ]);
  assert.deepEqual(groups.map((x) => x.stage), ["attention", "progress", "delivered", "cancelled"]);
  assert.equal(groups[2].title, "Release");
  assert.equal(groups[2].completed, 2);
  assert.equal(groups[2].past.length, 1);
  assert.ok(groups[1].stoppable && groups[1].hold);
  assert.ok(!groups[0].stoppable);
});

test("a completed background step needs a visible reply before delivery", () => {
  const row = { id: "a", matter: "work", title: "Report", session: "s", status: "completed", background: true };
  const sent = { ...row, report: "delivered" as const, replySeq: 17 };
  for (const report of [undefined, "waiting", "queued", "delivered"] as const) {
    const [g] = groupMatters([{ ...row, report }, { ...sent, id: "b" }]);
    assert.equal(g.stage, "progress");
    assert.ok(g.pending);
  }
  assert.equal(groupMatters([sent])[0].stage, "delivered");
  assert.equal(groupMatters([{ ...row, report: "failed" }])[0].stage, "attention");
});
