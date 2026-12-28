import type { Group } from "three";
import { Models, group, milk, lightOak, oak, pi, ink, gold } from "./models";
import { plant, mug, lightStrip, slats } from "./room";
import { benchX, deskPitch, seats, wingOffset, type Occupant } from "./layout";
import { decals, display, personalItems } from "./deskArt";
import { meeting, studio, garden, reception } from "./spaces";

function platform(m: Models, room: Group, x: number) {
  const deck = group(room, x, 0, -4.72);
  m.shade(deck, 0, 1.96, 8.59, 2.2, .015, .31);
  m.box(deck, "#633e2e", 0, .08, 0, 6.28, .18, 4.44, .075);
  m.box(deck, "#dfc5a3", 0, .182, 0, 6.3, .062, 4.47, .03);
  lightStrip(m, deck, 0, .125, 2.235, 6.12);
  m.box(deck, gold, 0, .219, 2.099, 6.18, .014, .042);
  return deck;
}

function cafe(m: Models, room: Group) {
  platform(m, room, -8.1);
  const g = group(room, -8.61, .208, -6.78);
  m.shade(g, 0, 1, 6, 2.2);
  slats(m, group(g, 0, 0, 1.19), 4.87, 1.21, .113);
  m.box(g, oak, 0, .607, .54, 4.83, 1.214, 1.14, .04);
  m.box(g, milk, 0, 1.29, .644, 5.04, .19, 1.57, .046);
  m.box(g, "#143b35", 0, 3.044, .018, 4.75, 3.3, .12);
  m.box(g, "#173f39", 0, 4.404, .167, 4.93, 1.01, .31);
  m.art(g, "cafe", 0, 4.4, .335, 3.15, .71, (c, w, h) => {
    c.fillStyle = "#ffe8b5";
    c.textAlign = "center";
    c.textBaseline = "middle";
    c.shadowColor = "#ffcd68";
    c.shadowBlur = 23;
    c.font = "600 113px Arial";
    c.fillText("C O F F E E", w / 2, h * .54);
  });
  for (const y of [3.81, 2.99]) {
    m.box(g, gold, 0, y, .278, 4.85, .083, .58);
    lightStrip(m, g, 0, y - .057, .577, 4.83);
  }
  for (let i = 0; i < 10; i++) {
    const bottle = group(g, -2.01 + .447 * i, 3.04, .282);
    const color = [milk, "#468375", "#bc7b4b", gold, "#d5ae79"][i % 5];
    m.tube(bottle, color, 0, .22, 0, .109, .44);
    m.tube(bottle, color, 0, .48, 0, .049, .12, .108);
    m.tube(bottle, gold, 0, .589, 0, .05, .11);
    m.tube(bottle, "#ffe5ba", 0, .245, 0, .111, .128);
  }
  // Espresso maker with lever, two bean hoppers and a stack of saucers.
  const machine = group(g, -.97, 1.39, .64);
  m.box(machine, ink, 0, .53, -.15, 1.49, 1.04, .56, .09);
  m.box(machine, ink, 0, .065, .1, 1.5, .13, .91, .045);
  m.box(machine, "#a7bec1", 0, .96, .1, 1.54, .44, .93, .07);
  for (const x of [-.38, .38]) {
    m.tube(machine, "#714531", x, 1.31, 0, .249, .28, .18);
    m.tube(machine, ink, x, 1.46, 0, .254, .07);
    m.ball(machine, ink, x, .96, .567, .108, .108, .034);
    m.tube(machine, ink, x, .68, .38, .13, .14);
    m.box(machine, ink, x + .16, .675, .48, .42, .06, .077, .026).rotation.y = -.38;
    if (x < 0) mug(m, machine, x, .13, .335, milk);
  }
  for (let i = 0; i < 3; i++) m.tube(g, milk, .96, 1.42 + i * .07, .79, .27, .065);
  mug(m, g, .96, 1.6, .79, gold);
  plant(m, g, 1.79, 1.39, .7, .63, "#cb9158");
  const island = group(room, -9.55, .214, -3.48);
  m.tube(island, ink, 0, .06, 0, .51, .1);
  m.tube(island, gold, 0, .63, 0, .092, 1.19);
  m.tube(island, gold, 0, 1.17, 0, .924, .11);
  m.tube(island, milk, 0, 1.249, 0, .924, .111);
  mug(m, island, -.34, 1.31, .09, ink);
  m.tube(island, milk, .24, 1.332, -.12, .29, .04);
  m.ring(island, lightOak, .24, 1.428, -.12, .147, .081).rotation.x = pi / 2;
  for (const i of [-1, 1]) {
    const pendant = group(island, i * .442, 0, -.32);
    m.tube(pendant, ink, 0, 4.272 + i * .095, 0, .022, 1.384 - i * .19);
    m.tube(pendant, gold, 0, 3.685 + i * .19, 0, .176, .607);
    m.ball(pendant, "#fff6ca", 0, 3.384 + i * .19, 0, .176);
  }
}

function lounge(m: Models, room: Group) {
  platform(m, room, 8.1);
  const g = group(room, 8.15, .204, -5.24);
  const cream = "#ffeacc";
  m.box(g, "#975423", .44, 3.439, -1.48, 4.12, 2.18, .083);
  m.box(g, gold, .44, 3.439, -1.419, 4.06, 2.11, .051);
  m.art(g, "painting", .44, 3.439, -1.39, 3.97, 2.027, (c, w, h) => {
    c.fillStyle = "#f3e1c0";
    c.fillRect(0, 0, w, h);
    c.fillStyle = "#de873c";
    c.beginPath();
    c.arc(509, 152, 90, 0, 2 * pi);
    c.fill();
    ["#c79b62", "#72a89c", "#2f716b", "#133d3d"].forEach((shade, i) => {
      c.fillStyle = shade;
      c.beginPath();
      c.moveTo(0, h);
      for (let x = 0; x <= w; x++) c.lineTo(x, 168 + i * 53 + Math.sin(i * 4 + x * .008) * 56 + Math.cos(x * .02 + i * 5) * 17);
      c.lineTo(w, h); c.fill();
    });
  });
  m.tube(g, "#995633", -.37, .032, 1.018, 2.584, .054).scale.z = 1.57;
  m.tube(g, "#bf8158", -.37, .065, 1.018, 2.483, .02).scale.z = 1.49;
  m.shade(g, 0, .2, 7.68, 3.52, .08, .46);
  m.box(g, oak, 0, .25, 0, 4.99, .39, 1.84, .138);
  m.box(g, cream, 0, .98, -.752, 5.16, 1.65, .57, .19);
  for (const i of [-1, 0, 1]) {
    m.box(g, cream, i * 1.507, .528, .12, 1.506, .405, 1.37, .125);
    m.box(g, "#fff3dc", i * 1.507, 1.19, -.495, 1.516, 1.16, .51, .19).rotation.x = -.14;
  }
  for (const i of [-1, 1]) m.box(g, cream, i * 2.394, .74, .04, .49, .99, 1.77, .17);
  m.box(g, "#1e7367", -1.624, 1.115, .01, .88, .88, .4, .18).rotation.z = .29;
  m.box(g, "#edae63", -1.106, .986, .18, .686, .686, .365, .16).rotation.z = -.21;
  const table = group(g, -.66, .08, 1.84);
  m.shade(table, 0, 0, 3.11, 1.973);
  m.tube(table, gold, 0, .296, 0, .55, .59, .694);
  m.tube(table, "#23413f", 0, .635, 0, 1.084, .151).scale.z = .701;
  for (let i = 0; i < 2; i++) m.box(table, i ? "#e7ac6e" : milk, -.3, .756 + i * .086, .03, .58, .085, .4, .018).rotation.y = -.19 + i * .32;
  mug(m, table, .4, .726, -.09, milk);
  const lamp = group(g, -2.804, 0, -.79);
  m.tube(lamp, ink, 0, .08, 0, .37, .11);
  m.tube(lamp, gold, 0, 1.64, 0, .041, 3.27);
  m.tube(lamp, "#ffe3ad", 0, 3.072, 0, .438, .931, .642);
  m.ball(lamp, "#ffffce", 0, 2.60, 0, .28, .168, .28);

}
function arcade(m: Models, room: Group) {
  const g = group(room, -7.59, 0, 3.72);
  m.tube(g, "#214d50", .041, .032, 0, 3.421, .063).scale.z = 2.306;
  const trim = m.ring(g, gold, .04, .068, 0, 3.22, .023);
  trim.rotation.x = pi / 2;
  trim.scale.y = .65;
  const machine = group(g, -1.801, .066, -.536, .819);
  m.shade(machine, 0, 0, 2.57, 2.62);
  m.box(machine, "#403455", 0, 1.26, 0, 1.54, 2.52, 1.12, .117);
  m.box(machine, "#2c2653", 0, 1.7, .53, 1.41, 1.22, .32, .08).rotation.x = -.13;
  m.box(machine, "#8166a1", 0, 2.48, .19, 1.7, .51, 1.49, .086);
  m.art(machine, "arcade", 0, 2.49, .94, 1.53, .38, (c, w, h) => {
    c.fillStyle = "#221751";
    c.fillRect(0, 0, w, h);
    c.font = "italic 900 152px Arial";
    c.textAlign = "center";
    c.textBaseline = "middle";
    c.fillStyle = "#ffbf32";
    c.fillText("ARCADE", w / 2, h * .55);
  });
  m.art(machine, "game", 0, 1.743, .701, 1.17, .9, (c, w, h) => {
    c.fillStyle = "#131939";
    c.fillRect(0, 0, w, h);
    c.fillStyle = "#ffd567";
    for (let i = 0; i < 32; i++) c.fillRect((i * 237) % w, (i * 139) % h, 11, 11);
    c.fillStyle = "#ff658a";
    ["01100110", "11111111", "11111111", "01111110", "00111100", "00011000"].forEach((line, y) => {
      for (let x = 0; x < 8; x++) if (line[x] === "1") c.fillRect(144 + x * 60, 117 + y * 60, 60, 60);
    });
  }).rotation.x = -.13;
  m.box(machine, "#c69458", 0, 1.09, .7, 1.61, .22, .79, .054);
  m.box(machine, gold, 0, .65, .59, .47, .24, .08, .03);
  m.tube(machine, ink, -.41, 1.32, .87, .035, .26);
  m.ball(machine, "#fe4353", -.41, 1.49, .87, .112);
  for (const x of [.19, .46]) m.tube(machine, x > .3 ? gold : "#ff5767", x, 1.23, .864, .102, .08);
  for (const [sx, , sz] of seats.play) {
    const x = sx + 2.9 + wingOffset, z = sz - 2.04;
    m.shade(room, x, z, 1.9, 1.9, .067);
    m.tube(room, gold, x, .179, z, .653, .221);
    m.tube(room, "#ce8854", x, .41, z, .747, .406);
    m.ball(room, "#ecad69", x, .565, z, .764, .176, .763);
  }
  plant(m, room, -10.29, 0, 5.82, 1.081, gold);
}

export function dumbbell(m: Models, g: Group, x: number, y: number, z: number, color: string) {
  m.tube(g, "#9aacc3", x, y, z, .054, .68).rotation.z = pi / 2;
  for (const k of [-1, 1]) {
    m.tube(g, color, x + k * .255, y, z, .174, .16).rotation.z = pi / 2;
    m.tube(g, ink, x + k * .34, y, z, .11, .06).rotation.z = pi / 2;
  }
}

function gym(m: Models, room: Group) {
  const g = group(room, 7.26, .072, 4.27);
  m.box(g, "#73492e", .459, -.042, -.493, 6.68, .079, 5.18, .037);
  for (let i = 0; i < 20; i++) m.box(g, ["#ad7a58", "#ae7954", "#a26f52"][i % 3], .46, .004, i * .258 - 2.92, 6.66, .043, .249);
  const track = group(g, 2.58, 0, -.498, -.109);
  m.shade(track, 0, 0, 2.86, 5.51, .031);
  m.box(track, ink, 0, .212, 0, 1.596, .333, 3.43, .117);
  m.box(track, "#526166", 0, .38, 0, 1.193, .071, 3.213, .031);
  for (const k of [-1, 1]) {
    m.box(track, "#b99a73", k * .68, 1.162, -1.08, .095, 1.96, .19, .035).rotation.x = -.18;
    m.box(track, ink, k * .68, 1.651, -.827, .113, .114, 1.323, .036);
  }
  m.box(track, ink, 0, 2.22, -1.202, 1.546, .827, .231, .099).rotation.x = -.42;
  m.box(track, "#3ecfa5", 0, 2.283, -1.091, .813, .064, .045).rotation.x = -.42;
  m.box(track, "#e5bd79", -.127, 2.114, -1.019, .539, .055, .042).rotation.x = -.42;
  m.box(g, "#498d85", -.63, .044, .05, 3.98, .077, 2.64, .037);
  for (const x of [-2.44, 1.18]) m.box(g, "#aad6bc", x, .086, .05, .059, .008, 2.48);
  for (let i = 0; i < 9; i++) m.box(g, "#aad6bc", -2.06 + i * .35, .085, 1.13, .18, .009, .049);
  const rack = group(g, -1.695, .032, -2.206, .169);
  for (const x of [-.89, .89]) {
    m.box(rack, ink, x, .65, 0, .1, 1.22, .12).rotation.x = -.22;
    m.box(rack, ink, x, .09, 0, .18, .18, 1.01, .052);
  }
  for (const i of [0, 1]) {
    m.box(rack, "#47536b", 0, .38 + i * .64, .24 - i * .2, 2.21, .092, .51);
    for (const x of [-.43, .43]) dumbbell(m, rack, x, .59 + i * .64, .24 - i * .2, i ? "#56677d" : "#f78753");
  }
  m.shade(g, .69, -2.108, 2.06, 2.06, .031);
  m.ball(g, "#596786", .69, .716, -2.108, .69);
  for (const y of [-.18, -.09, 0, .09, .18]) m.ring(g, "#7386a4", .69, .716 + y, -2.108, Math.sqrt(.69 ** 2 - y ** 2), .012).rotation.x = pi / 2;
  m.tube(g, gold, -2.448, .368, -.967, .159, .57);
  m.tube(g, ink, -2.448, .694, -.967, .138, .112);
  m.ring(g, ink, -2.448, .808, -.967, .079, .025);
}

function desks(m: Models, room: Group) {
  for (const side of [-1, 1]) {
    const table = group(room, side * benchX, 0, 1.05);
    const width = deskPitch * 3;
    m.shade(table, 0, 0, width + 2.6, 5.15, .017, .33);
    for (const x of [-1.41, -.5, .5, 1.41]) {
      m.box(table, oak, x * deskPitch, .59, 0, .16, 1.19, 2.46, .052);
      m.box(table, gold, x * deskPitch, .124, 0, .18, .092, 2.48);
      m.shade(table, x * deskPitch, 0, .95, 3.6, .026, .34);
    }
    m.box(table, oak, 0, 1.131, 0, width, .221, 2.69, .063);
    m.box(table, gold, 0, 1.2, 0, width, .044, 2.7);
    m.box(table, "#edba86", 0, 1.251, 0, width, .076, 2.7, .035);
  }
  const displays: ReturnType<typeof display>[] = [];
  const mats = ["#c6d9ea", "#eadad4", "#f2e1c1", "#cae0d7", "#d5e3ca", "#dcd8e3"];
  const keys = ["#5297be", "#da8464", "#e3a753", "#378877", "#80a770", "#927dba"];
  for (const [i, [x, , z, angle]] of seats.work.entries()) {
    const desk = group(room, x, 0, z, angle);
    const rear = angle === 0;
    const theme = (i + (rear ? 0 : 1)) % mats.length;
    m.box(desk, mats[theme], 0, 1.298, 1.311, 1.989, .018, 1.252, .009);
    m.box(desk, keys[theme], -.872, 1.309, .753, .164, .005, .051);
    const fabric = i % 4 < 2 ? "#344961" : "#296962";
    const chair = group(desk);
    m.shade(chair, 0, 0, 2, 2);
    for (let k = 0; k < 5; k++) {
      const foot = group(chair, 0, 0, 0, k * pi * .4);
      m.box(foot, ink, 0, .15, .29, .078, .068, .58);
      m.ball(foot, ink, 0, .086, .55, .085);
    }
    m.tube(chair, ink, 0, .38, 0, .073, .5);
    m.box(chair, fabric, 0, .63, 0, 1.13, .19, 1, .093);
    m.box(chair, fabric, 0, 1.048, -.45, 1.11, .97, .205, .099).rotation.x = -.12;
    m.box(chair, gold, 0, .932, -.575, .091, .59, .081, .024).rotation.x = -.12;
    for (const k of [-1, 1]) m.box(chair, ink, k * .55, .93, 0, .096, .113, .62, .044);
    chair.scale.y = 1.126;
    const pc = group(desk, 0, 1.307, rear ? 1.493 : 1.803, pi);
    m.box(pc, "#9ba9ba", 0, .032, 0, .68, .064, .39, .031);
    m.box(pc, "#91a3b3", 0, .223, -.055, .14, .42, .095);
    const panel = group(pc, 0, .666, 0);
    panel.rotation.x = -.081;
    m.box(panel, rear ? "#526481" : ink, 0, 0, 0, 1.455, .938, .122, .06);
    displays.push(display(m, panel, i));
    if (rear) decals(m, panel, i);
    m.box(desk, "#627586", 0, 1.338, .93, .904, .06, .327, .025);
    for (let k = -4; k <= 4; k++) for (const j of [-1, 0, 1]) {
      const color = (k === 4 && j === 1) || (k === -4 && j < 1) ? keys[theme] : milk;
      m.box(desk, color, k * .096, 1.373, .93 + j * .095, .079, .029, .078);
    }
    const mouse = i === 8 ? .697 : -.697;
    m.ball(desk, milk, mouse, 1.36, .95, .105, .074, .132);
    m.ball(desk, keys[theme], mouse, 1.431, .986, .019, .015, .042);
    personalItems(m, desk, i);
  }
  return (time: number, occupants: ReadonlyMap<number, Occupant>, sleeping?: ReadonlySet<number>) => {
    displays.forEach((update, seat) => update(time, occupants.get(seat), sleeping?.has(seat)));
  };
}

export function furnish(m: Models, room: Group) {
  cafe(m, group(room, -2.9 - wingOffset, 0, -2.04));
  lounge(m, group(room, 2.9 + wingOffset, 0, -2.04));
  arcade(m, group(room, -2.9 - wingOffset, 0, 2.04));
  gym(m, group(room, 2.9 + wingOffset, 0, 2.04));
  const screens = desks(m, room);
  const lunchTable = meeting(m, room);
  // Independent partitions can be cut away when looking into the rooms behind.
  const acoustic = group(room), trellis = group(room);
  studio(m, room, acoustic);
  garden(m, room, trellis);
  acoustic.removeFromParent();
  trellis.removeFromParent();
  m.batch(acoustic);
  m.batch(trellis);
  reception(m, room);
  return { acoustic, trellis, screens, lunchTable };
}
