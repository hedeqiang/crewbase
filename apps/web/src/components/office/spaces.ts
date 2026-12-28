import { Vector3, Group } from "three";
import { Models, group, milk, lightOak, oak, pi, ink, gold } from "./models";
import { plant, books, mug, lightStrip, slats } from "./room";
import { capsuleAt, pinboard, podcastX } from "./collaboration";
import { seats, wingOffset } from "./layout";
import { makeLunchTable } from "./lunchTable";

function chair(m: Models, room: Group, [x, , z, angle]: number[], fabric: string) {
  const g = group(room, x, 0, z, angle);
  m.shade(g, 0, 0, 2, 1.84);
  for (const k of [-1, 1]) for (const j of [-1, 1]) {
    m.tube(g, oak, k * .44, .326, j * .37, .056, .68, .043).rotation.z = .16 * k;
  }
  m.box(g, fabric, 0, .667, 0, 1.3, .226, 1.12, .11);
  m.box(g, fabric, 0, 1.12, -.48, 1.28, 1.04, .25, .122).rotation.x = -.16;
}

export function meeting(m: Models, room: Group) {
  const g = group(room, 0, 0, -6.2);
  m.box(g, "#71aaa6", 0, .024, .09, 9.93, .05, 5.31);
  const board = group(room, pinboard.x, pinboard.y, pinboard.z);
  m.box(board, oak, 0, 0, 0, 4.54, 4.69, .22);
  m.box(board, "#eee5cc", 0, 0, .12, 4.32, 4.46, .1);
  const ideas = m.art(board, "ideas", 0, 0, .18, 4.25, 4.36, (c, w, h) => {
    c.fillStyle = "#fff9ed";
    c.fillRect(0, 0, w, h);
    c.fillStyle = "#eadfc9";
    for (let x = 17; x < w; x += 21) for (let y = 13; y < h; y += 21) c.fillRect(x, y, 3, 3);
    // Three illustrated idea cards: a bulb, a rough wireframe and a flower.
    for (let i = 0; i < 3; i++) {
      c.save();
      c.translate(w / 2 + (i - 1) * 237, 207);
      c.lineCap = "round";
      c.lineWidth = 9;
      c.strokeStyle = "#46716b";
      c.beginPath();
      c.moveTo(-74, -126); c.lineTo(23, -126);
      c.moveTo(49, -126); c.lineTo(74, -126);
      c.stroke();
      c.save();
      c.rotate(i === 1 ? .065 : -.079);
      c.fillStyle = "#6d533b33"; c.fillRect(-82, -76, 178, 188);
      c.fillStyle = ["#ffd363", "#85d9ca", "#ffa996"][i];
      c.fillRect(-89, -87, 178, 188);
      c.fillStyle = "#fff5cabe"; c.fillRect(-35, -98, 70, 24);
      c.strokeStyle = "#43615a";
      c.lineWidth = 7;
      c.beginPath();
      if (!i) {
        c.arc(0, -8, 32, 0, Math.PI * 2);
        c.moveTo(-13, 38); c.lineTo(13, 38);
        for (let n = 0; n < 5; n++) {
          const a = n * Math.PI / 4;
          c.moveTo(44 * Math.cos(a), -8 - 44 * Math.sin(a));
          c.lineTo(56 * Math.cos(a), -8 - 56 * Math.sin(a));
        }
      } else if (i === 1) {
        c.rect(-58, -41, 116, 89); c.rect(-39, -4, 32, 32);
        c.moveTo(-58, -21); c.lineTo(58, -21);
        c.moveTo(12, -4); c.lineTo(39, -4);
        c.moveTo(12, 19); c.lineTo(32, 19);
      } else {
        c.arc(0, 6, 14, 0, Math.PI * 2);
        for (let n = 0; n < 6; n++) {
          c.rotate(Math.PI / 3);
          c.moveTo(0, -13); c.bezierCurveTo(39, -62, -39, -62, 0, -13);
        }
      }
      c.stroke();
      c.restore();
      for (const k of [-1, 1]) {
        c.save(); c.translate(53 * k, 197); c.rotate(k * .086);
        c.fillStyle = ["#ffd24b", "#97d5ba", "#f6a793", "#a8c4f3"][i + (k > 0 ? 1 : 0)];
        c.fillRect(-44, -45, 88, 91);
        c.fillStyle = "#4855798c";
        for (let line = 0; line < 3; line++) c.fillRect(-29, line * 16 - 22, line < 2 ? 56 : 32, 6);
        c.restore();
      }
      c.restore();
    }
    c.strokeStyle = "#438590";
    c.lineWidth = 8;
    c.beginPath(); c.moveTo(82, 667); c.lineTo(261, 547); c.lineTo(430, 614); c.lineTo(650, 491); c.stroke();
  });
  m.box(board, lightOak, 0, -2.108, .327, 4.43, .095, .438, .028);
  for (const [i, col] of ["#347eb8", "#da6253", "#256c53"].entries()) {
    m.tube(board, col, -.966 + i * .669, -2.002, .358, .054, .576).rotation.z = pi / 2;
  }
  for (const k of [-1, 1]) {
    const screen = group(g, k * 5.15, 0, -.95);
    m.box(screen, "#203f43", 0, 2.1, 0, .096, 4.21, 3.44);
    slats(m, group(screen, 0, 0, 0, -k * pi / 2), 3.47, 4.26, .156);
    m.box(screen, gold, 0, 4.26, 0, .32, .084, 3.52);
    plant(m, g, k * 4.57, 0, .76, .94, milk);
  }
  m.shade(g, 0, 0, 6.74, 4.3, .058);
  for (const k of [-1, 1]) m.tube(g, "#455b60", k * 1.24, .658, 0, .29, 1.21, .514);
  m.box(g, lightOak, 0, 1.24, 0, 4.42, .2, 1.94, .1);
  m.box(g, "#ffe0b7", 0, 1.331, 0, 4.47, .082, 1.99, .04);
  const top = group(g, 0, 1.374), stationery = new Group();
  for (const [index, seat] of seats.meet.entries()) {
    chair(m, room, seat, "#ec9e3f");
    const [x, , z, angle] = seat;
    const journal = group(group(stationery, x, 0, z - g.position.z, angle), 0, 0, index < 2 ? 1.246 : .943);
    m.box(journal, ["#da7266", "#44988f", "#7a89ce", "#e2a854"][index], 0, .019, 0, .647, .035, .749, .013);
    m.box(journal, milk, 0, .043, .02, .609, .028, .689, .011);
    for (let k = 0; k < 4; k++) {
      m.box(journal, "#96b2b4", -.019, .06, .187 - k * .12, k === 3 ? .241 : .422, .008, .019);
      m.tube(journal, ink, -.195 + k * .124, .061, .329, .024, .012);
    }
  }
  for (const k of [-1, 1]) {
    m.shade(stationery, k * 1.814, -.599, .634, .604, .002);
    mug(m, stationery, k * 1.814, 0, -.599, k > 0 ? "#39796e" : "#df6e44");
    m.box(stationery, k < 0 ? "#f9c864" : "#79cab9", k * .493, .018, .487, .313, .034, .288, .014).rotation.y = .18 * k;
  }
  m.shade(stationery, 0, 0, 1.074, 1.074, .002);
  m.tube(stationery, ink, 0, .056, 0, .315, .12);
  m.tube(stationery, "#576572", 0, .124, 0, .186, .023);
  return makeLunchTable(m, top, stationery, board, ideas);
}

export function studio(m: Models, room: Group, backdrop: Group) {
  const g = group(room, podcastX, 0, 0);
  m.box(g, "#454263", 0, .034, -.148, 7.21, .066, 5.68);
  for (const k of [-1, 1]) {
    m.box(g, "#ba8d7e", 0, .071, -.148 + k * 2.638, 6.82, .008, .034);
    m.box(g, "#ba8d7e", k * 3.395, .071, -.148, .034, .008, 5.29);
  }
  const panel = group(backdrop, podcastX, 0, -2.92);
  m.box(panel, ink, 0, 1.741, 0, 7.18, 3.49, .24, .111);
  for (let i = 0; i < 18; i++) {
    m.box(panel, ["#504968", "#383d5f", "#33364f"][i % 3], i * .389 - 3.31, 1.74, .165, .36, 3.41, .171, .081);
  }
  m.box(panel, "#231e36", 0, 2.694, .29, 3.33, .95, .148, .069);
  m.art(panel, "studio", 0, 2.69, .38, 3.22, .9, (c, w, h) => {
    c.fillStyle = "#746e89";
    c.font = "bold 105px Arial"; c.textAlign = "center"; c.textBaseline = "middle";
    c.fillText("STUDIO", w / 2, h * .54);
  });
  for (const k of [-1, 1]) {
    m.box(panel, "#d89868", k * 3.471, 1.743, .229, .103, 3.495, .129);
    const speaker = group(panel, 2.61 * k, 1.96, .56);
    m.box(speaker, ink, 0, 0, 0, .896, 1.42, .62, .077);
    for (const i of [-1, 1]) {
      const r = i === 1 ? .178 : .298;
      m.tube(speaker, i === 1 ? milk : "#ffc65b", 0, i * .316, .314, r, .042).rotation.x = pi / 2;
      m.ball(speaker, ink, 0, i * .316, .345, r * .54);
    }
  }
  m.shade(g, 0, .12, 6.85, 3.5, .073);
  for (const seat of seats.studio) chair(m, room, seat, "#ed7b64");
  m.box(g, "#d59b74", 0, 1.255, .44, 4.56, .186, 1.74, .09);
  m.box(g, "#35324c", 0, .816, 1, 3.542, .71, .118, .059);
  for (let j = -11; j <= 11; j++) {
    m.box(g, "#94634e", j * .14, .817, 1.087, .082, .619, .071);
  }
  m.box(g, "#edb48a", 0, 1.169, 1.187, 3.58, .037, .156);
  for (const k of [-1, 1]) {
    m.box(g, ink, 1.74 * k, .618, .44, .12, 1.212, 1.47);
    const mic = group(g, 1.54 * k, 1.36, .21);
    m.tube(mic, ink, 0, .038, 0, .212, .071);
    m.tube(mic, ink, 0, .212, 0, .034, .376);
    m.ball(mic, ink, 0, .401, 0, .079);
    const capsule = group(g, capsuleAt.x * k, capsuleAt.y, capsuleAt.z);
    capsule.rotation.x = capsuleAt.tilt;
    const start = new Vector3(1.54 * k, 1.761, .21);
    const end = new Vector3(0, -.17, 0).applyQuaternion(capsule.quaternion).add(capsule.position);
    const boom = m.tube(g, ink, 0, 0, 0, .032, start.distanceTo(end));
    boom.position.lerpVectors(start, end, .5);
    boom.quaternion.setFromUnitVectors(new Vector3(0, 1, 0), end.sub(start).normalize());
    m.box(capsule, "#171928", 0, 0, 0, .262, .515, .262, .119);
    m.tube(capsule, "#766982", 0, -.047, 0, .146, .065);
    for (let i = 0; i < 3; i++) m.ring(capsule, "#454659", 0, .021 + i * .039, 0, .133, .009).rotation.x = pi / 2;
    m.box(g, milk, k * .963, 1.37, .759, .466, .03, .631, .015).rotation.y = -.177 * k;
    for (let j = 0; j < 4; j++) m.box(g, "#879ba5", k * .966, 1.389, .564 + .113 * j, j === 3 ? .132 : .317, .009, .023);
    mug(m, g, k * 1.845, 1.349, .907, k > 0 ? gold : milk);
  }
  const mixer = group(g, 0, 1.384, .45);
  m.box(mixer, ink, 0, .082, 0, 1.1, .178, .79, .052);
  for (let i = 0; i < 6; i++) {
    m.box(mixer, "#919ba8", i * .15 - .38, .184, 0, .032, .02, .58);
    m.box(mixer, i % 2 ? milk : "#f36a65", i * .15 - .38, .212, .174 * Math.cos(i * 3), .115, .065, .093);
  }
  plant(m, g, -2.94, 0, 1.79, .95);
  const stand = group(g, 2.82, .071, 1.87, -.78);
  for (let i = 0; i < 3; i++) m.tube(group(stand, 0, 0, 0, 2.094 * i), ink, 0, .889, .294, .034, 1.91).rotation.x = -.312;
  m.box(stand, ink, 0, 1.935, 0, .839, .56, .418, .067);
  m.tube(stand, "#4f5968", 0, 1.93, -.32, .188, .36).rotation.x = pi / 2;
  m.ball(stand, "#543748", .264, 2.109, .206, .051);
}

export function garden(m: Models, room: Group, backdrop: Group) {
  const g = group(room, 10.53 + wingOffset, 0, -.17);
  for (let i = 0; i < 14; i++) {
    m.box(g, ["#ab6240", "#ae724c", "#be7f51"][i % 3], 0, .066, -2.985 + i * .441, 7.32, .151, .422, .017);
  }
  // A trellis and low glass-free railing keep the cutaway open to the camera.
  for (const z of [-2.91, 0, 2.91]) m.box(g, oak, 3.54, .92, z, .134, 1.74, .15);
  for (let i = 0; i < 5; i++) m.box(g, lightOak, 3.54, .39 + i * .312, 0, .15, .14, 5.96, .024);
  const screen = group(backdrop, 10.53 + wingOffset, 0, -.17);
  for (const x of [-3.52, 0, 3.52]) m.box(screen, oak, x, 2, -2.951, .175, 4, .175);
  for (let i = 0; i < 6; i++) m.box(screen, lightOak, 0, .34 + i * .386, -2.949, 7.28, .27, .125);
  m.box(screen, oak, 0, 4, -2.96, 7.41, .193, .271);
  for (let i = 0; i < 16; i++) {
    const x = i * .45 - 3.38;
    const y = 3.8 - .64 * Math.abs(Math.sin((i + .5) * pi / 8));
    m.box(screen, ink, x, y, -2.79, .496, .038, .038).rotation.z = -.425 * Math.cos((i % 8 + .5) * pi / 8);
    m.tube(screen, ink, x, y - .111, -2.79, .051, .22);
    m.ball(screen, "#fff6ca", x, y - .283, -2.79, .125, .166, .125);
  }
  for (const x of [-2.8, -1.55, .44, 2.6]) {
    plant(m, g, x, .15, -2, .74 + Math.cos(x * 8) * .325, "#d36d46");
  }
  plant(m, g, 2.72, .15, -.26, .89);
  plant(m, g, -2.97, .15, .72, .766, "#a65336");
  for (const [i, [x, , z]] of seats.garden.entries()) {
    const pot = group(room, x + .47, .147, z + 1.18);
    m.box(pot, "#b4613a", 0, .32, 0, 1.92, .644, .894, .084);
    m.box(pot, "#70351f", 0, .65, 0, 1.808, .04, .772);
    for (let j = 0; j < 9; j++) {
      const stem = group(pot, j * .19 - .77, .67, .217 * Math.sin(j * 2.4));
      stem.rotation.z = Math.cos(j * 3.8) * .35;
      stem.scale.setScalar(.7 + j % 4 * .113);
      m.tube(stem, "#32744c", 0, .242, 0, .03, .53);
      for (const side of [-1, 1]) m.ball(stem, "#69ad35", side * .104, .221, 0, .08, .18, .08).rotation.z = -side * .64;
      m.ball(stem, [gold, milk, "#ff5e60", "#fe884f"][(i + j) % 4], 0, .569, 0, .123, .164, .123);
    }
  }
  plant(m, g, 2.95, .15, 2.12, 1.12, "#ec9d52");
}

export function reception(m: Models, room: Group) {
  const g = group(room, 0, 0, 7.8);
  for (const k of [-1, 1]) {
    const shelf = group(g, k * 3.25, 0, 0);
    m.shade(shelf, 0, 0, 6.86, 2.2);
    m.box(shelf, oak, 0, .641, 0, 4.4, 1.22, .86, .044);
    for (let j = 0; j < 3; j++) {
      const x = (j - 1) * 1.433;
      m.box(shelf, "#4b3328", x, .721, .439, 1.32, .851, .043);
      if (j === 1) plant(m, shelf, x, .317, .625, .375, "#e9b578");
      else books(m, shelf, x - .372, .31, .622);
    }
    m.box(shelf, "#f5c795", 0, 1.268, .156, 4.52, .132, 1.353, .061);
    lightStrip(m, shelf, 0, 1.17, .843, 4.5);
    plant(m, shelf, k * 1.635, 1.336, 0, .56, "#377965");
    plant(m, shelf, -k * 1.734, 1.336, 0, .423, milk);
    books(m, shelf, -.4, 1.336, -.15);
  }
  // Cat tree, sisal posts, hideaway and a small wool ball.
  const cat = group(g, -5.84, 0, -2.193);
  m.tube(g, "#be7143", -6.75, .026, -.764, 1.52, .049).scale.z = 1.65;
  m.tube(g, "#ffcd86", -6.75, .052, -.764, 1.408, .028).scale.z = 1.55;
  m.shade(cat, 0, 0, 3.57, 2.62);
  m.box(cat, "#d69458", 0, .107, 0, 1.8, .2, 1.39, .088);
  m.box(cat, "#ffddae", -.29, .686, 0, 1.14, 1.024, 1.093, .109);
  m.ball(cat, "#69442d", -.29, .617, .545, .379, .388, .02);
  for (const k of [-1, 1]) {
    m.tube(cat, "#d7a269", k * .48, 1.051, 0, .146, k === 1 ? 1.79 : .75);
    m.tube(cat, "#ffd7a3", k * .48, 1.679 + k * .247, 0, .622, .163);
  }
  m.ball(cat, "#f36752", -.97, .231, .47, .223);
  plant(m, g, 6.182, 0, -.31, 1.024, "#567884");
}
