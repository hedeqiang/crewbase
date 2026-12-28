import { Box3, Ray, Vector3 } from "three";
import { benchX, deskPitch, wingOffset, zoneAt, type Zone } from "./layout";
import { nook } from "./catWalk";
import { machineX } from "./coffee";

// Small volumes around the actual props also catch taps on their edges. Furniture
// is instanced, so these pick tests don't need to raycast every key and leaf.
function box(x: number, y: number, z: number, width: number, height: number, depth: number) {
  return new Box3().setFromCenterAndSize(new Vector3(x, y, z), new Vector3(width, height, depth));
}

const props = {
  bowl: box(nook.x + .381, .24, nook.z + .98, 1.18, .55, 1.18),
  ball: box(-6.81, .36, 6.08, .86, .84, .79),
  tree: box(-5.84, 1.07, 5.607, 2.12, 2.18, 1.37),
  brewer: box(machineX - .38, 2.34, -8.04, 1.89, 1.65, 1.33),
  arcade: box(-12.29 - wingOffset, 1.49, 5.32, 2.09, 2.85, 2.17),
  mixer: box(-10.46 - wingOffset, 1.92, .08, 3.45, 1.3, 1.61),
  desk: box(0, 1.29, 1.05, 2 * (benchX + deskPitch * 1.5), .34, 2.72),
} as const;
export type Prop = keyof typeof props;
const targets = Object.entries(props) as [Prop, Box3][];
const recipes = {
  latte: box(machineX + 1.55, 1.974, -8.03, .52, .45, .5),
  black: box(-12.79 - wingOffset, 1.67, -5.43, .5, .51, .51),
  mocha: box(machineX - .76, 1.846, -7.845, .413, .43, .47),
};

export function pickCup(ray: Ray) {
  if (ray.intersectsBox(recipes.black)) return "black";
  if (ray.intersectsBox(recipes.mocha)) return "mocha";
  if (ray.intersectsBox(recipes.latte)) return "latte";
}

export function pickProp(ray: Ray) {
  const point = new Vector3();
  let best = Infinity;
  let target: Prop | undefined;
  for (const [name, bounds] of targets) {
    if (!ray.intersectBox(bounds, point)) continue;
    if (name === "desk" && Math.abs(point.x) < .8) continue;
    const distance = ray.origin.distanceToSquared(point);
    if (distance < best) {
      target = name;
      best = distance;
    }
  }
  return target;
}

// Project the pointer to sitting height so dropping onto a person or their
// workstation works even when the camera is tilted.
export function dropZone(ray: Ray): Zone | undefined {
  const point = ray.at((1.14 - ray.origin.y) / ray.direction.y, new Vector3());
  const view = zoneAt(point.x, point.z);
  if (view === "bar") return "coffee";
  if (view === "cat" || view === "all" || view === "nap" || view === "cabinet") return;
  return view;
}

// A single pointer-transparent caption follows the hovered prop or drop target.
export function sceneTip(canvas: HTMLCanvasElement) {
  const el = document.createElement("span");
  el.className = "of-scene-tip";
  el.hidden = true;
  canvas.after(el);
  let timer: ReturnType<typeof setTimeout> | undefined;
  function hide() {
    clearTimeout(timer);
    el.hidden = true;
    canvas.style.cursor = "";
  }
  function show(e: PointerEvent, text: string, cursor = "pointer", ms = 0) {
    clearTimeout(timer);
    el.hidden = false;
    canvas.style.cursor = cursor;
    if (el.textContent !== text) el.textContent = text;
    const rect = canvas.getBoundingClientRect();
    const half = el.offsetWidth / 2 + 10;
    const x = Math.min(rect.width - half, Math.max(half, e.clientX - rect.left));
    const y = Math.max(42, e.clientY - rect.top - (cursor === "grabbing" ? 69 : e.pointerType === "touch" ? 52 : 24));
    el.style.transform = `translate(${x}px,${y}px) translate(-50%,-100%)`;
    if (ms) timer = setTimeout(hide, ms);
  }
  return { show, hide, dispose() { hide(); el.remove(); } };
}
