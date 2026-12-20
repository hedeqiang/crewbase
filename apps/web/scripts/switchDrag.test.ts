import assert from "node:assert/strict";
import test from "node:test";
import { switchDrag } from "../src/components/settings/switchDrag.ts";

const at = (clientX: number, clientY = 100) => ({ clientX, clientY });

test("a tap with a small wobble leaves activation to the native button", () => {
  const move = switchDrag(at(40), false, 18);
  assert.equal(move(at(44, 105)), "tap");
  assert.equal(move(at(40)), "tap");
});

test("a vertical scroll crossing the track never activates the switch", () => {
  const move = switchDrag(at(40), true, 18);
  assert.equal(move(at(42, 93)), "scroll");
  assert.equal(move(at(16, 98)), "scroll");
  assert.equal(move(at(40)), "scroll");
});

test("track travel follows desktop and touch sizes, clamps at the ends and supports dragging back", () => {
  for (const travel of [14, 18]) {
    const right = switchDrag(at(40), false, travel);
    assert.deepEqual(right(at(40 + travel / 2)), { offset: travel / 2, on: false });
    assert.deepEqual(right(at(41 + travel / 2)), { offset: travel / 2 + 1, on: true });
    assert.deepEqual(right(at(100)), { offset: travel, on: true });
    assert.deepEqual(right(at(40)), { offset: 0, on: false });
    const left = switchDrag(at(40), true, travel);
    assert.deepEqual(left(at(40 - travel / 2)), { offset: travel / 2, on: true });
    assert.deepEqual(left(at(39 - travel / 2)), { offset: travel / 2 - 1, on: false });
    assert.deepEqual(left(at(0)), { offset: 0, on: false });
    assert.deepEqual(left(at(60)), { offset: travel, on: true });
  }
});
