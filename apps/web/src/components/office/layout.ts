import type { AgentView, ApprovalRequest } from "../../api/types";

export const zones = ["work", "meet", "studio", "coffee", "garden", "rest", "gym", "play"] as const;
export type Zone = typeof zones[number];
export type Area = Zone | "all";
export type View = Area | "cat" | "bar" | "nap" | "cabinet";
export const drinks = ["latte", "black", "mocha"] as const;
export type Drink = typeof drinks[number];
type StudioAgent = Pick<AgentView, "id" | "shape" | "face" | "session" | "paused" | "introducing" | "status" | "statusSession"> & { queue?: { length: number } };
export type Member = Pick<AgentView, "id" | "name" | "status" | "role" | "session"> & { color: string; agent?: StudioAgent; activity?: import("../../lib/agentActivity").Activity };
export type Occupant = Member & { zone: Zone; seat: number; floor: number; drink?: Drink };
export type SeatHint = Pick<Occupant, "zone" | "seat" | "floor">;

export function liveMember(agent: AgentView, color: string, approval?: ApprovalRequest): Member {
  const { id, name, role, status, paused } = agent;
  const waiting = approval && status !== "failed";
  return {
    id, name, role, color, agent,
    status: waiting ? "waiting" : status === "idle" && paused ? "paused" : status,
    session: (waiting && approval.session) || agent.statusSession || agent.session,
  };
}

export const needsAttention = (m: Member) => m.status === "waiting" || m.status === "failed";

// Leave a centre aisle between two six-seat benches. Fill the two halves alternately.
export const wingOffset = 1.8;
export const deskPitch = 2.16;
export const benchX = deskPitch * 1.5 + .83;
const deskSeats: [number, number, number, number][] = [];
for (const [z, heading] of [[-.94, 0], [3.04, Math.PI]]) {
  for (const column of [0, -1, 1]) {
    for (const side of [-1, 1]) deskSeats.push([side * (benchX + column * deskPitch), .79, z, heading]);
  }
}

// x, height, z, heading. Furniture, actors and capacity use the same anchors.
export const seats: Record<Zone, [number, number, number, number][]> = {
  work: deskSeats,
  meet: [[-2.82, .75, -6.2, 1.35], [2.82, .75, -6.2, -1.35], [-.98, .75, -7.56, 0], [.98, .75, -7.56, 0]],
  studio: [[-11.67, .75, -1.09, .48], [-9.2, .75, -1.09, -.42]],
  coffee: [[-10.44, .216, -5.67, .58], [-8.57, .216, -6.21, -.29]],
  rest: [[11.05, .87, -7.2, .13], [12.77, .87, -7.2, -.25]],
  garden: [[9.51, .16, .43, .44], [11.64, .16, -.27, .37]],
  gym: [[10.014, .159, 6.55, .26], [8.133, .159, 6.55, .26]],
  play: [[-9.818, .57, 6.323, .63], [-8.31, .57, 5.52, .2]],
};

// Positions in the two wings use the local furnishing coordinates.
for (const zone of zones) {
  if (zone === "work" || zone === "meet") continue;
  for (const seat of seats[zone]) seat[0] += Math.sign(seat[0]) * wingOffset;
}

const breaks: Zone[] = ["coffee", "garden", "rest", "gym", "play", "studio", "meet"];

// Each additional floor repeats the same plan, so no two avatars ever share a seat.
export function placeMembers(members: Member[], choices: ReadonlyMap<string, Zone>, demo: boolean, cycle: number,
  hints?: ReadonlyMap<string, SeatHint>): Occupant[] {
  const count = { work: 0, coffee: 0, rest: 0, gym: 0, play: 0, garden: 0, studio: 0, meet: 0 };
  // Reserve non-idle seats before manual placements. An idle preference must
  // never send an active task to the next floor while a desk is available.
  const assigned = new Map<string, Occupant>();
  function seat(member: Member, zone: Zone) {
    const i = count[zone]++;
    const capacity = seats[zone].length;
    assigned.set(member.id, { ...member, zone, seat: i % capacity, floor: Math.floor(i / capacity) });
  }
  if (!demo) {
    for (const member of members) {
      if (member.status !== "idle") seat(member, member.status === "paused" ? "rest" : "work");
    }
  }
  for (const member of members) {
    const choice = choices.get(member.id);
    if (choice && !assigned.has(member.id)) seat(member, choice);
  }
  let idle = 0;
  for (const member of members) {
    if (assigned.has(member.id)) continue;
    // Stagger breaks, then use any free seat on the lowest available floor.
    const turn = idle++ + cycle;
    const offset = Math.floor(turn / 2) % breaks.length;
    const order = [...breaks.slice(offset), ...breaks.slice(0, offset)];
    if (turn % 2) order.unshift("work");
    else order.push("work");
    const previous = hints?.get(member.id);
    if (previous) order.unshift(previous.zone);
    const level = (z: Zone) => Math.floor(count[z] / seats[z].length);
    const zone = order.reduce((best, z) => level(z) < level(best) ? z : best);
    seat(member, zone);
  }
  const placed = members.map(member => assigned.get(member.id)!);
  if (!hints?.size) return placed;
  // Preserve occupied seats first. A newcomer must not displace an existing
  // occupant just because their ID appeared earlier in the roster.
  const taken = new Set<string>();
  const key = (p: Occupant, i: number) => [p.floor, p.zone, i].join();
  const pending: Occupant[] = [];
  for (const p of placed) {
    const hint = hints.get(p.id);
    if (hint?.zone === p.zone && hint.floor === p.floor && seats[p.zone][hint.seat] && !taken.has(key(p, hint.seat))) {
      p.seat = hint.seat;
      taken.add(key(p, p.seat));
    } else pending.push(p);
  }
  for (const p of pending) {
    p.seat = seats[p.zone].findIndex((_, i) => !taken.has(key(p, i)));
    taken.add(key(p, p.seat));
  }
  return placed;
}

// Project a tap on a piece of furniture into its room. Keep the aisles neutral.
export function zoneAt(x: number, z: number): View | undefined {
  if (Math.abs(x) > 14.65 + wingOffset || Math.abs(z) > 9.45) return;
  if (x < -5.36 && x > -8 && z > 5.6) return "cat";
  if (x > -13.5 - wingOffset && x < -11.38 - wingOffset && z < -7.37 && z > -8.87) return "bar";
  if (z < -3.44 && Math.abs(x) < 5.3) return "meet";
  if (z > -2.4 && z < 4.42 && Math.abs(x) < benchX + deskPitch * 1.5) return "work";
  if (Math.abs(x) > 6.65 + wingOffset) {
    if (z < -3.72) return x < 0 ? "coffee" : "rest";
    if (z < 3.07) return x < 0 ? "studio" : "garden";
    return x < 0 ? "play" : "gym";
  }
}
