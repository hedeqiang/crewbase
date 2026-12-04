import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

const { project, lastSnippet } = await import("../src/projection.ts");
import type { SessionEvent } from "../src/api.ts";

const ev = (seq: number, type: string, data: any, agent = "a1", time = "2026-01-01T10:00:00Z"): SessionEvent => ({
  seq,
  session: "s1",
  type,
  agent,
  time,
  data,
});

test("project builds user + assistant messages and sanitizes citation URLs", () => {
  const events: SessionEvent[] = [
    ev(1, "message/user", { text: "Hello world" }, ""),
    ev(2, "turn/start", {}, "a1", "2026-01-01T10:00:01Z"),
    ev(
      3,
      "message/assistant",
      {
        message: {
          parts: [
            { type: "text", text: "Answer with links" },
            { type: "citation", text: "Safe HTTPS", meta: { url: "https://example.com/docs" } },
            { type: "citation", text: "Duplicate HTTPS", meta: { url: "https://example.com/docs" } },
            { type: "citation", text: "Safe HTTP", meta: { url: "http://example.org/" } },
            { type: "citation", text: "XSS JS", meta: { url: "javascript:alert(1)" } },
            { type: "citation", text: "Data URI", meta: { url: "data:text/html,<script>alert(1)</script>" } },
            { type: "citation", text: "File URI", meta: { url: "file:///etc/passwd" } },
          ],
        },
      },
      "a1",
      "2026-01-01T10:00:02Z",
    ),
    ev(4, "turn/end", { status: "completed" }, "a1", "2026-01-01T10:00:03Z"),
  ];

  const out = project(events);
  const user = out.items.find((x) => x.k === "user");
  assert.ok(user && user.k === "user");
  assert.equal(user.text, "Hello world");

  const turn = out.items.find((x) => x.k === "turn");
  assert.ok(turn && turn.k === "turn");
  assert.equal(turn.open, false);
  const msgPart = turn.parts.find((p) => p.k === "msg");
  assert.ok(msgPart && msgPart.k === "msg");
  assert.deepEqual(msgPart.it.citations, [
    { title: "Safe HTTPS", url: "https://example.com/docs" },
    { title: "Safe HTTP", url: "http://example.org/" },
  ]);
  assert.equal(lastSnippet(events)?.text, "Answer with links");
});

test("project memoizes results in WeakMap per events array and card set", () => {
  const events: SessionEvent[] = [ev(1, "message/user", { text: "Ping" }, "")];
  const p1 = project(events);
  const p2 = project(events);
  assert.equal(p1, p2);

  const cardsA = new Set(["ext:a", "ext:b"]);
  const cardsB = new Set(["ext:b", "ext:a"]);
  const p3 = project(events, cardsA);
  const p4 = project(events, cardsB);
  assert.equal(p3, p4);
  assert.notEqual(p1, p3);

  const copy = [...events];
  const p5 = project(copy);
  assert.notEqual(p1, p5);
});
