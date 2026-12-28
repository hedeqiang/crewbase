import type { Group } from "three";
import { group, milk, pi, type Models } from "./models";
import { supper } from "./catWalk";
import { meal } from "./lunch";

// A separate little place on the rug. Nothing is taken from the team's plates.
export function catLunch(m: Models, parent: Group) {
  const g = group(parent, supper.x + .35, .063, supper.z + .98, .36);
  m.shade(g, 0, 0, 1.5, 1.5);
  m.tube(g, "#d35043", 0, .128, 0, .429, .206, .52);
  m.ring(g, milk, 0, .236, 0, .409, .045).rotation.x = pi / 2;
  m.tube(g, "#fff1c8", 0, .203, 0, .389, .045);
  for (const i of [-1, 0, 1]) m.ball(g, milk, i * .132, .126, .459 - Math.abs(i) * .021, .043);
  const fish = group(g, 0, .305, 0);
  m.ball(fish, "#ee813f", -.034, 0, 0, .254, .108, .145);
  m.tube(fish, "#ed693f", .202, 0, 0, .134, .224, .024).rotation.z = -pi / 2;
  m.ball(fish, "#42232d", -.174, .084, .043, .029);
  for (const i of [0, 1]) m.box(fish, milk, i * .081, .097, 0, .028, .026, .168, .011).rotation.y = .35;
  g.traverse(o => { o.castShadow = o.receiveShadow = false; });
  function window(t: number, from: number, until: number, blend: number) {
    return Math.max(0, Math.min(1, (t - from) / blend, (until - t) / blend));
  }
  return (time: number, present: boolean) => {
    const t = time - meal.eat;
    const reveal = window(t, 3.7, 18.8, .56);
    g.visible = reveal > 0 && present;
    if (g.visible) {
      g.scale.setScalar(reveal);
      fish.scale.setScalar(Math.min(1, Math.max(0, (12.42 - t) / 5)));
      fish.position.y = .313 + Math.sin(t * 4) * .02;
    }
    return {
      look: present ? window(t, -.64, 4.65, .82) + window(t, 14.52, 18.35, .83) : 0,
      bite: present ? window(t, 5.01, 13.34, .59) * (.89 + .11 * Math.sin(t * 7)) : 0,
      happy: present && t > 13.65 && t < 15.17,
    };
  };
}
