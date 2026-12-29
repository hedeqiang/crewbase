import test from "node:test";
import assert from "node:assert/strict";
import type { SessionMeta, SessionSummary } from "../src/api/types.ts";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
Object.assign(globalThis, { document: { documentElement: {} }, window: {} });
const { imRow, imRows, imSender } = await import("../src/lib/imSessions.ts");
const { loadLang, setLang } = await import("../src/i18n.ts");
await loadLang("zh");
setLang("zh");

const base: SessionMeta = { id: "dm", kind: "im", title: "Feishu / Lark · Kai", created: "2026-12-10", agents: ["kai"] };
const dm: SessionSummary = { ...base, imChatType: "private", topic: "本周计划", updated: "2026-12-21", events: 9,
  last: { type: "message/assistant", time: "2026-12-21", text: "**完成**进度表" } };
const group: SessionMeta = { ...base, id: "group", imPlatform: "Feishu / Lark", imChatType: "group", topic: "会议纪要", created: "2026-12-18" };

test("IM rows preserve separate threads, sorted by activity and limited to current live sessions in this team", () => {
  const sessions = { dm: base, group, other: { ...group, id: "other", team: "other" }, thread: { ...group, id: "thread", created: "2026-12-19" },
    agent: { ...base, id: "agent", kind: "agent" }, channel: { ...base, id: "channel", kind: "channel" }, child: { ...base, id: "child", kind: "subagent" } };
  const rows = (q: string, team = "default") => imRows(sessions, { dm, gone: { ...dm, id: "gone" } }, { kai: { name: "小凯" } }, team, q).map((r) => r.id);
  assert.deepEqual(rows(""), ["dm", "thread", "group"]);
  assert.deepEqual(rows("LArk "), rows("飞书"));
  assert.deepEqual(rows("小凯"), rows(""));
  assert.deepEqual(rows("外部会话"), rows(""));
  assert.deepEqual(rows("私聊"), ["dm"]);
  assert.deepEqual(rows("群聊"), ["thread", "group"]);
  assert.deepEqual(rows("纪要"), ["thread", "group"]);
  assert.deepEqual(rows("完成进度"), ["dm"]);
  assert.deepEqual(rows("计划"), ["dm"]);
  assert.deepEqual(rows("群聊", "other"), ["other"]);
  assert.deepEqual(rows("不存在"), []);
});

test("IM labels work with legacy metadata, missing agents, and partial summaries", () => {
  assert.equal(imSender("ou_01234567890123456789"), "用户 …456789");
  assert.equal(imSender("小林"), "小林");
  assert.equal(imRow(base).source, "飞书 / Lark · Kai");
  assert.equal(imRow(base, dm).source, "飞书 / Lark · 私聊 · Kai");
  assert.equal(imRow(group).source, "飞书 / Lark · 群聊 · Kai");
  assert.equal(imRow(base, { ...dm, topic: "" }).title, "完成进度表");
  assert.equal(imRow({ ...base, title: undefined, imPlatform: "Slack" }).source, "Slack");
  assert.equal(imRow({ ...base, title: undefined }).source, "外部会话");
});

test("an agent's menu lists only its own threads and highlights only the actual running thread", () => {
  const sessions = { dm: base, group, another: { ...group, id: "another", agents: ["other"] } };
  const kai = { name: "小凯", status: "running", statusSession: "group" } as const;
  const rows = imRows(sessions, { dm }, { kai }, "default", "", "kai");
  assert.deepEqual(rows.map((r) => [r.id, r.status]), [["group", "running"], ["dm", undefined]]);
  assert.equal(imRow(group, undefined, { ...kai, status: "waiting" }).status, "waiting");
  assert.equal(imRow(group, undefined, { ...kai, status: "idle" }).status, undefined);
  assert.equal(imRow(group, undefined, { ...kai, statusSession: "home" }).status, undefined);
  assert.deepEqual(imRows(sessions, { dm }, { kai }, "default", "", "other").map((r) => r.id), ["another"]);
});

test("direct and group rows use the original agent identity and identify the source in text", () => {
  const [direct, thread] = imRows({ dm: base, group }, { dm }, { kai: { name: "主理人" } }, "default", "");
  assert.equal(direct.agentId, "kai");
  assert.equal(thread.agentId, "kai");
  assert.equal(direct.source, "飞书 / Lark · 私聊 · 主理人");
  assert.equal(thread.source, "飞书 / Lark · 群聊 · 主理人");
  assert.equal(imRow({ ...base, agents: [] }).agentId, undefined);
});

test("the platform badge uses the original provider for legacy and current chats", () => {
  assert.equal(imRow(base).provider, "feishu");
  assert.equal(imRow(group).provider, "feishu");
  assert.equal(imRow({ ...base, imPlatform: "Lark" }).provider, "feishu");
  assert.equal(imRow({ ...base, imPlatform: "Slack" }).provider, "slack");
  assert.equal(imRow({ ...base, title: undefined }).provider, "");
});
