import { Vector3, type Group, type Ray } from "three";
import { group, milk, Models, pi } from "./models";
import { drinks, wingOffset, type Drink } from "./layout";

export const recipes = {
  latte: { cup: "#ffbc56", liquid: "#c67c41" },
  black: { cup: "#3f7a76", liquid: "#472216" },
  mocha: { cup: "#ec9075", liquid: "#83442a" },
};

// An open cup, with the surface and foam moving together as it fills.
export function beverage(m: Models, parent: Group, recipe: Drink) {
  const cup = group(parent);
  const { cup: glaze, liquid } = recipes[recipe];
  m.tube(cup, glaze, 0, .039, 0, .129, .071, .112);
  for (let i = 0; i < 8; i++) {
    m.ring(cup, glaze, 0, .073 + i * .027, 0, .118 + .0034 * i, .017).rotation.x = pi / 2;
  }
  m.ring(cup, milk, 0, .273, 0, .142, .014).rotation.x = pi / 2;
  m.ring(cup, glaze, .172, .153, 0, .073, .022);
  const surface = group(cup, 0, .247);
  m.tube(surface, liquid, 0, 0, 0, .129, .017);
  if (recipe === "latte") {
    for (const k of [-1, 1]) m.ball(surface, milk, .025 * k, .011, 0, .039, .004, .067).rotation.y = -.59 * k;
  } else if (recipe === "mocha") {
    for (let j = 0; j < 4; j++) m.ball(surface, milk, 0, .013 + j * .024, 0, .109 - j * .025, .025, .104 - j * .025);
    m.ball(surface, "#663129", .024, .11, .009, .022);
  } else m.ring(surface, "#b16a38", 0, .009, 0, .114, .008).rotation.x = pi / 2;
  return { cup, surface };
}

export const machineX = -12.1 - wingOffset;
export type CoffeeStep = "brew" | "sip";
export function barista(m: Models, parent: Group) {
  const machine = group(parent, machineX, 1.728, -7.845);
  const mugs = drinks.map(recipe => beverage(m, machine, recipe));
  const stream = m.tube(machine, "#894423", 0, .319, .04, .015, .383);
  const steam = Array.from({ length: 5 }, () => m.ball(machine, milk, 0, 0, 0, .02));
  const led = m.ball(machine, "#8fffc1", 0, .83, .272, .067, .067, .026);
  let start = 0, step: CoffeeStep = "brew", sips = 0;
  let finish: (() => void) | undefined;
  let mug = mugs[0];
  machine.visible = false;
  // Keep the static shadow map independent of the moving mug and steam.
  machine.traverse(o => { o.castShadow = false; });

  function animate(now: number, reduced: boolean) {
    if (!machine.visible) return;
    const u = reduced ? 1 : Math.min(1, Math.max(0, now - start) / (step === "brew" ? 3200 : 1120));
    const pouring = step === "brew";
    const carry = pouring ? Math.max(0, (u - .67) / .33) : 1;
    const lift = Math.sin(carry * pi);
    const sip = pouring ? 0 : Math.sin(pi * u) ** 2;
    const fill = pouring ? Math.min(1, u * 1.55) : 1 - (sips - 1 + u) / 3;
    const { cup, surface } = mug;
    cup.scale.setScalar(1);
    cup.position.set(.804 * carry, .186 * lift + .37 * sip - .135 * carry, .04 + .248 * carry + .49 * sip);
    cup.rotation.x = .61 * sip;
    cup.rotation.y = .28 * carry;
    surface.visible = fill > .04;
    surface.position.y = .07 + fill * .177;
    stream.visible = pouring && u < .65;
    led.visible = !pouring || u === 1 || Math.sin(38 * u) > 0;
    steam.forEach((p, i) => {
      const k = ((reduced ? .5 : now / 1150) + i * .2) % 1;
      p.visible = fill > .1 && carry >= .999 && sip < .1;
      p.position.set(cup.position.x + Math.sin(6 * k) * .042, .18 + .43 * k, cup.position.z);
      p.scale.setScalar((1 - k) * .034);
    });
    if (u === 1 && finish) {
      const done = finish;
      finish = undefined;
      done();
    }
  }

  return {
    animate,
    carry(ray: Ray, unit: number) {
      const scale = Math.max(1, unit * 124);
      mug.cup.scale.setScalar(scale);
      mug.cup.position.copy(machine.worldToLocal(ray.at(14, new Vector3())));
      mug.cup.position.y += 12 * unit;
      for (const puff of steam) puff.visible = false;
    },
    hitsCup(ray: Ray) {
      if (!machine.visible || finish) return false;
      const centre = mug.cup.localToWorld(new Vector3(0, .15, 0));
      return ray.distanceToPoint(centre) <= .206;
    },
    run(action: CoffeeStep, recipe: Drink, done: () => void) {
      machine.visible = true;
      step = action;
      start = performance.now();
      finish = done;
      sips = action === "brew" ? 0 : sips + 1;
      mug = mugs[drinks.indexOf(recipe)];
      for (const item of mugs) item.cup.visible = item === mug;
    },
    clear() {
      machine.visible = false;
      finish = undefined;
    },
  };
}
