import * as T from "three";
import { Models, group } from "./models";
import { buildRoom } from "./room";
import { furnish } from "./furniture";
import { robot } from "./robot";
import type { Occupant, View } from "./layout";

// Horizontal focus, height, depth, heading, elevation, frame width and height.
const shots: Record<View, number[]> = {
  all: [0, 2.23, 0, .354, .556, 28.82, 17.91],
  work: [0, 1.46, .32, .39, .619, 11.41, 7.32],
  coffee: [-8.17, 2.31, -4.69, .344, .355, 8.41, 7.43],
  rest: [8.03, 2.17, -4.93, .239, .368, 8.08, 6.52],
  gym: [7.58, 1.12, 3.75, .137, .538, 8.76, 5.85],
  play: [-7.89, 1.46, 3.71, .422, .437, 8.14, 5.29],
};

const clamp = T.MathUtils.clamp;

export function createStage(canvas: HTMLCanvasElement, select: (id: string | null) => void) {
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
  Object.assign(sun.shadow.camera, { left: -16, right: 16, bottom: -16, top: 16, near: .25, far: 55 });
  sun.shadow.normalBias = .018;
  sun.shadow.bias = -.00023;
  const fill = new T.DirectionalLight(0xc8e7ff, .71);
  fill.position.set(6, 5, -4);
  scene.add(hemisphere, sun, fill);
  const bulbs = [[-8.68, 3.06, -5.16], [6.21, 3, -4.74], [-.2, 3.79, .4], [-8.1, 3.024, 3.3], [7.3, 3.3, 3.1], [0, 4.07, -5.39]].map(([x, y, z], i) => {
    const lamp = new T.PointLight([0xffae55, 0xffb247, 0xffdda8, 0xbe8eff, 0x9ac9ff, 0xffc284][i], 0, 6);
    lamp.position.set(x, y, z);
    scene.add(lamp);
    return lamp;
  });
  const models = new Models();
  const room = group(scene);
  const skies = buildRoom(models, room);
  furnish(models, room);
  models.batch(room);
  const visitors = group(scene);
  const figures = new Map<string, { model: ReturnType<typeof robot>; key: string; label: HTMLElement }>();
  const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
  let width = 1, height = 1, raf = 0, last = 0, dirty = true, time = 0;
  let goal = [...shots.all], current = [...goal], zoomGoal = 1, zoom = 1;
  let overview = true;
  const target = new T.Vector3();
  const position = new T.Vector3();

  function draw(now: number) {
    raf = requestAnimationFrame(draw);
    if (!dirty && (motion.matches || now - last < 1000 / 32)) return;
    const elapsed = Math.min(.075, (now - last) / 1000);
    last = now;
    dirty = false;
    const t = motion.matches ? 1 : 1 - Math.exp(-elapsed * 8);
    current = current.map((v, i) => T.MathUtils.lerp(v, goal[i], t));
    zoom = T.MathUtils.lerp(zoom, zoomGoal, t);
    const [x, y, z, turn, tilt, w, h] = current;
    const unit = Math.max(w / width, h / Math.max(height * .6, height - 132)) / zoom;
    const halfW = unit * width / 2, halfH = unit * height / 2;
    Object.assign(camera, { left: -halfW, right: halfW, top: halfH - 21 * unit, bottom: -halfH - 21 * unit });
    target.set(x, y, z);
    camera.position.setFromSphericalCoords(36, Math.PI / 2 - tilt, turn).add(target);
    camera.lookAt(target);
    camera.updateProjectionMatrix();
    camera.updateMatrixWorld();
    if (!motion.matches) time += elapsed;
    for (const { model, label } of figures.values()) {
      model.animate(time);
      position.copy(model.root.position);
      position.y += model.height;
      position.project(camera);
      const px = (position.x + 1) * width / 2;
      const py = (1 - position.y) * height / 2 - 6;
      label.style.transform = 'translate(' + px + 'px,' + py + 'px) translate(-50%, -100%)';
      label.style.visibility = py < 0 || py > height ? "hidden" : "";
    }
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
  resize();
  raf = requestAnimationFrame(draw);

  function magnify(factor: number) {
    zoomGoal = clamp(zoomGoal * factor, .66, 2.8);
    dirty = true;
  }
  const pointers = new Map<number, { x: number; y: number }>();
  let drag = 0;
  const span = () => {
    const [a, b] = [...pointers.values()];
    return Math.max(1, Math.hypot(a.x - b.x, a.y - b.y));
  };
  const down = (e: PointerEvent) => {
    if (e.button !== 0) return;
    canvas.setPointerCapture(e.pointerId);
    if (pointers.size === 0) drag = 0;
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
  };
  const move = (e: PointerEvent) => {
    const prev = pointers.get(e.pointerId);
    if (!prev) return;
    const dx = e.clientX - prev.x, dy = e.clientY - prev.y;
    drag += Math.abs(dx) + Math.abs(dy);
    const dist = pointers.size === 2 && span();
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (dist) magnify(span() / dist);
    else {
      goal[3] = clamp(goal[3] - dx * .006, -.23, 1.52);
      goal[4] = clamp(goal[4] + dy * .005, .17, 1.34);
      if (overview) {
        // Keep the entire floor in frame when orbiting the overview.
        const depth = 23.3 * Math.abs(Math.sin(goal[3])) + 14.5 * Math.cos(goal[3]);
        goal[6] = Math.max(shots.all[6], 23.3 * Math.cos(goal[3]) + 14.5 * Math.abs(Math.sin(goal[3])) + 1.4);
        goal[7] = Math.max(shots.all[7], depth * Math.sin(goal[4]) + 6.3 * Math.cos(goal[4]) + 1.24);
      }
      dirty = true;
    }
  };
  const release = (e: PointerEvent) => {
    if (!pointers.delete(e.pointerId) || drag > 5 || e.type === "pointercancel" || pointers.size) return;
    const { left, top } = canvas.getBoundingClientRect();
    const ray = new T.Raycaster();
    ray.setFromCamera(new T.Vector2((e.clientX - left) / width * 2 - 1, 1 - (e.clientY - top) / height * 2), camera);
    const hit = ray.intersectObjects(visitors.children).find((v) => (v.object as T.Mesh).castShadow);
    let obj = hit?.object;
    while (obj && obj.parent !== visitors) obj = obj.parent ?? undefined;
    select(obj?.name || null);
  };
  const wheel = (e: WheelEvent) => {
    e.preventDefault();
    magnify(Math.exp(clamp(-e.deltaY * (e.deltaMode ? .05 : .002), -.25, .25)));
  };
  canvas.addEventListener("wheel", wheel, { passive: false });
  canvas.addEventListener("pointerdown", down);
  canvas.addEventListener("pointermove", move);
  canvas.addEventListener("pointerup", release);
  canvas.addEventListener("pointercancel", release);

  return {
    magnify,
    focus(view: View) {
      overview = view === "all";
      goal = [...shots[view]];
      zoomGoal = 1;
      dirty = true;
    },
    lighting(night: boolean) {
      hemisphere.color.set(night ? 0x8aa4ff : 0xfffaff);
      hemisphere.intensity = night ? 1.26 : 1.81;
      sun.intensity = night ? .72 : 1.89;
      sun.color.set(night ? 0xb1caff : 0xfff6e6);
      fill.intensity = night ? .37 : .71;
      bulbs.forEach((b) => { b.intensity = night ? 13 : 1.4; });
      for (const setSky of skies) setSky(night);
      dirty = true;
    },
    populate(people: Occupant[], labels: Map<string, HTMLElement>) {
      for (const [id, { model, key }] of figures) {
        if (people.some((p) => p.id === id && key === [p.zone, p.seat, p.color].join())) continue;
        model.root.removeFromParent();
        figures.delete(id);
      }
      for (const p of people) {
        const label = labels.get(p.id);
        if (!label || figures.has(p.id)) continue;
        const model = robot(models, visitors, p);
        model.root.name = p.id;
        figures.set(p.id, { model, key: [p.zone, p.seat, p.color].join(), label });
      }
      renderer.shadowMap.needsUpdate = true;
      dirty = true;
    },
    dispose() {
      cancelAnimationFrame(raf);
      canvas.removeEventListener("wheel", wheel);
      canvas.removeEventListener("pointerdown", down);
      canvas.removeEventListener("pointermove", move);
      canvas.removeEventListener("pointerup", release);
      canvas.removeEventListener("pointercancel", release);
      observer.disconnect();
      models.dispose();
      sun.shadow.dispose();
      renderer.dispose();
    },
  };
}
