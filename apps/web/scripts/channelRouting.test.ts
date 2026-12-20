import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { channelEmails, channelMentionAt, channelPlan, channelSuggestion, memberHandles, mentionHandle, recipientRange } from "../src/lib/channelRouting.ts";

const members = [
  { id: "owner", name: "Owner" }, { id: "kai", name: "Kai" }, { id: "lan", name: "阿岚" },
  { id: "review-a", name: "审计" }, { id: "review-b", name: "审计" }, { id: "other", name: "Kai" },
];
const handles = memberHandles(members);

test("a suggested follow-up stays with the answering member after acceptance", () => {
  const author = members[2];
  const line = "就选十点吧。";
  const next = channelSuggestion(line, author, handles, ["owner"]);
  assert.equal(next, "@阿岚 " + line);
  assert.deepEqual(channelPlan(next, handles, "owner").targets, ["lan"]);
  assert.equal(channelSuggestion(line, author, handles, ["lan"]), line);
  assert.equal(channelSuggestion(next, author, handles, ["owner"]), next);
  assert.equal(channelSuggestion(line, author, handles, ["lan", "owner"]), next);
  assert.equal(channelSuggestion("@owner " + line, author, handles, ["lan"]), "");
  assert.equal(channelSuggestion(line, { id: "gone", name: "Gone" }, handles, ["lan"]), "");
  assert.equal(channelSuggestion(line, undefined, handles, ["owner"]), "");
  assert.equal(channelSuggestion(line, members[3], handles, ["owner"]), "@review-a " + line);
});

test("email addresses are links, only actual mentions route a channel post", () => {
  const text = "联系：team+qa@Kai.com。\nreview@test.example, @阿岚 帮忙核对";
  assert.deepEqual([...channelEmails(text)].map(({ start, end }) => text.slice(start, end)), ["team+qa@Kai.com", "review@test.example"]);
  assert.deepEqual(channelPlan(text, handles, "owner").targets, ["lan"]);
  assert.deepEqual([...channelEmails("https://user@host.test/path @Kai @scope/package")], []);
});

test("channel preview and backend share the same dispatch contract", () => {
  const cases = JSON.parse(readFileSync(new URL("../../../features/channel/testdata/routing.json", import.meta.url), "utf8"));
  for (const { text, targets, ambiguous } of cases) {
    const plan = channelPlan(text, handles, "owner");
    assert.deepEqual(plan.targets, targets, text);
    assert.equal(!!plan.ambiguous, !!ambiguous, text);
  }
  assert.deepEqual(channelPlan("@Kai @unknown", handles, "owner").unknown, ["unknown"]);
});

test("autocomplete is reversible and only offers routable mentions", () => {
  for (const a of members) {
    assert.deepEqual(channelPlan("@" + mentionHandle(a, handles), handles, "owner").targets, [a.id]);
  }
  for (const text of ["`@Ka", "test@Ka", "> @Ka", "~~~json\n@Ka"]) assert.equal(channelMentionAt(text, text.length), null);
  const input = "👋，@阿";
  assert.deepEqual(channelMentionAt(input, input.length), { start: 3, end: 5, q: "阿" });
  assert.deepEqual(channelMentionAt("@", 1), { start: 0, end: 1, q: "" });
  for (const suffix of ["排期提早一天，\n请仅给时点。", "only one line", "只要一句。文案再短些"]) {
    const text = "@K" + suffix;
    const m = channelMentionAt(text, 2)!;
    assert.equal(text.slice(m.end), suffix);
  }
});

test("explicit recipient beats quoted author, then topic defaults, then owner", () => {
  assert.deepEqual(channelPlan("@Kai check", handles, "owner", "lan", ["other"]).targets, ["kai"]);
  assert.deepEqual(channelPlan("check", handles, "owner", "lan", ["other"]).targets, ["lan"]);
  assert.deepEqual(channelPlan("check", handles, "owner", undefined, ["other"]).targets, ["other"]);
  assert.deepEqual(channelPlan("check", handles, "owner", "lan").targets, ["lan"]);
});

test("switching recipients after cancelling @ completion preserves the original draft", () => {
  const draft = "@A请保留周五，只回一句。";
  assert.equal(draft.slice(recipientRange(draft, 2)), "请保留周五，只回一句。");
  assert.equal(recipientRange("@Ada 周五"), 5);
  assert.equal(recipientRange("请 @Ada 回复"), undefined);
  assert.equal(recipientRange("@scope/package"), undefined);
  assert.equal(recipientRange("@Kai @阿岚 回复", undefined, handles), undefined);
  for (const extra of ["sales@example.com", "「@阿岚」", "@scope/package", "`@owner`"]) {
    assert.equal(recipientRange("@Kai 请核对 " + extra, undefined, handles), 5);
    const pasted = "@Kai请核对 " + extra;
    assert.equal(pasted.slice(recipientRange(pasted, undefined, handles)), "请核对 " + extra);
  }
});

test("changing a pasted recipient preserves adjacent Chinese text without caret history", () => {
  for (const draft of ["@K请保留周五", "  @Kai请保留周五", "@阿岚请保留周五", "@请保留周五", "@阿岚 请保留周五"]) {
    assert.equal(draft.slice(recipientRange(draft, undefined, handles)), "请保留周五");
  }
  assert.equal(recipientRange("@阿岚 周五", 3, handles), 4);
});
