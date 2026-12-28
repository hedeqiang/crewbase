import { MathUtils, Vector3, type Group, type Mesh } from "three";
import { group, ink, milk, pi, type Models } from "./models";
import type { LunchBeat } from "./lunch";

const { smoothstep, lerp } = MathUtils;
const axis = new Vector3(1, 0, 0);
const up = new Vector3(0, 1, 0);
const cycle = 4.7;
export const nigiriOffsets = [[-.172, -.132], [.172, -.132], [-.172, .132], [.172, .132]] as const;

// The plate and the character share the instant the food leaves the dish.
export function biteTime(seat: number, bite: number): number {
  return 1 + seat * .64 + bite * cycle;
}

function envelope(t: number, start: number, up: number, down: number, end: number) {
  return smoothstep(t, start, up) * (1 - smoothstep(t, down, end));
}

function dining(m: Models, props: Group, seat: number, head: Group, hands: Group[], mouth: Mesh) {
  const side = seat % 2 ? 1 : -1;
  const utensil = group(props), bite = group(props);
  const grip = hands[seat % 2], spare = hands[1 - seat % 2];
  const reach = seat < 2 ? 1.17 : .94;
  const chopsticks: Group[] = [];
  if (side < 0) {
    for (const k of [-1, 1]) {
      const stick = group(utensil, 0, 0, k * .027);
      m.tube(stick, "#8e3f21", .388, 0, 0, .026, .773, .019).rotation.z = -pi / 2;
      m.tube(stick, "#ffae26", .73, 0, 0, .028, .06).rotation.z = -pi / 2;
      chopsticks.push(stick);
    }
  } else {
    m.ball(utensil, "#b9cdda", 0, -.019, 0, .152, .046, .114);
    m.tube(utensil, "#8298b0", .368, 0, 0, .035, .586).rotation.z = pi / 2;
    m.ball(utensil, "#ffc03a", .589, 0, 0, .129, .055, .047);
  }
  const noodles = group(bite);
  const nigiri = group(bite);
  if (!seat) {
    for (const k of [-1, 0, 1]) {
      const length = .253 + .051 * k;
      m.tube(noodles, "#ffce56", 0, -length / 2, .049 * k, .019, length).rotation.z = k * .106;
    }
    m.ball(bite, "#ff6528", 0, 0, 0, .076, .073, .112);
    m.ball(bite, "#ffe3ad", 0, 0, 0, .081, .077, .031);
  } else if (seat === 2) {
    m.box(bite, milk, 0, -.024, 0, .219, .119, .158, .059);
    m.box(bite, "#ff6423", 0, .042, 0, .261, .072, .166, .034);
    m.box(nigiri, ink, 0, 0, 0, .062, .165, .177, .022);
  } else {
    m.ball(bite, milk, 0, .046, 0, .128, .058, .093);
    m.ball(bite, "#ffb400", .022, .087, 0, seat === 1 ? .112 : .064, .051, .071);
    if (seat === 1) m.ball(bite, "#ef4426", .037, .124, .017, .061, .023, .035);
  }
  const tip = new Vector3(), offset = new Vector3(), angle = new Vector3();
  return ({ elapsed: t, duration }: LunchBeat) => {
    const round = Math.min(3, Math.max(0, Math.floor((t - biteTime(seat, 0) + .88) / cycle)));
    const u = t - biteTime(seat, round);
    const hold = envelope(t, 0, .63, duration - .63, duration);
    const pick = envelope(u, -.87, -.08, .05, .89);
    const lift = envelope(u, .02, .93, 1.21, 1.87);
    const chew = envelope(u, 1.14, 1.28, 2.12, 2.43);
    const reply = envelope(u, 2.23, 2.58, 3.18, 3.63);
    const chat = round % 2 === seat % 2 ? reply : 0;
    const nod = Math.sin(u * 8.9) * (reply - chat);
    const jaw = .5 + .5 * Math.sin(u * 16.5);
    const open = envelope(u, .62, .9, 1.13, 1.32);
    const turn = seat < 2 ? .32 * side : -.57 * side;
    head.position.y += hold * (.053 * chew * jaw - .096 * pick + .059 * chat);
    head.rotation.x = lerp(head.rotation.x, -.08 + .367 * pick + .144 * nod + .083 * chew * jaw, hold);
    const follow = seat < 2 ? .297 * side * (1 - .69 * lift - .871 * pick) : 0;
    head.rotation.y = lerp(head.rotation.y, follow + turn * (reply + .33 * chew) + side * .113 * pick, hold);
    head.rotation.z += hold * side * (.078 * chew - .146 * chat);
    mouth.visible = hold > .05;
    mouth.scale.y = hold * (.011 + .092 * open + jaw * (.042 * chew + .068 * chat));
    mouth.scale.x = .087 + .033 * reply;

    // Move the *tip* to the actual mouth under the glasses. The handle and
    // hand pivot together while the bite and noodles stay upright.
    const shift = .116 * Math.sin(round * 2.4 + seat);
    tip.set(side * .173, 1.037 + .052 * Math.cos(t * 3 + seat), reach - .137);
    if (seat === 2) {
      const [x, z] = nigiriOffsets[round];
      tip.lerp(offset.set(x, .826, reach + z), pick);
      nigiri.visible = round === 1;
    } else {
      tip.lerp(offset.set(shift, (seat === 1 ? .927 : .908) - .023 * round, reach + shift * .51), pick);
    }
    offset.set(0, -.186, .616).applyQuaternion(head.quaternion).add(head.position);
    tip.lerp(offset, lift);
    tip.y += .082 * Math.sin(lift * pi);
    utensil.position.copy(tip);
    if (seat < 2) offset.set(side * (.279 - .114 * lift), .168 - .246 * lift, .297 + .153 * lift);
    else offset.set(side * (.422 - .147 * lift), .156 + .039 * pick - .193 * lift, -.031 + .397 * lift);
    utensil.quaternion.setFromUnitVectors(axis, angle.copy(offset).normalize());
    utensil.scale.setScalar(hold);
    grip.position.lerp(offset.add(tip), hold);
    for (const [i, stick] of chopsticks.entries()) {
      stick.rotation.y = (i ? -1 : 1) * (.109 + .154 * envelope(u, -.76, -.3, -.24, .02));
    }
    bite.position.copy(tip);
    bite.scale.setScalar(hold * envelope(u, -.112, .057, .932, 1.186));
    noodles.scale.y = envelope(u, 0, .53, .8, 1.12);
    noodles.rotation.z = .21 * Math.sin(8 * u);
    spare.position.lerp(offset.set(-side * (.439 + chat * .132), .837 + chat * (.35 + .153 * jaw),
      reach - .092 - .349 * reply), hold);
  };
}

function orderIcon(m: Models, parent: Group, confirmed: boolean) {
  return m.art(parent, "order-" + confirmed, 0, 0, 0, 1, 1, c => {
    // An open bowl and the confirmation mark share the same round border.
    const disc = (x: number, y: number, r: number, color: string) => {
      c.fillStyle = color;
      c.beginPath(); c.arc(x, y, r, 0, pi * 2); c.fill();
    };
    disc(384, 384, 380, milk);
    disc(384, 384, 338, confirmed ? "#158664" : "#ffbe39");
    if (confirmed) {
      c.strokeStyle = milk; c.lineWidth = 81; c.lineCap = "round";
      c.beginPath(); c.moveTo(190, 374); c.lineTo(331, 508); c.lineTo(568, 256); c.stroke();
    } else {
      disc(384, 369, 182, milk);
      disc(270, 375, 115, milk);
      disc(487, 372, 128, milk);
      disc(351, 340, 79, "#ff9a13");
      c.fillStyle = "#b8321c";
      c.beginPath(); c.arc(384, 384, 249, 0, pi); c.fill();
      c.fillStyle = "#eb4d25"; c.fillRect(127, 357, 514, 80);
      for (const k of [-1, 0, 1]) disc(384 + k * 76, 497, 19, milk);
    }
  });
}

// Bend the elbows beside the tray and keep the forearms on the near side of
// the face, especially on the two seats seen in profile.
function foldArms(m: Models, props: Group, hands: Group[]) {
  const delta = new Vector3();
  const forearms = hands.map(() => m.tube(props, ink, 0, 0, 0, .094, 1));
  const elbows = hands.map(() => m.ball(props, ink, 0, 0, 0, .102));
  return ({ elapsed: t, duration, kind }: LunchBeat) => {
    const bend = envelope(t, 0, .55, duration - .55, duration);
    for (let i = 0; i < 2; i++) {
      const sign = i ? 1 : -1, hand = hands[i].position, arm = forearms[i];
      const joint = elbows[i].position;
      joint.set(sign * .328, .638, 0).lerp(hand, .48);
      joint.x += sign * bend * (kind === "order" ? .164 : .258);
      joint.y -= bend * Math.min(.178, .45 * (hand.y - .712));
      if (kind === "order") joint.z += .231 * bend;
      delta.subVectors(hand, joint);
      arm.position.copy(joint).addScaledVector(delta, .5);
      arm.scale.y = delta.length();
      arm.quaternion.setFromUnitVectors(up, delta.normalize());
    }
    return elbows;
  };
}

function ordering(m: Models, props: Group, seat: number, heading: number, head: Group, hands: Group[]) {
  const side = seat === 8 ? 1 : -1;
  const phone = group(props), panel = group(phone, 0, 0, -.059, pi);
  m.box(phone, ink, 0, 0, 0, .493, .823, .107, .052);
  m.box(panel, "#fff7dc", 0, 0, 0, .417, .728, .018, .009);
  m.box(panel, ink, 0, .326, .014, .098, .028, .013, .006);
  m.box(panel, "#1c9470", 0, -.249, .014, .319, .128, .013, .006);
  const pin = group(props, 0, 0, 0, -heading);
  pin.rotation.set(-.54, -heading, 0, "YXZ");
  const menu = orderIcon(m, panel, false);
  menu.position.set(-.079, .144, .021);
  for (const [i, w] of [.132, .093, .287].entries()) {
    m.box(panel, i === 2 ? "#ff7623" : ink, i === 2 ? 0 : .09, .21 - .109 * i, .016, w, .038, .013);
  }
  const dish = orderIcon(m, pin, false), done = orderIcon(m, pin, true);
  const target = new Vector3();
  return ({ elapsed: t, duration, index }: LunchBeat) => {
    const lift = envelope(t, 0, .86, duration - .89, duration);
    const browse = Math.sin(4.1 * t + index);
    const buy = 5.2 + .18 * index;
    const tap = envelope(t, 1.31, 1.69, 1.79, 2.17) + envelope(t, 3.14, 3.45, 3.53, 3.91)
      + envelope(t, buy - .37, buy, buy + .13, buy + .46);
    const success = smoothstep(t, buy + .13, buy + .39);
    const bounce = Math.sin(pi * success);
    const grip = hands[side > 0 ? 1 : 0], finger = hands[side > 0 ? 0 : 1];
    phone.scale.setScalar(lift);
    phone.position.set(side * (.883 + .032 * browse), .8 + lift * (.489 + .048 * browse - .054 * tap), .914);
    phone.rotation.set((heading ? .814 : 1.307) + .085 * browse, -.25 * side, -.043 * side, "YXZ");
    grip.position.lerp(target.set(side * .121, -.243, .13).applyQuaternion(phone.quaternion).add(phone.position), lift);
    target.set(side * (-.412 + .286 * tap), -.207 - .042 * tap, -.211 + .044 * tap);
    finger.position.lerp(target.applyQuaternion(phone.quaternion).add(phone.position), lift);
    head.rotation.y = lerp(head.rotation.y, side * (.623 + .065 * browse - .41 * success), lift);
    head.rotation.x = lerp(head.rotation.x, .055 + .14 * tap - .214 * success, lift);
    head.rotation.z += side * lift * (.072 * browse + .186 * bounce);
    const appear = envelope(t, .796, 1.19, duration - 1.3, duration - .8);
    pin.position.set(phone.position.x, 2.019 + .068 * browse + .134 * bounce, .85);
    pin.scale.setScalar(appear * (.673 + .13 * bounce - .053 * tap));
    menu.scale.setScalar(.207 + .053 * tap);
    dish.scale.setScalar(1 - success);
    done.scale.setScalar(success);
  };
}

function snooze(m: Models, props: Group, seat: number, heading: number, torso: Group, head: Group,
    eyes: Group, hands: Group[]) {
  // Turn towards the aisle. Keep the two front corners free for the tabby.
  const side = seat % 2 ? 1 : -1;
  const corner = seat === 8 || seat === 9;
  const away = corner ? -.33 * side : 0;
  const cushion = group(props, away * .8, .737, .664);
  const cloth = seat % 2 ? "#ffb44f" : "#74d2bb";
  m.box(cushion, cloth, 0, 0, 0, 1.512, .358, 1.012, .177);
  m.box(cushion, milk, 0, -.013, 0, 1.518, .029, 1.022, .014);
  for (const k of [-1, 1]) {
    m.ball(cushion, cloth, k * .584, .151, -.306, .164, .124, .133);
    m.box(cushion, milk, k * .471, .179, 0, .081, .015, .741);
  }
  const letters = m.art(props, "lunch-nap", 0, 0, 0, 1, 1, c => {
    c.strokeStyle = milk; c.fillStyle = "#2c4777"; c.lineWidth = 42; c.lineJoin = "round";
    for (const [x, y, size] of [[61, 674, 345], [346, 439, 467]]) {
      c.font = "900 " + size + "px Arial";
      c.strokeText("Z", x, y); c.fillText("Z", x, y);
    }
  });
  letters.rotation.set(-.57, -heading, 0, "YXZ");
  const target = new Vector3();
  return ({ elapsed: t, duration, kind, index }: LunchBeat) => {
    const sleeping = kind === "nap";
    const pillow = sleeping ? envelope(t, 0, .84, duration - .63, duration) : 0;
    const curl = sleeping ? envelope(t, .48, 1.85, duration - 1.23, duration) : 0;
    const stretch = sleeping ? 0 : envelope(t, .13, 1.23, 2.49, duration - .19);
    const breath = Math.sin(1.96 * t + index * 2.7);
    const sway = Math.sin(2.31 * t + seat);
    const doze = sleeping ? envelope(t, .47, 1.24, duration - .76, duration)
      : envelope(t, .11, .63, 2.63, 3.21);
    cushion.scale.set(pillow, pillow * (1 - .157 * curl + .086 * breath), pillow);
    cushion.position.y = .737 + .014 * breath;
    const drift = (.5 + .5 * breath) * curl;
    letters.position.set(-side * (.745 + .077 * drift), 1.982 + .141 * drift, .373);
    letters.scale.setScalar(curl * (.591 + .144 * drift));

    torso.rotation.x = .849 * curl - .117 * stretch;
    head.position.set(away * curl, lerp(head.position.y, 1.359 + .031 * breath, curl) + .163 * stretch, (heading ? .793 : .528) * curl);
    head.rotation.set(
      lerp(head.rotation.x, .074 + .046 * breath, curl) - .297 * stretch,
      lerp(head.rotation.y, side * (heading ? 2.214 : .565), curl),
      lerp(head.rotation.z, -side * (.894 + .055 * breath), curl) + .187 * stretch * sway, "YXZ");
    eyes.scale.y = lerp(eyes.scale.y, .116, doze);
    for (const [i, hand] of hands.entries()) {
      const sign = i ? 1 : -1;
      hand.position.lerp(target.set(away * .7 + sign * .343, .938, sign === side ? .253 : .227), pillow);
      const reach = stretch * (1 + sign * sway * .067);
      hand.position.lerp(target.set(sign * (.881 + .196 * Math.sin(stretch * pi)),
        2.093 + .073 * sign * sway, .194), reach);
    }
  };
}

// Create props only once an actor participates. All transforms are sampled
// from the current beat so a cancellation never needs a timeout or a rewind.
export function lunchAct(m: Models, body: Group, torso: Group, head: Group, eyes: Group, hands: Group[],
    mouth: Mesh | null, seat: number, heading: number) {
  const props = group(body);
  const desk = group(props), rest = group(props);
  const fold = foldArms(m, props, hands);
  const eat = mouth && dining(m, props, seat, head, hands, mouth);
  const order = !mouth && ordering(m, desk, seat, heading, head, hands);
  const nap = !mouth && snooze(m, rest, seat, heading, torso, head, eyes, hands);
  props.traverse(o => { o.castShadow = o.receiveShadow = false; });
  return (beat?: LunchBeat) => {
    props.visible = !!beat;
    if (!beat) return;
    desk.visible = beat.kind === "order";
    rest.visible = beat.kind === "nap" || beat.kind === "stretch";
    if (eat) eat(beat);
    else if (order && desk.visible) order(beat);
    else if (nap && rest.visible) nap(beat);
    return fold(beat);
  };
}
