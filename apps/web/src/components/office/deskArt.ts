import type { Group, MeshBasicMaterial } from "three";
import { type Occupant, needsAttention } from "./layout";
import { Models, group, ink, milk, pi } from "./models";
import { mug, plant } from "./room";

type Pen = CanvasRenderingContext2D;
const colors = ["#6de3c2", "#668fff", "#ffa75f", "#ef77a5", "#af96f6", "#ffdd71"];

function disc(c: Pen, x: number, y: number, r: number, color: string) {
  c.fillStyle = color;
  c.beginPath();
  c.arc(x, y, r, 0, pi * 2);
  c.fill();
}

function line(c: Pen, color: string, x: number, y: number, width: number, height: number) {
  c.fillStyle = color;
  c.fillRect(x, y, width, height);
}

// Abstract, locally drawn work surfaces. Never render a message or a real task.
function draw(c: Pen, kind: number, tick: number, occupant?: Occupant) {
  line(c, "#152539", 0, 0, 256, 150);
  line(c, "#314865", 0, 0, 256, 17);
  for (const [i, color] of ["#ff806f", "#ffcd61", "#77e4ac"].entries()) disc(c, 11 + i * 12, 9, 3.4, color);
  line(c, "#8897b1", 95, 7, 60, 4);
  if (kind === 0) {
    line(c, "#273b53", 0, 17, 52, 133);
    for (let n = 0; n <= 7; n++) {
      const row = (n + Math.floor(tick / 9)) % 9;
      const y = 27 + 15 * n, x = 65 + row % 3 * 11;
      line(c, "#8799bd", 10, y, 22 + row % 2 * 10, 5);
      line(c, colors[(row + 2) % 6], x, y, 29 + row * 5, 7);
      const len = n === 7 ? tick % 9 * 7 : 31 + row * 23 % 51;
      line(c, colors[row % 6], x + 35 + row * 5, y, len, 7);
    }
  } else if (kind === 1) {
    // Two tracks and a moving playhead on the editing desk.
    for (let n = 0; n < 37; n++) {
      for (const row of [0, 1]) {
        const h = 4 + 19 * Math.abs(Math.sin(n * .73 + row) * Math.cos(n * .28 + row));
        line(c, row ? "#fc9772" : "#68d9c1", 9 + n * 6.5, 66 + row * 52 - h, 4.5, h * 2);
      }
      if (!(n % 3)) line(c, "#8099c4", 10 + n * 6.5, 25, 2, 8);
    }
    line(c, milk, 14 + tick * 5 % 230, 30, 3, 112);
  } else if (kind === 2) {
    // A tiny sprite editor, with a cat that blinks every few seconds.
    line(c, "#30696a", 16, 26, 161, 113);
    for (const [j, row] of ["110000011", "121000121", "111111111", "111111111", "131111131", "114434411", "011444110"].entries()) {
      for (const [k, pixel] of [...row].entries()) {
        if (pixel === "0") continue;
        line(c, ["", "#f49b43", "#ffcec1", ink, "#ffecc6"][+pixel],
          34 + k * 14, 34 + j * 14, 14, pixel === "3" && tick % 19 === 6 ? 4 : 14);
      }
    }
    for (let j = 0; j < 6; j++) line(c, colors[j], 194 + j % 2 * 24, 32 + Math.floor(j / 2) * 25, 21, 21);
    line(c, "#758bac", 194, 119, 45, 6);
  } else if (kind === 3) {
    for (let y = 35; y < 135; y += 23) line(c, "#304565", 11, y, 235, 2);
    c.beginPath();
    for (let n = 0; n < 10; n++) {
      const x = 24 + 23 * n;
      const h = 19 + n * 6 + 15 * Math.sin(n * 1.84 + tick * .15);
      line(c, colors[n % 3 ? 0 : 1], x - 8, 138 - h, 16, h);
      c.lineTo(x, 113 - h);
    }
    c.strokeStyle = "#ffb555"; c.lineWidth = 5; c.stroke();
  } else if (kind === 4) {
    line(c, "#364069", 55, 17, 201, 133);
    for (let n = 0; n < 5; n++) line(c, colors[n], 11, 30 + n * 22, 31, 11);
    disc(c, 156, 82, 47, "#ff9366");
    c.beginPath();
    c.moveTo(55, 116); c.lineTo(102, 62); c.lineTo(176, 145);
    c.lineTo(208, 93); c.lineTo(256, 121); c.lineTo(256, 150); c.lineTo(55, 150);
    c.fillStyle = "#59b9b1"; c.fill();
    const x = 163 + Math.sin(tick * .14) * 23;
    line(c, milk, x, 75, 51, 5);
    line(c, milk, x - 35, 58, 24, 5);
  } else {
    for (const j of [0, 1, 2]) {
      const x = 9 + j * 82;
      line(c, "#2d415f", x, 25, 74, 116);
      line(c, colors[j], x, 25, 74, 11);
      for (let k = 0; k < 3 - j % 2; k++) {
        line(c, "#495b7a", x + 6, 44 + k * 32, 62, 26);
        disc(c, x + 16, 55 + k * 32, 6, colors[k + 2]);
        line(c, "#bdd2e1", x + 28, 53 + k * 32, 31, 5);
      }
    }
    disc(c, 235, 127, 6 + Math.sin(tick * .28) * 2, "#7dfadb");
  }
  if (occupant && needsAttention(occupant)) {
    disc(c, 211, 52, 32, milk);
    disc(c, 211, 52, 28, occupant.status === "failed" ? "#df4c2e" : "#ea9027");
    line(c, milk, 207, 33, 8, 21);
    disc(c, 211, 64, 5, milk);
  }
}

// When someone falls asleep the computer dreams of a cat under the moon.
function dream(c: Pen, tick: number) {
  line(c, "#172447", 0, 0, 256, 150);
  for (let i = 0; i < 17; i++) {
    const x = (i * 43 + tick * 2) % 256, y = 12 + i * 71 % 97;
    disc(c, x, y, 2.5 + Math.sin(tick * .48 + i), "#fff9bd");
  }
  disc(c, 198, 52, 33, "#ffda74");
  disc(c, 185, 43, 30, "#172447");
  for (let i = 0; i <= 8; i++) disc(c, i * 31, 157 + Math.sin(i) * 11, 42, "#455287");
  const y = 96 + 2 * Math.sin(tick * .51);
  disc(c, 77, y, 35, "#ec914a");
  for (const side of [-1, 1]) {
    c.fillStyle = "#ec914a";
    c.beginPath(); c.moveTo(77 + side * 33, y);
    c.lineTo(77 + side * 28, y - 49); c.lineTo(77, y - 19); c.fill();
    line(c, ink, 71 + side * 15, y - 2, 12, 5);
  }
  disc(c, 77, y + 11, 5, milk);
}

// Run the screens on their own slow refresh. Idle or empty desks cost no
// texture uploads after the first frame, and every map is owned by Models.
export function display(m: Models, panel: Group, seat: number) {
  const kind = [3, 2, 1, 4, 0, 5, 0, 3, 2, 4, 1, 5][seat];
  let pen: Pen;
  const front = m.art(panel, "desk-screen-" + seat, 0, 0, .065, 1.348, .795, c => {
    c.canvas.width = 256; c.canvas.height = 150;
    pen = c;
    draw(c, kind, seat);
  });
  const material = front.material as MeshBasicMaterial;
  let previous = -1;
  let status: Occupant["status"] | undefined;
  return (time: number, person?: Occupant, sleeping = false) => {
    const active = person && (!person.agent || person.status === "running");
    const tick = sleeping ? -2 - Math.floor(4 * time) : active ? Math.floor(4 * time + seat * .913) : seat;
    if (previous === tick && status === person?.status) return;
    status = person?.status;
    previous = tick;
    material.color.setScalar(person ? 1 : .71);
    if (sleeping) dream(pen, -tick);
    else draw(pen, kind, tick, person);
    material.map!.needsUpdate = true;
  };
}

export function decals(m: Models, panel: Group, seat: number) {
  // Large die-cut motifs are visible above the other row of monitors.
  const back = group(panel, 0, 0, -.064, pi);
  m.art(back, "desk-sticker-" + seat, 0, 0, 0, 1.373, .862, c => {
    c.canvas.width = 256; c.canvas.height = 160;
    const center = seat % 2 ? 190 : 65;
    c.save();
    c.translate(center, 52);
    c.rotate(seat % 2 ? .14 : -.17);
    disc(c, 0, 0, 40, milk);
    disc(c, 0, 0, 35, colors[seat]);
    if (seat === 0) {
      // A two-leaf sprout.
      line(c, "#24655a", -3, -4, 6, 28);
      for (const k of [-1, 1]) {
        c.fillStyle = k < 0 ? "#196b5e" : "#ffef9b";
        c.beginPath(); c.ellipse(k * 11, -8, 16, 8, -k * .76, 0, 2 * pi); c.fill();
      }
    } else if (seat === 1) {
      disc(c, 0, 0, 18, milk);
      c.beginPath(); c.ellipse(0, 0, 30, 7, -.58, 0, 2 * pi);
      c.strokeStyle = "#354d79"; c.lineWidth = 5; c.stroke();
      disc(c, -20, -18, 4, "#ffed8d");
    } else if (seat === 2) {
      disc(c, 0, 8, 14, "#724441");
      for (const x of [-18, -6, 6, 18]) disc(c, x, Math.abs(x) - 20, 6, "#724441");
    } else if (seat === 3) {
      // A postcard-sized pair of cherries.
      c.beginPath();
      c.moveTo(-14, 7); c.quadraticCurveTo(-10, 0, 1, -20);
      c.quadraticCurveTo(11, -8, 14, 6);
      c.strokeStyle = "#244331"; c.lineWidth = 5; c.stroke();
      disc(c, -13, 9, 12, "#bf263c"); disc(c, 13, 9, 12, "#961f38");
      for (const k of [-1, 1]) disc(c, k * 13 - 4, 5, 3, milk);
    } else if (seat === 4) {
      c.beginPath();
      for (let j = 0; j < 10; j++) {
        const r = j % 2 ? 13 : 29;
        c.lineTo(Math.sin(j * pi / 5) * r, -Math.cos(j * pi / 5) * r);
      }
      c.closePath(); c.fillStyle = "#ffde68"; c.fill();
      for (const x of [-6, 6]) disc(c, x, -4, 3, ink);
    } else {
      // Headphones around a smiling face.
      c.beginPath(); c.arc(0, 0, 21, pi, 2 * pi);
      c.strokeStyle = "#30425c"; c.lineWidth = 7; c.stroke();
      for (const k of [-1, 1]) {
        disc(c, k * 8, 1, 3.5, ink);
        disc(c, k * 21, 5, 8, "#30425c");
      }
      c.beginPath(); c.arc(0, 7, 8, .1 * pi, .9 * pi);
      c.lineWidth = 4; c.stroke();
    }
    c.restore();
    if (seat === 1 || seat === 4) {
      // A taped photo from a weekend hike.
      c.translate(255 - center, 13);
      c.rotate(seat === 1 ? .096 : -.081);
      line(c, milk, -43, 0, 86, 73);
      line(c, seat === 1 ? "#63a9d5" : "#f6915d", -37, 6, 74, 54);
      disc(c, 18, 21, 9, "#ffdf84");
      c.fillStyle = "#29586c"; c.beginPath(); c.moveTo(-37, 54);
      c.lineTo(-10, 20); c.lineTo(9, 46); c.lineTo(20, 35); c.lineTo(37, 60);
      c.lineTo(-37, 60); c.fill();
      line(c, "#f0cd85b8", -18, -6, 36, 15);
      return;
    }
    c.translate(255 - center, 14);
    c.rotate(seat % 2 ? -.068 : .091);
    line(c, seat % 2 ? "#ffe994" : "#ffc0ad", -32, 0, 64, 55);
    line(c, "#ffffffac", -14, -6, 28, 14);
    line(c, "#775c5d", -21, 19, 38, 5);
    line(c, "#775c5d", -21, 32, 26, 5);
  });
}

// Furnish the far side of the keyboard. The two inner front desks share
// a free landing spot for the cat, on opposite sides of the centre aisle.
export function personalItems(m: Models, desk: Group, seat: number) {
  if (seat === 8 || seat === 9) return;
  const g = group(desk, .79, 1.307, 1.078, pi - .14);
  if (seat === 0 || seat === 7) {
    m.tube(g, seat === 0 ? "#568dd7" : "#f1a44c", 0, .156, 0, .174, .311, .147);
    m.tube(g, ink, 0, .313, 0, .144, .012);
    for (const k of [-1, 0, 1]) {
      const pen = group(g, k * .061, .302, k * .021);
      pen.rotation.z = k * -.196;
      m.tube(pen, colors[k + 3], 0, .117, 0, .031, .391 + k * .104);
      m.tube(pen, milk, 0, .334 + k * .052, 0, .009, .059, .03);
    }
  } else if (seat === 1 || seat === 6) {
    m.tube(g, "#b87b4c", 0, .019, 0, .213, .038);
    mug(m, g, 0, .04, 0, seat === 1 ? "#d77869" : "#307c72");
  } else if (seat === 2 || seat === 5) {
    plant(m, g, 0, 0, 0, .332, seat === 2 ? milk : "#da9363");
  } else if (seat === 3 || seat === 10) {
    const book = group(g, -.026, 0, -.098, -.114);
    for (const k of [0, 1]) {
      const cover = k ? "#5e98a7" : "#ec9761";
      const notebook = group(book, 0, k * .088, 0, k * .27);
      m.box(notebook, cover, 0, .043, 0, .438, .086, .546, .022);
      m.box(notebook, milk, 0, .045, .011, .427, .053, .541, .012);
      m.box(notebook, ink, .157, .087, 0, .022, .01, .534);
    }
    m.box(book, "#ffa74c", -.071, .203, 0, .044, .044, .438, .015).rotation.y = .47;
  } else if (seat === 11) {
    // Round-eared desktop mascot.
    const fur = "#c08760";
    for (const k of [-1, 1]) m.ball(g, fur, k * .126, .39, -.038, .089);
    m.ball(g, fur, 0, .138, 0, .16, .135, .168);
    m.ball(g, fur, 0, .282, 0, .203, .173, .181);
    m.ball(g, milk, 0, .257, .157, .101, .072, .034);
    for (const k of [-1, 1]) m.ball(g, ink, k * .084, .303, .159, .028);
    m.ball(g, ink, 0, .263, .194, .029);
  } else {
    const lamp = group(g, -.031, 0, -.067, .55);
    m.tube(lamp, ink, 0, .025, 0, .187, .05);
    m.tube(lamp, "#eca749", -.042, .244, 0, .028, .428).rotation.z = .21;
    m.tube(lamp, "#eca749", .013, .533, 0, .024, .296).rotation.z = -.896;
    const dome = group(lamp, .173, .583, 0);
    dome.rotation.z = .463;
    m.tube(dome, "#ffae35", 0, 0, 0, .103, .25, .225);
    m.ball(dome, "#fff5b4", 0, -.12, 0, .164, .054, .164);
  }
}
