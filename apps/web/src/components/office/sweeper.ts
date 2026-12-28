import type { Group } from "three";
import { group, ink, milk, pi, type Models } from "./models";
import type { patrol } from "./patrol";

export function sweeper(m: Models, parent: Group, trip: ReturnType<typeof patrol>) {
  const base = group(parent);
  m.shade(base, 0, 0, 2.55, 2.55, .019, .47);
  m.tube(base, ink, 0, .176, 0, .785, .236, .729);
  m.tube(base, "#44acaa", 0, .295, 0, .796, .087);
  m.tube(base, milk, 0, .386, 0, .727, .102, .804);
  m.ring(base, "#c0dcd1", 0, .438, 0, .622, .018).rotation.x = pi / 2;
  m.tube(base, "#2f807b", 0, .449, -.47, .111, .023);
  const brushes = [-1, 1].map(side => {
    const g = group(base, side * .537, .055, .483);
    for (let i = 0; i < 3; i++) {
      const arm = group(g, 0, 0, 0, i * 2 * pi / 3);
      m.box(arm, "#2c4a50", 0, 0, .169, .061, .036, .352);
      m.box(arm, "#509898", 0, 0, .332, .143, .037, .117);
    }
    m.ball(base, "#e5ffff", side * .162, .201, .765, .051, .071, .027);
    return g;
  });
  const light = m.ball(base, "#e5ffff", 0, .447, -.47, .076, .027, .076);
  // A simple paw print on the lid.
  m.ball(base, "#f58058", 0, .438, .104, .168, .016, .135);
  for (let j = -1; j <= 1; j++) m.ball(base, "#f58058", j * .159, .438, -.143 + .072 * Math.abs(j), .064, .014, .084);
  base.traverse(o => { o.castShadow = o.receiveShadow = false; });
  function animate(t: number) {
    const { x, z, angle } = trip.pose;
    base.position.set(x, 0, z);
    base.rotation.y = angle;
    light.scale.y = .035 + (1 + Math.sin(t * 3)) * .019;
    if (trip.moving()) brushes.forEach((brush, i) => { brush.rotation.y = t * (i ? 7 : -7); });
  }
  return { base, animate };
}
