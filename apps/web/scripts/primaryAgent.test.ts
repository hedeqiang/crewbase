import { test } from "node:test";
import assert from "node:assert/strict";
import { LEGACY_PRIMARY_ROLE, localizePrimaries, localizePrimary, meetingLayout, meetingView, PRIMARY_SEED, soloMeeting } from "../src/lib/primaryAgent.ts";
import { memberHandles, mentionHandle } from "../src/lib/channelRouting.ts";

const en = { name: "Assistant", role: "Local machine ops, Crewbase admin & team orchestration" };
const seeded = { id: "primary", primary: true, name: PRIMARY_SEED.name, role: PRIMARY_SEED.role };

test("the greeting and naming replies stay simple, work and failures retain their controls", () => {
  const a = { ...seeded, introducing: true, session: "private" };
  const reply = { k: "turn" as const, id: "7", agent: a.id, time: "", open: false, parts: [] };
  const opening = { ...reply, id: "opening", greeting: true };
  const step = (name: string) => ({ time: "", call: { name, args: {}, id: "1" } });
  const naming = { ...reply, id: "name", parts: [{ k: "steps" as const, id: "8", steps: [step("personalize")] }] };
  const work = { ...reply, parts: [{ k: "steps" as const, id: "9", steps: [step("personalize"), step("read")] }] };
  const failed = { ...reply, parts: [{ k: "steps" as const, id: "10", steps: [{ ...step("personalize"), result: { callId: "1", content: "", isError: true } }] }] };
  assert.equal(meetingLayout(a, a.session, [])?.composer, true);
  assert.deepEqual(meetingLayout(a, a.session, [opening, naming]), { replies: new Set(["opening", "name"]), composer: true });
  for (const task of [reply, work, failed]) {
    assert.deepEqual(meetingLayout(a, a.session, [opening, task, naming]), { replies: new Set(["opening"]), composer: false });
  }
  const named = { ...a, introducing: false };
  assert.deepEqual(meetingLayout(named, a.session, [opening, naming]), { replies: new Set(["opening", "name"]), composer: false });
  assert.deepEqual(meetingLayout(named, a.session, [naming]), { replies: new Set(), composer: false });
  assert.equal(meetingLayout(a, "other", []), undefined);
  assert.equal(meetingLayout({ ...a, primary: false }, a.session, []), undefined);
});

test("only the first companion alone gets a collapsed conversation list", () => {
  const primary = { session: "first", primary: true, introducing: true };
  const first = { current: "first", agents: { primary }, sessions: { first: { kind: "agent" } } };
  assert.equal(soloMeeting(first), true);
  assert.equal(soloMeeting({ ...first, current: "other" }), false);
  assert.equal(soloMeeting({ ...first, agents: { primary: { ...primary, introducing: false } } }), false);
  assert.equal(soloMeeting({ ...first, agents: { primary, chat: { session: "chat" } } }), false);
  assert.equal(soloMeeting({ ...first, sessions: { ...first.sessions, channel: { kind: "channel" } } }), false);
  assert.equal(soloMeeting({ ...first, sessions: { ...first.sessions, dm: { kind: "im" } } }), false);
  assert.equal(soloMeeting({ ...first, agents: { primary, worker: { session: "child", ephemeral: true } } }), true);
});

test("a first meeting only opens in the original private conversation", () => {
  const a = { primary: true, introducing: true, session: "private", name: "搭档" };
  assert.equal(localizePrimary(a, { ...en, companion: "Companion" }).name, "Companion");
  assert.equal(meetingView(a, "private", []), "new");
  assert.equal(meetingView(a, "other", []), null);
  assert.equal(meetingView({ ...a, primary: false }, "private", []), null);
  assert.equal(meetingView({ ...seeded, session: "private" }, "private", []), null);
  assert.equal(meetingView(a, "private", [{ type: "turn/end" }]), "retry");
  assert.equal(meetingView(a, "private", [{ type: "message/assistant" }, { type: "turn/end" }]), "greeted");
  assert.equal(meetingView(a, "private", [{ type: "message/user" }]), null);
});

test("the seeded primary assistant reads in English, and keeps the daemon's name", () => {
  assert.deepEqual(localizePrimary(seeded, en), { id: "primary", primary: true, name: "Assistant", role: en.role, serverName: "主助理" });
  assert.deepEqual(localizePrimary({ ...seeded, name: "搭档", role: LEGACY_PRIMARY_ROLE }, { ...en, companion: "Companion" }), {
    id: "primary",
    primary: true,
    name: "Companion",
    role: en.role,
    serverName: "搭档",
  });
});

test("a Chinese interface, an edited name and other agents stay as they are", () => {
  assert.equal(localizePrimary(seeded, null), seeded);
  const renamed = { ...seeded, name: "Ada" };
  assert.deepEqual(localizePrimary(renamed, en), { ...renamed, role: en.role });
  const edited = { ...seeded, name: "Ada", role: "写代码" };
  assert.equal(localizePrimary(edited, en), edited);
  const other = { ...seeded, primary: false };
  assert.equal(localizePrimary(other, en), other);
});

test("a map without a seeded primary is returned as is; a second pass changes nothing", () => {
  const plain = { a: { id: "a", name: "主助理" } };
  assert.equal(localizePrimaries(plain, en), plain);
  const once = localizePrimaries({ primary: seeded, a: plain.a }, en);
  assert.equal(once.primary.name, "Assistant");
  assert.equal(once.a, plain.a);
  assert.equal(localizePrimaries(once, en), once);
});

test("channel mentions keep resolving against the daemon's name", () => {
  const shown = localizePrimary(seeded, en);
  const handles = memberHandles([shown, { id: "dev", name: "Dev" }]);
  assert.equal(handles.get("主助理"), "primary");
  assert.equal(handles.has("assistant"), false);
  assert.equal(mentionHandle(shown, handles), "primary");
  assert.equal(mentionHandle({ id: "dev", name: "Dev" }, handles), "Dev");
});
