import test from "node:test";
import assert from "node:assert/strict";
import { dismissDrag } from "../src/lib/dismissDrag.ts";

const at = (clientX: number, clientY: number, timeStamp: number) => ({clientX, clientY, timeStamp});

test("taps, scrolls and diagonal gestures do not dismiss an overlay", () => {
  const drag = dismissDrag(1, 390, at(0, 0, 0));
  assert.equal(drag(at(6, 4, 50)), "pending");
  assert.equal(drag(at(10, 9, 70)), "ignore");
  assert.equal(drag(at(180, 50, 150)), "ignore");
  assert.equal(dismissDrag(-1, 280, at(0, 0, 0))(at(48, 0, 60)), "ignore");
});

test("a slow pull must travel far enough and can be reversed", () => {
  const move = dismissDrag(-1, 280, at(280, 40, 0));
  assert.deepEqual(move(at(222, 45, 200)), {offset: 58, dismiss: false});
  assert.deepEqual(move(at(150, 55, 500)), {offset: 130, dismiss: true});
  assert.deepEqual(move(at(305, 60, 600)), {offset: 0, dismiss: false});
});

test("only a fresh outward drag takes over a returning sheet, without borrowing flick speed", () => {
  let stops = 0;
  const resume = () => { stops++; return 38; };
  const move = dismissDrag(1, 390, at(100, 40, 0), resume);
  assert.equal(dismissDrag(1, 390, at(100, 40, 0), resume)(at(100, 70, 5)), "ignore");
  assert.equal(move(at(103, 41, 5)), "pending");
  assert.equal(stops, 0);
  assert.deepEqual(move(at(116, 42, 15)), {offset: 54, dismiss: false});
  assert.deepEqual(move(at(190, 42, 200)), {offset: 128, dismiss: true});
  assert.deepEqual(move(at(80, 42, 300)), {offset: 18, dismiss: false});
  assert.equal(stops, 1);
});

test("a deliberate flick closes a topic but a small bump or a held flick does not", () => {
  const move = dismissDrag(1, 390, at(10, 10, 0));
  assert.deepEqual(move(at(36, 10, 20)), {offset: 26, dismiss: false});
  assert.deepEqual(move(at(68, 10, 75)), {offset: 58, dismiss: true});
  assert.deepEqual(move(at(68, 10, 350)), {offset: 58, dismiss: false});
  assert.deepEqual(move(at(440, 10, 700)), {offset: 390, dismiss: true});
});
