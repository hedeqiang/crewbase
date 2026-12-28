import type { Group } from "three";
import type { Light } from "./life";
import { wingOffset } from "./layout";
import { Models, group, milk, oak, pi, ink, gold, leaf } from "./models";

export function plant(m: Models, room: Group, x: number, y: number, z: number, size: number, pot = milk) {
  const g = group(room, x, y, z);
  g.scale.setScalar(size);
  m.shade(g, 0, 0, 1.5, 1.45, .015, .45);
  m.tube(g, pot, 0, .3, 0, .41, .59, .32);
  m.tube(g, pot, 0, .56, 0, .43, .12);
  m.tube(g, "#654138", 0, .625, 0, .36, .01);
  for (let i = 0; i < 11; i++) {
    const stem = group(g, 0, .57, 0, i * 2.4);
    const length = 1.52 - i * .064;
    stem.rotation.order = "YXZ";
    stem.rotation.x = .04 + i * .103;
    m.tube(stem, leaf, 0, length * .29, 0, .022, length * .56);
    m.ball(stem, ["#287957", "#7cc254", "#3faa67", "#5ab943"][i % 4], 0, length * .72, 0, .204, length * .36, .083).rotation.x = .21;
  }
}

export function mug(m: Models, g: Group, x: number, y: number, z: number, color: string) {
  m.tube(g, color, x, y + .14, z, .155, .28, .135);
  m.tube(g, "#673828", x, y + .282, z, .125, .01);
  m.ring(g, color, x + .16, y + .14, z, .078, .028);
}

// The same shore through the three windows. Only the light changes with the hour.
function lakeside(c: CanvasRenderingContext2D, width: number, height: number, frame: number, light: Light) {
  c.save();
  c.scale(height / 770, height / 770);
  width *= 770 / height;
  const night = light === "night", dusk = light === "sunset";
  const colors = night ? ["#101e46", "#737fa8", "#536389", "#324563", "#233650", "#182e43", "#10293c"]
    : dusk ? ["#988cb8", "#ffe5a8", "#e0a491", "#996c82", "#634e68", "#80546a", "#553e54"]
    : ["#79c6e6", "#fff9da", "#a0c5c8", "#6b9fa0", "#458281", "#709f6a", "#386c5c"];
  let seed = 523 + frame * 101;
  const rand = () => (seed = seed * 16807 % 2147483647) / 2147483647;
  const sky = c.createLinearGradient(0, 0, 0, 770);
  sky.addColorStop(0, colors[0]);
  sky.addColorStop(.55, colors[1]);
  sky.addColorStop(.58, colors[2]);
  sky.addColorStop(1, colors[3]);
  c.fillStyle = sky;
  c.fillRect(0, 0, width, 770);
  const disc = (x: number, y: number, r: number) => {
    c.beginPath();
    c.arc(x, y, r, 0, pi * 2);
    c.fill();
  };
  c.fillStyle = "#fffde39e";
  for (let i = 0; i < 58; i++) {
    const x = width * rand(), y = 338 * rand();
    if (night) disc(x, y, 1 + i % 3);
    else if (i % 4 === 0) c.fillRect(x, y, 69 + i, i % 9 + 2);
  }
  if (frame === 1) {
    c.fillStyle = night ? "#fffad8" : "#fff8d2";
    c.shadowBlur = 50;
    c.shadowColor = "#fff3b5";
    disc(width * .62, dusk ? 293 : 186, night ? 44 : 53);
    c.shadowBlur = 0;
  }
  for (let j = 0; j < 3; j++) {
    c.fillStyle = colors[2 + j];
    c.beginPath();
    c.moveTo(0, 449);
    for (let x = 0; x <= width + 9; x += 9) {
      const t = x / 83 + frame + j * 2;
      c.lineTo(x, 312 + j * 51 + (56 - j * 21) * (Math.sin(t * .57) + .5 * Math.sin(t * 1.6)) - rand() * (j ? 13 : 4));
    }
    c.lineTo(width, 449); c.fill();
  }
  c.fillStyle = night ? "#ffd3a8b8" : "#fffbdd9c";
  for (let i = 0; i < width / 5; i++) c.fillRect(width * rand(), 451 + rand() * 254, 4 + rand() * 42, rand() * 4);
  for (let j = 0; j < 2; j++) {
    c.fillStyle = colors[5 + j];
    for (let x = 0; x < width + 60; x += 39) {
      const y = 652 + j * 84 + 46 * Math.sin(x * .009 + frame * 1.8 + j);
      disc(x, y, 44 + rand() * 55);
      c.fillRect(x - 36, y, 74, 770 - y);
    }
  }
  c.fillStyle = "#ffffff1e";
  for (let x = 248; x < width + 530; x += 811) {
    c.beginPath();
    c.moveTo(x, 0); c.lineTo(x + 201, 0); c.lineTo(x - 326, 770); c.lineTo(x - 527, 770);
    c.fill();
  }
  c.restore();
}

function windows(m: Models, g: Group, w: number, panes: number, frame = 0) {
  const views = (["day", "sunset", "night"] as const).map(light => ({
    light, sky: m.art(g, "sky" + frame + light, 0, 2.63, .04, w, 5.25,
      (c, width, height) => lakeside(c, width, height, frame, light)),
  }));
  for (let i = 0; i <= panes; i++) {
    m.box(g, "#423a32", (i / panes - .5) * w, 2.67, .118, .086, 5.31, .15);
    m.box(g, gold, (i / panes - .5) * w + .035, 2.67, .196, .018, 5.31, .016);
  }
  for (const y of [.17, 4.42, 5.21]) m.box(g, ink, 0, y, .119, w + .07, .091, .17);
  m.box(g, oak, 0, .129, .144, w + .02, .25, .387);
  return (current: Light) => {
    for (const { sky, light } of views) sky.visible = light === current;
  };
}

export function lightStrip(m: Models, parent: Group, x: number, y: number, z: number, width: number) {
  m.art(parent, "strip", x, y, z, width, width * .041, (c, w, h) => {
    const glow = c.createLinearGradient(0, 0, 0, h);
    glow.addColorStop(0, "#ffad3b00");
    glow.addColorStop(.42, "#ffb64088");
    glow.addColorStop(.46, "#fff6b9");
    glow.addColorStop(.54, "#fff6b9");
    glow.addColorStop(.58, "#ffb64088");
    glow.addColorStop(1, "#ffad3b00");
    c.fillStyle = glow;
    c.fillRect(0, 0, w, h);
  });
}

export function slats(m: Models, g: Group, w: number, h: number, pitch: number) {
  m.box(g, "#583524", 0, h / 2, 0, w, h, .13);
  const count = Math.round(w / pitch);
  for (let i = 0; i < count; i++) m.box(g, ["#925b39", "#a2613c", "#935437"][i % 3], (i + .5 - count / 2) * w / count, h / 2, .08, pitch * .72, h, .096);
}

function sign(m: Models, room: Group) {
  const g = group(room, 2.26, 0, -8.94);
  m.box(g, "#164d46", 0, 2.62, .07, 5.64, 5.25, .27);
  for (const k of [-1, 1]) {
    m.box(g, gold, k * 2.72, 2.62, .234, .052, 5.25, .08);
    slats(m, group(g, k * 3.03, 0, .175), .47, 5.25, .12);
  }
  // Slim brass reveals around the backlit logo.
  for (const k of [-1, 1]) {
    m.box(g, gold, 0, 2.89 + 2.025 * k, .213, 4.98, .029, .018);
    m.box(g, gold, k * 2.48, 2.89, .213, .029, 4.05, .018);
  }
  m.art(g, "brand", 0, 2.64, .235, 4.87, 2.91, (c, w) => {

    c.shadowColor = "#ffe6a4a3";
    c.shadowBlur = 13;
    c.fillStyle = "#ffe2aa";
    c.font = 'bold 132px "Helvetica Neue", Arial, sans-serif';
    c.textBaseline = "middle";
    c.textAlign = "center";
    c.fillText("Crewbase", w / 2, 286);
    c.font = '500 24px Arial';
    c.fillText("A G E N T    S T U D I O", w / 2, 394);
  });
  m.box(g, gold, 0, 3.52, .294, 1.16, 1.16, .19, .09);
  for (const x of [-.187, .187]) {
    m.ball(g, milk, x, 3.55, .4, .189, .189, .079);
    m.ball(g, ink, x + .04, 3.51, .464, .101, .101, .048);
  }
  m.box(g, ink, 0, 3.22, .399, .39, .069, .046, .02);
  m.box(g, "#183e3e", 0, .427, .54, 5.65, .82, 1.08, .049);
  lightStrip(m, g, 0, .17, 1.09, 5.53);
  m.box(g, gold, 0, .85, .54, 5.68, .047, 1.1);
  plant(m, g, 2.035, .88, .64, .489, "#dad3ba");
}

// Stagger the joints so the grain runs the length of each oak plank.
function parquet(c: CanvasRenderingContext2D, w: number, h: number) {
  const step = h / 40, plank = w / 7;
  let seed = 187;
  const rand = () => (seed = seed * 16807 % 2147483647) / 2147483647;
  c.fillStyle = "#b88861";
  c.fillRect(0, 0, w, h);
  for (let row = 0; row < 40; row++) {
    for (let j = -1; j < 7; j++) {
      const x = (j + row % 3 * .333) * plank, y = row * step;
      c.fillStyle = ["#efcfac", "#eccaa8", "#f2d8b7", "#eed0af", "#eed5b4"][Math.floor(rand() * 5)];
      c.fillRect(x, y, plank - 1, step - 1);
      for (let n = 0; n < 27; n++) {
        c.strokeStyle = n % 2 ? "#92572b13" : "#fffdf428";
        c.beginPath();
        const yy = y + rand() * step;
        c.moveTo(x, yy);
        c.bezierCurveTo(x + rand() * plank, yy + rand() * 5, x + plank * .6, yy - rand() * 9, x + plank, yy);
        c.stroke();
      }
    }
  }
}

export function buildRoom(m: Models, room: Group) {
  m.shade(room, 0, .71, 45, 29, -1.06, .34);
  for (const x of [-9.2, 9.2]) m.shade(room, x, .35, 22, 28, -.988, .39);
  m.box(room, "#243e45", -.1, -.581, -.1, 29.08 + wingOffset * 2, .67, 18.54, .19);
  m.box(room, "#c6955a", -.1, -.49, -.1, 29.1 + wingOffset * 2, .107, 18.56, .046);
  m.box(room, "#edcba3", -.1, -.146, -.1, 29.11 + wingOffset * 2, .29, 18.55, .067);
  m.box(room, "#eed1b5", 0, -.047, 0, 28.63 + wingOffset * 2, .094, 18.1);
  const floor = m.art(room, "stone", 0, .002, 0, 28.63 + wingOffset * 2, 18.1, parquet);
  floor.rotation.x = -pi / 2;
  // Use the wood as a lit floor so that sunlight and moving actors cast shadows onto it.
  m.surface(floor);
  for (const wall of [group(room, -.1, 0, -9.18), group(room, -14.44 - wingOffset, 0, 0, pi / 2)]) {
    const w = wall.position.z ? 28.9 + wingOffset * 2 : 18.26;
    m.box(wall, "#39484d", 0, 2.64, 0, w, 5.38, .28, .043);
    m.box(wall, "#705041", 0, 5.32, .039, w, .195, .43, .023);
    m.box(wall, gold, 0, 5.224, .221, w, .046, .093);
    lightStrip(m, wall, 0, 5.194, .277, w);
  }
  const skies = [windows(m, group(room, -14.3 - wingOffset, 0, 0, pi / 2), 18.1, 8)];
  for (const k of [-1, 1]) {
    skies.push(windows(m, group(room, (7.06 + wingOffset / 2) * k, 0, -9.03), 4.37 + wingOffset, 4, k));
    slats(m, group(room, (11.75 + wingOffset) * k, 0, -9.014), 5.07, 5.23, .16);
    plant(m, room, (6.93 + wingOffset) * k, 0, -7.87, 1.22, "#e0c29a");
  }
  for (let i = 0; i < 15; i++) m.shade(room, i * 2.16 - 15.12, -8.9, 5.38, 2.8, .013);
  sign(m, room);
  return skies;
}
export function books(m: Models, g: Group, x: number, y: number, z: number) {
  for (const [i, color] of ["#f97758", milk, "#71afbb", "#44629f", gold].entries()) {
    const h = [.55, .61, .5, .49, .6][i];
    m.box(g, color, x + i * .155, y + h / 2, z, .15, h, .39, .014);
    m.box(g, milk, x + i * .155, y + h - .13, z + .196, .102, .028, .012);
  }
}
