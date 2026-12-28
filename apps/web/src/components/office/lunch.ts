import type { Occupant, SeatHint } from "./layout.ts";

export type LunchBeat = {
  kind: "order" | "eat" | "nap" | "stretch";
  elapsed: number;
  duration: number;
  index: number;
};
export type LunchMode = "everyday" | "lunch" | "team" | "off";
type Diner = {
  id: string;
  home: SeatHint;
  table: SeatHint;
  depart: number;
  back: number;
};
export type Lunch = { start: number; guests: Diner[] };
export const meal = { delivery: 8, eat: 20, clear: 40, nap: 50, end: 72 } as const;

export type LunchPhase = "ordering" | "arriving" | "eating" | "returning" | "dozingAtDesk" | "stretching";
export function lunchPhase(t: number): LunchPhase {
  if (t < meal.delivery) return "ordering";
  if (t < meal.eat) return "arriving";
  if (t < meal.clear) return "eating";
  if (t < meal.nap) return "returning";
  return t < meal.nap + 16 ? "dozingAtDesk" : "stretching";
}

// Reserved desks are never reallocated. At most two people leave their desks.
// A conversation already at the table can join without a seat change.
export function gather(people: Occupant[], seconds: number, count: number): Lunch | undefined {
  const atTable = people.filter(p => p.zone === "meet");
  const available = [0, 1, 2, 3].filter(i => !atTable.some(p => p.seat === i));
  const workers = people.filter(p => p.zone === "work");
  if (!workers.length || !available.length) return;
  // One face is visible over the back row while the cat shares the inner desk.
  const first = workers.find(p => p.seat === (count % 2 ? 9 : 8))
    ?? workers.find(p => p.seat === (count % 2 ? 8 : 9)) ?? workers[count % workers.length];
  const rest = workers.filter(p => p !== first);
  const other = rest.find(p => p.seat < 6 && p.seat % 2 !== first.seat % 2) ?? rest[0];
  const seats: Diner[] = atTable.map(({ id, zone, floor, seat }) => {
    const home = { zone, floor, seat };
    return { id, home, table: home, depart: 0, back: meal.clear };
  });
  for (const [i, p] of [first, other].entries()) {
    if (!p || !available.length) break;
    const spot = available.findIndex(n => n % 2 === p.seat % 2);
    const seat = available.splice(Math.max(0, spot), 1)[0];
    seats.push({
      id: p.id, home: { zone: p.zone, floor: p.floor, seat: p.seat },
      table: { zone: "meet", floor: p.floor, seat },
      depart: meal.delivery + i * 2, back: meal.clear + i * 2,
    });
  }
  return { start: seconds, guests: seats };
}

export function lunchBeat(guest: Diner, t: number): LunchBeat | undefined {
  const atDesk = guest.home.zone === "work";
  const index = guest.table.seat;
  if (atDesk && t >= guest.depart - 8 && t < guest.depart) {
    return { kind: "order", elapsed: t - guest.depart + 8, duration: 8, index };
  }
  if (t >= meal.eat && t < meal.clear) return { kind: "eat", elapsed: t - meal.eat, duration: 20, index };
  if (!atDesk) return;
  const sleep = t - guest.back - 10;
  if (sleep >= 0 && sleep < 16) return { kind: "nap", elapsed: sleep, duration: 16, index };
  if (sleep >= 16 && sleep < 20) return { kind: "stretch", elapsed: sleep - 16, duration: 4, index };
}

export function due(mode: LunchMode, seconds: number, last: number | undefined, minutes: number) {
  if (mode === "team") return last === undefined && seconds >= 3 && minutes >= 690 && minutes < 840;
  if (mode === "lunch") return last === undefined || seconds - last >= 130;
  if (mode === "everyday") return seconds >= 63 && (last === undefined || seconds - last >= 360);
  return false;
}
