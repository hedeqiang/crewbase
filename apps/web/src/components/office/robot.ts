import { Vector3, type Group } from "three";
import { Models, group, ink, milk, pi } from "./models";
import { dumbbell, seats } from "./furniture";
import { mug } from "./room";
import type { Occupant } from "./layout";

export function robot(m: Models, parent: Group, { zone, seat, color }: Occupant) {
  const [x, y, z, heading] = seats[zone][seat];
  const root = group(parent, x, y, z, heading);
  const body = group(root);
  const head = group(body, 0, 1.31);
  const face = "#182435";
  const sleeping = zone === "rest";
  const sitting = sleeping || zone === "play" || zone === "work";
  const gym = zone === "gym";
  const phase = x * 1.4 + z;

  m.shade(root, 0, 0, sitting ? 1.36 : 1.85, 1.35, sitting ? .145 : .03, .39);
  if (!sitting) m.shade(root, 0, .061, 1.139, .922, .023, .54);
  m.box(body, color, 0, .596, 0, .82, .796, .67, .25);
  m.box(body, milk, 0, .622, .285, .48, .421, .127, .06);
  m.ball(body, color, 0, .633, .35, .09, .09, .027);
  m.box(head, color, 0, 0, 0, 1.29, 1.04, 1.04, .325);
  m.box(head, face, 0, -.012, .387, 1.082, .751, .334, .166);
  const eyes = group(head, 0, -.02, .554);
  for (const k of [-1, 1]) {
    m.ball(eyes, "#e5ffff", k * .222, 0, 0, sleeping ? .127 : .078, sleeping ? .024 : .162, .026);
    m.ball(head, "#ff967b", k * .348, -.156, .55, .062, .034, .013);
    m.tube(head, milk, k * .65, -.059, -.028, .204, .114).rotation.z = pi / 2;
    m.tube(head, color, k * .715, -.059, -.028, .142, .054).rotation.z = pi / 2;
    m.box(body, face, k * .236, .22, sitting ? .333 : 0, .292, .273, sitting ? .486 : .292, .107);
    m.box(body, milk, k * .236, .148, sitting ? .569 : .079, .37, .269, .45, .123);
  }
  m.tube(head, ink, 0, .583, 0, .032, .235);
  m.ball(head, color, 0, .733, 0, .111);

  const hands = [-1, 1].map((k) => {
    const hand = group(body, k * (gym ? .624 : .434), .576, .39);
    m.ball(hand, color, 0, 0, 0, .176, .188, .198);
    if (gym) dumbbell(m, hand, 0, 0, .104, ink);
    return hand;
  });
  if (zone === "play") {
    m.box(body, ink, 0, .618, .537, .89, .49, .13, .04).rotation.x = -.34;
    for (const k of [-1, 1]) m.box(body, k === -1 ? "#5de5ff" : "#ff6651", k * .424, .616, .539, .185, .49, .16, .07).rotation.x = -.34;
    m.ball(body, milk, 0, .616, .604, .072, .072, .026);
  }
  const arms = hands.map(() => m.tube(body, ink, 0, 0, 0, .093, 1));
  const axis = new Vector3(0, 1, 0), delta = new Vector3();
  const cup = group(body, .27, .52, .59);
  if (zone === "coffee") mug(m, cup, 0, 0, 0, milk);
  const puffs = zone === "coffee" ? [0, 1, 2].map(() => m.ball(cup, milk, 0, 0, 0, .045)) : [];
  if (sleeping) {
    m.art(head, "sleep", .816, .67, 0, .664, .67, (c) => {
      c.fillStyle = "#296981";
      c.font = "900 330px Arial";
      c.fillText("z", 52, 663);
      c.font = "900 382px Arial";
      c.fillText("Z", 283, 405);
    });
  }

  function animate(time: number) {
    const t = time + phase;
    const breath = Math.sin(t * 2.6);
    head.position.y = 1.31 + breath * .027;
    head.rotation.set(sleeping ? -.22 : -.106, Math.sin(t * 1.7) * .125, sleeping ? .24 : breath * .035);
    eyes.scale.y = Math.max(.08, 1 - Math.max(0, Math.cos(t * 1.86) - .982) * 65);
    if (zone === "work") {
      head.rotation.y -= .072;
      for (const [i, hand] of hands.entries()) {
        hand.position.set(i === 0 ? -.301 : .301, .734 + Math.sin(t * 12 + i * pi) * .065, .767);
      }
    } else if (sleeping) {
      head.position.y = 1.26 + .058 * Math.sin(t * 1.7);
      body.rotation.z = .082;
    } else if (zone === "coffee") {
      const lift = Math.max(0, Math.sin(t * 1.34)) ** 2;
      cup.position.set(.205 - lift * .17, .526 + lift * .395, .632 + lift * .09);
      cup.rotation.x = -.53 * lift;
      hands[1].position.copy(cup.position);
      hands[1].position.x += .2;
      hands[1].position.y += .134;
      hands[0].position.set(-.468, .477, .217);
      for (const [i, puff] of puffs.entries()) {
        const u = ((time + i * .46) % 1.38) / 1.38;
        puff.position.set(Math.sin(u * 6.28) * .075, .32 + u * .476, .055);
        puff.scale.setScalar((1 - u) * .065);
      }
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
    arms.forEach((arm, i) => {
      arm.position.set(i ? .328 : -.328, .638, 0);
      delta.subVectors(hands[i].position, arm.position);
      arm.position.addScaledVector(delta, .5);
      arm.scale.y = delta.length();
      arm.quaternion.setFromUnitVectors(axis, delta.normalize());
    });
  }
  return { root, animate, height: sleeping ? 2.31 : 2.17 };
}
