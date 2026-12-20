import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

const { acceptsSuggestion, applySuggestion, ghostText, settleSuggestion, suggestionKey, syncSuggestions } = await import("../src/lib/suggestions.ts");
const { topicKey } = await import("../src/lib/topics.ts");

const idle = { enabled: true, draft: "", picker: false, composing: false, busy: false, sending: false, special: false, extras: false };

test("a suggestion belongs to its conversation or channel topic", () => {
  assert.equal(suggestionKey({ session: "s1" }), "s1");
  assert.equal(suggestionKey({ session: "s1", thread: 0 }), "s1");
  assert.equal(suggestionKey({ session: "c1", thread: 42 }), topicKey("c1", 42));
});

test("the speaker survives delivery and an older turn cannot clear the prediction", () => {
  const m = applySuggestion({}, { session: "ch", seq: 11, agent: "bo", text: "就选十点吧" });
  assert.equal(m.ch.agent, "bo");
  assert.equal(applySuggestion(m, { session: "ch", seq: 9, text: "" }), m);
  assert.equal(settleSuggestion(m, "ch").ch.agent, "bo");
});

test("applying keeps the newest guess and drops on an empty text", () => {
  let m = applySuggestion({}, { session: "s1", seq: 5, text: "run the tests" });
  assert.deepEqual(m, { s1: { seq: 5, text: "run the tests" } });
  // an older guess arriving late is ignored
  assert.equal(applySuggestion(m, { session: "s1", seq: 3, text: "old" }), m);
  m = applySuggestion(m, { session: "s1", seq: 9, text: "commit it" });
  assert.equal(m.s1.text, "commit it");
  // a topic's guess leaves the conversation's alone
  m = applySuggestion(m, { session: "s1", thread: 2, seq: 10, text: "ship" });
  assert.equal(Object.keys(m).length, 2);
  m = applySuggestion(m, { session: "s1", seq: 9, text: "" });
  assert.equal(ghostText(m.s1, idle), "");
  assert.equal(ghostText(m[topicKey("s1", 2)], idle), "ship");
});

test("a drop wins against a late event or a snapshot that started earlier", () => {
  const item = { session: "s1", seq: 10, agent: "bo", text: "old" };
  for (const before of [{}, settleSuggestion(applySuggestion({}, item), "s1")]) {
    const dropped = applySuggestion(before, { ...item, text: "" });
    assert.equal(applySuggestion(dropped, item), dropped);
    assert.equal(syncSuggestions(dropped, before, "s1", [item]), dropped);
    const later = applySuggestion(dropped, { ...item, seq: 11, text: "new" });
    assert.equal(ghostText(later.s1, idle), "new");
  }
});

test("an empty snapshot expires missing replies only in its session and keeps newer pushes", () => {
  const item = { session: "s", seq: 3, text: "guess" };
  let before = applySuggestion({}, item);
  before = applySuggestion(before, { ...item, session: "s2" });
  before = applySuggestion(before, { ...item, thread: 1 });
  before = applySuggestion(before, { ...item, thread: 2 });
  const cur = applySuggestion(before, { ...item, thread: 2, seq: 9, text: "new" });
  const next = syncSuggestions(cur, before, "s", []);
  assert.equal(ghostText(next.s, idle), "");
  assert.equal(ghostText(next[topicKey("s", 1)], idle), "");
  assert.equal(ghostText(next[topicKey("s", 2)], idle), "new");
  assert.equal(ghostText(next.s2, idle), "guess");
  assert.equal(applySuggestion(next, item), next);
});

test("a taken or dismissed guess stays away when the same one comes back", () => {
  let m = applySuggestion({}, { session: "s1", seq: 5, text: "go on" });
  m = settleSuggestion(m, "s1");
  assert.equal(ghostText(m.s1, idle), "");
  assert.equal(applySuggestion(m, { session: "s1", seq: 5, text: "go on" }), m);
  // a new guess shows again
  m = applySuggestion(m, { session: "s1", seq: 7, text: "deploy" });
  assert.equal(ghostText(m.s1, idle), "deploy");
  assert.equal(settleSuggestion({}, "s1").s1, undefined);
});

test("the ghost text shows only in an idle, empty composer", () => {
  const held = { seq: 1, text: "yes, do it" };
  assert.equal(ghostText(held, idle), "yes, do it");
  assert.equal(ghostText(undefined, idle), "");
  for (const k of ["picker", "composing", "busy", "sending", "special", "extras"] as const) {
    assert.equal(ghostText(held, { ...idle, [k]: true }), "", k);
  }
  assert.equal(ghostText(held, { ...idle, enabled: false }), "");
  assert.equal(ghostText(held, { ...idle, draft: "y" }), "");
  assert.equal(ghostText(held, { ...idle, draft: " " }), "");
});

test("Tab and → take it; with a modifier they do not", () => {
  assert.equal(acceptsSuggestion({ key: "Tab" }), true);
  assert.equal(acceptsSuggestion({ key: "ArrowRight" }), true);
  assert.equal(acceptsSuggestion({ key: "Tab", shiftKey: true }), false);
  assert.equal(acceptsSuggestion({ key: "ArrowRight", metaKey: true }), false);
  assert.equal(acceptsSuggestion({ key: "Enter" }), false);
  assert.equal(acceptsSuggestion({ key: "a" }), false);
});
