import test from "node:test";
import assert from "node:assert/strict";
import type { AgentView, SessionEvent } from "../src/api/types.ts";
import { agentActivity, workElsewhere, restoreTools, updateTools, type ActiveTools } from "../src/lib/agentActivity.ts";

const agent = { id: "a", session: "home", statusSession: "channel", status: "running", paused: false } as AgentView;
const preview = (arg: unknown) => String(arg);
const ev = (seq: number, type: string, id = "", session = "channel", agent = "a"): SessionEvent => ({
  seq, type, agent, session, v: 1, time: String(seq),
  data: type === "tool/call" ? { call: { id, name: "read", args: id } } : { callId: id },
});

test("the face follows live work, but failures and requests for input take priority", () => {
  assert.equal(agentActivity(agent, false, false, false), "thinking");
  assert.equal(agentActivity(agent, false, false, true), "writing");
  assert.equal(agentActivity(agent, false, true, true), "executing");
  assert.equal(agentActivity(agent, true, true, false), "waiting");
  assert.equal(agentActivity({ ...agent, status: "waiting" }, false, true, true), "waiting");
  assert.equal(agentActivity({ ...agent, status: "failed" }, true, true, true), "failed");
  assert.equal(agentActivity({ ...agent, status: "idle" }, false, true, true), "idle");
  assert.equal(agentActivity({ ...agent, status: "paused" }, false, false, false), "paused");
  assert.equal(agentActivity({ ...agent, status: "idle", paused: true }, false, false, false), "paused");
  assert.equal(agentActivity({ ...agent, paused: true }, false, true, false), "executing");
});

test("parallel tool completions fall back to the remaining call and then release the face", () => {
  let state: ActiveTools = {};
  const apply = (event: SessionEvent) => { state = updateTools(state, event, preview); };
  apply(ev(1, "tool/call", "first"));
  apply(ev(2, "tool/call", "second"));
  apply(ev(2, "tool/call", "second"));
  assert.deepEqual(state.a?.calls.map((c) => c.id), ["first", "second"]);
  apply(ev(3, "tool/result", "second"));
  apply(ev(4, "tool/result", "first", "other-session"));
  apply(ev(5, "tool/result", "first", "channel", "other-agent"));
  assert.equal(state.a?.calls.at(-1)?.arg, "first");
  apply(ev(6, "tool/result", "first"));
  assert.equal(state.a?.calls.length, 0);
  apply(ev(7, "tool/call", "third"));
  apply(ev(8, "turn/end"));
  assert.equal(state.a, undefined);
});

test("an interrupted turn cannot keep the next one in executing state", () => {
  const state = updateTools({}, ev(5, "tool/call", "old"), preview);
  assert.equal(updateTools(state, ev(7, "turn/start"), preview).a, undefined);
  assert.equal(updateTools(state, ev(1, "turn/start", "", "home"), preview).a, undefined);
});

test("reload recovers only the running session and does not undo a newer pushed result", () => {
  const agents = { a: agent };
  const log = [ev(1, "tool/call", "old"), ev(2, "turn/end"), ev(3, "turn/start"), ev(4, "tool/call", "live")];
  const tools = restoreTools({}, "channel", log, agents, preview);
  assert.deepEqual(tools.a?.calls.map((c) => c.id), ["live"]);
  assert.equal(restoreTools(tools, "home", [ev(9, "turn/start", "", "home")], agents, preview), tools);
  const done = updateTools(tools, ev(5, "tool/result", "live"), preview);
  assert.equal(restoreTools(done, "channel", log, agents, preview), done);
  const restored = restoreTools(tools, "channel", [...log, ev(5, "tool/result", "live")], agents, preview);
  assert.equal(restored.a?.calls.length, 0);
});

test("a gap before a pushed call is repaired even when that call already finished", () => {
  const log = [ev(1, "turn/start"), ev(2, "tool/call", "long"), ev(3, "tool/call", "short"), ev(4, "tool/result", "short")];
  const partial = updateTools(updateTools({}, log[2], preview), log[3], preview);
  const repaired = restoreTools(partial, "channel", log, { a: agent }, preview);
  assert.deepEqual(repaired.a?.calls.map((c) => c.id), ["long"]);
  const complete = restoreTools(repaired, "channel", [...log, ev(5, "turn/end")], { a: agent }, preview);
  assert.equal(complete.a, undefined);
});

test("agent work links require a visible live session and a visible parent for delegated work", () => {
  const im = { id: "dm", agents: [agent.id], kind: "im", created: "" };
  const child = { ...im, id: "child", kind: "subagent", parent: im.id };
  const sessions = { dm: im, child };
  const working = { ...agent, statusSession: im.id };
  assert.equal(workElsewhere(working, sessions), im);
  assert.equal(workElsewhere({ ...working, status: "waiting" }, sessions), im);
  assert.equal(workElsewhere({ ...working, status: "idle" }, sessions), undefined);
  assert.equal(workElsewhere({ ...working, session: im.id }, sessions), undefined);
  assert.equal(workElsewhere({ ...working, id: "another" }, sessions), undefined);
  assert.equal(workElsewhere(working, {}), undefined);
  assert.equal(workElsewhere({ ...working, statusSession: child.id }, sessions), child);
  assert.equal(workElsewhere({ ...working, statusSession: child.id }, { child }), undefined);
});
