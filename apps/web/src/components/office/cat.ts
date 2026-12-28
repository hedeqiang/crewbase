import type { Group, Mesh } from "three";
import { Models, group, ink, milk, pi } from "./models";
import type { View } from "./layout";
import { catLunch } from "./catLunch";
import { meal, type Lunch } from "./lunch";
import { catWalk, nook, supper, type Side } from "./catWalk";
import { patrol } from "./patrol";
import { sweeper } from "./sweeper";

export type CatAction = "feed" | "pet" | "toy";
export type CatEvent = CatAction | "here" | "coming" | "happy" | "dozing" | "purring" | "snack";

const stroll: (View | "ride")[] = ["work", "cat", "ride", "coffee", "studio", "work", "play", "all", "work", "gym", "garden", "work", "cat", "rest", "meet"];

export function officeCat(m: Models, parent: Group, notify: (event: CatEvent) => void) {
  const snack = catLunch(m, parent);
  const route = catWalk();
  const p = route.p;
  const trip = patrol(p);
  const vacuum = sweeper(m, parent, trip);
  const root = group(parent, p.x, 0, p.z);
  const body = group(root);
  const head = group(body, 0, .859, .458);
  const fur = "#ed8c39", stripe = "#b5441b";
  const shadow = m.shade(root, 0, .051, 1.69, 2.15, .027);
  m.ball(body, fur, 0, .536, -.044, .373, .395, .682);
  m.ball(body, milk, 0, .462, .264, .355, .353, .345);
  m.tube(body, "#168f7c", 0, .637, .35, .361, .109);
  m.ball(body, "#ffce47", 0, .572, .686, .094);
  m.ball(head, fur, 0, 0, 0, .503, .422, .407);
  const eyes: Mesh[] = [], ears: Mesh[] = [];
  for (const k of [-1, 1]) {
    ears.push(m.tube(head, fur, k * .303, .368, 0, .023, .433, .189));
    m.ball(head, milk, k * .116, -.102, .318, .188, .149, .083);
    eyes.push(m.ball(head, ink, k * .203, .045, .366, .051, .079, .041));
    eyes.push(m.ball(head, milk, k * .203 + .011, .069, .401, .016));
    m.ball(head, stripe, k * .151, .281, .26, .037, .101, .064).rotation.x = -.51;
  }
  m.ball(head, "#6d3545", 0, -.054, .403, .056, .037, .033);
  const legs = [-1, 1, -1, 1].map((k, i) => {
    const leg = group(body, k * .206, .376, i < 2 ? .283 : -.393);
    m.tube(leg, fur, 0, -.112, 0, .11, .311);
    m.ball(leg, milk, 0, -.248, .035, .126, .127, .15);
    return leg;
  });
  const tail = group(body, 0, .531, -.529);
  for (let i = 0; i < 8; i++) {
    m.ball(tail, i > 5 ? milk : i % 3 === 0 ? stripe : fur, 0, i * .106, -.4 * Math.sin(i * .34), .096);
  }
  const snooze = m.art(parent, "cat-snooze", 0, 0, 0, .88, .88, (c) => {
    c.fillStyle = "#365667";
    c.strokeStyle = "#fffaf1";
    c.lineJoin = "round";
    c.lineWidth = 42;
    for (const [x, y, size] of [[64, 675, 273], [311, 444, 397]]) {
      c.font = "900 " + size + "px Arial";
      c.strokeText("Z", x, y);
      c.fillText("Z", x, y);
    }
  });
  const heart = group(parent, 0, 1.9, 0);
  for (const k of [-1, 1]) m.ball(heart, "#ff4160", k * .098, 0, .1, .132, .232, .108).rotation.z = -k * .68;

  heart.traverse(o => { o.castShadow = o.receiveShadow = false; });
  const bowl = group(parent, nook.x + .381, .068, nook.z + .98);
  m.shade(bowl, 0, 0, 1.37, 1.37);
  m.tube(bowl, "#36a999", 0, .103, 0, .402, .195, .49);
  m.tube(bowl, milk, 0, .192, 0, .357, .023);
  m.ring(bowl, milk, 0, .211, 0, .371, .034).rotation.x = pi / 2;
  const treats = Array.from({ length: 14 }, (_, i) => {
    const r = Math.sqrt(i) * .077;
    return m.ball(bowl, i % 2 ? "#9b4f2b" : "#ce8039", Math.cos(i * 2.4) * r, .255, Math.sin(i * 2.4) * r, .069, .054, .069);
  });
  const hand = group(root);
  m.ball(hand, milk, 0, 0, 0, .255, .143, .222);
  for (let i = 0; i < 4; i++) m.ball(hand, milk, -.174, -.021, i * .098 - .143, .172 - .017 * Math.abs(1.5 - i), .069, .064);
  m.ball(hand, milk, .04, -.025, .17, .152, .083, .111);
  m.tube(hand, "#69ccaa", .223, .041, 0, .147, .154).rotation.z = pi / 2;
  const feather = group(root);
  m.tube(feather, ink, 0, .54, 0, .011, 1.08);
  m.ball(feather, "#e84d82", .079, -.1, 0, .092, .239, .083).rotation.z = .423;
  m.ball(feather, "#47bba8", -.089, -.07, .01, .093, .197, .077).rotation.z = -.526;
  m.ball(feather, "#ffc552", 0, .047, 0, .094);

  let met = false, joinedNap = false;
  let next = 0, idle = 4, called = false;
  let pinned: "cat" | "nap" | undefined;
  let action: CatAction | null = null, pending: CatAction | undefined;
  let began = 0, napAt = 0;
  let guided: number | undefined;

  function interact(kind: CatAction, spontaneous = false) {
    if (route.moving() && (pinned || p.flight)) {
      pending = kind;
      return;
    }
    idle = route.perched() ? 24 : spontaneous ? 2.15 : 12;
    guided = undefined;
    action = kind;
    began = performance.now();
    notify(spontaneous ? "snack" : kind === "pet" && p.sleep > .5 ? "purring" : kind);
  }

  function arrive() {
    idle = route.perched() ? 29 : 11;
    if (called) notify(p.sleep === 1 ? "dozing" : "here");
    if (pending) interact(pending, !called && pending === "feed");
    pending = undefined;
  }

  function visit(view: View, immediate: boolean, summon = true, desk?: Side, dine = false) {
    trip.cancel(immediate);
    called = summon;
    pinned = view === "cat" || view === "nap" ? view : undefined;
    action = null;
    guided = undefined;
    pending = undefined;
    route.go(view, immediate, desk, dine ? "lunch" : undefined);
    if (!route.moving()) arrive();
    else if (called) notify("coming");
  }

  function ride() {
    if (!trip.ready()) return;
    pinned = pending = guided = undefined;
    called = false;
    action = null;
    if (stroll[next % stroll.length] === "ride") next++;
    trip.summon();
    route.go("all", false, undefined, "pickup");
  }

  function animate(t: number, delta: number, reduced: boolean, now: number, neighbour: boolean, noon: number, diners?: Lunch["guests"]) {
    if (reduced) trip.cancel(true);
    if (noon < 1) met = joinedNap = false;
    const available = !pinned && !action && !pending && !trip.busy() && !reduced && !route.moving();
    if (available && !met && noon >= 16.5 && noon < meal.clear - 5) {
      met = true;
      visit("meet", false, false, undefined, true);
    } else if (available && !joinedNap && noon >= meal.nap + 1 && noon < meal.nap + 9) {
      joinedNap = true;
      const friend = diners?.find(g => g.home.zone === "work" && (g.home.seat === 8 || g.home.seat === 9));
      if (friend) visit("work", false, false, friend.home.seat === 8 ? -1 : 1);
    } else if (available && !(noon >= meal.delivery && noon < meal.end) && (idle -= delta) <= 0) {
      // A manual desk invitation can coincide with the next automatic nap.
      if (route.perched() && stroll[next % stroll.length] === "work") next++;
      const stop = stroll[next++ % stroll.length];
      if (stop === "ride") ride();
      else visit(stop, false, false, stop === "work" && noon >= 0 ? 1 : undefined);
      if (stop === "cat") {
        pinned = undefined;
        if (route.moving()) pending = "feed";
        else interact("feed", true);
      }
    }
    const resting = p.sleep === 1;
    if ((!action || reduced) && route.advance(delta, called, reduced)) arrive();
    trip.advance(delta, route.moving());
    vacuum.animate(t);
    if (!resting && p.sleep === 1 && !action && !reduced) notify("dozing");
    const atTable = met && !route.moving() && Math.hypot(p.x - supper.x, p.z - supper.z) < .02;
    const treat = snack(noon, atTable);
    const peek = action ? 0 : treat.look;
    root.position.set(p.x, p.y, p.z);
    root.rotation.y = p.angle;
    const walk = route.moving() && !action && !p.flight && !p.sleep && !reduced ? Math.sin(t * 14) : 0;
    const duration = action === "feed" ? 3800 : action === "toy" ? 3350 : 2600;
    const u = guided !== undefined || reduced ? .45 : Math.min(1, Math.max(0, now - began) / duration);
    const eating = action === "feed", playing = action === "toy", rubbing = action === "pet";
    // One quiet greeting as the cat settles. Direct touch always takes priority.
    if (p.sleep < 1) napAt = t;
    const hello = t - napAt;
    const pat = neighbour && !action && !reduced && p.sleep === 1
      ? Math.max(0, Math.min(1, hello * 1.7, (2.85 - hello) * 1.9)) : 0;
    const press = rubbing ? Math.sin(pi * u) : pat * .75;
    const nibble = !action ? treat.bite : eating ? Math.max(0, Math.min(1, (u - .2) * 7, (1 - u) * 6)) : 0;
    const leap = playing ? Math.max(0, Math.sin(guided === undefined ? u * pi * 6 : t * 6)) ** 2 : 0;
    const sway = pat ? Math.sin(t * 6) : guided ?? Math.sin(u * 4 * pi);
    const curl = p.sleep;
    const breath = curl * Math.sin(t * 2.35);
    const flight = Math.abs(p.flight);
    const drowsy = curl > .5;
    shadow.visible = !flight;
    for (const [i, leg] of legs.entries()) {
      const front = i < 2;
      leg.rotation.x = (i === 1 || i === 2 ? -1 : 1) * .71 * walk - (front ? leap * 1.75 : 0)
        + (front ? -1 : 1) * (1.32 * curl + 1.1 * flight);
      leg.position.y = .376 - .082 * curl;
    }
    for (const [i, ear] of ears.entries()) {
      const flick = Math.max(0, Math.sin(t * 1.18 + i * 1.9)) ** 46;
      ear.rotation.z = (i ? -1 : 1) * (.29 + .16 * curl + .27 * flick * curl);
    }
    // Fold the tail around the flank, with only the white tip twitching.
    for (const [i, tuft] of tail.children.entries()) {
      const k = i / 7;
      const sweep = Math.sin(k * 2.27);
      tuft.position.set(
        curl * (.44 * sweep + .053 * k * Math.sin(t * 2.8)),
        i * .106 * (1 - curl) - curl * .169 * k,
        -.4 * Math.sin(i * .34) * (1 - curl) + curl * (.37 - .37 * Math.cos(k * 2.27)),
      );
    }
    tail.rotation.z = Math.sin(t * (rubbing ? 7 : 3.4)) * .55 * (1 - curl);
    head.position.set(.114 * press * sway, .859 - nibble * (.42 + .051 * Math.sin(47 * u)) + .061 * press - .242 * curl,
      .458 + .241 * nibble + .072 * curl);
    head.rotation.set(.625 * nibble - .315 * leap - press * .21 - .095 * curl - .32 * peek,
      playing ? sway * .74 : .218 * Math.sin(t * 2) * (1 - curl) + route.side() * .424 * curl + peek * (.835 + .31 * Math.sin(t * 4)),
      press * sway * .23 + .16 * curl);
    eyes.forEach((eye, i) => {
      if (i % 2) eye.visible = !drowsy && press < .28;
      else eye.scale.y = drowsy || press > .28 ? .015 : .079;
    });
    body.position.set(.28 * leap * sway, .08 * Math.abs(walk) + .408 * leap - .137 * curl + .014 * breath, 0);
    body.scale.y = 1 + .028 * breath;
    body.rotation.x = -.51 * leap - .46 * p.flight - .214 * peek;
    snooze.visible = drowsy && !action && pat < .65 && route.perched();
    snooze.position.set(p.x - route.side() * 1.02, p.y + 1.36 + .083 * breath, p.z + .15);
    hand.visible = rubbing;
    hand.position.set(.22 + .333 * sway, 1.34 + .41 * (1 - press) - .379 * curl, .531);
    hand.rotation.z = .29 + .11 * sway;
    feather.visible = playing;
    feather.position.set(.673 * sway, 1.69 + .248 * Math.cos(6 * pi * u), .969);
    treats.forEach((item, i) => {
      const fall = u * 6.92 - i * .06;
      item.visible = eating && fall >= 0 && u < .45 + .031 * i;
      item.position.y = .251 + 1.08 * (1 - Math.min(1, Math.max(0, fall) ** 2));
    });
    heart.visible = treat.happy || pat >= .65 || (!!action && (rubbing || u > .782));
    heart.position.set(p.x + .74 * Math.sin(p.angle), p.y + 1.85 + .115 * Math.sin(t * 7) - .29 * curl,
      p.z + .47 * Math.cos(p.angle));
    if (action && guided === undefined && (u === 1 || reduced)) {
      action = null;
      notify(drowsy ? "dozing" : "happy");
    }
    return pat;
  }
  return {
    trip, vacuum, ride, root, body, bowl, feather, snooze, heart, route, animate, visit, interact,
    atBowl(action: "feed" | "toy", immediate: boolean) {
      visit("cat", immediate);
      interact(action);
      pinned = undefined;
    },
    guide(x?: number) {
      if (!action && feather.visible && x !== undefined) interact("toy");
      if (action !== "pet" && action !== "toy") return;
      if (x === undefined) {
        if (guided !== undefined) began = performance.now() - (action === "pet" ? 1250 : 1600);
        guided = undefined;
      } else {
        guided = Math.max(-1, Math.min(1, x / (action === "pet" ? .38 : .673)));
      }
    },
    release() {
      if (!pinned) return;
      idle = pinned === "nap" ? 24 : 5;
      pinned = undefined;
      pending = undefined;
      called = false;
      action = null;
      guided = undefined;
    },
  };
}
