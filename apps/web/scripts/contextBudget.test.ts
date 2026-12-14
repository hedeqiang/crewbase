import { test } from "node:test";
import assert from "node:assert/strict";
import { contextBudget, tokenLabel } from "../src/lib/contextBudget.ts";
import type { ContextBreakdown } from "../src/api.ts";

const usage: ContextBreakdown = {
  agent: "reader", session: "private", model: { provider: "local", model: "test" },
  window: 1000, threshold: 0.8, estimated: 350, used: 350, free: 650, percent: 35, compactions: 0, overThreshold: false,
  segments: [
    { key: "tools", label: "Tools", tokens: 150 },
    { key: "messages", label: "Messages", tokens: 200 },
    { key: "free", label: "Free", tokens: 650 },
  ],
  items: [
    { id: "tool:a", kind: "tools", label: "read", tokens: 50 },
    { id: "tool:b", kind: "tools", label: "server__get", tokens: 100, mcp: true },
  ],
  deferred: [{ id: "deferred:tool:c", kind: "tools", label: "generate", tokens: 700 }],
};

test("active and deferred tools have separate budgets and preserve the window total", () => {
  const { rows, space, deferred } = contextBudget(usage);
  assert.deepEqual(rows.map((r) => [r.kind, r.tokens]), [["messages", 200], ["mcpTools", 100], ["tools", 50]]);
  assert.deepEqual(space.map((r) => [r.kind, r.tokens]), [["buffer", 200], ["free", 450]]);
  assert.equal(deferred[0].tokens, 700);
  assert.equal(deferred[0].deferred, true);
  assert.equal(tokenLabel(167500), "167.5K");
  assert.equal(tokenLabel(1000000), "1M");
});

test("usage past the trigger eats into reserved space and cannot create negative free space", () => {
  const above = contextBudget({ ...usage, used: 915 });
  assert.deepEqual(above.space.map((r) => r.tokens), [85, 0]);
  assert.deepEqual(contextBudget({ ...usage, used: 1010 }).space.map((r) => r.tokens), [0, 0]);
  assert.deepEqual(contextBudget({ ...usage, threshold: .5 }).space.map((r) => r.tokens), [500, 150]);
});

test("rounded categories reconcile to a lower provider count without changing item estimates", () => {
  const { rows, scaled } = contextBudget({ ...usage, used: 123, counted: true });
  assert.equal(scaled, true);
  assert.equal(rows.reduce((sum, r) => sum + r.tokens, 0), 123);
  assert.equal(rows.find((r) => r.kind === "mcpTools")?.items[0].tokens, 100);
});
