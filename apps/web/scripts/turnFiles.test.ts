import test from "node:test";
import assert from "node:assert/strict";
import { turnOrigins } from "../src/lib/turnFiles.ts";
import type { FeedItem } from "../src/projection.ts";

const reply = {
  k: "agent", agent: "weekly", id: "21", text: "done", time: "now", thinking: "", citations: [], searches: [], refusal: false,
  turnInput: "t1", turnEnded: "end", stats: { steps: [], status: "completed" },
} satisfies FeedItem;
const turn = {
  k: "turn", agent: "weekly", id: "19", time: "now", open: false,
  parts: [{ k: "msg", it: reply, narration: false }],
} satisfies FeedItem;
const check = {
  k: "sys", id: "22", tone: "info", text: "", verification: { passed: true }, turnInput: "t1", ended: "end",
} satisfies FeedItem;

test("file history links a turn to the original reply even if there is also a verification result", () => {
  const found = turnOrigins([turn, check, { ...check, turnInput: "t2" }], "weekly");
  assert.deepEqual([...found], [["t1", { ended: "end", seq: 21 }], ["t2", { ended: "end" }]]);
  assert.deepEqual(turnOrigins([reply], "weekly").get("t1"), found.get("t1"));
});

test("file history excludes other agents, superseded replies and unfinished turns", () => {
  const superseded = { from: 1, at: 23, agent: "weekly", reason: "edit" };
  const items: FeedItem[] = [
    { ...turn, superseded }, { ...reply, superseded }, { ...check, superseded },
    { ...turn, agent: "other" }, { ...reply, agent: "other" }, { ...reply, turnEnded: undefined },
  ];
  assert.equal(turnOrigins(items, "weekly").size, 0);
});
