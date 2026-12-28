import { Group, MathUtils, type Mesh, type MeshBasicMaterial } from "three";
import { group, ink, leaf, milk, pi, type Models } from "./models";
import { seats } from "./layout";
import { meal as schedule } from "./lunch";
import { biteTime, nigiriOffsets } from "./lunchAct";

const { smoothstep } = MathUtils;
const red = "#ee3821", yolk = "#ffb300";
const duration = schedule.clear - schedule.eat;

// The same ginger tabby as in the office, sneaking a taste of the noodles.
function lunchPoster(c: CanvasRenderingContext2D, w: number, h: number) {
  c.fillStyle = "#ffc653"; c.fillRect(0, 0, w, h);
  c.translate(w / 2, 309);
  c.lineJoin = c.lineCap = "round";
  const brown = "#6b3222", ginger = "#f5802b", cream = "#fff9e3";
  function path(color: string, d: string, line = 0) {
    const shape = new Path2D(d);
    if (line) {
      c.strokeStyle = color; c.lineWidth = line; c.stroke(shape);
    } else {
      c.fillStyle = color; c.fill(shape);
    }
  }
  function dot(color: string, x: number, y: number, rx: number, ry = rx) {
    c.fillStyle = color; c.beginPath(); c.ellipse(x, y, rx, ry, 0, 0, 2 * pi); c.fill();
  }
  for (let i = 0; i < 20; i++) {
    c.save(); c.rotate(i * pi / 10);
    path("#ffda72", "M0 0 L-64 -680 H64Z"); c.restore();
  }
  for (const [x, y, r] of [[-287, -187, 32], [251, -121, 25], [298, -182, 13], [-251, 54, 21], [282, 162, 36]]) {
    c.save(); c.translate(x, y); c.scale(r, r);
    path(cream, "M0 -1 Q0 0 1 0 Q0 0 0 1 Q0 0 -1 0 Q0 0 0 -1"); c.restore();
  }
  const head = "M-169 -37 Q-193 -234 -151 -216 L-73 -169 Q0 -184 73 -169 L151 -216 Q193 -234 169 -37 C210 117 -210 117 -169 -37Z";
  path(cream, head, 35); path(ginger, head);
  for (const k of [-1, 1]) {
    c.save(); c.scale(k, 1);
    path("#ed5449", "M105 -144 Q159 -194 153 -159 L146 -112Z");
    path("#b23e22", "M23 -166 L20 -122", 19);
    dot(cream, 45, 5, 78, 50);
    dot("#ff8851", 126, -15, 24, 13);
    path(brown, "M41 -51 Q65 -84 87 -51", 12);
    path(brown, "M0 -7 Q22 18 40 -3", 9);
    path(brown, "M163 -42 l51 -12 M166 -21 l47 4", 7);
    c.restore();
  }
  dot(brown, 0, -20, 14, 10);
  // Lacquered bowl, a soft-boiled egg and two spring onions.
  path(cream, "M-212 122 Q-174 275 0 275 Q174 275 212 122Z", 26);
  path("#d93c31", "M-212 122 Q-174 275 0 275 Q174 275 212 122Z");
  dot(cream, 0, 123, 221, 57);
  dot("#b74121", 0, 125, 193, 41);
  dot(cream, -114, 105, 39, 44); dot("#ffa229", -114, 111, 24);
  for (const x of [41, 92, 143]) dot(leaf, x, 112 + 18 * Math.sin(x), 19, 15);
  path(brown, "M27 64 L284 -53 M32 81 L306 10", 12);
  for (const x of [-18, 3, 24]) {
    path("#ffcf44", `M${x} 12 c-19 42 29 55 0 91 q-16 26 4 38`, 13);
  }
  dot(cream, 0, 218, 26, 19);
  for (const k of [-1, 1]) dot(cream, k * 26, 194, 9, 11);
  dot(cream, 0, 184, 9, 11);
  for (let i = -4; i < 4; i++) {
    c.fillStyle = i % 2 ? "#ee5e35" : cream;
    c.fillRect(i * 96, -309, 96, 32);
    dot(c.fillStyle, i * 96 + 48, -277, 48, 27);
  }
}

function noodles(m: Models, meal: Group) {
  m.tube(meal, "#dc501b", 0, .013, 0, .378, .035);
  for (let i = 0; i < 5; i++) {
    m.ring(meal, "#ffca44", .018 * Math.sin(i * 2), .047, 0, .073 + i * .055, .023).rotation.x = pi / 2;
  }
  // Curled shrimp with white bands, tails and chopped scallions.
  for (const side of [-1, 1]) {
    const shrimp = group(meal, side * .147, .099, side * -.063, side * .91);
    for (let i = 0; i < 8; i++) {
      const a = i * .55;
      m.ball(shrimp, i % 3 === 1 ? "#ffdfb2" : "#ff5820", .096 * Math.cos(a), 0, .096 * Math.sin(a), .065 - .004 * i);
    }
    m.ball(shrimp, red, .016, .038, -.106, .075, .031, .044).rotation.z = .6;
    for (let i = 0; i < 3; i++) {
      m.tube(meal, i % 2 ? leaf : "#81bb2f", (.19 - i * .063) * side, .078, side * (.16 + .049 * i), .03, .031);
    }
  }
}

function omelette(m: Models, meal: Group) {
  m.ball(meal, milk, 0, .068, .02, .298, .073, .194);
  m.ball(meal, "#ffba00", 0, .12, .02, .327, .139, .206);
  for (let i = 0; i < 23; i++) {
    const x = .02 * (i - 11), z = .093 * Math.sin(39 * x);
    const y = .12 + .139 * Math.sqrt(1 - (x / .327) ** 2 - (z / .206) ** 2);
    m.ball(meal, red, x, y, z + .02, .056, .024, .024).rotation.y = -Math.atan(3.627 * Math.cos(39 * x));
  }
  for (const k of [-1, 0, 1]) {
    m.ball(meal, k ? "#4c9a37" : "#94c843", -.106 + k * .078, .115, -.178, .088, .09, .08);
  }
  m.ball(meal, red, .129, .126, -.197, .088);
  m.ball(meal, leaf, .128, .213, -.193, .038, .013, .031);
}

function rice(m: Models, meal: Group) {
  m.ball(meal, milk, 0, .006, 0, .376, .071, .376);
  for (const k of [-1, 0, 1]) {
    m.box(meal, "#a5431c", -.202, .085, k * .116, .224, .095, .106, .039).rotation.y = -.25;
    m.ball(meal, k ? leaf : "#7bbb3a", .194, .072, k * .115, .134, .068, .082).rotation.y = k * -.46;
    m.ball(meal, milk, -.01 + k * .082, .104, .052, .116, .041, .152);
  }
  m.ball(meal, yolk, 0, .15, .076, .096, .068, .096);
  m.ball(meal, red, .036, .089, -.223, .079);
}

function sushi(m: Models, meal: Group, i: number) {
  m.box(meal, milk, 0, .059, 0, .249, .118, .196, .055);
  m.box(meal, i === 1 ? "#ed4244" : "#ff6528", 0, .132, 0, .293, .078, .208, .038);
  if (i === 1) {
    m.box(meal, "#203939", 0, .1, 0, .088, .179, .228, .022);
  } else {
    for (const k of [-1, 0, 1]) {
      m.box(meal, "#ffdeb7", k * .07, .172, 0, .019, .008, .159).rotation.y = -.38;
    }
  }
}

function placeSetting(m: Models, table: Group, index: number) {
  const [x, , z, angle] = seats.meet[index], distance = index < 2 ? 1.17 : .94;
  const place = group(table, x + Math.sin(angle) * distance, 0, z - seats.meet[0][2] + Math.cos(angle) * distance);
  const bowl = index === 0 || index === 3;
  const plate = new Group();
  m.shade(plate, 0, 0, 1.19, 1.19, .009, .41);
  if (index === 2) {
    m.box(plate, "#8f4825", 0, .043, 0, .834, .082, .662, .039);
    m.box(plate, "#233740", 0, .081, 0, .799, .034, .633, .016);
    m.ball(plate, "#80bc39", .318, .133, .241, .053, .058, .048);
  } else {
    const height = bowl ? .198 : .076;
    const glaze = index === 0 ? red : "#1a8c83";
    m.tube(plate, glaze, 0, height / 2, 0, .419, height, .268);
    m.tube(plate, bowl ? "#e8ceaf" : "#fff0db", 0, height, 0, .405, .014);
    m.ring(plate, bowl ? milk : glaze, 0, height, 0, .408, .018).rotation.x = pi / 2;
    if (bowl) {
      m.ring(plate, "#ffc564", 0, .148, 0, .378, .012).rotation.x = pi / 2;
      m.ring(plate, "#ffe8c8", 0, height + .003, 0, .34, .029).rotation.x = pi / 2;
    }
    // The paw stamped inside the crockery is revealed after the last bite.
    m.ball(plate, glaze, 0, height + .007, .046, .086, .004, .062);
    for (const k of [-1, 0, 1]) m.tube(plate, glaze, k * .078, height + .008, k ? -.044 : -.084, .029, .004);
  }
  m.batch(plate);
  place.add(plate);
  const portions = Array.from({ length: index === 2 ? 4 : 1 }, (_, i) => {
    const food = new Group();
    [noodles, omelette, sushi, rice][index](m, food, i);
    m.batch(food);
    place.add(food);
    food.position.y = bowl ? .202 : .084;
    if (index === 2) {
      food.position.set(nigiriOffsets[i][0], .098, nigiriOffsets[i][1]);
      food.rotation.y = -.169;
    }
    return food;
  });
  const steam = index === 2 ? [] : [-1, 1].map(k => {
    const puff = m.art(place, "meal-steam", k * .112, 0, -.031, 1, 1, c => {
      c.scale(1, .375);
      c.strokeStyle = "#ffffffbf"; c.lineWidth = 204; c.lineCap = "round";
      c.beginPath(); c.moveTo(300, 1850); c.bezierCurveTo(950, 1330, -240, 806, 512, 166); c.stroke();
    });
    puff.rotation.y = .19;
    return puff;
  });
  return (t: number, occupied: boolean) => {
    place.visible = occupied;
    if (!occupied) return;
    const serve = smoothstep(t, .18 + index * .09, .55 + index * .09) - smoothstep(t, duration - .81, duration - .31);
    place.scale.setScalar(serve + .095 * Math.sin(pi * serve));
    place.position.y = .135 * Math.sin(pi * serve);
    let bites = 0;
    for (let i = 0; i < 4; i++) {
      const at = biteTime(index, i);
      const bite = smoothstep(t, at, at + .32);
      if (index === 2) {
        portions[i].visible = bite < 1;
        portions[i].scale.setScalar(1 - bite);
      }
      bites += bite;
    }
    if (index !== 2) {
      const left = 1 - bites / 4;
      portions[0].visible = left > 0;
      portions[0].scale.set(Math.sqrt(left), left, Math.sqrt(left));
    }
    steam.forEach((puff, i) => {
      const rise = (t * .78 + i * .5 + index * .33) % 1;
      const s = Math.sin(pi * rise) * (1 - smoothstep(t, 7, 13));
      puff.visible = s > .02;
      puff.position.y = .365 + rise * .434;
      puff.scale.set(.132 * s, .294 * s, 1);
    });
  };
}

// A small basket of buns shared by the table. The front one has tabby markings.
function picnic(m: Models, table: Group) {
  const spread = new Group();
  m.box(spread, milk, 0, .004, 0, 1.116, .008, 1.99);
  for (const k of [-1, 1]) {
    m.box(spread, red, k * .508, .01, 0, .031, .006, 1.99);
    m.box(spread, red, k * .456, .01, 0, .013, .006, 1.99);
  }
  m.art(spread, "lunch-gingham", 0, -.177, 1.002, 1.116, .37, (c, w, h) => {
    c.fillStyle = milk; c.fillRect(0, 0, w, h);
    c.fillStyle = "#e533279c";
    for (let i = 0; i < 9; i += 2) c.fillRect(i * w / 9, 0, w / 9, h);
    for (let i = 0; i < 3; i += 2) c.fillRect(0, i * h / 3, w, h / 3);
  });
  const basket = group(spread, 0, .019, .299);
  m.shade(basket, 0, 0, 1.525, 1.41, .002, .36);
  m.tube(basket, "#df8a34", 0, .081, 0, .501, .162);
  m.tube(basket, "#ae5e28", 0, .165, 0, .487, .007);
  for (let i = -4; i <= 4; i++) {
    const x = i * .108;
    m.box(basket, "#edaa4d", x, .17, 0, .078, .009, 2 * Math.sqrt(.225 - x * x));
  }
  for (const y of [.051, .154]) m.ring(basket, "#ffca74", 0, y, 0, .504, .022).rotation.x = pi / 2;
  for (const [i, color] of [milk, "#ffb695", "#ffd35b"].entries()) {
    const bun = group(basket, (i - 1) * .219, .247, i === 1 ? .21 : -.126, .41 - i * .223);
    bun.rotation.x = -.328;
    m.ball(bun, color, 0, 0, 0, .203, .179, .18);
    for (const k of [-1, 1]) {
      m.tube(bun, color, k * .126, .138, 0, .008, .133, .076).rotation.z = -.26 * k;
      m.ball(bun, ink, k * .079, .011, .168, .016, .026, .014);
      m.ball(bun, "#fd714f", k * .117, -.027, .145, .024, .013, .012);
      if (i === 1) m.ball(bun, "#ce6224", k * .035, .131, .119, .016, .037, .02).rotation.x = -.597;
    }
    m.ball(bun, "#913126", 0, -.017, .18, .021, .014, .009);
  }
  m.batch(spread);
  table.add(spread);
  return spread;
}

function feast(m: Models, board: Group, ideas: Mesh) {
  const food = new Group();
  const poster = m.art(board, "lunch-cat", 0, 0, .183, 4.25, 4.36, lunchPoster);
  const paper = (poster.material as MeshBasicMaterial).map!;
  poster.renderOrder = 1;
  const spread = picnic(m, food);
  const places = seats.meet.map((_, seat) => placeSetting(m, food, seat));
  food.traverse(o => { o.castShadow = o.receiveShadow = false; });
  return {
    food, poster,
    animate(t: number, occupied: ReadonlySet<number>) {
      const reveal = smoothstep(t, 0, .47) - smoothstep(t, duration - .47, duration);
      // Unroll over the existing board, keeping the drawing at full size.
      ideas.visible = reveal < 1;
      paper.repeat.y = reveal;
      paper.offset.y = 1 - reveal;
      poster.scale.y = 4.36 * reveal;
      poster.position.y = 2.18 * (1 - reveal);
      spread.scale.setScalar(reveal);
      places.forEach((place, seat) => place(t, occupied.has(seat)));
    },
  };
}

export function makeLunchTable(m: Models, top: Group, stationery: Group, board: Group, ideas: Mesh) {
  // Mount after the room's static batch. Only build lunch props once a meal is served.
  m.batch(stationery);
  stationery.traverse(o => { o.castShadow = o.receiveShadow = false; });
  let meal: ReturnType<typeof feast> | undefined;
  return (seconds: number | null, occupiedSeats: ReadonlySet<number>) => {
    if (!stationery.parent) top.add(stationery);
    if (seconds === null || !occupiedSeats.size) {
      if (meal?.food.parent) {
        meal.food.removeFromParent();
        meal.poster.visible = false;
        ideas.visible = stationery.visible = true;
        stationery.scale.setScalar(1);
      }
      return;
    }
    meal ??= feast(m, board, ideas);
    if (!meal.food.parent) top.add(meal.food);
    meal.poster.visible = true;
    const reset = 1 - smoothstep(seconds, 0, .19) + smoothstep(seconds, duration - .31, duration);
    stationery.visible = reset > 0;
    stationery.scale.setScalar(reset);
    meal.animate(seconds, occupiedSeats);
  };
}
