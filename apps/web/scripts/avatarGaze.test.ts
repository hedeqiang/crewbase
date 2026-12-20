import assert from "node:assert/strict";
import test from "node:test";

test("avatar gaze shares frames, skips touch and offscreen faces, and stops on reduced motion or unmount", async () => {
  const motion = Object.assign(new EventTarget(), { matches: false });
  const win = Object.assign(new EventTarget(), { matchMedia: () => motion });
  let observe: (entries: { target: object; isIntersecting: boolean }[]) => void;
  let nextFrame: (() => void) | undefined;
  let requests = 0;
  Object.assign(globalThis, {
    window: win, innerHeight: 640,
    IntersectionObserver: class {
      constructor(callback: typeof observe) { observe = callback; }
      observe() {}
      unobserve() {}
      disconnect() {}
    },
    requestAnimationFrame(callback: () => void) { nextFrame = callback; return ++requests; },
    cancelAnimationFrame() { nextFrame = undefined; },
  });
  const { watchEyes } = await import("../src/lib/avatarGaze.ts");
  const css = new Map<string, string>();
  const face = {
    style: { setProperty: css.set.bind(css), removeProperty: css.delete.bind(css) },
    getBoundingClientRect: () => ({ width: 32, height: 32, left: 0, top: 0, bottom: 32 }),
  } as unknown as SVGSVGElement;
  const other = { ...face, getBoundingClientRect: () => assert.fail("measured offscreen face") };
  const stop = watchEyes(face)!;
  const stopOther = watchEyes(other as unknown as SVGSVGElement)!;
  const move = (clientX: number, pointerType = "mouse") =>
    win.dispatchEvent(Object.assign(new Event("pointermove"), { clientX, clientY: 16, pointerType }));
  observe!([{ target: face, isIntersecting: true }, { target: other, isIntersecting: false }]);
  move(100, "touch");
  assert.equal(requests, 0);
  move(16);
  move(420);
  assert.equal(requests, 1);
  nextFrame!();
  assert.equal(css.get("--px"), "1.50px");
  assert.equal(css.get("--py"), "0.00px");
  win.dispatchEvent(new Event("blur"));
  assert.equal(css.size, 0);
  move(400);
  motion.matches = true;
  motion.dispatchEvent(new Event("change"));
  move(100);
  assert.equal(nextFrame, undefined);
  motion.matches = false;
  motion.dispatchEvent(new Event("change"));
  move(-500);
  nextFrame!();
  assert.equal(css.get("--px"), "-1.50px");
  observe!([{ target: face, isIntersecting: false }]);
  assert.equal(css.size, 0);
  move(200);
  assert.equal(requests, 3);
  stopOther();
  observe!([{ target: face, isIntersecting: true }]);
  move(220);
  assert.equal(requests, 4);
  stop();
  assert.equal(nextFrame, undefined);
  move(260);
  assert.equal(requests, 4);
});
