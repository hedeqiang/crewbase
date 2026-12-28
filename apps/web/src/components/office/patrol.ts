// The right bench has a continuous loop with clearance for the bumper.
// Round the four turns, so the passenger and side brushes don't pivot in place.
const front = 4.62, back = -2.74, right = 8.22, radius = .85;
export const dock = { x: 3.35, z: front };
export const pickup = { x: dock.x - 1.39, z: front };
const quarter = Math.PI * radius / 2;
const width = right - 2 * radius, depth = front - back - 2 * radius;
const length = 2 * (width + depth) + 4 * quarter;
const lapTime = 13.4;

export function circuit(seconds: number) {
  const progress = Math.max(0, Math.min(1, seconds / lapTime));
  // Accelerate and brake at the dock.
  let d = (length * (progress - Math.sin(progress * Math.PI * 2) / (Math.PI * 2) * .54) + dock.x - radius) % length;
  for (let i = 0; i < 4; i++) {
    const line = i % 2 ? depth : width;
    const angle = (i + 1) * Math.PI / 2;
    const x = i < 2 ? right - radius : radius;
    const z = i === 0 || i === 3 ? front - radius : back + radius;
    if (d < line) return {
      x: x - radius * Math.cos(angle) + (d - line) * Math.sin(angle),
      z: z + radius * Math.sin(angle) + (d - line) * Math.cos(angle), angle,
    };
    d -= line;
    if (d < quarter) {
      const a = angle + d / radius;
      return { x: x - radius * Math.cos(a), z: z + radius * Math.sin(a), angle: a };
    }
    d -= quarter;
  }
  return { ...dock, angle: Math.PI / 2 };
}

type Passenger = { x: number; y: number; z: number; angle: number; flight: number };

export function patrol(p: Passenger) {
  const pose = circuit(0);
  const hop = .52;
  let phase: "ready" | "waiting" | "boarding" | "riding" | "landing" | "empty" = "ready";
  let elapsed = 0;
  function cancel(immediate: boolean) {
    if (phase === "ready") return;
    if (phase !== "waiting" && phase !== "empty") p.flight = p.y = 0;
    phase = !immediate && (phase === "riding" || phase === "empty") ? "empty" : "ready";
    if (phase === "ready") Object.assign(pose, circuit(0));
  }
  function advance(dt: number, walking: boolean) {
    if (phase === "ready") return;
    if (phase === "waiting") {
      if (walking) return;
      phase = "boarding";
      elapsed = 0;
    }
    elapsed += dt;
    if (phase === "boarding" || phase === "landing") {
      const up = phase === "boarding";
      const u = Math.min(1, elapsed / hop);
      const f = up ? u : 1 - u;
      p.x = pickup.x + (dock.x - pickup.x) * f;
      p.z = dock.z;
      p.y = .43 * f + 2.48 * f * (1 - f);
      p.flight = Math.sin(Math.PI * u) * (up ? 1 : -1);
      p.angle = up ? 1.5 - .43 * f : -1.25;
      if (u < 1) return;
      p.flight = elapsed = 0;
      phase = up ? "riding" : "ready";
      return;
    }
    Object.assign(pose, circuit(elapsed));
    if (phase === "riding") {
      p.x = pose.x;
      p.z = pose.z;
      const turn = Math.max(0, Math.min(1, (elapsed - lapTime + 1.3) / 1.3));
      p.angle = pose.angle - .51 + .14 * Math.sin(2 * elapsed) - 2.38 * turn * turn * (3 - 2 * turn);
    }
    if (elapsed >= lapTime) {
      elapsed = 0;
      phase = phase === "empty" ? "ready" : "landing";
    }
  }
  return {
    pose, cancel, advance,
    ready: () => phase === "ready",
    busy: () => phase !== "ready" && phase !== "empty",
    moving: () => phase === "riding" || phase === "empty",
    summon() { if (phase === "ready") phase = "waiting"; },
  };
}
