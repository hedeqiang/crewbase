import test from "node:test";
import assert from "node:assert/strict";
import { savedView, studioMember } from "../src/components/office/studio.ts";
import { advanceDay, daylight, free, homeRoster, morning, reconcile, visiting } from "../src/components/office/life.ts";
import { footpath, journey } from "../src/components/office/walk.ts";
import { observeTurnEnd, onTurnCompleted } from "../src/lib/turnCompletions.ts";
import { exampleCast, scenes, sceneChoices } from "../src/components/office/scenarios.ts";
import { circuit, dock, patrol, pickup } from "../src/components/office/patrol.ts";
import { catWalk, nook, perch } from "../src/components/office/catWalk.ts";
import type { AgentView, ApprovalRequest } from "../src/api/types.ts";
import { benchX, deskPitch, liveMember, needsAttention, seats, zoneAt, placeMembers, type Member, type Zone, zones } from "../src/components/office/layout.ts";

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

test("all seven break scenes rotate and the demo can choose any activity", () => {
  const agent = member("idle");
  assert.deepEqual([0, 2, 4, 6, 8, 10, 12, 14].map((n) => placeMembers([agent], new Map(), false, n)[0].zone),
    ["coffee", "garden", "rest", "gym", "play", "studio", "meet", "coffee"]);
  assert.equal(placeMembers([agent], new Map(), false, 1)[0].zone, "work");
  for (const zone of zones) {
    assert.equal(placeMembers([agent], new Map([[agent.id, zone]]), true, 0)[0].zone, zone);
  }
});

test("overflow agents get their own seats on additional floors", () => {
  const people = Array.from({ length: 35 }, (_, i) => member(i < 13 ? "running" : "idle", String(i)));
  const placed = placeMembers(people, new Map(), false, 0);
  assert.ok(placed.slice(0, 12).every(p => p.floor === 0));
  assert.equal(placed[12].floor, 1);
  assert.equal(placed[12].seat, 0);
  assert.equal(placed[13].floor, 0);
  assert.equal(new Set(placed.map((p) => [p.floor, p.zone, p.seat].join())).size, people.length);
});

test("each preset fits one floor and uses distinct seats in the intended rooms", () => {
  for (const scene of scenes) {
    const people = placeMembers(exampleCast(), sceneChoices(scene), true, 0);
    const visits = new Set();
    for (const person of people) {
      assert.equal(person.floor, 0);
      const [x, , z] = seats[person.zone][person.seat];
      assert.equal(zoneAt(x, z), person.zone);
      visits.add([x, z].join());
    }
    assert.equal(visits.size, people.length);
    if (scene === "sprint") assert.equal(people.filter(p => p.zone === "work").length, 12);
    if (scene === "standup") assert.equal(people.filter(p => p.zone === "meet").length, 4);
    if (scene === "podcast") assert.equal(people.filter(p => p.zone === "studio").length, 2);
    if (scene === "everyday") assert.equal(new Set(people.map(p => p.zone)).size, zones.length);
    if (scene === "break") assert.ok(people.every(p => p.zone !== "work"));
  }
  assert.equal(zoneAt(0, 6), undefined);
  assert.equal(zoneAt(55, -8), undefined);
});

test("the cat bowl and espresso machine open their own close-ups without covering the café seats", () => {
  assert.equal(zoneAt(-6.83, 6.884), "cat");
  assert.equal(zoneAt(-13.9, -7.845), "bar");
  for (const [x, , z] of seats.coffee) assert.equal(zoneAt(x, z), "coffee");
});

test("moving a teammate to an empty chair keeps everyone else in place, including later roster entries", () => {
  const cast = exampleCast();
  const choices = sceneChoices("everyday");
  const initial = placeMembers(cast, choices, true, 0);
  for (const [id, zone, seat] of [["Nova", "rest", 1], ["Nova", "work", 4], ["Pixel", "studio", 1]] as const) {
    const hints = new Map(initial.map(p => [p.id, { zone: p.zone, seat: p.seat, floor: p.floor }]));
    hints.set(id, { zone, seat, floor: 0 });
    const after = placeMembers(cast, new Map(choices).set(id, zone), true, 0, hints);
    for (const person of after) {
      const { zone, seat, floor } = person;
      assert.deepEqual({ zone, seat, floor }, hints.get(person.id));
    }
  }
});

test("a returning worker gets a free desk even if an idle member took their old seat", () => {
  const staff = [member("running", "one"), member("idle", "two"), member("running", "three")];
  const hints = new Map(staff.map(p => [p.id, { zone: "work" as const, floor: 0, seat: 2 }]));
  const people = placeMembers(staff, new Map([["two", "work"]]), false, 0, hints);
  assert.equal(new Set(people.map(p => p.seat)).size, 3);
  assert.ok(people.every(p => p.zone === "work" && seats.work[p.seat]));
});

test("the cat runs down the centre aisle, jumps onto a desk, then settles and changes sides", () => {
  const cat = catWalk();
  cat.go("work", false);
  let peak = 0;
  for (let i = 0; i < 100 && cat.moving(); i++) {
    cat.advance(.04, false, false);
    peak = Math.max(peak, cat.p.y);
    if (cat.p.y < .01) assert.equal(cat.p.x, 0);
  }
  assert.ok(peak > perch.y);
  assert.equal(cat.p.y, perch.y);
  assert.equal(cat.p.sleep, 0);
  assert.equal(zoneAt(cat.p.x, cat.p.z), "work");
  for (let i = 0; i < 75; i++) cat.advance(.04, false, false);
  assert.equal(cat.p.sleep, 1);
  const first = cat.p.x;
  cat.go("nap", false);
  assert.equal(cat.p.sleep, 1);
  assert.ok(cat.perched());
  cat.go("nap", false, 1);
  let landed = false;
  for (let i = 0; i < 100 && cat.moving(); i++) {
    cat.advance(.04, true, false);
    if (cat.p.y === 0) landed = true;
  }
  assert.ok(landed);
  assert.equal(cat.p.x, -first);
});

test("the patrol follows clear aisles, rounds each bend and returns to its starting position", () => {
  let last = circuit(0);
  let passedBack = false, passedCentre = false;
  for (let i = 1; i <= 1550; i++) {
    const point = circuit(i / 100);
    const { x, z } = point;
    assert.ok(Math.hypot(x - last.x, z - last.z) < .04);
    const dx = Math.max(0, Math.abs(x - benchX) - deskPitch * 1.5);
    const dz = Math.max(0, Math.abs(z - 1.05) - 1.35);
    assert.ok(Math.hypot(dx, dz) > .8, "bumper clears the desk");
    for (const [cx, , cz] of seats.work) assert.ok(Math.hypot(x - cx, z - cz) > 1.44, "bumper clears chair wheels");
    if (z < -2.72) passedBack = true;
    if (x < .01 && z > 0) passedCentre = true;
    last = point;
  }
  assert.ok(passedBack && passedCentre);
  assert.ok(Math.hypot(last.x - dock.x, last.z - dock.z) < .00001);
});

test("the cat can join from either desk or her bowl and disembark without losing the next destination", () => {
  for (const source of ["work", "nap", "cat"] as const) {
    const cat = catWalk();
    const ride = patrol(cat.p);
    cat.go(source, true, source === "nap" ? 1 : -1);
    cat.go("all", false, undefined, "pickup");
    ride.summon();
    let secondsOnBoard = 0;
    for (let i = 0; i < 1000 && ride.busy(); i++) {
      const { x, y, z } = cat.p;
      cat.advance(.025, false, false);
      ride.advance(.025, cat.moving());
      assert.ok(Math.hypot(x - cat.p.x, y - cat.p.y, z - cat.p.z) < .27);
      if (ride.moving()) {
        secondsOnBoard += .025;
        assert.ok(Math.hypot(cat.p.x - ride.pose.x, cat.p.z - ride.pose.z) < .00001);
        assert.equal(cat.p.y, .43);
      }
    }
    assert.ok(ride.ready() && secondsOnBoard > 13);
    assert.deepEqual([cat.p.x, cat.p.y, cat.p.z], [pickup.x, 0, pickup.z]);
    cat.go("work", false);
    for (let i = 0; i < 150 && !cat.perched(); i++) cat.advance(.04, false, false);
    assert.ok(cat.perched());
  }
});

test("calling the cat mid-lap lets the vacuum finish alone, reduced motion ends the lap immediately", () => {
  for (const reduce of [true, false]) {
    const cat = catWalk();
    const ride = patrol(cat.p);
    cat.go("all", false, undefined, "pickup");
    ride.summon();
    for (let i = 0; i < 130; i++) {
      cat.advance(.04, false, false);
      ride.advance(.04, cat.moving());
    }
    assert.ok(ride.moving());
    ride.cancel(reduce);
    assert.equal(ride.ready(), reduce);
    assert.ok(!ride.busy());
    cat.go("cat", reduce);
    for (let i = 0; i < 410; i++) {
      cat.advance(.04, true, reduce);
      ride.advance(.04, cat.moving());
    }
    assert.deepEqual([cat.p.x, cat.p.z, cat.p.flight], [nook.x, nook.z, 0]);
    assert.ok(ride.ready());
  }
});

test("summoning a jumping cat finishes the leap and routes it safely to the bowl", () => {
  const cat = catWalk();
  cat.go("nap", false);
  for (let i = 0; i < 80 && !cat.p.flight; i++) cat.advance(.04, true, false);
  assert.ok(cat.p.flight > 0);
  cat.go("cat", false);
  let previous = cat.p.y;
  for (let i = 0; i < 150 && cat.moving(); i++) {
    cat.advance(.04, true, false);
    assert.ok(Math.abs(cat.p.y - previous) < .4);
    previous = cat.p.y;
  }
  assert.equal(cat.p.x, nook.x);
  assert.equal(cat.p.z, nook.z);
  assert.equal(cat.p.sleep, 0);
  cat.go("work", true);
  assert.equal(cat.p.sleep, 1);
  cat.go("all", false);
  cat.advance(0, true, true);
  assert.equal(cat.p.y, 0);
  assert.equal(cat.moving(), false);
});

test("an approval opens its source session, while draft tasks keep the agent's own session", () => {
  const agent = { ...member("running"), paused: true, statusSession: "channel" } as AgentView;
  const request = { agent: agent.id, session: "review" } as ApprovalRequest;
  const live = liveMember(agent, "red");
  assert.equal(live.status, "running");
  assert.equal(live.session, "channel");
  assert.equal(needsAttention(live), false);
  const pending = liveMember(agent, "red", request);
  assert.equal(needsAttention(pending), true);
  assert.equal(pending.status, "waiting");
  assert.equal(pending.session, "review");
  assert.equal(pending.agent?.session, "s-agent");
  assert.equal(liveMember({ ...agent, status: "idle" }, "red").status, "paused");
  assert.ok(needsAttention(liveMember({ ...agent, status: "failed" }, "red")));
});

test("idle members use the whole floor and give active tasks first pick of desks", () => {
  const idle = Array.from({ length: 28 }, (_, i) => member("idle", String(i)));
  for (let cycle = 0; cycle < 14; cycle++) {
    const full = placeMembers(idle, new Map(), false, cycle);
    assert.ok(full.every(p => p.floor === 0));
    assert.equal(full.filter(p => p.zone === "work").length, 12);
  }
  const workers = Array.from({ length: 12 }, (_, i) => member("running", "task" + i));
  const placed = placeMembers([idle[0], ...workers], new Map([["0", "work"]]), false, 0);
  assert.equal(placed[0].floor, 1);
  assert.ok(placed.slice(1).every(p => p.floor === 0 && p.zone === "work"));
});

test("the first tea break unfolds without input and returns Nova to her original seat", () => {
  const base = homeRoster(exampleCast(), true, "everyday", sceneChoices("everyday"));
  assert.deepEqual(base.filter(p => ["Finn", "Luna"].includes(p.id)).map(p => p.seat), [8, 9]);
  let state = morning();
  for (let i = 0; i <= 45; i++) {
    state = advanceDay(state, base, i, 0, "day");
    const current = visiting(base, state, i);
    if (i >= 11 && i < 33) {
      assert.deepEqual(current.filter(p => p.zone === "coffee").map(p => p.id), ["Nova", "Latte"]);
      assert.deepEqual(current.slice(1), base.slice(1));
    } else assert.deepEqual(current, base);
  }
  assert.equal(state.round, 1);
});

test("a new task immediately interrupts travel, including short jobs between ticks", () => {
  const base = homeRoster([member("idle")], false, "", new Map());
  const state = advanceDay(morning(), base, 11, 0, "night");
  assert.equal(visiting(base, state, 11)[0].zone, "coffee");
  for (const status of ["running", "waiting", "failed", "paused"] as const) {
    const busy = homeRoster([member(status)], false, "", new Map());
    assert.equal(visiting(busy, state, 11)[0].zone, status === "paused" ? "rest" : "work");
    const next = reconcile(state, busy, 11);
    assert.equal(next.visits.length, 0);
    assert.equal(visiting(base, next, 11)[0].zone, "work");
    assert.equal(advanceDay(next, busy, 15, 0, "day", true).visits.length, 0);
  }
  for (const prop of [{ paused: true }, { queue: [{ id: "pending" }] }, { introducing: true }]) {
    const busy = [{ ...base[0], agent: prop as AgentView }];
    assert.equal(free(busy[0]), false);
    assert.equal(advanceDay(state, busy, 12, 0, "day", true).visits.length, 0);
  }
});

test("thirty minutes of outings reserve home and guest seats, stagger pairs and stay on one floor", () => {
  const members = Array.from({ length: 22 }, (_, i) => member(i < 2 ? "running" : "idle", String(i)));
  const base = homeRoster(members, false, "", new Map());
  assert.equal(base.filter(p => p.floor === 0 && p.zone === "work").length, 12);
  const last = new Map<string, number>();
  for (const floor of [0, 1]) {
    let state = morning();
    const rooms = new Set<Zone>();
    for (let s = 0; s < 1800; s++) {
      state = advanceDay(state, base, s, floor, "day");
      const positions = visiting(base, state, s);
      assert.ok(state.visits.length <= 2);
      assert.ok(state.visits.filter(v => v.depart === s).length <= 1);
      const seats = new Set(positions.map(p => [p.floor, p.zone, p.seat].join()));
      assert.equal(seats.size, base.length);
      for (const p of positions) {
        if (p.zone === "work") continue;
        assert.equal(p.floor, floor);
        assert.ok(free(p));
        rooms.add(p.zone);
      }
      for (const v of state.visits) {
        if (v.depart !== s) continue;
        assert.ok(s - (last.get(v.id) ?? -120) >= 120);
        last.set(v.id, s);
      }
    }
    assert.equal(rooms.size, 7);
  }
});

test("a full cafe or a full schedule cannot displace an occupant", () => {
  const base = homeRoster(exampleCast(), true, "break", sceneChoices("break"));
  assert.equal(advanceDay(morning(), base, 1, 0, "day", true).visits.length, 0);
  const desks = homeRoster(exampleCast(), true, "sprint", sceneChoices("sprint"));
  const tea = advanceDay(morning(), desks, 3, 0, "day", true);
  assert.deepEqual(tea.visits.map(t => t.depart), [3, 8]);
  assert.equal(advanceDay(tea, desks, 4, 0, "day", true), tea);
  assert.equal(visiting(desks, tea, 4).filter(p => p.zone === "coffee").length, 1);
  assert.equal(visiting(desks, tea, 8).filter(p => p.zone === "coffee").length, 2);
});

test("paths use real seats and cross aisles at a consistent walking speed", () => {
  const from = { zone: "work", seat: 9, floor: 0 } as const;
  const to = { zone: "coffee", seat: 1, floor: 0 } as const;
  const path = footpath(from, to);
  assert.deepEqual(path[0], seats.work[9].slice(0, 3));
  assert.deepEqual(path.at(-1), seats.coffee[1].slice(0, 3));
  assert.ok(path.some(([x,,z]) => x === 0 && z > 4));
  const trip = journey(from, to);
  let prev = trip.sample(0)!;
  for (let i = .05; i < trip.duration; i += .05) {
    const step = trip.sample(i)!;
    assert.ok(Math.hypot(step.x - prev.x, step.z - prev.z) <= .187);
    prev = step;
  }
  assert.equal(trip.sample(trip.duration + .01), undefined);
});

test("office lighting follows local hours and only a confirmed live turn triggers a wave", () => {
  assert.deepEqual([0, 5, 6, 7, 16, 17, 19, 20, 23].map(daylight),
    ["night", "night", "sunset", "day", "day", "sunset", "sunset", "night", "night"]);
  const ids: string[] = [];
  const event = { type: "turn/end", agent: "a", v: 1, seq: 1, session: "x", time: "", data: { status: "completed" } };
  observeTurnEnd(event);
  const off = onTurnCompleted(id => ids.push(id));
  try {
    for (const status of ["cancelled", "incomplete", "blocked", "refused", "failed", "idle", ""]) {
      observeTurnEnd({ ...event, data: { status } });
    }
    observeTurnEnd({ ...event, type: "turn/start" });
    assert.deepEqual(ids, []);
    observeTurnEnd(event);
    observeTurnEnd(event);
    observeTurnEnd({ ...event, session: "y", agent: "b" });
  } finally { off(); }
  observeTurnEnd({ ...event, seq: 2 });
  assert.deepEqual(ids, ["a", "b"]);
});

test("the studio restores only regular areas", () => {
  assert.equal(savedView("play"), "play");
  for (const transient of ["bar", "nap", "cabinet", "toString", undefined]) assert.equal(savedView(transient), "all");
});

test("studio snapshots link the active conversation and keep private task content out", () => {
  const agent = { ...member("running"), statusSession: "group", prompt: "private instructions",
    queue: [{ id: "queued", text: "private task" }] } as unknown as AgentView;
  const approval = { agent: agent.id, session: "review", summary: "private detail" } as unknown as ApprovalRequest;
  const current = studioMember(agent, "#478fff", approval, true, true);
  assert.equal(current.session, "review");
  assert.equal(current.agent?.session, "s-agent");
  assert.equal(current.activity, "waiting");
  assert.equal(current.agent?.queue?.length, 1);
  assert.ok(!JSON.stringify(current).includes("private"));
  const working = studioMember(agent, "#478fff", undefined, true, false);
  assert.equal(working.session, "group");
  assert.equal(working.activity, "executing");
  assert.equal(studioMember(agent, "#478fff", undefined, false, true).activity, "writing");
});
