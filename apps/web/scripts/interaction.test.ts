import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { acknowledgeComposer, emptyComposer, updatePicks } = await import("../src/lib/composerDraft.ts");
const { canLeaveEditor, hasUnsavedSettings, leaveEditor, registerEditorGuard } = await import("../src/lib/editorGuard.ts");
const { tabIndexForKey } = await import("../src/lib/tabNavigation.ts");

test("send acknowledgement only retires unchanged picks and mode", () => {
  const skill = { kind: "skill", name: "metrics" } as const;
  const prompt = { kind: "prompt", name: "db/orders", args: { day: "today" } } as const;
  const definitions = [{ name: "day", required: true }];
  const sent = updatePicks({ ...emptyComposer, mode: "plan" }, [skill, prompt], definitions);
  const edited = { ...prompt, args: { day: "tomorrow" } };
  const added = { kind: "skill", name: "other" } as const;
  const next = updatePicks({ ...sent, mode: "goal" }, [skill, edited, added]);
  const remaining = acknowledgeComposer(next, sent);
  assert.equal(remaining.mode, "goal");
  assert.deepEqual(remaining.picks, [edited, added]);
  assert.deepEqual(remaining.args, { "db/orders": definitions });
  assert.deepEqual(acknowledgeComposer(sent, sent), emptyComposer);
  assert.equal(sent.picks.length, 2);
});

test("switching arena participants during send keeps the new selection", () => {
  const sent = { ...emptyComposer, mode: ["a", "b"] };
  assert.equal(acknowledgeComposer(sent, sent).mode, null);
  const current = { ...sent, mode: ["a", "c"] };
  assert.deepEqual(acknowledgeComposer(current, sent).mode, ["a", "c"]);
});

test("stale leave approval cannot close a different editor", async () => {
  let answer!: (value: boolean) => void;
  const unregisterFirst = registerEditorGuard(() => new Promise<boolean>((resolve) => { answer = resolve; }));
  const pending = canLeaveEditor();
  const unregisterSecond = registerEditorGuard(async () => false);
  unregisterFirst();
  answer(true);
  assert.equal(await pending, false);
  assert.equal(hasUnsavedSettings(), true);
  assert.equal(await canLeaveEditor(), false);
  unregisterSecond();
  let moved = false;
  leaveEditor(() => { moved = true; });
  assert.equal(moved, true);
});

test("leave only on explicit acceptance when a draft is dirty", async () => {
  const unregister = registerEditorGuard(async () => true);
  assert.equal(await canLeaveEditor(), true);
  unregister();
  assert.equal(hasUnsavedSettings(), false);
});

test("tab keys wrap on the correct axis and leave unrelated shortcuts alone", () => {
  assert.equal(tabIndexForKey("ArrowLeft", 0, 3), 2);
  assert.equal(tabIndexForKey("ArrowRight", 2, 3), 0);
  assert.equal(tabIndexForKey("ArrowLeft", 0, 3, true), null);
  assert.equal(tabIndexForKey("ArrowUp", 0, 3, true), 2);
  assert.equal(tabIndexForKey("Home", 1, 3), 0);
  assert.equal(tabIndexForKey("End", 1, 3), 2);
  assert.equal(tabIndexForKey("End", -1, 0), null);
  assert.equal(tabIndexForKey("Tab", 1, 3), null);
});

test("plan checks clear only after their own send completes", () => {
  const sent = { ...emptyComposer, mode: "plan" as const, checks: "file:report" };
  assert.deepEqual(acknowledgeComposer(sent, sent), emptyComposer);
  const newer = { ...sent, checks: "file:summary" };
  assert.equal(acknowledgeComposer(newer, sent).checks, newer.checks);
  assert.equal(acknowledgeComposer(newer, sent).mode, "plan");
});
