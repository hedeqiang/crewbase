import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { channelMentionAt, channelPlan, memberHandles, mentionHandle } from "../src/lib/channelRouting.ts";

const members = [
  { id: "owner", name: "Owner" }, { id: "kai", name: "Kai" }, { id: "lan", name: "阿岚" },
  { id: "review-a", name: "审计" }, { id: "review-b", name: "审计" }, { id: "other", name: "Kai" },
];
const handles = memberHandles(members);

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
});
