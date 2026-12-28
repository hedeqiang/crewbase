import { Raycaster, Vector2, Vector3, type Group, type Mesh, type OrthographicCamera } from "three";
import { t } from "../../i18n";
import { dropZone, pickCup, pickProp, sceneTip } from "./interactions";
import { seats, zones, zoneAt, type Occupant, type View, type Zone } from "./layout";
import type { CoffeeControls } from "./Breaks";
import type { officeCat } from "./cat";
import type { barista } from "./coffee";
import type { delivery } from "./delivery";
import type { robot } from "./robot";

export type Figure = { model: ReturnType<typeof robot>; key: string; label: HTMLElement; person: Occupant };
type Context = {
  canvas: HTMLCanvasElement; camera: OrthographicCamera; room: Group; figures: Map<string, Figure>;
  cat: ReturnType<typeof officeCat>; drinks: ReturnType<typeof barista>; motion: MediaQueryList;
  view: () => View; time: () => number; invalidate: () => void;
  select: (id: string) => void; focus: (view: View) => void;
  rotate: (dx: number, dy: number) => void; magnify: (factor: number) => void;
  drop: (id: string, zone: Zone, seat: number) => void;
  landing: Group;
  bar: () => CoffeeControls | null; delivery: (on: boolean) => void;
  studio: () => void;
  courier: ReturnType<typeof delivery>;
  handsOn: () => boolean;
  invite: () => boolean;
};

type Grab = { kind: "cat" | "toy" } | { kind: "cup"; original: OrthographicCamera }
  | { kind: "person"; figure: Figure; origin: Vector3; label: boolean };

const hints = {
  bowl: "office.feed", tree: "office.cat", ball: "office.toy", desk: "office.invite",
  brewer: "office.bar", arcade: "office.start", mixer: "office.soundCheck",
} as const;

export function gestures(ctx: Context) {
  const { canvas, camera, figures, cat, drinks, motion } = ctx;
  const world = canvas.parentElement!;
  const tip = sceneTip(canvas);
  const pointers = new Map<number, { x: number; y: number }>();
  const prevStart = { x: 0, y: 0 };
  let grab: Grab | undefined, moved = 0, carrying = false;
  let dropButton: HTMLElement | null = null;
  let lastEvent: PointerEvent | undefined;
  let target: Figure | undefined;
  let selected: Figure | undefined;
  let selectedAt = 0;
  let deliveryAt = 0;
  const unit = () => (camera.right - camera.left) / canvas.clientWidth;
  const travel = () => {
    const [a, b] = [...pointers.values()];
    return Math.max(1, Math.hypot(a.x - b.x, a.y - b.y));
  };
  function cast(e: PointerEvent, lens = camera) {
    const r = canvas.getBoundingClientRect();
    const ray = new Raycaster();
    ray.setFromCamera(new Vector2((e.clientX - r.left) / r.width * 2 - 1, 1 - (e.clientY - r.top) / r.height * 2), lens);
    return ray;
  }
  function personAt(ray: Raycaster, skip?: Figure) {
    let closest: Figure | undefined, distance = Infinity;
    for (const figure of figures.values()) {
      if (figure === skip) continue;
      const root = figure.model.root;
      if (ray.ray.distanceToPoint(root.position.clone().setY(root.position.y + .92)) > 1.48) continue;
      const walking = figure.label.hasAttribute("data-walking");
      const hit = ray.intersectObject(root).find(v => walking || (v.object as Mesh).castShadow);
      if (hit && hit.distance < distance) {
        distance = hit.distance;
        closest = figure;
      }
    }
    return closest;
  }
  function catAt(ray: Raycaster, touch: boolean) {
    const head = cat.root.localToWorld(new Vector3(0, .86 - .37 * cat.route.p.sleep, .48));
    const radius = touch ? 22 * unit() : Math.min(1.06, 8 * unit());
    return ray.ray.distanceToPoint(head) < radius || (cat.snooze.visible && ray.intersectObject(cat.snooze).length > 0)
      || ray.intersectObject(cat.body).length > 0;
  }
  function cartAt(ray: Raycaster) {
    return !motion.matches && (ctx.view() === "meet" || ctx.view() === "work" || ctx.view() === "all") && ctx.courier.hit(ray);
  }
  function vacuumAt(ray: Raycaster, touch: boolean) {
    if (motion.matches || !cat.trip.ready() || (ctx.view() !== "work" && ctx.view() !== "all")) return false;
    const center = cat.vacuum.base.localToWorld(new Vector3(0, .26, 0));
    return ray.ray.distanceToPoint(center) < (touch ? Math.max(.76, Math.min(1.14, 15 * unit())) : .74);
  }
  function stroke(ray: Raycaster) {
    const point = ray.ray.closestPointToPoint(cat.root.position, new Vector3());
    cat.guide(cat.root.worldToLocal(point).x);
    ctx.invalidate();
  }
  function hover(e: PointerEvent) {
    if (e.pointerType === "touch" || ctx.view() === "cabinet") return;
    const ray = cast(e);
    const prop = pickProp(ray.ray);
    if (ctx.view() === "bar") {
      const cup = pickCup(ray.ray);
      if (drinks.hitsCup(ray.ray)) return tip.show(e, t(ctx.bar()?.canGive ? "office.dragCup" : "office.sip"), "grab");
      if (cup || prop === "brewer") return tip.show(e, t(cup ? `office.${cup}` : "office.brew"));
    } else if (catAt(ray, false)) return tip.show(e, t(ctx.handsOn() ? "office.strokeHint" : "office.pet"));
    else if (cartAt(ray)) return tip.show(e, t("office.thanks"));
    else if (vacuumAt(ray, false)) return tip.show(e, t("office.ride"));
    else if (ctx.view() !== "nap") {
      const actor = personAt(ray);
      if (actor && ctx.view() !== "cat") return tip.show(e, actor.person.name + " · " +
        t(ctx.handsOn() && actor.person.status === "idle" ? "office.dragHint" : "office.details"),
        ctx.handsOn() && actor.person.status === "idle" ? "grab" : "pointer");
      if (!ctx.handsOn() && prop === "brewer") return tip.show(e, t("office.treat"));
      if (!ctx.handsOn() && prop === "desk") return tip.show(e, t("office.work"));
      if (selected && performance.now() - selectedAt < 4500) {
        const zone = dropZone(ray.ray);
        if (zone) return tip.show(e, selected.person.name + " → " + t(`office.${zone}`));
      }
      if (prop && (ctx.view() !== "cat" || prop === "bowl" || prop === "ball")) return tip.show(e, t(hints[prop]));
    }
    tip.hide();
  }

  function down(e: PointerEvent) {
    if (e.button !== 0 || ctx.view() === "cabinet") return;
    canvas.setPointerCapture(e.pointerId);
    tip.hide();
    if (pointers.size) {
      clearGrab();
      moved = 20;
    } else {
      moved = 0;
      prevStart.x = e.clientX; prevStart.y = e.clientY;
      const ray = cast(e);
      const name = [...figures.values()].find(f => f.label.contains(e.target as Node));
      if (ctx.view() === "bar") {
        if (drinks.hitsCup(ray.ray)) grab = { kind: "cup", original: camera.clone() };
      } else if (cat.feather.visible && (ray.ray.distanceToPoint(cat.root.localToWorld(new Vector3(0, 1.69, .969))) < .91 ||
        ray.intersectObject(cat.feather).length > 0)) {
        grab = { kind: "toy" };
        stroke(ray);
      } else if (!name && catAt(ray, e.pointerType === "touch") &&
        (catAt(ray, false) || !pickProp(ray.ray))) {
        grab = { kind: "cat" };
        cat.interact("pet");
        stroke(ray);
      } else if (ctx.view() !== "cat" && ctx.view() !== "nap") {
        const figure = name ?? personAt(ray);
        if (figure) grab = { kind: "person", figure, origin: figure.model.root.position.clone(), label: !!name };
      }
    }
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
  }

  function destination(e: PointerEvent) {
    const element = document.elementFromPoint(e.clientX, e.clientY);
    const dock = element?.closest<HTMLElement>(".of-dock [data-zone]")?.dataset.zone;
    if (dock && zones.includes(dock as Zone)) return dock as Zone;
    if (element !== canvas && !element?.closest(".of-world")) return;
    return dropZone(cast(e).ray);
  }
  function nearest(f: Figure, zone: Zone, e: PointerEvent) {
    const taken = new Set([...figures.values()].filter(g => g !== f && g.person.zone === zone).map(g => g.person.seat));
    const ray = cast(e).ray;
    let best = Infinity, index = -1;
    for (const [i, [x, y, z, angle]] of seats[zone].entries()) {
      if (taken.has(i)) continue;
      const point = new Vector3(x, y + .43, z + (zone === "work" ? .68 * Math.cos(angle) : 0));
      const distance = ray.distanceToPoint(point);
      if (distance < best) { best = distance; index = i; }
    }
    return index;
  }
  function highlight(zone?: Zone) {
    const button = zone ? world.parentElement?.querySelector<HTMLElement>(`.of-dock [data-zone="${zone}"]`) ?? null : null;
    if (button === dropButton) return;
    dropButton?.removeAttribute("data-drop");
    dropButton = button;
    button?.setAttribute("data-drop", "");
  }
  function recipient(e: PointerEvent, cup: Extract<Grab, { kind: "cup" }>) {
    const label = [...figures.values()].find(f => {
      if (f.person.status !== "idle" || !f.label.offsetWidth) return false;
      const r = f.label.getBoundingClientRect();
      return e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom;
    });
    const hit = label ?? personAt(cast(e)) ?? (performance.now() - deliveryAt < 850 ? personAt(cast(e, cup.original)) : undefined);
    return hit?.person.status === "idle" ? hit : undefined;
  }

  function updateCarry(e: PointerEvent) {
    if (!grab) return;
    const ray = cast(e);
    if (grab.kind === "cup") {
      const hit = recipient(e, grab);
      if (hit !== target) {
        target?.label.removeAttribute("data-target");
        target = hit;
        target?.label.setAttribute("data-target", "");
      }
      tip.show(e, target ? t("office.give", { name: target.person.name }) : t("office.dropCup"), "grabbing");
    } else if (grab.kind === "person") {
      const f = grab.figure;
      const zone = destination(e);
      const index = zone ? nearest(f, zone, e) : -1;
      const ok = zone && index >= 0 && (zone !== f.person.zone || index !== f.person.seat);
      ctx.landing.visible = !!ok;
      if (ok) {
        const [x, y, z] = seats[zone][index];
        ctx.landing.position.set(x, y + .17, z);
      }
      highlight(ok ? zone : undefined);
      tip.show(e, ok ? f.person.name + " → " + t(`office.${zone}`) :
        t(zone && zone !== f.person.zone ? "office.full" : "office.dropHint"), "grabbing");
      f.model.root.position.copy(ray.ray.at(15, new Vector3()));
      f.model.root.position.y -= .62;
    } else {
      const zone = destination(e);
      const prop = pickProp(ray.ray);
      const feed = prop === "bowl" || prop === "tree" || prop === "ball";
      highlight(feed ? undefined : zone);
      tip.show(e, feed ? t("office.feed") : zone === "work" ? t("office.nap") :
        zone ? t(`office.${zone}`) : t("office.dropHint"), "grabbing");
    }
  }

  function move(e: PointerEvent) {
    const prev = pointers.get(e.pointerId);
    if (!prev) return hover(e);
    const dx = e.clientX - prev.x, dy = e.clientY - prev.y;
    moved += Math.hypot(dx, dy);
    const dist = pointers.size === 2 && travel();
    pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (dist) return ctx.magnify(travel() / dist);
    if (!grab) return ctx.rotate(dx, dy);
    if (!ctx.handsOn() && grab.kind === "person") return ctx.rotate(dx, dy);
    if (!ctx.handsOn() && grab.kind === "cat") return stroke(cast(e));
    if (grab.kind === "toy" || (grab.kind === "cat" && (ctx.view() === "cat" || ctx.view() === "nap" ||
      (!carrying && Math.hypot(e.clientX - prevStart.x, e.clientY - prevStart.y) < Math.max(45, 1.4 / unit()))))) {
      return stroke(cast(e));
    }
    if (moved <= 7) return;
    if (!carrying) {
      if (grab.kind === "cup") {
        if (!ctx.bar()?.canGive) return;
        deliveryAt = performance.now();
        world.setAttribute("data-delivery", "");
        ctx.delivery(true);
      } else if (grab.kind === "person") {
        if (grab.figure.person.status !== "idle") return tip.show(e, t("office.busy"), "not-allowed", 1300);
        world.setAttribute("data-carrying", "");
      } else cat.guide();
      carrying = true;
    }
    lastEvent = e;
    updateCarry(e);
    ctx.invalidate();
  }

  function clearGrab() {
    if (grab?.kind === "cat" || grab?.kind === "toy") cat.guide();
    if (grab?.kind === "person" && carrying) grab.figure.model.root.position.copy(grab.origin);
    if (grab?.kind === "cup" && carrying) ctx.delivery(false);
    target?.label.removeAttribute("data-target");
    world.removeAttribute("data-delivery");
    world.removeAttribute("data-carrying");
    ctx.landing.visible = false;
    highlight();
    target = grab = lastEvent = undefined;
    carrying = false;
    tip.hide();
    ctx.invalidate();
  }

  function invite(ray: Raycaster) {
    const side = ray.ray.at((1.29 - ray.ray.origin.y) / ray.ray.direction.y, new Vector3()).x < 0 ? -1 : 1;
    cat.visit("work", motion.matches, true, side);
    ctx.invalidate();
  }
  function place(f: Figure, zone: Zone | undefined, e: PointerEvent) {
    if (!zone || figures.get(f.person.id) !== f || f.person.status !== "idle") return;
    const seat = nearest(f, zone, e);
    if (seat < 0) {
      if (zone !== f.person.zone) tip.show(e, t("office.full"), "not-allowed", 1500);
      return;
    }
    if (zone === f.person.zone && seat === f.person.seat) {
      tip.show(e, t("office.sameSeat"), "grab", 1600);
      return;
    }
    ctx.drop(f.person.id, zone, seat);
    tip.show(e, f.person.name + " · " + t(`office.${zone}`), "grab", 1500);
  }

  function up(e: PointerEvent) {
    if (!pointers.delete(e.pointerId)) return;
    const item = grab, dragged = carrying;
    const cupTarget = dragged && item?.kind === "cup" ? recipient(e, item) : undefined;
    clearGrab();
    if (e.type === "pointercancel" || pointers.size) return;
    const ray = cast(e);
    const prop = pickProp(ray.ray);
    const picked = performance.now() - selectedAt < 4500 ? selected : undefined;
    selected = undefined;
    if (dragged) {
      if (item?.kind === "cup") {
        if (cupTarget) ctx.bar()?.give(cupTarget.person.id);
      } else if (item?.kind === "person") place(item.figure, destination(e), e);
      else {
        const zone = destination(e);
        if (prop === "bowl" || prop === "tree" || prop === "ball") cat.atBowl("feed", motion.matches);
        else if (zone === "work") invite(ray);
        else if (zone) cat.visit(zone, motion.matches);
      }
      return;
    }
    if (moved > 7 || item?.kind === "cat" || item?.kind === "toy") return;
    if (item?.kind === "person") {
      const { figure: f } = item;
      if (!ctx.handsOn() || item.label || f.person.status !== "idle") ctx.select(f.person.id);
      else {
        if (!motion.matches) f.model.wave(ctx.time());
        selected = f;
        selectedAt = performance.now();
        tip.show(e, f.person.name + " · " + t("office.tapPlace"), "grab", 3300);
      }
      return;
    }
    if (ctx.view() === "bar") {
      const cup = pickCup(ray.ray);
      if (item?.kind === "cup") ctx.bar()?.tap("sip");
      else if (cup || prop === "brewer") ctx.bar()?.tap("brew", cup);
      return;
    }
    if (picked && ctx.view() !== "cat" && ctx.view() !== "nap") {
      const zone = destination(e);
      if (zone) return place(picked, zone, e);
    }
    if (cartAt(ray)) return ctx.courier.thank();
    if (vacuumAt(ray, e.pointerType === "touch")) return cat.ride();
    if (prop === "bowl" || prop === "ball") {
      const kind = prop === "bowl" ? "feed" : "toy";
      if (ctx.view() === "cat") cat.interact(kind);
      else {
        if (ctx.view() !== "all") ctx.focus("all");
        cat.atBowl(kind, motion.matches);
      }
      return;
    }
    if (ctx.view() === "cat" || ctx.view() === "nap") return;
    if (prop === "desk") return ctx.handsOn() ? invite(ray) : ctx.focus("work");
    if (prop === "brewer") return brew(e);
    if (prop === "arcade") return ctx.focus("cabinet");
    if (prop === "tree") return ctx.focus("cat");
    if (prop === "mixer") return ctx.studio();
    const point = ray.intersectObjects(ctx.room.children.filter(child => child.visible)).find(v => v.point.y >= 0)?.point;
    const zone = point && zoneAt(point.x, point.z);
    if (zone === "bar") return brew(e);
    if (zone && ctx.view() !== zone) ctx.focus(zone);
  }

  function brew(e: PointerEvent) {
    if (ctx.handsOn()) return ctx.focus("bar");
    tip.show(e, t(ctx.invite() ? "office.sharedCoffee" : "office.coffeeLater"), "pointer", 2000);
  }

  // Touch taps already ran in pointerup. A synthesized click would hit the
  // newly mounted panel (or the dismiss layer beneath it) on mobile.
  function touchEnd(e: TouchEvent) {
    if (e.cancelable && (e.target === canvas || (e.target as Element).closest(".of-name"))) e.preventDefault();
  }
  const wheel = (e: WheelEvent) => {
    e.preventDefault();
    if (ctx.view() !== "cabinet") ctx.magnify(Math.exp(Math.max(-.25, Math.min(.25, -e.deltaY * (e.deltaMode ? .05 : .002)))));
  };
  world.addEventListener("wheel", wheel, { passive: false });
  world.addEventListener("pointerdown", down);
  world.addEventListener("pointermove", move);
  world.addEventListener("pointerup", up);
  world.addEventListener("touchend", touchEnd, { passive: false });
  world.addEventListener("pointercancel", up);
  world.addEventListener("pointerleave", tip.hide);
  return {
    carry() {
      if (carrying && grab?.kind === "cup" && lastEvent) {
        drinks.carry(cast(lastEvent).ray, unit());
        updateCarry(lastEvent);
      }
    },
    reset() { clearGrab(); selected = undefined; pointers.clear(); },
    dispose() {
      tip.dispose();
      world.removeEventListener("wheel", wheel);
      world.removeEventListener("pointerdown", down);
      world.removeEventListener("pointermove", move);
      world.removeEventListener("pointerup", up);
      world.removeEventListener("touchend", touchEnd);
      world.removeEventListener("pointercancel", up);
      world.removeEventListener("pointerleave", tip.hide);
    },
  };
}
