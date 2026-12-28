import type { Group } from "three";
import { seats, wingOffset, type Occupant, type View } from "./layout";
import { group, type Models } from "./models";

export type Cue = {
  speak: number;
  volume: number;
  listen: number;
  look: number;
  nod: number;
  note: number;
  raise: number;
  point: number;
};

const ramp = (n: number) => {
  const f = Math.max(0, Math.min(1, n));
  return f * f * (3 - 2 * f);
};

function pulse(t: number, start: number, end: number, edge: number) {
  return ramp((t - start) / edge) * ramp((end - t) / edge);
}

// A phrase has an introduction, a pause, a response and a handover. All of
// the facial movements, microphone lamps and meters use this same envelope.
function exchange(guests: Occupant[], time: number, cues: Map<string, Cue>) {
  const meeting = guests[0]?.zone === "meet";
  const cast = guests.filter(person => !person.agent && person.status === "idle");
  const length = meeting ? 7.46 : 5.85;
  const turn = Math.floor(time / length), t = time - turn * length;
  const host = cast.length < (meeting ? 2 : 1) ? undefined : cast[turn % cast.length];
  const partner = cast.length > 1 ? cast[(turn + 1) % cast.length] : undefined;
  const speak = pulse(t, .1, length * .84, .53) * (1 - .84 * pulse(t, 2.27, 2.91, .21));
  const phrase = speak * (.57 + .244 * Math.sin(t * 12) + .17 * Math.sin(t * 21.33 + .39));
  const point = meeting ? pulse(t, .4, 3.55, .58) : 0;
  const focus = host && seats[host.zone][host.seat];
  for (const p of guests) {
    const active = p === host;
    const reply = p === partner;
    const listen = focus && !active && !p.agent ? pulse(t, 0, length, .67) : 0;
    const [x, , z, heading] = seats[p.zone][p.seat];
    const angle = focus ? Math.atan2(focus[0] - x, focus[2] - z) - heading : 0;
    const look = Math.max(-.88, Math.min(.88, Math.atan2(Math.sin(angle), Math.cos(angle))));
    const nodAt = t - 2.29 - (reply ? 0 : .26 * p.seat);
    const nod = listen * pulse(nodAt, 0, 1.25, .26) * (.5 - .5 * Math.cos(nodAt * 9.73));
    const raise = reply ? pulse(t, length - 1.86, length, .47) : 0;
    const start = reply ? .63 : 2.73 + (p.seat + turn) % 3;
    const writing = host ? pulse(t, start, Math.min(start + 2.75, length - .32), .53)
      : pulse((time + p.seat * 2) % 8, 1.85, 5.91, .69);
    cues.set(p.id, {
      speak: active ? speak : 0, volume: active ? phrase : 0, listen, look, nod, raise,
      note: meeting && !active ? writing : 0, point: active ? point : 0,
    });
  }
  return { host, turn, point, phrase };
}

export const podcastX = -10.46 - wingOffset;
export const capsuleAt = { x: .59, y: 1.825, z: -.265, tilt: -.86 };
export const pinboard = { x: -2.91, y: 2.86, z: -8.85 };

export function collaboration(m: Models, parent: Group) {
  const panel = group(parent, podcastX, 2.69, -2.52);
  m.art(panel, "air-sign", 0, 0, 0, 3.18, .85, (c, w, h) => {
    c.fillStyle = "#231e36";
    c.fillRect(0, 0, w, h);
    c.fillStyle = "#ffbcab";
    c.shadowBlur = 26;
    c.shadowColor = "#ff094f";
    c.font = "bold 101px Arial";
    c.textAlign = "center";
    c.textBaseline = "middle";
    c.fillText("ON AIR", w / 2, h * .54);
  });
  const channels = [-1, 1].map(k => {
    const color = k < 0 ? "#64ffda" : "#ffad62";
    const bars = Array.from({ length: 5 }, (_, i) =>
      m.box(panel, color, k * (.969 + i * .126), 0, .02, .084, 1, .039));
    const lamp = group(parent, podcastX + capsuleAt.x * k, capsuleAt.y, capsuleAt.z);
    lamp.rotation.x = capsuleAt.tilt;
    m.tube(lamp, color, 0, -.048, 0, .153, .071);
    m.ball(lamp, color, 0, -.038, .149, .047);
    const fader = m.box(parent, color, podcastX + k * .305, 1.583, .779, .334, .026, .056, .011);
    return { bars, lamp, fader };
  });
  const rec = group(parent, podcastX + 2.82, 2.109, 1.87, -.78);
  m.ball(rec, "#ff4c49", .264, 0, .225, .06);
  const beam = group(parent, pinboard.x, pinboard.y, pinboard.z + .213);
  m.ring(beam, "#ea6139", 0, 0, 0, .154, .022);
  m.ball(beam, "#ff4726", 0, 0, .026, .056);
  const halo = m.ring(parent, "#86ffe8", 0, 1.503, -6.2, .228, .033);
  halo.rotation.x = Math.PI / 2;
  parent.traverse(o => { o.castShadow = false; });

  const cues = new Map<string, Cue>();
  return (time: number, people: readonly Occupant[], view: View): ReadonlyMap<string, Cue> => {
    cues.clear();
    const meeting = exchange(people.filter(p => p.zone === "meet"), time, cues);
    const podcast = exchange(people.filter(p => p.zone === "studio"), time, cues);
    // The acoustic wall retracts for the overview and clears the café entirely.
    panel.visible = !!podcast.host && view !== "coffee" && view !== "bar";
    panel.position.y = view === "studio" ? 2.69 : .73;
    rec.visible = !!podcast.host;
    channels.forEach(({ lamp, bars, fader }, i) => {
      const power = i === podcast.host?.seat ? podcast.phrase : 0;
      lamp.visible = fader.visible = power > .056;
      fader.scale.x = .28 + .94 * power;
      bars.forEach((bar, col) => {
        bar.scale.y = .045 + power * (.458 + .246 * Math.cos(col * 6.96 + time * 9));
      });
    });
    halo.visible = !!meeting.host && meeting.phrase > .045;
    halo.scale.setScalar(.88 + meeting.phrase * .42);
    beam.visible = !!meeting.host && meeting.point > .43;
    beam.position.x = pinboard.x + (meeting.turn % 3 - 1) * 1.313 + .109 * Math.cos(time * 4.62);
    beam.position.y = pinboard.y + 1.027 + .094 * Math.sin(time * 3.51);
    beam.scale.setScalar(meeting.point);
    return cues;
  };
}
