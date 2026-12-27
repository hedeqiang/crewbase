import type { Group } from "three";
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

// A continuous city panorama, lit windows at dusk and blue haze in the distance.
function skyline(c: CanvasRenderingContext2D, width: number, h: number, night: boolean) {
  // Keep the building proportions consistent across wide and narrow glazing.
  c.save();
  c.scale(h / 770, h / 770);
  width *= 770 / h;
  h = 770;
  const sky = c.createLinearGradient(0, 0, 0, h);
  sky.addColorStop(0, night ? "#15204a" : "#81c6e1");
  sky.addColorStop(.62, night ? "#c27980" : "#fdf3df");
  c.fillStyle = sky;
  c.fillRect(0, 0, width, h);
  let seed = 191;
  const rand = () => (seed = seed * 16807 % 2147483647) / 2147483647;
  c.fillStyle = night ? "#ffeaad" : "#ffffff8a";
  for (let i = 0; i < 100; i++) c.fillRect(rand() * width, rand() * h * .52, night ? 3 : 38, 2);
  for (let layer = 0; layer < 3; layer++) {
    for (let x = -10; x < width;) {
      const w = 42 + Math.floor(rand() * 113);
      const y = h * (.22 + layer * .145 + rand() * .32);
      c.fillStyle = (night ? ["#665779", "#383862", "#202644"] : ["#ccdde0", "#aecdd9", "#7bacbe"])[layer];
      if (rand() > .6) {
        c.fillRect(x + w * .12, y - 21, w * .7, 24);
        c.fillRect(x + w * .48, y - 82, 4, 81);
      }
      c.fillRect(x, y, w, h);
      c.fillStyle = "#14325021";
      c.fillRect(x, y, w * .19, h);
      for (let col = 0; col < w * .76 - 14; col += 15) for (let row = y + 13; row < h; row += 20) {
        c.fillStyle = night ? (rand() > .59 ? "#ffcf83" : "#eabb8117") : "#ffffff63";
        c.fillRect(x + w * .22 + col, row, 8, 11);
      }
      x += w + 4;
    }
  }
  c.fillStyle = "#ffffff20";
  for (const x of [0, 840, 1550]) {
    c.beginPath();
    c.moveTo(x, 0); c.lineTo(x + 270, 0); c.lineTo(x - 260, h); c.lineTo(x - 530, h);
    c.fill();
  }
  c.restore();
}

function windows(m: Models, g: Group, w: number, panes: number) {
  const views = [false, true].map((night) => m.art(g, "sky" + w + night, 0, 2.63, .04, w, 5.25,
    (c, width, height) => skyline(c, width, height, night)));
  for (let i = 0; i <= panes; i++) {
    m.box(g, "#423a32", (i / panes - .5) * w, 2.67, .118, .086, 5.31, .15);
    m.box(g, gold, (i / panes - .5) * w + .035, 2.67, .196, .018, 5.31, .016);
  }
  for (const y of [.17, 4.42, 5.21]) m.box(g, ink, 0, y, .119, w + .07, .091, .17);
  m.box(g, oak, 0, .129, .144, w + .02, .25, .387);
  return (night: boolean) => {
    views[0].visible = !night;
    views[1].visible = night;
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
  const g = group(room, 0, 0, -6.9);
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
  for (const x of [-2.035, 2.035]) plant(m, g, x, .88, .64, .489, "#dad3ba");
}

// A continuous, low-contrast vein pattern between the travertine tile seams.
function stone(c: CanvasRenderingContext2D, w: number, h: number) {
  for (let i = 0; i < 26; i++) {
    const x = i * 373 % (w + h) - h;
    c.strokeStyle = i % 2 ? "#92704e0b" : "#ffffff13";
    c.lineWidth = 1 + i % 4;
    c.beginPath();
    for (let y = 0; y < h; y += 3) {
      const drift = Math.sin(y * .019 + i) * 13 + Math.sin(y * .056) * 5 + Math.sin(y * .416) * 2;
      c.lineTo(x + drift + (.91 + Math.cos(i) * .18) * y, y);
    }
    c.stroke();
  }
}

export function buildRoom(m: Models, room: Group) {
  m.shade(room, 0, .71, 34, 21, -1.04, .31);
  for (const x of [-7.8, 7.8]) m.shade(room, x, .31, 16.7, 20, -.988, .265);
  m.box(room, "#233836", -.1, -.583, -.1, 23.22, .64, 14.43, .18);
  m.box(room, gold, -.1, -.391, -.1, 23.23, .083, 14.43, .038);
  m.box(room, "#dfc9a8", -.1, -.165, -.1, 23.25, .289, 14.45, .069);
  for (let i = 0; i < 10; i++) for (let j = 0; j < 6; j++) {
    m.box(room, ["#ede1d1", "#eee3d5", "#ecdfcd", "#efe3d2"][(i + j * 11) % 4],
      (i - 4.5) * 2.28, -.047, (j - 2.5) * 14 / 6, 2.269, .094, 14 / 6 - .012);
  }
  m.art(room, "stone", 0, .003, 0, 22.8, 14, stone).rotation.x = -pi / 2;
  for (const k of [-1, 1]) {
    m.box(room, gold, k * 11.13, .007, 0, .036, .01, 13.49);
    m.box(room, gold, 0, .007, k * 6.74, 22.27, .01, .038);
  }
  for (const wall of [group(room, -.1, 0, -7.14), group(room, -11.54, 0, 0, pi / 2)]) {
    const w = wall.position.z ? 23.1 : 14.03;
    m.box(wall, ink, 0, 2.64, 0, w, 5.38, .28, .043);
    m.box(wall, oak, 0, 5.32, .039, w, .195, .43, .023);
    m.box(wall, gold, 0, 5.224, .221, w, .046, .093);
    lightStrip(m, wall, 0, 5.194, .277, w);
  }
  const skies = [windows(m, group(room, -11.4, 0, 0, pi / 2), 13.98, 6)];
  for (const k of [-1, 1]) {
    skies.push(windows(m, group(room, 4.76 * k, 0, -6.99), 3.18, 2));
    slats(m, group(room, 8.85 * k, 0, -6.974), 5.07, 5.23, .16);
    plant(m, room, 4.03 * k, 0, -5.829, 1.113, "#e0c29a");
  }
  for (let i = 0; i < 10; i++) m.shade(room, i * 2.26 - 10.1, -6.86, 5.38, 2.8, .013);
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
