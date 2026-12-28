import test from "node:test";
import assert from "node:assert/strict";
import { advanceDay, homeRoster, morning, reconcile, visiting } from "../src/components/office/life.ts";
import { due, gather, lunchBeat, lunchPhase, meal } from "../src/components/office/lunch.ts";
import { exampleCast, sceneChoices } from "../src/components/office/scenarios.ts";
import { catWalk, supper, perch } from "../src/components/office/catWalk.ts";
import { journey } from "../src/components/office/walk.ts";
import type { Member, Occupant } from "../src/components/office/layout.ts";

const demo = homeRoster(exampleCast(), true, "lunch", sceneChoices("lunch"));
const start = advanceDay(morning(), demo, 1, 0, "day", false, "lunch");
const team = (n: number) => homeRoster(Array.from({ length: n }, (_, id) => ({
  id: "teammate" + id, name: "Tester", role: "", color: "#ccc", session: "", status: "idle" as const,
})), false, "", new Map());

test("a lunch preview starts immediately, a normal day waits for the tea break, real teams use local noon", () => {
  assert.deepEqual([0, 8, 20, 40, 50, 66].map(lunchPhase),
    ["ordering", "arriving", "eating", "returning", "dozingAtDesk", "stretching"]);
  assert.ok(start.lunch);
  assert.ok(!due("everyday", 62, undefined, 700));
  assert.ok(due("everyday", 63, undefined, 700));
  assert.ok(!due("off", 100, undefined, 700));
  for (const minute of [0, 689, 690, 810, 839, 840, 1000]) {
    const ready = minute >= 690 && minute < 840;
    assert.equal(due("team", 3, undefined, minute), ready);
    assert.equal(due("team", 155, 3, minute), false);
    assert.equal(!!advanceDay(morning(), team(1), 3, 0, "day", false, "team", minute).lunch, ready);
  }
});

test("four people eat together, only the two workers move, and everyone keeps their original desk", () => {
  const { guests } = start.lunch!;
  assert.equal(guests.length, 4);
  assert.equal(new Set(guests.map(g => g.table.seat)).size, 4);
  for (const g of guests) {
    assert.equal(lunchBeat(g, 23)?.kind, "eat");
    if (g.home.zone !== "work") {
      assert.equal(lunchBeat(g, 5), undefined);
      assert.equal(lunchBeat(g, 54), undefined);
      continue;
    }
    assert.equal(lunchBeat(g, 4)?.kind, "order");
    assert.equal(lunchBeat(g, 54)?.kind, "nap");
    assert.equal(lunchBeat(g, g.back + 27)?.kind, "stretch");
    assert.equal(lunchBeat(g, meal.end), undefined);
    assert.ok(journey(g.home, g.table).duration < meal.eat - g.depart);
    assert.ok(journey(g.table, g.home).duration < 10);
  }
  let state = start;
  for (let s = 1; s <= 75; s++) {
    state = advanceDay(state, demo, s, 0, "day", false, "lunch");
    const live = visiting(demo, state, s);
    assert.equal(new Set(live.map(p => p.zone + p.seat)).size, demo.length);
    if (s >= 21 && s <= 40) assert.equal(live.filter(p => p.zone === "meet").length, 4);
    if (s > 44) assert.deepEqual(live, demo);
    assert.equal(!!state.lunch, s < 73);
  }
});

test("a one-tick task interrupts ordering, walking, eating and napping without resuming the interrupted outing", () => {
  for (const s of [4, 14, 25, 46, 57]) {
    for (const status of ["running", "paused", "waiting", "failed"] as Member["status"][]) {
      const busy = demo.map(p => p.id === "Finn" ? { ...p, status } : p);
      const state = reconcile(start, busy, s);
      assert.equal(state.lunch!.guests.length, 3);
      assert.ok(!state.lunch!.guests.some(g => g.id === "Finn"));
      assert.equal(visiting(demo, state, s + 1).find(p => p.id === "Finn")!.zone, "work");
    }
  }
  const busy = team(3).map(p => ({ ...p, status: "running" as const }));
  assert.equal(advanceDay(morning(), busy, 4, 0, "day", false, "team", 720).lunch, undefined);
  const working = team(2);
  const atLunch = advanceDay(morning(), working, 4, 0, "day", false, "team", 720);
  assert.equal(reconcile(atLunch, busy, 25).lunch, undefined);
});

test("a full table, coffee invitation, newcomer or other work area cannot steal a lunch seat", () => {
  assert.equal(gather(homeRoster(exampleCast(), true, "standup", sceneChoices("standup")), 1, 0), undefined);
  const base = team(27);
  const state = advanceDay(morning(), base, 5, 1, "day", false, "team", 710);
  const invited = advanceDay(state, base, 8, 1, "day", true);
  assert.equal(invited.visits.length, 2);
  assert.ok(invited.visits.every(v => !state.lunch!.guests.some(g => g.id === v.id)));
  const people = visiting(base, invited, 27);
  assert.ok(people.filter(p => p.zone !== "work").every(p => p.floor === 1));
  const guest = state.lunch!.guests[0];
  const newMember: Occupant = { ...base[0], ...guest.table, id: "new" };
  const reset = reconcile(state, [...base, newMember], 27);
  assert.equal(reset.lunch!.guests.length, 1);
  assert.ok(!reset.lunch!.guests.some(g => g.id === guest.id));
});

test("the cat comes down to a separate dish, then takes the right or left desk for a shared nap", () => {
  for (const side of [-1, 1] as const) {
    const cat = catWalk();
    cat.go("work", true, side);
    cat.go("meet", false, undefined, "lunch");
    for (let n = 0; n < 130; n++) cat.advance(.03, false, false);
    assert.deepEqual([cat.p.x, cat.p.z, cat.p.sleep], [supper.x, supper.z, 0]);
    cat.go("work", false, side);
    for (let n = 0; n < 210; n++) cat.advance(.03, false, false);
    assert.deepEqual([cat.p.x, cat.p.y, cat.p.sleep], [side * perch.x, perch.y, 1]);
  }
});
