import assert from "node:assert/strict";
import test from "node:test";
import { hasPrivateChat, matchingOpenId, notificationTarget, groupIds, groupMembers, groupPatch, removeGroupPatch, unrestricted } from "../src/components/settings/imGroups.ts";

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
