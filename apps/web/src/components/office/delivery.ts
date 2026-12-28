import { MathUtils, type Group, type Mesh, type Raycaster } from "three";
import { group, ink, milk, pi, type Models } from "./models";

const orange = "#f77a21", coral = "#e6472e", glow = "#e5ffff";
const { smoothstep } = MathUtils;

function courier(m: Models, cart: Group) {
  m.shade(cart, 0, 0, 1.96, 2.35, .023, .52);
  m.box(cart, ink, 0, .254, 0, .845, .289, 1.433, .13);
  m.box(cart, orange, 0, .396, 0, 1.069, .139, 1.585, .065);
  m.box(cart, milk, 0, .486, 0, 1.043, .084, 1.55, .04);
  const head = group(cart, 0, .811, .361);
  m.box(head, milk, 0, 0, 0, .957, .649, .687, .202);
  m.box(head, "#172437", 0, -.011, .268, .824, .471, .219, .108);
  // A mandarin cap, with a short peak so the face reads from above.
  m.ball(head, orange, 0, .258, 0, .527, .269, .391);
  m.box(head, orange, 0, .235, .312, .871, .073, .307, .036);
  m.ball(head, "#3a8b48", .071, .524, 0, .134, .045, .068).rotation.z = .43;
  const eyes = group(head, 0, .004, .38);
  const wheels: Group[] = [];
  for (const side of [-1, 1]) {
    m.ball(eyes, glow, side * .162, 0, 0, .055, .093, .024);
    m.ball(head, "#ff9885", side * .274, -.085, .377, .053, .026, .012);
    m.ball(head, glow, side * .031, -.083, .379, .047, .018, .012).rotation.z = side * .49;
    m.box(cart, glow, side * .317, .393, .791, .156, .055, .02, .01);
    m.box(cart, coral, side * .317, .393, -.791, .156, .065, .02, .01);
    for (const end of [-1, 1]) {
      const wheel = group(cart, side * .464, .192, end * .479);
      m.tube(wheel, ink, 0, 0, 0, .192, .166).rotation.z = pi / 2;
      m.tube(wheel, milk, side * .085, 0, 0, .117, .023).rotation.z = pi / 2;
      m.box(wheel, orange, side * .098, .028, 0, .014, .127, .047);
      wheels.push(wheel);
    }
  }
  return (t: number, distance: number, yaw: number) => {
    for (const wheel of wheels) wheel.rotation.x = (distance - wheel.position.x * yaw) / .192;
    const waiting = smoothstep(t, 8.1, 9) - smoothstep(t, 32, 32.55);
    const bow = smoothstep(t, 10.45, 10.9) - smoothstep(t, 10.9, 11.56);
    head.rotation.y = waiting * (-.56 + .18 * Math.sin(t * 1.25));
    head.rotation.x = -.16 + bow * .31 + .03 * Math.sin(t * 4);
    head.position.y = .811 + .011 * Math.sin(t * 7) - .035 * bow;
    eyes.scale.y = 1 - .81 * Math.max(bow, smoothstep(Math.cos(t * 2.09 - 1.2), .978, 1));
  };
}

function takeout(m: Models, cart: Group) {
  const bag = group(cart, 0, .528, -.402);
  m.box(bag, "#995230", 0, .024, 0, .884, .048, .609);
  const flaps = [-1, 1].map(side => {
    m.box(bag, "#d49351", side * .429, .375, 0, .032, .75, .599);
    m.box(bag, "#f0bb77", 0, .375, side * .292, .898, .75, .031);
    const flap = group(bag, side * .438, .75);
    m.box(flap, "#ffcc88", -side * .215, 0, 0, .43, .027, .61);
    m.ring(flap, "#86422a", -side * .374, .012, 0, .171, .027).rotation.y = pi / 2;
    return flap;
  });
  // The camera sees the back of the sack on approach, the gusset at the table.
  for (const print of [group(bag, 0, .345, -.313, pi), group(bag, -.449, .345, 0, -pi / 2)]) {
    m.ball(print, coral, 0, 0, 0, .192, .178, .014);
    m.ball(print, "#296a47", .063, .193, .006, .101, .041, .013).rotation.z = .47;
  }
  m.box(bag, milk, .285, .625, -.317, .186, .229, .012).rotation.z = .12;
  const lunch = group(cart, 0, .961, -.402);
  m.box(lunch, coral, 0, 0, 0, .737, .264, .472, .065);
  m.box(lunch, milk, 0, .139, 0, .752, .088, .491, .041);
  m.box(lunch, orange, 0, .027, 0, .142, .326, .506, .032);
  return (t: number) => {
    const open = smoothstep(t, 9, 9.83) - smoothstep(t, 11.62, 12.39);
    flaps[0].rotation.z = open * 1.88;
    flaps[1].rotation.z = -open * 1.88;
    const empty = smoothstep(t, 12.19, 12.93);
    bag.scale.set(1, 1 - .55 * empty, 1 - .35 * empty);
    lunch.visible = t < 11.72;
    const lift = smoothstep(t, 9.68, 10.61);
    const serve = smoothstep(t, 10.61, 11.72);
    lunch.position.set(.61 * serve, .961 + .842 * lift - .277 * serve + .198 * Math.sin(pi * serve), -.402 - 1.25 * serve);
    lunch.rotation.y = -.88 * serve;
    lunch.scale.setScalar(1 - smoothstep(t, 11.38, 11.72));
  };
}

export function delivery(m: Models, parent: Group) {
  const cart = group(parent);
  const drive = courier(m, cart);
  const unpack = takeout(m, cart);
  const heart = group(cart);
  for (const k of [-1, 1]) {
    m.ball(heart, "#f33b57", k * .116, 0, 0, .16, .245, .095).rotation.z = -k * .67;
  }
  let greeting = -10, time = -10;
  cart.traverse(o => { o.castShadow = o.receiveShadow = false; });
  cart.visible = false;
  function animate(seconds: number | null) {
    if (seconds == null || seconds <= 0 || seconds >= 40) {
      greeting = -10;
      cart.visible = false;
      return;
    }
    cart.visible = true;
    time = seconds;
    const u = time - greeting;
    const thanks = smoothstep(u, 0, .25) - smoothstep(u, 1.07, 1.61);
    heart.visible = thanks > 0;
    heart.position.set(0, 1.64 + .38 * u, .44);
    heart.scale.setScalar(thanks);
    // Retrace the centre aisle. Pivot only once clear of the two desk banks.
    const leaving = seconds > 32;
    const t = leaving ? (40 - seconds) * 9 / 8 : seconds;
    const straight = smoothstep(t, 0, 6.49);
    const turn = smoothstep(t, 6.41, 7.13);
    const park = smoothstep(t, 7.06, 8.58);
    const yaw = (leaving ? 0 : pi) * (1 - turn) + 1.793 * turn - .913 * smoothstep(t, 8.49, 9);
    cart.position.set(1.55 * park, .049 * smoothstep(straight, .944, .986), 8.7 - 12.5 * straight - .35 * park);
    cart.rotation.y = yaw;
    cart.scale.setScalar(smoothstep(t, 0, .69));
    // Reverse off the mat, then drive forwards to reception.
    const distance = 12.5 * (leaving ? 2 - straight : straight) + 1.589 * park;
    heart.rotation.y = .26 - yaw;
    cart.rotation.z = .136 * thanks * Math.sin(u * 13);
    drive(seconds, distance, yaw);
    unpack(seconds);
  }
  return {
    animate,
    hit: (ray: Raycaster) => cart.visible && ray.intersectObject(cart).some(h => h.object.visible && h.object.type === "Mesh" &&
      h.object.parent !== heart && (h.object as Mesh).geometry.type !== "PlaneGeometry"),
    thank() { greeting = time; },
  };
}
