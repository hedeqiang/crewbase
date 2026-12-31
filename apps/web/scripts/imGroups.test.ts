import assert from "node:assert/strict";
import test from "node:test";
import type { AgentView } from "../src/api/types.ts";
import { eligibleAgents, groupDefault, groupRouting, toggleGroupAgent, changeMemberRole, hasPrivateChat, matchingOpenId, notificationTarget, groupIds, groupMembers, groupPatch, groupAccessPatch, splitMemberIds, removeGroupPatch, unrestricted } from "../src/components/settings/imGroups.ts";

const bot = {
  id: "lark", platform: "feishu", region: "intl", appId: "cli_1", channel: "oc_main",
  allowUsers: ["ou_a", "ou_b"], allowChats: ["oc_main", "oc_work"],
  relayReplies: true, approvals: true, enabled: false, running: false, hasToken: true,
};

test("adding a group only patches the saved bot's group scope", () => {
  assert.deepEqual(groupPatch(bot, "oc_new", null), { allowChats: ["oc_main", "oc_work", "oc_new"] });
  assert.deepEqual(groupIds({ ...bot, channel: "oc_work" }), ["oc_work", "oc_main"]);
  assert.throws(() => removeGroupPatch(bot, "oc_main"));
});

test("the first group restriction preserves the existing groups' members", () => {
  const patch = groupPatch(bot, "oc_new", ["ou_b", "ou_unknown"]);
  assert.deepEqual(patch.chatUsers, { oc_main: bot.allowUsers, oc_work: bot.allowUsers, oc_new: ["ou_b"] });
  const updated = { ...bot, ...patch };
  assert.deepEqual(groupPatch(updated, "oc_work", []), {
    chatUsers: { oc_main: bot.allowUsers, oc_work: [], oc_new: ["ou_b"] },
  });
  assert.deepEqual(groupMembers(updated, "oc_work"), bot.allowUsers);
  assert.deepEqual(groupMembers(updated, "oc_unlisted"), []);
});

test("removing the only member rule keeps other groups denied and clears primary access", () => {
  const restricted = { ...bot, briefOnly: true, primaryGroups: ["oc_work"], chatUsers: { oc_work: ["ou_a"] } };
  const patch = removeGroupPatch(restricted, "oc_work");
  assert.deepEqual(patch, { allowChats: ["oc_main"], chatUsers: { oc_main: [] }, primaryGroups: [] });
  assert.deepEqual(groupMembers({ ...restricted, ...patch }, "oc_main"), []);
});

test("legacy unrestricted bots retain configured groups when narrowing scope, brief-only bots use the notification group", () => {
  const open = { ...bot, allowChats: [], chatUsers: { oc_team: ["ou_a"] } };
  assert.equal(unrestricted(open), true);
  assert.deepEqual(groupPatch(open, "oc_new", ["ou_b"]).allowChats, ["oc_main", "oc_team", "oc_new"]);
  assert.deepEqual(groupPatch({ ...open, chatUsers: {} }, "oc_main", ["ou_a"]).allowChats, ["oc_main"]);
  const brief = { ...open, briefOnly: true };
  assert.equal(unrestricted(brief), false);
  assert.deepEqual(groupIds(brief), ["oc_main"]);
  assert.deepEqual(groupPatch(brief, "oc_new", []).allowChats, ["oc_main", "oc_new"]);
});

test("a personal bot never inherits group access or a group notification target", () => {
  const personal = { ...bot, chatMode: "private" as const, channel: "", allowChats: [] };
  assert.deepEqual(groupIds(personal), []);
  assert.equal(unrestricted(personal), false);
  assert.equal(hasPrivateChat(personal), true);
  assert.equal(hasPrivateChat({ ...bot, chatMode: "groups" }), false);
  assert.equal(hasPrivateChat({ ...bot, chatMode: "both" }), true);
  assert.equal(notificationTarget("private"), "off");
  assert.equal(notificationTarget("private", "group"), "off");
  assert.equal(notificationTarget("both", "private"), "private");
  assert.equal(notificationTarget("groups", "off"), "off");
  assert.equal(notificationTarget("groups", "private"), "off");
});

test("CLI open_id is valid only for the same app and edition", () => {
  const auth = { brand: "lark", configured: true, loggedIn: true, appId: "cli_1", openId: "ou_1" };
  assert.equal(matchingOpenId(auth, "cli_1", "intl"), "ou_1");
  assert.equal(matchingOpenId(auth, "cli_2", "intl"), undefined);
  assert.equal(matchingOpenId(auth, "cli_1", "cn"), undefined);
});

test("a member selected from a group is authorized only in that group, without approval rights", () => {
  const patch = groupAccessPatch(bot, "oc_work", ["ou_c", "ou_b", "ou_c"]);
  assert.deepEqual(patch.allowUsers, ["ou_a", "ou_b", "ou_c"]);
  assert.deepEqual(patch.chatUsers, { oc_main: bot.allowUsers, oc_work: ["ou_c", "ou_b"] });
  assert.deepEqual(patch.approvers, bot.allowUsers);
  const first = groupAccessPatch({ ...bot, allowUsers: [], approvers: null }, "oc_main", ["ou_a"]);
  assert.deepEqual(first, { allowUsers: ["ou_a"], approvers: [], chatUsers: { oc_main: ["ou_a"], oc_work: [] } });
});

test("adding an open_id cannot reactivate stale group or approver entries", () => {
  const g = { ...bot, chatUsers: { oc_main: ["ou_c", "ou_a"] }, approvers: ["ou_c", "ou_b"] };
  const patch = groupAccessPatch(g, "oc_new", ["ou_c"]);
  assert.deepEqual(patch.chatUsers, { oc_main: ["ou_a"], oc_new: ["ou_c"] });
  assert.deepEqual(patch.approvers, ["ou_b"]);
  assert.deepEqual(patch.allowChats, ["oc_main", "oc_work", "oc_new"]);
  assert.deepEqual(g.chatUsers.oc_main, ["ou_c", "ou_a"]);
  assert.deepEqual(groupAccessPatch(bot, "oc_main", []), { chatUsers: { oc_main: [], oc_work: bot.allowUsers } });
  assert.deepEqual(splitMemberIds(" ou_a , ou_b，ou_a\nou_c "), ["ou_a", "ou_b", "ou_c"]);
});

test("changing a role saves membership and approval together", () => {
  const original = ["ou_1"];
  const approval = changeMemberRole(original, [], "ou_2", "approve");
  assert.deepEqual(approval, { users: ["ou_1", "ou_2"], approvers: ["ou_2"] });
  assert.deepEqual(changeMemberRole(approval.users, approval.approvers, "ou_2", "chat"),
    { users: ["ou_1", "ou_2"], approvers: [] });
  assert.deepEqual(changeMemberRole(approval.users, approval.approvers, "ou_2", "none"),
    { users: ["ou_1"], approvers: [] });
  assert.deepEqual(changeMemberRole(original, undefined, "ou_2", "chat"),
    { users: ["ou_1", "ou_2"], approvers: undefined });
  assert.deepEqual(original, ["ou_1"]);
});

const roster = [
  { id: "sls", team: "ops" }, { id: "db", team: "ops" }, { id: "audit" },
  { id: "owner", primary: true, team: "ops" }, { id: "chat", kind: "chat" }, { id: "worker", ephemeral: true },
] as AgentView[];

test("the group picker mirrors gateway reachability before applying any room limits", () => {
  assert.deepEqual(eligibleAgents(bot, roster).map((a) => a.id), ["sls", "db", "audit"]);
  assert.deepEqual(eligibleAgents({ ...bot, team: "default" }, roster).map((a) => a.id), ["audit"]);
  assert.deepEqual(eligibleAgents({ ...bot, team: "ops" }, roster).map((a) => a.id), ["sls", "db"]);
});

test("groups inherit only an eligible and allowed default, and can require a mention", () => {
  const g = { ...bot, team: "ops", defaultAgent: "db" };
  const agents = eligibleAgents(g, roster);
  assert.equal(groupDefault(g, {}, agents)?.id, "db");
  assert.equal(groupDefault(g, { defaultAgent: "sls" }, agents)?.id, "sls");
  assert.equal(groupDefault(g, { allowed: ["sls"] }, agents), undefined);
  assert.equal(groupDefault(g, { defaultAgent: "" }, agents), undefined);
  assert.equal(groupDefault(g, { defaultAgent: "audit" }, agents), undefined);
  assert.equal(groupDefault(g, { defaultAgent: "deleted" }, agents), undefined);
});

test("narrowing a group snapshots allowed agents and removing the last one keeps access closed", () => {
  const agents = eligibleAgents({ ...bot, team: "ops" }, roster);
  const first = toggleGroupAgent({ defaultAgent: "db" }, agents, "sls");
  assert.deepEqual(first, { defaultAgent: "db", allowed: ["db"] });
  const none = toggleGroupAgent(first, agents, "db");
  assert.deepEqual(none, { allowed: [] });
  assert.deepEqual(toggleGroupAgent(none, agents, "sls"), { allowed: ["sls"] });
});

test("group routing uses only available agents and preserves a deliberate mention-only choice", () => {
  const g = { ...bot, team: "ops" };
  const agents = eligibleAgents(g, roster);
  assert.equal(groupRouting(g, {}, agents).mode, "smart");
  assert.equal(groupRouting(g, { defaultAgent: "sls" }, agents).agent?.id, "sls");
  assert.equal(groupRouting(g, { allowed: ["audit", "deleted"] }, agents).mode, "empty");
  const single = groupRouting(g, { allowed: ["db", "audit"] }, agents);
  assert.equal(single.mode, "single");
  assert.equal(single.agent?.id, "db");
  assert.equal(groupRouting(g, { defaultAgent: "", allowed: ["db"] }, agents).mode, "manual");
  assert.equal(groupRouting(g, { defaultAgent: "" }, agents).mode, "manual");
});
