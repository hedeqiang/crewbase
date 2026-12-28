import "../../styles/30-office.css";
import * as T from "three";
import { Models, group } from "./models";
import { buildRoom } from "./room";
import { furnish } from "./furniture";
import type { Lunch, LunchPhase } from "./lunch";
import { mealtime } from "./mealtime";
import { collaboration } from "./collaboration";
import { robot } from "./robot";
import { journey } from "./walk";
import { free } from "./life";
import { officeCat, type CatAction, type CatEvent } from "./cat";
import { dock } from "./patrol";
import { nook, perch } from "./catWalk";
import { barista, machineX, type CoffeeStep } from "./coffee";
import { gestures, type Figure } from "./gestures";
import type { CoffeeControls } from "./Breaks";
import { seats, wingOffset, type Zone, type Drink, type Occupant, type View } from "./layout";

// Horizontal focus, height, depth, heading, elevation, frame width and height.
const shots: Record<View, number[]> = {
  cat: [nook.x, .9, nook.z, .298, .39, 5.09, 3.91],
  cabinet: [-13.579, 1.809, 5.703, .819, .13, 1.72, 1.72],
  nap: [perch.x, 1.78, perch.z, -.69, .55, 4.66, 3.54],
  bar: [machineX + .26, 2.06, -7.748, .191, .371, 3.12, 2.48],
  all: [0, 1.98, 0, .326, .66, 39.03, 24.63],
  work: [.19, 1.38, 1.22, .18, .762, 18.63, 10.31],
  meet: [0, 2.13, -6.38, .187, .476, 12.04, 7.37],
  studio: [-10.41 - wingOffset, 1.74, .03, .229, .483, 8.54, 6.68],
  coffee: [-11.07 - wingOffset, 2.43, -6.73, .297, .562, 8.41, 7.23],
  rest: [10.93 + wingOffset, 2.37, -7.05, .239, .569, 8.08, 6.91],
  garden: [10.58 + wingOffset, 1.86, -.38, .229, .51, 8.79, 6.67],
  gym: [10.48 + wingOffset, 1.12, 5.79, .137, .538, 8.76, 5.85],
  play: [-10.79 - wingOffset, 1.46, 5.75, .422, .489, 8.14, 5.66],
};

const clamp = T.MathUtils.clamp;

export function createStage(
  canvas: HTMLCanvasElement, select: (id: string | null) => void,
  notify: (event: CatEvent) => void, focus: (view: View) => void, bar: () => CoffeeControls | null, stopFollowing?: () => void,
) {
  const renderer = new T.WebGLRenderer({ canvas, antialias: true, alpha: true, powerPreference: "low-power" });
  renderer.shadowMap.enabled = true;
  renderer.shadowMap.type = T.VSMShadowMap;
  renderer.shadowMap.autoUpdate = false;
  const scene = new T.Scene();
  const camera = new T.OrthographicCamera(-1, 1, 1, -1, .1, 90);
  const hemisphere = new T.HemisphereLight(0xfffaff, 0xdecfca, 1.81);
  const sun = new T.DirectionalLight(0xfff6e6, 1.96);
  sun.position.set(-7, 24, 10);
  sun.castShadow = true;
  sun.shadow.mapSize.set(2048, 2048);
  sun.shadow.radius = 5;
  sun.shadow.blurSamples = 12;
  Object.assign(sun.shadow.camera, { left: -21, right: 21, bottom: -21, top: 21, near: .25, far: 55 });
  sun.shadow.normalBias = .018;
  sun.shadow.bias = -.00023;
  const fill = new T.DirectionalLight(0xc8e7ff, .71);
  fill.position.set(6, 5, -4);
  scene.add(hemisphere, sun, fill);
  const bulbs = [
    [-11.58 - wingOffset, 3.06, -7.2],
    [9.11 + wingOffset, 3, -6.78],
    [-.2, 3.79, 1.1],
    [-11 - wingOffset, 3.024, 5.34],
    [10.2 + wingOffset, 3.3, 5.14],
    [0, 4.07, -6.1],
    [-10.5 - wingOffset, 3.19, .18],
    [10.3 + wingOffset, 3.36, .21],
  ].map(([x, y, z], i) => {
    const lamp = new T.PointLight([0xffae55, 0xffb247, 0xffdda8, 0xbe8eff, 0x9ac9ff, 0xffc284, 0xff7192, 0xffbc59][i], 0, 7);
    lamp.position.set(x, y, z);
    scene.add(lamp);
    return lamp;
  });
  const models = new Models();
  const room = group(scene);
  const skies = buildRoom(models, room);
  const { acoustic, trellis, screens, lunchTable } = furnish(models, room);
  models.batch(room);
  room.add(acoustic, trellis);
  const noon = mealtime(models, group(scene), lunchTable);
  const conversation = collaboration(models, group(scene));
  const arrived: Occupant[] = [];
  const desks = new Map<number, Occupant>();
  const snoozing = new Set<number>();
  const visitors = group(scene);
  const cat = officeCat(models, group(scene), notify);
  const drinks = barista(models, group(scene));
  // Dynamic shadows are contact decals. Avoid stale cast shadows on the cached map.
  cat.root.traverse(o => { o.castShadow = o.receiveShadow = false; });
  acoustic.position.y = -1.96;
  const figures = new Map<string, Figure>();
  let onDrop: (id: string, zone: Zone, seat: number) => void;
  const landing = group(scene);
  landing.visible = false;
  for (const [r, color] of [[.758, "#127259"], [.683, "#8dffd5"]] as const) {
    const circle = models.ring(landing, color, 0, 0, 0, r, .053);
    circle.rotation.x = Math.PI / 2;
    circle.castShadow = false;
  }
  let delivering = false;
  let sceneKey = "", handsOn = false;
  let invite: () => boolean = () => false;
  const walks = new Map<string, { path: ReturnType<typeof journey>; start: number }>();
  let toastAt = Infinity;
  const completed = new Map<string, number>();
  function arrive(f: Figure) {
    const { person, model, label } = f;
    walks.delete(person.id);
    label.removeAttribute("data-walking");
    model.root.removeFromParent();
    f.model = robot(models, visitors, person);
    f.model.root.name = person.id;
    renderer.shadowMap.needsUpdate = true;
    if (!motion.matches && person.zone === "coffee") {
      const companions = [...figures.values()].filter(g => g.person.zone === "coffee" && !walks.has(g.person.id));
      if (companions.length === 2) toastAt = time + 1.1;
    }
  }
  function stroll() {
    for (const [id, walk] of walks) {
      const f = figures.get(id)!;
      const step = walk.path.sample(time - walk.start);
      if (!step || motion.matches) {
        arrive(f);
        continue;
      }
      f.model.root.position.set(step.x, step.y, step.z);
      f.model.root.rotation.y = step.angle;
    }
    // The idle status and the turn result can arrive in either order.
    for (const [id, at] of completed) {
      const f = figures.get(id);
      if (f?.person.status === "running" && performance.now() - at < 2000) continue;
      completed.delete(id);
      if (f && free(f.person) && f.person.zone === "work" && !walks.has(id) &&
        !motion.matches && !document.hidden && performance.now() - at < 2000) f.model.wave(time);
    }
    if (time >= toastAt) {
      toastAt = Infinity;
      const pair = [...figures.values()].filter(f => f.person.zone === "coffee" && !walks.has(f.person.id));
      if (pair.length === 2) pair.forEach(f => f.model.cheers(time));
    }
  }
  const meter = group(scene, -10.46 - wingOffset, 1.82, .56);
  const bars = Array.from({ length: 11 }, (_, i) => models.box(meter, i % 3 ? "#7dfacc" : "#ff957f", (i - 5) * .109, 0, 0, .078, 1, .064));
  let soundCheck = -10;
  const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
  let width = 1, height = 1, raf = 0, last = 0, dirty = true, time = 0;
  let goal = [...shots.all], current = [...goal], zoomGoal = 1, zoom = 1;
  let view: View = "all", suspended = false;
  let watchingDesk = false, following: LunchPhase | undefined;
  const target = new T.Vector3();
  const position = new T.Vector3();
  const world = canvas.parentElement!;
  const tagObserver = new ResizeObserver(() => { dirty = true; });
  // Measure all tags together before writing transforms. The front bench labels
  // point upwards, leaving faces and the monitors in the second row visible.
  const frontTags = new Map<HTMLElement, { x: number; y: number; half: number; gap: number }>();
  function positionTags(unit: number) {
    frontTags.clear();
    const dense = figures.size > 4 && unit > (width > 800 ? .057 : .051) && (view === "all" || view === "work");
    world.toggleAttribute("data-dense", dense);
    const tags: { label: HTMLElement; px: number; py: number; direction: number; span: number; gap: number }[] = [];
    for (const { model, label } of figures.values()) {
      if (label.hasAttribute("data-concealed") && (!delivering || label.dataset.status !== "idle")) continue;
      const below = label.hasAttribute("data-below") && !label.hasAttribute("data-walking");
      position.copy(model.root.position);
      position.y += below ? -.72 : model.height;
      if (below) position.z += .59;
      position.project(camera);
      const px = (position.x + 1) * width / 2;
      const direction = below ? 1 : -1;
      const py = (1 - position.y) * height / 2 + direction * (dense ? 2 : 6);
      tags.push({ label, px, py, direction, span: label.offsetWidth / 2, gap: label.offsetHeight + 3 });
    }

    // Reserve a permanent touch target at the dock so a parked vacuum
    // remains usable on narrow screens and labels stay still during a lap.
    position.set(dock.x, .25, dock.z).project(camera);
    const placed = [{ x: (position.x + 1) * width / 2, y: (1 - position.y) * height / 2,
      half: .85 / unit, gap: Math.max(18, 1.42 / unit) }];
    for (const { label, px, py, direction, span, gap } of tags) {
      let centre = py + direction * gap / 2;
      for (const { x, y, half, gap: other } of placed.sort((a, b) => direction * (a.y - b.y))) {
        const distance = (gap + other) / 2;
        if (Math.abs(x - px) < span + half + 2 && Math.abs(y - centre) < distance) centre = y + direction * distance;
      }
      const bounds = { x: px, y: centre, half: span, gap };
      placed.push(bounds);
      if (direction > 0 && label.dataset.status === "idle") frontTags.set(label, bounds);
      else label.removeAttribute("data-behind");
      label.style.transform = `translate(${px}px,${centre}px) translate(-50%, -50%)`;
      label.style.visibility = centre < 0 || centre > height ? "hidden" : "";
    }
  }

  function draw(now: number) {
    if (suspended || document.hidden) return;
    raf = requestAnimationFrame(draw);
    if (!dirty && (motion.matches || now - last < 1000 / (document.hasFocus() ? 32 : 10))) return;
    const elapsed = last && now - last < 1000 ? Math.min(.14, (now - last) / 1000) : 0;
    last = now;
    if (!motion.matches) time += elapsed;
    const lunchTime = noon.prepare(time, motion.matches);
    let neighbour: Figure | undefined;
    if (!handsOn && cat.route.perched()) {
      for (const f of figures.values()) {
        if (f.person.zone !== "work" || noon.actions.has(f.person.id) || !free(f.person) || walks.has(f.person.id)) continue;
        const [x, , z] = seats.work[f.person.seat];
        if (z > 0 && Math.abs(x - cat.route.p.x) < 1) neighbour = f;
      }
    }
    const pat = cat.animate(time, motion.matches ? 0 : elapsed, motion.matches, now, !!neighbour, lunchTime, noon.guests());
    if (view === "nap" && !watchingDesk && cat.route.perched()) {
      watchingDesk = true;
      goal = [...shots.nap];
      goal[0] *= cat.route.side();
      goal[3] *= cat.route.side();
    }
    if (following === "arriving" && !motion.matches) {
      const drive = T.MathUtils.smoothstep(lunchTime, 8.4, 15.8);
      goal = [.26, 1.34, 6.14 - drive * 11.21, .23, .78 - .24 * drive, 9.3, 7.04];
    }
    const moving = dirty || walks.size > 0 || Math.abs(zoomGoal - zoom) > .00005 || current.some((v, i) => Math.abs(v - goal[i]) > .0001);
    dirty = false;
    const t = motion.matches ? 1 : 1 - Math.exp(-elapsed * 8);
    current = current.map((v, i) => T.MathUtils.lerp(v, goal[i], t));
    zoom = T.MathUtils.lerp(zoom, zoomGoal, t);
    const [x, y, z, turn, tilt, w, h] = current;
    const unit = Math.max(w / width, h / Math.max(height * .57, height - (width < 650 ? 202 : 156))) / zoom;
    const halfW = unit * width / 2, halfH = unit * height / 2;
    Object.assign(camera, { left: -halfW, right: halfW, top: halfH - 8 * unit, bottom: -halfH - 8 * unit });
    target.set(x, y, z);
    camera.position.setFromSphericalCoords(36, Math.PI / 2 - tilt, turn).add(target);
    camera.lookAt(target);
    camera.updateProjectionMatrix();
    camera.updateMatrixWorld();
    cat.snooze.quaternion.copy(camera.quaternion);
    cat.snooze.scale.setScalar(clamp(31 * unit, .74, 2.28));
    cat.heart.quaternion.copy(camera.quaternion);
    cat.heart.scale.setScalar(clamp(19 * unit, 1, 2.55));
    if (view === "cabinet" && moving) world.parentElement?.style.setProperty("--of-arcade-width", (1.18 / unit) + "px");
    stroll();
    arrived.length = 0;
    desks.clear();
    snoozing.clear();
    for (const { person } of figures.values()) {
      if (walks.has(person.id)) continue;
      arrived.push(person);
      if (person.zone === "work") {
        desks.set(person.seat, person);
        if (noon.actions.get(person.id)?.kind === "nap") snoozing.add(person.seat);
      }
    }
    screens(time, desks, snoozing);
    const places = noon.serve(arrived);
    const cues = conversation(time, places.size ? arrived.filter(p => p.zone !== "meet") : arrived, view);
    drinks.animate(now, motion.matches);
    meter.visible = view === "studio" && time - soundCheck < 6;
    if (meter.visible) bars.forEach((bar, i) => {
      bar.scale.y = .15 + Math.abs(Math.sin(i * 7.64 + time * 7)) * .53;
      bar.position.y = bar.scale.y / 2;
    });
    const napX = cat.route.perched() ? cat.route.p.x : undefined;
    for (const f of figures.values()) f.model.animate(time, napX, f === neighbour ? pat : 0, cues.get(f.person.id),
      walks.has(f.person.id) ? undefined : noon.actions.get(f.person.id));
    if (moving) positionTags(unit);
    // Leave the cat reachable as she passes in front of the desk labels.
    position.copy(cat.root.position);
    position.y += .68;
    position.project(camera);
    for (const [tag, rect] of frontTags) {
      const near = Math.abs(rect.x - (position.x + 1) * width / 2) < rect.half + .85 / unit
        && Math.abs(rect.y - (1 - position.y) * height / 2) < rect.gap / 2 + .83 / unit;
      tag.toggleAttribute("data-behind", !delivering && near && cat.route.p.z < 6.1);
    }
    controls.carry();
    renderer.render(scene, camera);
  }
  function resize() {
    width = Math.max(1, canvas.clientWidth);
    height = Math.max(1, canvas.clientHeight);
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2, 2400 / Math.max(width, height)));
    renderer.setSize(width, height, false);
    dirty = true;
  }
  const observer = new ResizeObserver(resize);
  observer.observe(canvas);
  motion.addEventListener("change", resize);
  function resume() {
    cancelAnimationFrame(raf);
    if (document.hidden || suspended) return;
    resize();
    raf = requestAnimationFrame(draw);
  }
  document.addEventListener("visibilitychange", resume);
  resume();

  function magnify(factor: number) {
    if (following) stopFollowing?.();
    zoomGoal = clamp(zoomGoal * factor, .66, 2.8);
    dirty = true;
  }
  const controls = gestures({
    canvas, camera, room, figures, cat, drinks, motion, select, focus, bar, magnify, courier: noon.courier,
    time: () => time, view: () => view, invalidate: () => { dirty = true; },
    handsOn: () => handsOn, invite: () => invite(),
    landing, drop: (id, zone, seat) => onDrop(id, zone, seat),
    studio() {
      if (view !== "studio") focus("studio");
      soundCheck = time;
      dirty = true;
    },
    delivery(on) {
      delivering = on;
      goal = [...shots[on ? "all" : "bar"]];
      zoomGoal = 1;
      dirty = true;
    },
    rotate(dx, dy) {
      if (following) stopFollowing?.();
      goal[3] = clamp(goal[3] - dx * .006, -.23, 1.52);
      goal[4] = clamp(goal[4] + dy * .005, .17, 1.34);
      if (view === "all") {
        // Keep the entire floor in frame when orbiting the overview.
        const depth = (29.2 + wingOffset * 2) * Math.abs(Math.sin(goal[3])) + 18.6 * Math.cos(goal[3]);
        goal[6] = Math.max(shots.all[6], (29.2 + wingOffset * 2) * Math.cos(goal[3]) + 18.6 * Math.abs(Math.sin(goal[3])) + 1.4);
        goal[7] = Math.max(shots.all[7], depth * Math.sin(goal[4]) + 6.3 * Math.cos(goal[4]) + 1.24);
      }
      dirty = true;
    }
  });

  return {
    magnify,
    suspend(paused: boolean) {
      if (suspended === paused) return;
      suspended = paused;
      resume();
    },
    follow(phase?: LunchPhase) {
      following = phase;
      if (phase === "ordering") goal = [.72, 1.55, .82, .22, .66, 13.57, 8.47];
      if (phase === "dozingAtDesk" || phase === "stretching") {
        const sign = noon.guests()?.some(g => g.home.zone === "work" && g.home.seat === 8) ? -1 : 1;
        goal = [sign * 1.82, 1.74, 1.87, -sign * .65, .55, 6.82, 4.94];
      }
      dirty = true;
    },
    coffee(step: CoffeeStep, recipe: Drink, done: () => void) {
      drinks.run(step, recipe, done);
      dirty = true;
    },
    interact(kind: CatAction) {
      cat.interact(kind);
      dirty = true;
    },
    completed(id: string) {
      if (!motion.matches && figures.has(id)) completed.set(id, performance.now());
    },
    callCat() {
      cat.visit(view, motion.matches);
      dirty = true;
    },
    switchDesk() {
      cat.visit("nap", motion.matches, true, cat.route.side() === 1 ? -1 : 1);
      watchingDesk = false;
      goal = [...shots.work];
      zoomGoal = 1;
      dirty = true;
    },
    focus(next: View) {
      controls.reset();
      visitors.visible = next !== "cabinet";
      if (next === "cat" || next === "nap") cat.visit(next, motion.matches);
      else cat.release();
      if (next !== "bar") drinks.clear();
      view = next;
      acoustic.position.y = view === "studio" ? 0 : -1.96;
      acoustic.visible = view !== "coffee" && view !== "bar";
      trellis.visible = view !== "rest";
      renderer.shadowMap.needsUpdate = true;
      watchingDesk = false;
      goal = [...shots[view === "nap" ? "work" : view]];
      zoomGoal = 1;
      dirty = true;
    },
    lighting(night: boolean, sunset = false) {
      hemisphere.color.set(night ? 0x9ab6ff : sunset ? 0xffe9f1 : 0xfffaff);
      hemisphere.intensity = night ? 1.4 : sunset ? 1.58 : 1.81;
      sun.intensity = night ? .72 : 1.89;
      sun.color.set(night ? 0xb1caff : sunset ? 0xffb25c : 0xfff6e6);
      fill.intensity = night ? .37 : .71;
      bulbs.forEach((b) => { b.intensity = night ? 17 : sunset ? 6 : 1.4; });
      for (const setSky of skies) setSky(night ? "night" : sunset ? "sunset" : "day");
      dirty = true;
    },
    populate(people: Occupant[], labels: Map<string, HTMLElement>, drop: typeof onDrop,
      key: string, manual: boolean, coffee: () => boolean, lunch?: Lunch, elapsed = 0) {
      onDrop = drop;
      handsOn = manual;
      invite = coffee;
      const continuing = key === sceneKey;
      noon.update(lunch, elapsed, time, !continuing);
      if (lunch || motion.matches) dirty = true;
      if (!continuing) {
        controls.reset();
        toastAt = Infinity;
        completed.clear();
        drinks.clear();
      }
      sceneKey = key;
      const previous = new Map<string, Occupant>();
      let changed = false;
      const modelKey = (p: Occupant) => [p.zone, p.seat, p.color, p.status, p.drink, free(p)].join();
      for (const [id, f] of figures) {
        if (continuing && people.some(p => p.id === id && f.key === modelKey(p))) continue;
        if (!walks.has(id)) previous.set(id, f.person);
        walks.delete(id);
        f.label.removeAttribute("data-walking");
        tagObserver.unobserve(f.label);
        f.model.root.removeFromParent();
        figures.delete(id);
        changed = true;
      }
      for (const p of people) {
        const label = labels.get(p.id);
        if (!label) continue;
        const existing = figures.get(p.id);
        if (existing) { existing.person = p; continue; }
        const from = previous.get(p.id);
        if (from && continuing && !handsOn && !motion.matches && from.zone !== p.zone && free(from) && free(p)) {
          walks.set(p.id, { path: journey(from, p), start: time });
          label.setAttribute("data-walking", "");
          if (p.zone === "coffee") drinks.run("brew", "latte", () => drinks.clear());
        }
        const model = robot(models, visitors, p, walks.has(p.id));
        if (walks.has(p.id)) model.root.traverse(o => { o.castShadow = o.receiveShadow = false; });
        tagObserver.observe(label);
        model.root.name = p.id;
        figures.set(p.id, { model, person: p, key: modelKey(p), label });
        changed = true;
      }
      if (changed) {
        renderer.shadowMap.needsUpdate = true;
        dirty = true;
      }
    },
    dispose() {
      cancelAnimationFrame(raf);
      document.removeEventListener("visibilitychange", resume);
      controls.dispose();
      observer.disconnect();
      motion.removeEventListener("change", resize);
      tagObserver.disconnect();
      models.dispose();
      sun.shadow.dispose();
      renderer.dispose();
    },
  };
}
