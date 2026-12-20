import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

const { splitTopics, topicRecipients, topicRoot, topicTitle } = await import("../src/lib/topics.ts");
const { project } = await import("../src/projection.ts");
import type { SessionEvent } from "../src/api.ts";

const t0 = Date.parse("2026-01-01T10:00:00Z");
const ev = (seq: number, type: string, data: any, agent = ""): SessionEvent => ({ v: 1, seq, session: "ch1", type, agent, time: new Date(t0 + seq * 1000).toISOString(), data });
const say = (seq: number, agent: string, text: string, tools = false) =>
  ev(seq, "message/assistant", { message: { parts: [{ type: "text", text }, ...(tools ? [{ type: "tool_call", toolCall: { id: "c" + seq, name: "read" } }] : [])] } }, agent);
const seqs = (list: SessionEvent[] | undefined) => (list ?? []).map((e) => e.seq);

test("channel bubbles show only the three latest visible replies in order", () => {
  const events = [
    ev(1, "message/user", { text: "root", topic: true }),
    ev(2, "message/user", { thread: 1, text: "earlier" }),
    ev(3, "turn/start", { thread: 1 }, "a"),
    say(4, "a", "first"),
    ev(5, "message/user", { thread: 1, text: "second", from: "Kim" }),
    say(6, "a", "tool narration", true),
    say(7, "a", "third"),
  ];
  const info = splitTopics(events).topics.get(1)!;
  assert.equal(info.replies, 4);
  assert.deepEqual(info.recent.map((r) => [r.text, r.agent ?? r.from]), [["first", "a"], ["second", "Kim"], ["third", "a"]]);
  assert.equal(info.last, info.recent[2]);
});

test("topic headings use the first nonempty line and leave the message intact", () => {
  const root = ev(1, "message/user", { text: "\n  摊位招募 \r\n开放 20 个摊位" });
  assert.equal(topicTitle(root), "摊位招募");
  assert.equal(root.data?.text, "\n  摊位招募 \r\n开放 20 个摊位");
  assert.equal(topicTitle(say(2, "a", "海边的周末\n活动详情")), "海边的周末");
  assert.equal(topicTitle(), "");
});

test("a log without topic fields is its own main feed", () => {
  const events = [ev(1, "message/user", { text: "hi", to: "a" }), ev(2, "turn/start", { input: "in1" }, "a"), say(3, "a", "hello"), ev(4, "turn/end", { status: "completed" }, "a")];
  const s = splitTopics(events);
  assert.equal(s.main, events);
  assert.equal(s.topics.size, 0);
  assert.equal(s.threadOf.size, 0);
  // the same log grown: still the log itself
  const more = [...events, ev(5, "message/user", { text: "again", to: "a" })];
  assert.equal(splitTopics(more).main, more);
});

test("an explicit topic can mention a recipient and folds their turn into it", () => {
  const events = [
    ev(1, "message/user", { text: "@a look", to: "a", topic: true, inputs: { a: "in1" } }),
    ev(2, "input/claimed", { id: "in1" }, "a"),
    ev(3, "turn/start", { input: "in1", thread: 1 }, "a"),
    ev(4, "step/start", {}, "a"),
    say(5, "a", "reading", true),
    ev(6, "tool/call", { call: { id: "c5", name: "read", args: {} } }, "a"),
    ev(7, "tool/result", { callId: "c5", content: "ok" }, "a"),
    say(8, "a", "done: it works"),
    ev(9, "turn/end", { status: "completed", input: "in1" }, "a"),
    ev(10, "channel/state", { state: "active" }),
  ];
  const s = splitTopics(events);
  assert.deepEqual(seqs(s.main), [1, 10]);
  assert.deepEqual(seqs(s.events.get(1)), [1, 2, 3, 4, 5, 6, 7, 8, 9]);
  const info = s.topics.get(1)!;
  assert.equal(info.rootKind, "user");
  assert.equal(info.opened, true);
  assert.equal(info.replies, 1);
  assert.equal(info.last?.text, "done: it works");
  assert.equal(info.last?.agent, "a");
  assert.deepEqual(info.people, [{ agent: "a" }]);
  assert.deepEqual(info.working, []);
  assert.deepEqual(info.agents, ["a"]);
  assert.equal(topicRoot(s, 8), 1);
  assert.equal(topicRoot(s, 10), 10);

  // the main feed shows the root only; the topic its whole turn
  const main = project(s.main);
  assert.deepEqual(main.items.filter((i) => i.k !== "time").map((i) => i.k), ["user"]);
  const tp = project(s.events.get(1)!);
  const kinds = tp.items.filter((i) => i.k !== "time").map((i) => i.k);
  assert.deepEqual(kinds, ["user", "turn"]);
  const root = tp.items.find((i) => i.k === "user");
  assert.equal(root?.k === "user" && root.receipts?.[0].status, "completed");
});

test("while a topic turn is open the topic says who works in it", () => {
  const events = [
    ev(1, "message/user", { text: "@a go", to: "a", topic: true, inputs: { a: "in1" } }),
    ev(2, "turn/start", { input: "in1", thread: 1 }, "a"),
  ];
  const s = splitTopics(events);
  assert.deepEqual(s.topics.get(1)!.working, ["a"]);
  assert.equal(s.busy.get("a"), 1);
  assert.equal(s.topics.get(1)!.replies, 0);
  // incremental: the next event continues, earlier topics keep identity
  const grown = [...events, say(3, "a", "on it"), ev(4, "turn/end", { status: "completed" }, "a")];
  const s2 = splitTopics(grown);
  assert.notEqual(s2.topics.get(1), s.topics.get(1));
  assert.deepEqual(s.topics.get(1)!.working, ["a"], "a published topic does not change");
  assert.deepEqual(s2.topics.get(1)!.working, []);
  assert.equal(s2.busy.has("a"), false);
  assert.deepEqual(seqs(s2.events.get(1)), [1, 2, 3, 4]);
});

test("interleaved agents: each agent's events go to the topic its own turn works in", () => {
  const events = [
    ev(1, "message/user", { text: "@a one", to: "a", topic: true, inputs: { a: "ia" } }),
    ev(2, "message/user", { text: "@b two", to: "b", topic: true, inputs: { b: "ib" } }),
    ev(3, "turn/start", { input: "ia", thread: 1 }, "a"),
    ev(4, "turn/start", { input: "ib", thread: 2 }, "b"),
    say(5, "b", "b says"),
    say(6, "a", "a says"),
    ev(7, "approval/asked", { callId: "x1", tool: "bash", agent: "a" }, "a"),
    ev(8, "message/user", { text: "lunch?", to: "c", inputs: { c: "ic" } }),
    ev(9, "turn/start", { input: "ic" }, "c"),
    say(10, "c", "sure"),
    ev(11, "turn/end", { status: "completed" }, "c"),
    ev(12, "turn/end", { status: "completed" }, "b"),
    ev(13, "approval/decided", { callId: "x1", outcome: "allowed-once" }),
    ev(14, "turn/end", { status: "completed" }, "a"),
  ];
  const s = splitTopics(events);
  assert.deepEqual(seqs(s.main), [1, 2, 8, 9, 10, 11]);
  assert.deepEqual(seqs(s.events.get(1)), [1, 3, 6, 7, 13, 14]);
  assert.deepEqual(seqs(s.events.get(2)), [2, 4, 5, 12]);
  assert.equal(s.topics.get(1)!.waiting, 0);
  assert.equal(s.topics.get(1)!.last?.text, "a says");
  assert.equal(s.topics.get(2)!.last?.text, "b says");
  // the approval card stays actionable in the topic until decided
  const open = splitTopics(events.slice(0, 7));
  assert.equal(open.topics.get(1)!.waiting, 1);
  const tp = project(open.events.get(1)!);
  assert.ok(tp.items.some((i) => i.k === "approval" && !i.decided));
});

test("a handover inside a topic stays in it and moves its recipients", () => {
  const events = [
    ev(1, "message/user", { text: "@a build", to: "a", topic: true, inputs: { a: "ia" } }),
    ev(2, "turn/start", { input: "ia", thread: 1 }, "a"),
    say(3, "a", "handing to b", true),
    ev(4, "channel/handover", { from: "a", to: "b", note: "your turn" }, "a"),
    ev(5, "turn/end", { status: "completed" }, "a"),
    ev(6, "message/user", { text: "[handover] from a: your turn", to: "b", thread: 1, inputs: { b: "ib" } }),
    ev(7, "turn/start", { input: "ib", thread: 1 }, "b"),
    say(8, "b", "built"),
    ev(9, "turn/end", { status: "completed" }, "b"),
  ];
  const s = splitTopics(events);
  assert.deepEqual(seqs(s.main), [1]);
  assert.deepEqual(seqs(s.events.get(1)), [1, 2, 3, 4, 5, 6, 7, 8, 9]);
  const info = s.topics.get(1)!;
  assert.deepEqual(info.agents, ["b"]);
  // the injected note is not a reply; the agents' answers are
  assert.equal(info.replies, 1);
  assert.deepEqual(info.people, [{ agent: "a" }, { agent: "b" }]);
  assert.deepEqual(topicRecipients(info, "owner"), ["b"]);
  const tp = project(s.events.get(1)!);
  assert.ok(tp.items.some((i) => i.k === "handover"));
});

test("reply in topic on an agent's message makes it the root", () => {
  const events = [
    ev(1, "message/user", { text: "status?", to: "a", inputs: { a: "ia" } }),
    ev(2, "turn/start", { input: "ia" }, "a"),
    say(3, "a", "all green"),
    ev(4, "turn/end", { status: "completed" }, "a"),
  ];
  const before = splitTopics(events);
  assert.equal(before.topics.size, 0);
  const s = splitTopics([
    ...events,
    ev(5, "message/user", { text: "why?", to: "a", thread: 3, from: "Ann", inputs: { a: "ib" } }),
    ev(6, "turn/start", { input: "ib", thread: 3 }, "a"),
    say(7, "a", "because"),
    ev(8, "turn/end", { status: "completed" }, "a"),
    // posting to a message inside the topic lands in its root
    ev(9, "message/user", { text: "ok", to: "a", thread: 7 }),
  ]);
  assert.deepEqual(seqs(s.main), [1, 2, 3, 4]);
  assert.deepEqual(seqs(s.events.get(3)), [3, 5, 6, 7, 8, 9]);
  const info = s.topics.get(3)!;
  assert.equal(info.rootKind, "agent");
  assert.equal(info.opened, false);
  assert.equal(info.rootAgent, "a");
  assert.equal(info.replies, 3);
  assert.deepEqual(info.people, [{ human: "Ann" }, { agent: "a" }, { human: "" }]);
  assert.equal(topicRoot(s, 9), 3);
});

test("default recipients: the root's agent, then the latest person's message", () => {
  const events = [
    ev(1, "message/user", { text: "hi", to: "a" }),
    ev(2, "turn/start", {}, "a"),
    say(3, "a", "report"),
    ev(4, "turn/end", { status: "completed" }, "a"),
    ev(5, "message/user", { text: "@b check", to: "b", also: ["c"], topic: true }),
  ];
  // an agent root with no person's message in it yet: that agent
  const withRoot = splitTopics([...events, ev(6, "turn/start", { thread: 3 }, "a")]);
  assert.deepEqual(topicRecipients(withRoot.topics.get(3), "owner"), ["a"]);
  // a person's root: who it went to
  assert.deepEqual(topicRecipients(withRoot.topics.get(5), "owner"), ["b", "c"]);
  // a later message in the topic decides
  const later = splitTopics([...events, ev(6, "message/user", { text: "@c only you", to: "c", thread: 5 })]);
  assert.deepEqual(topicRecipients(later.topics.get(5), "owner"), ["c"]);
  // nothing known: the owner
  assert.deepEqual(topicRecipients(undefined, "owner"), ["owner"]);
});

test("reactions stay in the main stream, inputs follow their message", () => {
  const events = [
    ev(1, "message/user", { text: "@a go", to: "a", topic: true, inputs: { a: "ia" } }),
    ev(2, "input/queued", { id: "ia" }, "a"),
    ev(3, "turn/start", { input: "ia", thread: 1 }, "a"),
    ev(4, "message/reaction", { target: 1, emoji: "👍" }, "a"),
    ev(5, "message/user", { text: "meanwhile", to: "b", inputs: { b: "ib" } }),
    ev(6, "input/queued", { id: "ib" }, "b"),
    ev(7, "input/queued", { id: "other" }, "a"),
  ];
  const s = splitTopics(events);
  assert.deepEqual(seqs(s.main), [1, 4, 5, 6, 7]);
  assert.deepEqual(seqs(s.events.get(1)), [1, 2, 3]);
});

test("background work started in a topic reports back in it after the turn ended", () => {
  const events = [
    ev(1, "message/user", { text: "@a run the suite", to: "a", topic: true, inputs: { a: "in1" } }),
    ev(2, "turn/start", { input: "in1", thread: 1 }, "a"),
    say(3, "a", "started it in the background"),
    ev(4, "turn/end", { status: "completed", input: "in1" }, "a"),
    ev(5, "message/user", { text: "status?", to: "a" }),
    // the job's result, queued after the topic's turn ended
    ev(6, "input/queued", { id: "in9", session: "ch1", thread: 1, from: "job", tag: "job:j1", text: "[Background job finished] ok" }, "a"),
    ev(7, "input/claimed", { id: "in9" }, "a"),
    ev(8, "turn/start", { input: "in9", thread: 1 }, "a"),
    ev(9, "message/user", { text: "[Background job finished] ok", from: "job", to: "a", thread: 1, inputId: "in9" }),
    say(10, "a", "the suite passed"),
    ev(11, "turn/end", { status: "completed", input: "in9" }, "a"),
  ];
  const s = splitTopics(events);
  assert.deepEqual(seqs(s.main), [1, 5]);
  assert.deepEqual(seqs(s.events.get(1)), [1, 2, 3, 4, 6, 7, 8, 9, 10, 11]);
  const info = s.topics.get(1)!;
  // the job's report is not a reply; the agent's answer to it is
  assert.equal(info.replies, 2);
  assert.equal(info.last?.text, "the suite passed");
});

test("a helper answers in the topic that sent it, even while its caller works elsewhere", () => {
  const events = [
    ev(1, "message/user", { text: "@a research", to: "a", topic: true, inputs: { a: "in1" } }),
    ev(2, "turn/start", { input: "in1", thread: 1 }, "a"),
    ev(3, "subagent/spawned", { childSession: "sub1", child: "helper", task: "dig" }, "a"),
    ev(4, "turn/end", { status: "completed", input: "in1" }, "a"),
    ev(5, "message/user", { text: "@a other thing", to: "a", topic: true, inputs: { a: "in2" } }),
    ev(6, "turn/start", { input: "in2", thread: 5 }, "a"),
    ev(7, "subagent/finished", { childSession: "sub1", stop: "completed" }, "a"),
    ev(8, "turn/end", { status: "failed", error: "boom", input: "in2" }, "a"),
  ];
  const s = splitTopics(events);
  assert.deepEqual(seqs(s.events.get(1)), [1, 2, 3, 4, 7]);
  assert.deepEqual(seqs(s.events.get(5)), [5, 6, 8]);
  // a failed turn shows on its card until the agent works there again
  assert.deepEqual(s.topics.get(5)!.failed, ["a"]);
  assert.deepEqual(s.topics.get(1)!.failed, []);
  const again = [...events, ev(9, "message/user", { text: "retry", to: "a", thread: 5, inputs: { a: "in3" } }), ev(10, "turn/start", { input: "in3", thread: 5 }, "a")];
  assert.deepEqual(splitTopics(again).topics.get(5)!.failed, []);
});

test("a queued handover switches the preview immediately and delayed reports never take it back", () => {
  const events = [
    ev(1, "message/user", { topic: true, text: "@a start", to: "a" }),
    ev(2, "input/queued", { id: "handoff", thread: 1 }, "b"),
    ev(3, "channel/handover", { thread: 1, from: "a", to: "b" }, "a"),
  ];
  const pending = splitTopics(events).topics.get(1)!;
  assert.deepEqual(pending.agents, ["b"]);
  assert.deepEqual([...pending.queued.values()], ["b"]);
  const later = splitTopics([...events,
    ev(4, "message/user", { text: "@c take over", to: "c", thread: 1 }),
    ev(5, "input/claimed", { id: "handoff" }, "b"),
    ev(6, "message/user", { inputId: "handoff", text: "[handover] take over", to: "b", thread: 1 }),
    ev(7, "message/user", { inputId: "job", text: "result", from: "job", to: "a", thread: 1 }),
  ]).topics.get(1)!;
  assert.deepEqual(later.agents, ["c"]);
  assert.equal(later.replies, 1);
  assert.equal(later.queued.size, 0);
  assert.equal(pending.queued.size, 1);
});

test("delivery failures and cancelled inputs stay in their topic before turn/start", () => {
  const s = splitTopics([
    ev(1, "message/user", { topic: true, to: "a", also: ["b"], inputs: { a: "ia", b: "ib" } }),
    ev(2, "input/queued", { id: "ia", thread: 1 }, "a"),
    ev(3, "notice", { rejectedInput: "ib" }, "b"),
    ev(4, "input/cancelled", { id: "ia" }, "a"),
    ev(5, "input/queued", { id: "ic", thread: 1 }, "c"),
    ev(6, "turn/end", { input: "ic", status: "blocked" }, "c"),
  ]);
  assert.deepEqual(seqs(s.main), [1]);
  assert.deepEqual(s.topics.get(1)!.failed, ["b", "c"]);
  assert.equal(s.topics.get(1)!.queued.size, 0);
});

test("mentions select recipients without starting topics, including multiple recipients", () => {
  const log = [
    ev(1, "message/user", { text: "@a @b check", to: "a", also: ["b"], inputs: { a: "a1", b: "b1" } }),
    ev(2, "turn/start", { input: "a1" }, "a"),
    say(3, "a", "checked"),
    ev(4, "turn/end", { input: "a1", status: "completed" }, "a"),
  ];
  assert.equal(splitTopics(log).topics.size, 0);
  assert.equal(splitTopics(log).main, log);
  const s = splitTopics([...log, ev(5, "message/user", { text: "new topic", topic: true, to: "a" }), ev(6, "message/user", { text: "@b continue", thread: 5, to: "b" })]);
  assert.equal(s.topics.size, 1);
  assert.deepEqual(s.topics.get(5)?.agents, ["b"]);
  assert.equal(s.threadOf.get(6), 5);
});
