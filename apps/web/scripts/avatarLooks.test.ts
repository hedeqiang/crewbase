import test from "node:test";
import assert from "node:assert/strict";
import { catalog } from "../src/i18n.catalog.ts";
import { TEMPLATES } from "../src/lib/agentTemplates.ts";
import { BASE_COLORS, BASE_FACES, BASE_SHAPES, COLORS, CREW, FACES, SHAPES, assignLooks, randomCharacter } from "../src/lib/avatarLooks.ts";

test("the picker extends the original identity pools without duplicate choices", () => {
  for (const [base, choices] of [[BASE_SHAPES, SHAPES], [BASE_FACES, FACES], [BASE_COLORS, COLORS]] as const) {
    assert.deepEqual(choices.slice(0, base.length), base);
    assert.equal(new Set<string>(choices).size, choices.length);
  }
  for (const color of COLORS) assert.match(color, /^#[0-9a-f]{6}$/);
  for (const lang of ["zh", "en"] as const) {
    const strings = catalog(lang);
    for (const shape of SHAPES) assert.ok(strings[`shape.${shape}`]?.trim(), lang + " " + shape);
    for (const face of FACES) assert.ok(strings[`face.${face}`]?.trim(), lang + " " + face);
  }
});

test("a gallery uses every silhouette and colour before repeating either, with no duplicate avatars", () => {
  const keys = TEMPLATES.map((t) => t.key);
  const looks = assignLooks(keys);
  const first = keys.slice(0, SHAPES.length).map((key) => looks[key]);
  assert.deepEqual(new Set(first.map((x) => x.shape)), new Set(SHAPES));
  assert.deepEqual(new Set(first.map((x) => x.color)), new Set(COLORS));
  for (const preset of CREW) assert.ok(first.some((x) => x.shape === preset.shape && x.color === preset.color && x.face === preset.face));
  const ids = keys.map((key) => {
    const { shape, face, color } = looks[key];
    assert.ok(SHAPES.includes(shape) && FACES.includes(face) && COLORS.includes(color));
    return [shape, face, color].join();
  });
  assert.equal(new Set(ids).size, keys.length);
});

test("an occupied preset gets another expression and a fresh blank draft gets another silhouette", () => {
  const used = CREW.map((x) => ({ ...x, color: x.color.toUpperCase() }));
  const { example } = assignLooks(["example"], used);
  const preset = CREW.find((x) => x.shape === example.shape)!;
  assert.equal(example.color, preset.color);
  assert.notEqual(example.face, preset.face);
  assert.notEqual(randomCharacter(example).shape, example.shape);
});
