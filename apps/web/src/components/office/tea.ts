import type { Group } from "three";
import { group, milk, pi, type Models } from "./models";

// A pair of café guests split a box of doughnuts after clinking cups.
// Individual pieces disappear at the mouth instead of shrinking a whole ring.
export function pastry(m: Models, left: Group, seat: number) {
  const snack = group(left, .08, .177, .099);
  const bits: Group[] = [];
  for (let i = 0; i < 12; i++) {
    const piece = group(snack, 0, 0, 0, (i + 1.5) * pi / 6);
    m.ball(piece, "#d88136", 0, 0, .191, .105, .103, .108);
    m.ball(piece, seat ? "#ec7f95" : "#7f4136", 0, .059, .19, .096, .06, .109);
    m.box(piece, [milk, "#74dabe", "#ffd15e"][i % 3], 0, .116, .19, .059, .025, .024, .009).rotation.y = i * 1.84;
    bits.push(piece);
  }
  snack.traverse(o => { o.castShadow = o.receiveShadow = false; });
  return (elapsed: number, head: Group) => {
    const t = elapsed - 4.4 - seat * .56;
    snack.visible = t > 0 && t < 9;
    if (!snack.visible) return 0;
    const ready = Math.min(1, t * 2, (9 - t) * 2);
    const bite = Math.min(2, Math.floor(t / 3));
    const u = t - bite * 3;
    const lift = Math.max(0, Math.min(1, (u - .41) * 1.36, (2.36 - u) * 1.58));
    const chew = Math.max(0, Math.min(1, (u - 1.31) * 4, (2.94 - u) * 3));
    const pieces = (bite + (u > 1.54 ? 1 : 0)) * 4;
    bits.forEach((bit, i) => { bit.visible = i >= pieces; });
    snack.scale.setScalar(ready);
    snack.rotation.x = .35 + lift * .38;
    snack.rotation.y = pi - (bite + .5) * pi * 2 / 3;
    left.position.set(-.468 + .246 * lift, .477 + .227 * ready + .184 * lift, .217 + .489 * ready + .08 * lift);
    head.rotation.x += .24 * lift + .078 * Math.sin(t * 15) * chew;
    head.rotation.y -= .163 * lift;
    return ready;
  };
}
