import { test } from "node:test";
import assert from "node:assert/strict";
import type { PersonalShelf } from "../src/api.ts";
import { personalView } from "../src/lib/personalMemory.ts";

const fixture: PersonalShelf = {
  shared: false, agent: "ops", name: "Ops", team: "a", revision: 1, paused: false, assist: false,
  items: [
    { id: "1", input: "turn", session: "s", kind: "profile", text: "My name is Ari", saved: "2026-10-08", source: "automatic" },
    { id: "2", input: "turn", session: "s", kind: "pending", text: "Sign contract", saved: "2026-10-02", due: "2026-10-12", source: "automatic" },
    { id: "3", input: "turn", session: "s", kind: "pending", text: "Review payment", progress: "Vendor replied", saved: "2026-10-03", due: "2026-10-11", source: "automatic" },
  ],
};

test("team isolation, chronological review and access to pause with one assistant", () => {
  const { focus, matches, total, waiting } = personalView([fixture, { ...fixture, team: "b", agent: "support" }], "a", "", "", false, String);
  assert.equal(focus, fixture);
  assert.equal(total, 3);
  assert.equal(waiting, 2);
  assert.deepEqual(matches.map((r) => r.item.id), ["3", "2", "1"]);
  assert.equal(fixture.items[0].id, "1");
});

test("search covers progress and localized labels within the selected assistant", () => {
  const get = (q: string, pending = true) => personalView([fixture, { ...fixture, agent: "support" }], "a", "ops", q, pending, (k) => k === "profile" ? "背景" : k);
  assert.deepEqual(get(" VENDOR ").matches.map((x) => x.item.id), ["3"]);
  assert.equal(get("背景").matches.length, 0);
  assert.equal(get("背景", false).matches.length, 1);
});

test("a chat receipt only opens entries from that reply", () => {
  const items = [...fixture.items, { ...fixture.items[0], input: "other" }];
  const result = personalView([{ ...fixture, items }], "a", "ops", "", false, String, "other");
  assert.equal(result.total, 1);
  assert.equal(result.waiting, 0);
});

test("the owner's primary assistant follows team switches without bringing other shelves", () => {
  const pilot = { ...fixture, primary: true, agent: "pilot" };
  const { focus, available } = personalView([fixture, pilot], "b", "pilot", "", false, String);
  assert.equal(focus, pilot);
  assert.deepEqual(available, [pilot]);
});
