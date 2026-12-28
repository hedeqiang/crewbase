import { placeMembers, seats, type Member, type Occupant, type SeatHint, type Zone } from "./layout.ts";
import { due, gather, meal, type Lunch, type LunchMode } from "./lunch.ts";

export type Light = "day" | "sunset" | "night";

export function daylight(hour: number): Light {
  if (hour < 6 || hour >= 20) return "night";
  return hour === 6 || hour >= 17 ? "sunset" : "day";
}

export function free(p: Member) {
  return p.status === "idle" && !p.agent?.paused && !p.agent?.introducing && !p.agent?.queue?.length;
}

// Use the two inner desks first so a neighbour can notice the sleeping cat.
export function homeRoster(people: Member[], demo: boolean, scene: string, choices: ReadonlyMap<string, Zone>) {
  const seats = new Map<string, SeatHint>();
  if (demo) {
    if (scene === "everyday" || scene === "lunch") {
      seats.set("Finn", { zone: "work", seat: 8, floor: 0 });
      seats.set("Luna", { zone: "work", seat: 9, floor: 0 });
    }
  } else {
    const order = [8, 9, 0, 1, 2, 3, 6, 7, 4, 5, 10, 11];
    people.forEach((p, i) => seats.set(p.id, { zone: "work", seat: order[i % order.length], floor: Math.floor(i / order.length) }));
  }
  // Reserve a real desk on every floor, including during queues and introductions.
  const zones = demo ? choices : new Map(people.map(p => [p.id, "work" as const]));
  return placeMembers(people, zones, demo, 0, seats);
}

// An outing borrows an empty seat. The home seat stays reserved so nobody
// else has to move, and a real task can reclaim it immediately.
type Trip = { id: string; home: SeatHint; away: SeatHint; depart: number; back: number };
export type Routine = {
  next: number;
  round: number;
  visits: Trip[];
  lunch?: Lunch;
  lastLunch?: number;
  lunches: number;
  recent: Map<string, number>;
};

export function morning(): Routine {
  return { lunches: 0, next: 11, round: 0, visits: [], recent: new Map() };
}

function same(a: SeatHint, b: SeatHint) {
  return a.zone === b.zone && a.floor === b.floor && a.seat === b.seat;
}

function eligible(trip: Trip, base: Occupant[]) {
  const person = base.find(p => p.id === trip.id);
  return person && free(person) && same(person, trip.home) && !base.some(p => same(p, trip.away));
}

export function reconcile(previous: Routine, base: Occupant[], seconds: number): Routine {
  const visits = previous.visits.filter(v => v.back > seconds && eligible(v, base));
  let lunch = previous.lunch;
  if (lunch) {
    const guests = lunch.guests.filter(g => {
      const person = base.find(p => p.id === g.id);
      return person && free(person) && same(person, g.home) &&
        !base.some(p => p.id !== g.id && same(p, g.table));
    });
    if (seconds >= lunch.start + meal.end || !guests.length) lunch = undefined;
    else if (guests.length !== lunch.guests.length) lunch = { ...lunch, guests };
  }
  return visits.length === previous.visits.length && lunch === previous.lunch ? previous : { ...previous, visits, lunch };
}

export function visiting(base: Occupant[], routine: Routine, seconds: number) {
  const lunch = routine.lunch;
  if (!routine.visits.length && !lunch) return base;
  const away = routine.visits.filter(v => v.depart <= seconds && seconds < v.back && eligible(v, base));
  return base.map(p => {
    if (lunch && free(p)) {
      const guest = lunch.guests.find(g => g.id === p.id);
      const elapsed = seconds - lunch.start;
      if (guest && guest.home.zone === "work" && same(p, guest.home) && elapsed >= guest.depart && elapsed < guest.back)
        return { ...p, ...guest.table };
    }
    const trip = away.find(v => v.id === p.id);
    return trip ? { ...p, ...trip.away } : p;
  });
}

// Personal preferences are stable across rerenders and never use conversation data.
function affinity(id: string, zone: Zone) {
  let value = 7;
  for (const ch of id + zone) value = (value * 31 + ch.charCodeAt(0)) % 997;
  return value / 997;
}

const daytime: Zone[] = ["coffee", "garden", "studio", "play", "gym", "meet", "rest", "coffee", "play", "garden", "rest", "gym"];
const late: Zone[] = ["rest", "coffee", "garden", "rest", "play", "coffee"];

export function advanceDay(previous: Routine, base: Occupant[], seconds: number, floor: number, light: Light, invite = false,
  mode: LunchMode = "off", minutes = 0): Routine {
  const state = reconcile(previous, base, seconds);
  const visits = state.visits;
  const here = base.filter(p => p.floor === floor);
  if (!invite && !state.lunch && !visits.length && due(mode, seconds, state.lastLunch, minutes)) {
    const lunch = gather(here.filter(free), seconds, state.lunches);
    if (lunch) {
      const recent = new Map(state.recent);
      for (const g of lunch.guests) recent.set(g.id, seconds + g.depart);
      return { ...state, lunch, lastLunch: seconds, lunches: state.lunches + 1, next: seconds + meal.end + 6, recent };
    }
  }
  if ((!invite && (seconds < state.next || state.lunch)) || visits.length >= 2) return state;
  const available = here.filter(p => free(p) && !visits.some(v => v.id === p.id)
    && !state.lunch?.guests.some(g => g.id === p.id));
  const schedule = light === "night" ? late : daytime;
  const round = state.round;
  const recent = new Map([...state.recent].filter(([, at]) => seconds - at < 120));
  // Let the first guest return and the cat reach the bowl before a new outing.
  const next = seconds + (round === 0 ? 52 : 32 + (round * 7 % 13));
  for (let i = 0; i < (invite ? 1 : schedule.length); i++) {
    const zone = invite || (round === 0 && !i) ? "coffee" : schedule[(round + i) % schedule.length];
    const vacancies = seats[zone].map((_, seat) => ({ zone, floor, seat }))
      .filter(s => !base.some(p => same(p, s)) && !visits.some(v => same(v.away, s)));
    if (!vacancies.length) continue;
    const candidates = available.filter(p => p.zone !== zone && (invite || !recent.has(p.id)));
    if (!candidates.length) continue;
    function rank(p: Occupant) {
      const desk = p.zone === "work";
      const bias = desk ? .28 : 0;
      return bias + affinity(p.id, zone);
    }
    if (round === 0) candidates.sort((a, b) => Number(b.zone === "work") - Number(a.zone === "work"));
    else candidates.sort((a, b) => rank(b) - rank(a));
    const pair = zone === "coffee" || zone === "meet" || zone === "studio";
    const group = pair && !visits.length && vacancies.length === seats[zone].length && candidates.length > 1 ? 2 : 1;
    const start = candidates.slice(0, group).map((p, i) => {
      const depart = seconds + i * 5;
      recent.set(p.id, depart);
      const home = { floor, zone: p.zone, seat: p.seat };
      return { id: p.id, home, away: vacancies[i], depart, back: depart + 22 + (round * 3 % 7) };
    });
    return { ...state, next: Math.max(state.lunch ? state.next : 0, next), round: round + 1, recent, visits: [...visits, ...start] };
  }
  return invite ? state : { ...state, next: seconds + 8 };
}
