import { Vector3, type Group } from "three";
import { Models, group, ink, milk, pi } from "./models";
import { dumbbell } from "./furniture";
import { pastry } from "./tea";
import { beverage } from "./coffee";
import type { Cue } from "./collaboration";
import { lunchAct } from "./lunchAct";
import type { LunchBeat } from "./lunch";
import { free } from "./life";
import { seats, type Occupant } from "./layout";

const quiet: Cue = { speak: 0, volume: 0, listen: 0, look: 0, nod: 0, note: 0, point: 0, raise: 0 };

export function robot(m: Models, parent: Group, person: Occupant, walking = false) {
  const { seat, color, status, agent, drink } = person;
  const zone = walking ? "walk" : person.zone;
  const [x, y, z, heading] = seats[person.zone][seat];
  const root = group(parent, x, y, z, heading);
  const body = group(root);
  const torso = group(body, 0, .26);
  const head = group(body, 0, 1.31);
  const face = "#182435";
  const sleeping = zone === "rest";
  const sitting = sleeping || zone === "play" || zone === "work" || zone === "meet" || zone === "studio";
  const gym = zone === "gym";
  const phase = x * 1.4 + z;

  m.shade(root, 0, 0, sitting ? 1.36 : 1.85, 1.35, sitting ? .145 : .03, .39);
  if (!sitting) m.shade(root, 0, .061, 1.139, .922, .023, .54);
  m.box(torso, color, 0, .336, 0, .82, .796, .67, .25);
  m.box(torso, milk, 0, .362, .285, .48, .421, .127, .06);
  m.ball(torso, color, 0, .373, .35, .09, .09, .027);
  m.box(head, color, 0, 0, 0, 1.29, 1.04, 1.04, .325);
  m.box(head, face, 0, -.012, .387, 1.082, .751, .334, .166);
  const eyes = group(head, 0, -.02, .554);
  const legs: Group[] = [];
  for (const k of [-1, 1]) {
    m.ball(eyes, "#e5ffff", k * .222, 0, 0, sleeping ? .127 : .078, sleeping ? .024 : .162, .026);
    m.ball(head, "#ff967b", k * .348, -.156, .55, .062, .034, .013);
    m.tube(head, milk, k * .65, -.059, -.028, .204, .114).rotation.z = pi / 2;
    m.tube(head, color, k * .715, -.059, -.028, .142, .054).rotation.z = pi / 2;
    const leg = group(body, k * .236, .39, 0);
    legs.push(leg);
    m.box(leg, face, 0, -.17, sitting ? .333 : 0, .292, .273, sitting ? .486 : .292, .107);
    m.box(leg, milk, 0, -.242, sitting ? .569 : .079, .37, .269, .45, .123);
  }
  m.tube(head, ink, 0, .583, 0, .032, .235);
  m.ball(head, color, 0, .733, 0, .111);

  if (zone === "studio" || zone === "play") {
    for (const k of [-1, 1]) {
      m.tube(head, ink, k * .727, -.038, -.022, .285, .155).rotation.z = pi / 2;
      m.tube(head, "#ffaf55", k * .816, -.038, -.022, .193, .046).rotation.z = pi / 2;
      m.box(head, ink, k * .697, .278, -.026, .102, .553, .166, .05).rotation.z = k * .23;
    }
    m.box(head, ink, 0, .54, -.027, 1.25, .088, .17, .04);
  }
  if (zone === "garden") {
    m.tube(head, "#edb960", 0, .434, -.028, .934, .083);
    m.tube(head, "#ffe09c", 0, .58, -.028, .596, .277, .667);
    m.tube(head, "#338765", 0, .54, -.028, .66, .117);
  }
  if (zone === "gym") m.box(head, milk, 0, .271, 0, 1.356, .154, 1.103, .073);
  if (zone === "meet") {
    for (const k of [-1, 1]) m.ring(head, "#cc9651", k * .228, -.014, .59, .18, .021);
    m.box(head, "#cc9651", 0, -.014, .59, .102, .034, .031);
  }
  const hands = [-1, 1].map((k) => {
    const hand = group(body, k * (gym ? .624 : .434), .576, .39);
    m.ball(hand, color, 0, 0, 0, .176, .188, .198);
    if (gym) dumbbell(m, hand, 0, 0, .104, ink);
    return hand;
  });
  const mouth = zone === "meet" || zone === "studio"
    ? m.ball(head, "#ff9388", 0, -.186, .569, .087, .028, .016) : null;
  const pencil = zone === "meet" ? group(hands[1]) : null;
  if (pencil) {
    pencil.rotation.set(-.38, 0, -.733);
    m.tube(pencil, "#faad36", 0, .094, 0, .046, .56);
    m.tube(pencil, ink, 0, -.212, 0, .046, .118, .008);
    m.tube(pencil, "#e8645b", 0, .399, 0, .048, .079);
    pencil.traverse(o => { o.castShadow = false; });
  }
  const clicker = zone === "meet" ? group(hands[seat === 1 ? 1 : 0]) : null;
  if (clicker) {
    clicker.rotation.z = seat === 1 ? -.34 : .34;
    m.box(clicker, ink, 0, .208, 0, .129, .254, .105, .045);
    m.ball(clicker, "#ff4726", 0, .341, 0, .046);
    clicker.traverse(o => { o.castShadow = false; });
  }
  if (zone === "play") {
    m.box(body, ink, 0, .618, .537, .89, .49, .13, .04).rotation.x = -.34;
    for (const k of [-1, 1]) m.box(body, k === -1 ? "#5de5ff" : "#ff6651", k * .424, .616, .539, .185, .49, .16, .07).rotation.x = -.34;
    m.ball(body, milk, 0, .616, .604, .072, .072, .026);
  }
  const arms = hands.map(() => m.tube(body, ink, 0, 0, 0, .093, 1));
  const axis = new Vector3(0, 1, 0), delta = new Vector3();
  const cup = group(body, .27, .52, .59);
  if (zone === "coffee") beverage(m, cup, drink ?? "latte");
  const puffs = zone === "coffee" ? [0, 1, 2].map(() => m.ball(cup, milk, 0, 0, 0, .045)) : [];
  const can = group(body, .264, .616, .662);
  if (zone === "garden") {
    m.tube(can, "#409f8a", 0, 0, 0, .261, .391);
    m.ring(can, "#266d61", .225, .063, 0, .166, .047);
    m.tube(can, "#379685", -.112, .152, .314, .047, .517, .074).rotation.x = 1.18;
    m.ball(can, milk, -.112, .25, .542, .115, .115, .069);
  }
  const drops = zone === "garden" ? [0, 1, 2, 3].map(() => m.ball(body, "#69cafa", 0, 0, 0, .03, .062, .03)) : [];
  if (sleeping) {
    m.art(head, "sleep", .816, .67, 0, .664, .67, (c) => {
      c.fillStyle = "#296981";
      c.font = "900 330px Arial";
      c.fillText("z", 52, 663);
      c.font = "900 382px Arial";
      c.fillText("Z", 283, 405);
    });
  }

  let waveStart = -10, toastStart = -20;
  let dessert: ReturnType<typeof pastry> | undefined;
  let lunch: ReturnType<typeof lunchAct> | undefined;
  function animate(time: number, napX?: number, pat = 0, cue?: Cue, beat?: LunchBeat) {
    const t = time + phase;
    const breath = Math.sin(t * 2.6);
    const onBreak = beat && free(person) && (beat.kind === "eat" ? zone === "meet" : zone === "work");
    torso.rotation.x = 0;
    head.position.set(0, 1.31 + breath * .027, 0);
    head.rotation.set(sleeping ? -.22 : -.106, Math.sin(t * 1.7) * .125, sleeping ? .24 : breath * .035, "XYZ");
    eyes.scale.y = Math.max(.08, 1 - Math.max(0, Math.cos(t * 1.86) - .982) * 65);
    if (zone === "work") body.rotation.x = 0;
    if (walking) {
      const stride = Math.sin(time * 12);
      body.position.y = Math.abs(stride) * .073;
      body.rotation.z = .035 * stride;
      for (const [i, leg] of legs.entries()) {
        const sign = i ? 1 : -1;
        leg.rotation.x = sign * stride * .68;
        hands[i].position.set(sign * .53, .46 + .08 * Math.abs(stride), .09 + sign * stride * .31);
      }
    } else if (zone === "work" && (status === "failed" || status === "waiting")) {
      head.rotation.z = .18;
      hands[1].position.set(.747, 1.17 + breath * .18, .276);
    } else if (zone === "work" && agent && status === "idle") {
      head.rotation.y = Math.sin(t * .66) * .48;
      hands[0].position.set(-.39, .703, .552);
      hands[1].position.set(.47, .68, .525);
    } else if (zone === "work") {
      head.rotation.y -= .072;
      for (const [i, hand] of hands.entries()) {
        hand.position.set(i === 0 ? -.301 : .301, .734 + Math.sin(t * 12 + i * pi) * .065, .767);
      }
    } else if (sleeping) {
      head.position.y = 1.26 + .058 * Math.sin(t * 1.7);
      body.rotation.z = .082;
    } else if (zone === "coffee") {
      const elapsed = time - toastStart;
      const cheers = Math.min(1, Math.max(0, elapsed * 1.4)) * Math.min(1, Math.max(0, (3.8 - elapsed) * 1.5));
      hands[0].position.set(-.468, .477, .217);
      if (elapsed >= 4 && elapsed < 14) dessert ??= pastry(m, hands[0], seat);
      const tea = dessert?.(elapsed, head) ?? 0;
      const lift = Math.max(0, Math.sin(t * 1.34)) ** 2 * (1 - cheers) * (1 - tea);
      const clink = cheers * Math.max(0, Math.sin((elapsed - .55) * 1.3));
      const other = seats.coffee[1 - seat];
      const angle = Math.atan2(other[0] - x, other[2] - z);
      root.rotation.y = heading + (angle - heading) * cheers;
      head.rotation.x += .14 * clink;
      head.rotation.y += (seat ? 1 : -1) * .48 * cheers;
      cup.position.set((.205 - lift * .17) * (1 - cheers), .526 + lift * .395 + .43 * cheers, .632 + lift * .09 + .183 * clink);
      cup.rotation.x = -.53 * lift + clink * .14;
      hands[1].position.copy(cup.position);
      hands[1].position.x += .2;
      hands[1].position.y += .134;
      for (const [i, puff] of puffs.entries()) {
        const u = ((time + i * .46) % 1.38) / 1.38;
        puff.position.set(Math.sin(u * 6.28) * .075, .32 + u * .476, .055);
        puff.scale.setScalar((1 - u) * .065);
      }
    } else if (zone === "meet" || zone === "studio") {
      const { speak, volume, listen, look, nod, note, raise, point } = onBreak ? quiet : cue ?? quiet;
      const studio = zone === "studio";
      const side = studio ? (seat ? -1 : 1) : -Math.sign(x);
      head.rotation.x = -.092 + .19 * volume + .34 * nod + .38 * note - .207 * point;
      head.rotation.y = .126 * Math.sin(t) + listen * look * (studio ? .318 : 1 - note * .88)
        + speak * (studio ? .154 * side : .067 * side) - .49 * point;
      head.rotation.z = .046 * breath + .119 * raise;
      if (!studio && seat < 2) head.rotation.y -= heading * .278;
      if (mouth) {
        mouth.visible = volume > .072;
        mouth.scale.x = .087;
        mouth.scale.y = .012 + .066 * volume;
      }
      const gesture = speak * (.5 + .5 * Math.sin(t * 3.722));
      const [left, right] = hands;
      if (studio) {
        // Hold one earpiece to hear the handover, then lean in to reply.
        left.position.set(-.541 - .15 * raise, .82 + gesture * .276 + raise * .452, .806 - .602 * raise);
        right.position.set(.424 + .166 * volume, .866 + .359 * volume, .839);
      } else {
        left.position.set(-.468, .828 + .37 * gesture, .572);
        const page = seat < 2 ? 1.244 : .945;
        const mark = .103 * Math.sin(time * 16.4) + .088 * Math.sin(t * 4);
        right.position.set(.356 + note * (mark - .218), .876 + .24 * volume + .035 * Math.sin(t * 15) * note,
          .687 + note * (page - .687 + .098 * Math.cos(t * 2.9)));
        // The two end chairs face each other. Use the outer hand for the
        // question so it clears the glasses instead of passing through them.
        const gesturing = seat === 1 ? right : left;
        const sign = seat === 1 ? 1 : -1;
        const cueZ = seat < 2 ? -.783 : .242;
        gesturing.position.lerp(delta.set(sign * .75, 1.653, cueZ), point);
        gesturing.position.lerp(delta.set(sign * .721, 1.917, cueZ), raise);
        if (pencil) pencil.visible = note > .45;
        if (clicker) clicker.visible = point > .29;
      }
    } else if (zone === "garden") {
      const pour = Math.max(0, Math.sin(t * 1.44));
      can.rotation.x = .08 + pour * .719;
      can.position.y = .849 + pour * .268;
      hands[1].position.set(.483, can.position.y, .562);
      hands[0].position.set(-.173, can.position.y - .094, .627);
      head.rotation.x = .17;
      drops.forEach((drop, i) => {
        const u = (time * 2 + i * .25) % 1;
        drop.visible = pour > .36;
        drop.position.set(.15 + .046 * Math.cos(i * 3), can.position.y - .139 - .37 * u, 1.214 + .086 * u);
      });
    } else if (gym) {
      for (const [i, hand] of hands.entries()) {
        const curl = (1 + Math.sin(t * 3.24 + i * pi)) / 2;
        hand.position.set((i ? 1 : -1) * .635, .459 + .521 * curl, .436 + .282 * curl);
      }
      body.rotation.z = Math.sin(t * 3.24) * .056;
    } else {
      head.rotation.x = .196 + breath * .103;
      body.rotation.z = Math.sin(t * 4) * .084;
    }
    // Make room for the cat without interrupting work or hiding a raised hand.
    if (!onBreak && zone === "work" && z > 0 && napX !== undefined && Math.abs(x - napX) < 1 && status !== "waiting" && status !== "failed") {
      const side = Math.sign(x);
      const hand = hands[side > 0 ? 1 : 0];
      hand.position.set(side * .27, .746, .43);
      hand.position.lerp(delta.set(side * (.89 + .14 * Math.sin(time * 6)), 1.59, 1.06), pat);
      body.rotation.x = .105 * pat;
      const glance = .5 + .5 * Math.sin(t * 1.32);
      head.rotation.y = side * (.25 + .36 * glance);
      head.rotation.x += .32 * glance;
    }
    if (onBreak) lunch ??= lunchAct(m, body, torso, head, eyes, hands, mouth, seat, heading);
    const elbows = lunch?.(onBreak ? beat : undefined);
    const wave = time - waveStart;
    if (!onBreak && wave < 1.65) {
      const lift = Math.min(1, wave * 5, (1.65 - wave) * 5);
      hands[0].position.lerp(delta.set(-.88 + .11 * Math.sin(wave * 17), 1.58 + .105 * Math.cos(wave * 17), .34), lift);
      head.rotation.z += lift * .16;
    }
    arms.forEach((arm, i) => {
      arm.position.set(i ? .328 : -.328, .638, 0);
      delta.subVectors(elbows?.[i].position ?? hands[i].position, arm.position);
      arm.position.addScaledVector(delta, .5);
      arm.scale.y = delta.length();
      arm.quaternion.setFromUnitVectors(axis, delta.normalize());
    });
  }
  return { root, animate, wave(time: number) { waveStart = time; }, cheers(time: number) { toastStart = time; },
    height: sleeping ? 2.31 : 2.17 };
}
