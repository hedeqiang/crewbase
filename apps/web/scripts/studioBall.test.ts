import assert from "node:assert/strict";
import test from "node:test";
import { dockAt, readDock } from "../src/lib/studioBall.ts";

test("the studio ball rests at the nearest edge and remembers relative height", () => {
  const last = readDock(null);
  assert.deepEqual(last, { side: "right", y: 1 });
  const screen = { x: 960, y: 640 };
  const next = dockAt({ x: 210, y: 160 }, screen, last);
  assert.deepEqual(next, { side: "left", y: .25 });
  assert.deepEqual(readDock(JSON.stringify(next)), next);
  assert.deepEqual(dockAt({ x: 899, y: 785 }, screen, next), last);
  assert.deepEqual(dockAt({ x: -120, y: -100 }, screen, last), { side: "left", y: 0 });
  assert.deepEqual(dockAt({ x: 0, y: 0 }, { x: 0, y: 0 }, next), next);
});

test("a malformed preference cannot put the ball outside the window", () => {
  for (const raw of ["{", "null", '{"side":"right","y":-1}', '{"side":"far","y":.2}', '{"side":"left","y":"0.8"}']) {
    assert.deepEqual(readDock(raw), { side: "right", y: 1 });
  }
});
