import test from "node:test";
import assert from "node:assert/strict";
import { atEnd, readUp, returnToEnd, touchDirection } from "../src/lib/feedScroll.ts";

test("layout changes do not look like a keyboard or scrollbar move", () => {
  const previous = { top: 800, range: 800 };
  const feed = { scrollHeight: 1200, clientHeight: 400, scrollTop: 784 };
  assert.equal(readUp(feed, previous), true);
  // Shrinking range (e.g. composer shrinks -> clientHeight grows, or row shrinks) clamps scrollTop; ignore it.
  assert.equal(readUp({ ...feed, clientHeight: 412 }, previous), false);
  assert.equal(readUp({ ...feed, scrollHeight: 1184 }, previous), false);
  // Growing range during streaming with unchanged scrollTop is normal auto-follow; do not pause.
  assert.equal(readUp({ scrollHeight: 1390, clientHeight: 400, scrollTop: 800 }, previous), false);
  // Growing range during streaming WITH clear upward scrollTop movement (PageUp / scrollbar drag) pauses follow.
  assert.equal(readUp({ ...feed, scrollHeight: 1390 }, previous), true);
  // Tiny sub-threshold jitter while streaming stays pinned.
  assert.equal(readUp({ scrollHeight: 1210, clientHeight: 400, scrollTop: 798.5 }, previous), false);
});

test("reading even one line above the end pauses following, fractional zoom and bounce don't", () => {
  const el = { scrollHeight: 1200, clientHeight: 400, scrollTop: 780 };
  assert.equal(atEnd(el), false);
  el.scrollTop = 798.75;
  assert.equal(atEnd(el), true);
  el.scrollTop = 813;
  assert.equal(atEnd(el), true);
});

test("touch distinguishes history from horizontal scrolling and a reversal", () => {
  const start = { clientX: 0, clientY: 100 };
  const up = { clientX: 2, clientY: 50 };
  assert.equal(touchDirection(start, { clientX: 20, clientY: 105 }), 0);
  assert.equal(touchDirection(start, { clientX: 0, clientY: 103 }), 0);
  assert.equal(touchDirection(start, up), -1);
  assert.equal(touchDirection(up, { clientX: 2, clientY: 60 }), 1);
});

test("reduced motion and distant jumps go to the end without scheduling frames", () => {
  const el = { scrollHeight: 1200, clientHeight: 400, scrollTop: 780 };
  const jumps: [number, boolean][] = [];
  const write = (top: number, done: boolean) => jumps.push([top, done]);
  assert.equal(returnToEnd(el, true, write), undefined);
  el.scrollTop = 0;
  assert.equal(returnToEnd(el, false, write), undefined);
  assert.deepEqual(jumps, [[800, true], [800, true]]);
});

test("a short glide tracks the latest bottom and can be interrupted by a reader", () => {
  let next: FrameRequestCallback | undefined;
  const raf = globalThis.requestAnimationFrame;
  const cancel = globalThis.cancelAnimationFrame;
  globalThis.requestAnimationFrame = (fn) => { next = fn; return 1; };
  globalThis.cancelAnimationFrame = () => { next = undefined; };
  try {
    const el = { scrollHeight: 1200, clientHeight: 400, scrollTop: 500 };
    let finished = false;
    const write = (top: number, done: boolean) => {
      el.scrollTop = top;
      finished = done;
    };
    const stop = returnToEnd(el, false, write);
    assert.ok(stop);
    next!(performance.now() + 50);
    assert.ok(el.scrollTop > 500 && el.scrollTop < 800);
    assert.equal(finished, false);
    stop();
    assert.equal(next, undefined);
    returnToEnd(el, false, write);
    el.scrollHeight += 60;
    el.clientHeight -= 100;
    next!(performance.now() + 201);
    assert.equal(el.scrollTop, 960);
    assert.equal(finished, true);
  } finally {
    globalThis.requestAnimationFrame = raf;
    globalThis.cancelAnimationFrame = cancel;
  }
});
