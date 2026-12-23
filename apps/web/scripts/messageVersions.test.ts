import test from "node:test";
import assert from "node:assert/strict";
import type { SessionEvent } from "../src/api.ts";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { project } = await import("../src/projection.ts");
const { blocks } = await import("../src/components/conversation/feedUtil.ts");

function chat() {
  const events: SessionEvent[] = [];
  const push = (type: string, data: object, agent = "a") => events.push({
    v: 1, seq: events.length + 1, session: "s", agent, type, data, time: new Date(1800000000000 + events.length * 1000).toISOString(),
  });
  const ask = (text = "question") => push("message/user", { text }, "");
  const answer = (text?: string) => {
    push("turn/start", {});
    if (text) push("message/assistant", { message: { role: "assistant", parts: [{ type: "text", text }] }, stop: "end" });
    push("turn/end", { status: text ? "completed" : "failed", error: text ? "" : "no available model" });
  };
  const rewind = (from: number, reason = "regenerate") => push("history/rewind", { from, reason });
  return { ask, answer, rewind, view: () => blocks(project([...events]).items) };
}

test("failed retries keep a single question and its date without a version picker", () => {
  const c = chat();
  for (let i = 0; i < 3; i++) {
    const seq = c.ask();
    c.answer();
    c.rewind(seq);
    assert.equal(c.view().filter((b) => b.kind === "versions").length, 0);
  }
  const latest = c.ask();
  c.answer();
  const [one, rest] = c.view();
  assert.equal(rest, undefined);
  assert.ok(one.kind === "rows");
  assert.deepEqual(one.items.filter((it) => it.k === "user").map((it) => it.id), [String(latest)]);
  assert.equal(one.items.filter((it) => it.k === "time").length, 1);
});

test("real answers on either side of failed retries remain browsable in order", () => {
  const c = chat();
  const ids = [];
  for (const text of ["first", undefined, "second", undefined, "latest"]) {
    const seq = c.ask();
    c.answer(text);
    if (text) ids.push(String(seq));
    if (text !== "latest") c.rewind(seq);
  }
  const follow = c.ask("new topic");
  c.answer("unrelated");
  const [versions, rest] = c.view();
  assert.ok(versions.kind === "versions");
  const pages = [...versions.older, versions.current];
  assert.deepEqual(pages.map((rows) => rows[0].k), ["time", "time", "time"]);
  assert.deepEqual(pages.map((rows) => rows.find((it) => it.k === "user")?.id), ids);
  assert.deepEqual(pages.map((rows) => rows.filter((it) => it.k === "turn").length), [1, 1, 1]);
  assert.ok(rest.kind === "rows" && rest.items.some((it) => it.id === String(follow)));
});

test("a pending or failed replacement cannot swallow the next conversation", () => {
  const c = chat();
  const seq = c.ask();
  c.answer("old answer");
  c.rewind(seq);
  assert.equal(c.view()[0].kind, "rows");
  c.ask();
  c.answer();
  const next = c.ask("follow-up");
  const [versions, rest] = c.view();
  assert.ok(versions.kind === "versions" && versions.older.length === 1);
  assert.ok(rest.kind === "rows" && rest.items[0].id === String(next));
});

test("edits preserve the earlier wording even if no answer arrived", () => {
  const c = chat();
  const seq = c.ask("draft");
  c.answer();
  c.rewind(seq, "edit");
  c.ask("revised");
  c.answer("answer");
  const [versions] = c.view();
  assert.ok(versions.kind === "versions");
  assert.equal(versions.older[0].find((it) => it.k === "user")?.text, "draft");
  assert.equal(versions.current.find((it) => it.k === "user")?.text, "revised");
});
