import { benchX, deskPitch, wingOffset, type View } from "./layout.ts";
import { pickup } from "./patrol.ts";

export const supper = { x: -1.24, z: -4.34 };
export const nook = { x: -6.83, z: 6.884 };
const stops = {
  cat: [nook.x, nook.z], cabinet: [-9.47, 7.96], bar: [-9.47, -3.78], all: [0, 6.47], meet: [0, -4.24], studio: [-8.89, 2.17], garden: [7.87, 1.92],
  coffee: [-9.47, -3.78], rest: [10.94, -4.06], gym: [9.78, 8.18], play: [-9.47, 7.96],
} satisfies Record<Exclude<View, "work" | "nap">, [number, number]>;

export type Side = -1 | 1;
// Both inner corners face an unobstructed landing in the centre aisle.
export const perch = { x: benchX - deskPitch - .64, z: 1.91, y: 1.343 };
const aisleZ = 2.18;
const crossing = 4.48;
const jumpSeconds = .57;
type Step = { x: number; z: number; jump?: "up" | "down" };

export function catWalk() {
  const p = { x: 0, y: 0, z: stops.all[1], angle: .36, flight: 0, sleep: 0 };
  let path: Step[] = [];
  let dining = false;
  let side: Side = 1;
  let jumped = 0, settled = 0;
  let destination: View = "all";
  const atDesk = () => destination === "work" || destination === "nap";
  const perched = () => atDesk() && !path.length;

  function go(view: View, immediate: boolean, target?: Side, special?: "pickup" | "lunch") {
    const desk = view === "nap" || view === "work";
    const keep = desk && atDesk() && (!target || target === side);
    destination = view;
    dining = special === "lunch";
    if (keep && !immediate) return;
    // Finish an airborne leap before changing direction, even on repeated summons.
    const first = path[0];
    path = jumped ? [first] : [];
    const leave = jumped ? first.jump === "up" : p.y >= perch.y;
    if (leave) path.push({ x: 0, z: aisleZ, jump: "down" });
    const start = path.at(-1) ?? p;
    if (desk && !keep) side = target ?? (side === 1 ? -1 : 1);
    if (special === "pickup") {
      const lane = Math.sign(start.x) * 7.86;
      if (Math.abs(start.z - crossing) > .25) {
        if (lane) path.push({ x: lane, z: start.z });
        path.push({ x: lane, z: crossing });
      }
      path.push(pickup);
      return;
    }
    const [base, z] = view === "nap" || view === "work" ? [0, aisleZ] : stops[view];
    const x = view === "cat" ? base : base + Math.sign(base) * wingOffset;
    const from = Math.abs(start.x) < .81 || (start.z < -3.77 && Math.abs(start.x) < 1.46) ? 0 : Math.sign(start.x) * 7.86, to = Math.sign(x) * 7.86;
    if (Math.hypot(start.x - x, start.z - z) > .025) {
      if (Math.abs(start.z - crossing) < .55) path.push({ x: to, z: crossing });
      else if (from !== to) path.push({ x: from, z: start.z }, { x: from, z: crossing }, { x: to, z: crossing });
      path.push({ x: to, z }, { x, z });
    }
    if (dining) path.push(supper);
    if (desk) path.push({ x: side * perch.x, z: perch.z, jump: "up" });
    if (immediate) finish();
  }

  function finish() {
    const end = path.at(-1);
    if (end) { p.x = end.x; p.z = end.z; }
    path = [];
    jumped = p.flight = 0;
    p.y = atDesk() ? perch.y : destination === "cat" ? .069 : dining ? .061 : 0;
    p.angle = atDesk() ? -side * 1.12 : .36;
    settled = atDesk() ? 3 : 0;
    p.sleep = atDesk() ? 1 : 0;
  }

  function advance(dt: number, called: boolean, reduced: boolean) {
    const step = path[0];
    if (reduced) {
      finish();
      return !!step;
    }
    if (!step) {
      if (atDesk()) {
        settled += dt;
        const u = Math.min(1, Math.max(0, (settled - 1.1) / 1.45));
        p.sleep = u * u * (3 - 2 * u);
      }
      return false;
    }
    if (p.sleep > 0) {
      p.sleep = Math.max(0, p.sleep - dt * 2.3);
      return false;
    }
    const dx = step.x - p.x, dz = step.z - p.z;
    if (step.jump) {
      jumped = Math.min(1, jumped + dt / jumpSeconds);
      const up = step.jump === "up";
      const u = up ? jumped : 1 - jumped;
      // Descend along the same arc, clearing the table edge in both directions.
      const sign = Math.sign(up ? step.x : p.x);
      p.x = sign * perch.x * u;
      p.z = aisleZ + (perch.z - aisleZ) * u;
      p.y = perch.y * u + 3.32 * u * (1 - u);
      p.flight = Math.sin(Math.PI * jumped) * (up ? 1 : -1);
      p.angle = up ? sign * (1.72 - 2.84 * u ** 3) : -sign * 1.25;
      if (jumped < 1) return false;
      jumped = p.flight = settled = 0;
    } else {
      p.y = 0;
      const d = Math.hypot(dx, dz);
      const travel = (called ? 8 : 4.82) * dt;
      if (d > .001) p.angle = Math.atan2(dx, dz);
      if (d > travel) {
        p.x += dx * travel / d;
        p.z += dz * travel / d;
        return false;
      }
    }
    p.x = step.x;
    p.z = step.z;
    path.shift();
    if (path.length) return false;
    if (!atDesk()) {
      p.angle = .36;
      p.y = destination === "cat" ? .069 : dining ? .061 : 0;
    }
    return true;
  }

  return { p, go, advance, perched, moving: () => !!path.length, side: () => side };
}
