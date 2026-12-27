import test from "node:test";
import assert from "node:assert/strict";
import { placeMembers, type Member, type Zone, zones } from "../src/components/office/layout.ts";

const member = (status: Member["status"], id = "agent"): Member => ({
  id, name: id, session: "s-" + id, status, color: "#478fff",
});

test("live tasks override a local break, which resumes once the agent is idle", () => {
  const choices = new Map<string, Zone>([["agent", "play"]]);
  const spot = (s: Member["status"]) => placeMembers([member(s)], choices, false, 0)[0].zone;
  assert.equal(spot("running"), "work");
  assert.equal(spot("waiting"), "work");
  assert.equal(spot("failed"), "work");
  assert.equal(spot("paused"), "rest");
  assert.equal(spot("idle"), "play");
});

test("all four break scenes rotate and the demo can choose any activity", () => {
  const agent = member("idle");
  assert.deepEqual([0, 1, 2, 3, 4].map((n) => placeMembers([agent], new Map(), false, n)[0].zone),
    ["coffee", "rest", "gym", "play", "coffee"]);
  for (const zone of zones) {
    assert.equal(placeMembers([agent], new Map([[agent.id, zone]]), true, 0)[0].zone, zone);
  }
});

test("overflow agents get their own seats on additional floors", () => {
  const people = Array.from({ length: 18 }, (_, i) => member(i < 5 ? "running" : "idle", String(i)));
  const placed = placeMembers(people, new Map(), false, 0);
  assert.equal(placed[4].floor, 1);
  assert.equal(placed[4].seat, 0);
  assert.equal(placed[5].floor, 0);
  assert.equal(new Set(placed.map((p) => [p.floor, p.zone, p.seat].join())).size, people.length);
});
