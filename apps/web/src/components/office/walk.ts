import { seats, type SeatHint } from "./layout.ts";

type Point = [number, number, number];
const cross = [-2.74, 4.52];
const edge = 7.91;

// A seat leads to a side aisle, then to one of the two clear cross aisles.
// Keep the path on the floor except at platform steps and when standing up.
function exit(place: SeatHint) {
  const { zone, seat } = place;
  const [x, y, z] = seats[zone][seat];
  const side = Math.sign(x);
  const points: Point[] = [[x, y, z]];
  let lane = z < 0 ? 0 : 1;
  let aisle = side * edge;
  switch (zone) {
    case "work": {
      lane = z < 1 ? 0 : 1;
      aisle = Math.abs(x) < 2 ? 0 : side * edge;
      const gap = x + (Math.abs(x) < 2 ? -side : side) * 1.04;
      points.push([gap, 0, z], [gap, 0, cross[lane]]);
      break;
    }
    case "meet":
      // Enter from the ends of the table. The middle stays clear for the
      // delivery cart, the office cat and their return journeys.
      aisle = seat > 1 ? side * 3.94 : x;
      if (seat > 1) points.push([side * 3.94, 0, z], [side * 3.94, 0, -4.28]);
      else points.push([x, 0, -4.28]);
      break;
    case "coffee":
      points.push([x + .4, .21, -4.14], [aisle, 0, -4.14]);
      break;
    case "rest":
      points.push([x, .21, -5.66], [10.1, .21, -4.11], [aisle, 0, -4.11]);
      break;
    case "studio":
      points.push([x, .07, -2.16], [aisle, 0, -2.16]);
      break;
    case "garden":
      points.push([x, .15, -.94], [aisle, 0, -.94]);
      break;
    case "gym":
      points.push([x, .12, 4.52]);
      break;
    case "play":
      points.push([x + .76, .06, z + .74], [aisle, 0, z + .74]);
      break;
  }
  points.push([aisle, 0, cross[lane]]);
  return { points, aisle, lane };
}

export function footpath(from: SeatHint, to: SeatHint) {
  const a = exit(from), b = exit(to);
  const path = [...a.points];
  if (a.lane !== b.lane) {
    const lane = to.zone === "meet" ? Math.sign(b.aisle) * edge : from.zone === "meet" ? Math.sign(a.aisle) * edge : b.aisle;
    path.push([lane, 0, cross[a.lane]], [lane, 0, cross[b.lane]]);
  }
  path.push(...b.points.reverse());
  return path.filter(([x, , z], i) => !i || Math.hypot(x - path[i - 1][0], z - path[i - 1][2]) > .02);
}

// Travel by distance so long corridors don't make the feet slide faster.
export function journey(from: SeatHint, to: SeatHint) {
  const points = footpath(from, to);
  const lengths = points.slice(1).map(([x, , z], i) => Math.hypot(x - points[i][0], z - points[i][2]));
  const total = lengths.reduce((n, v) => n + v, 0);
  const speed = 3.72;
  return {
    duration: total / speed,
    sample(seconds: number) {
      let d = Math.max(0, seconds * speed);
      for (let i = 0; i < lengths.length; i++) {
        const length = lengths[i];
        if (d >= length) { d -= length; continue; }
        const [x, y, z] = points[i], [nx, ny, nz] = points[i + 1];
        const u = d / length;
        return { x: x + u * (nx - x), y: y + u * (ny - y), z: z + u * (nz - z), angle: Math.atan2(nx - x, nz - z) };
      }
    },
  };
}
