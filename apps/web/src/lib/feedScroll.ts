type Viewport = Pick<HTMLElement, "scrollHeight" | "scrollTop" | "clientHeight">;
type Point = Pick<Touch, "clientX" | "clientY">;

export const bottomGap = (el: Viewport) => Math.max(0, el.scrollHeight - el.clientHeight - el.scrollTop);

/** Allow rounding at fractional zoom, but a single line up is already reading history. */
export const atEnd = (el: Viewport) => bottomGap(el) <= 2;

// A shrinking composer or replacement of a streaming row can clamp
// scrollTop without any input. Explicit wheel/touch intent is handled
// before the scroll event. This fallback covers keys and the scrollbar.
export function readUp(el: Viewport, previous: { top: number; range: number }) {
  const range = el.scrollHeight - el.clientHeight;
  if (el.scrollTop >= previous.top - 1) return false;
  if (range === previous.range) return true;
  // While streaming grows scrollHeight (range > previous.range), layout never
  // lowers scrollTop on its own; a clear drop with room below means the reader
  // moved up via keyboard or scrollbar. When range shrinks (composer resize or
  // row replacement), the browser clamps scrollTop automatically, so ignore it.
  return range > previous.range && el.scrollTop < previous.top - 2 && bottomGap(el) > 24;
}

/** A finger moving down reveals older rows. Ignore sideways code scrolling. */
export function touchDirection(start: Point, next: Point) {
  const dy = next.clientY - start.clientY;
  if (Math.abs(dy) < 4 || Math.abs(dy) <= Math.abs(next.clientX - start.clientX)) return 0;
  return Math.sign(dy);
}

/** A short return tracks the moving end of a streamed answer. Long jumps
 * and reduced motion go there immediately. Returns a cancellation handle. */
export function returnToEnd(el: Viewport, reduced: boolean, write: (top: number, done: boolean) => void) {
  const start = el.scrollTop;
  if (reduced || atEnd(el) || bottomGap(el) >= el.clientHeight * 2) {
    write(el.scrollHeight - el.clientHeight, true);
    return;
  }
  const began = performance.now();
  let frame: number;
  const tick = (now: number) => {
    const t = Math.max(0, Math.min(1, (now - began) / 200));
    const end = el.scrollHeight - el.clientHeight;
    write(start + (end - start) * (1 - (1 - t) ** 3), t === 1);
    if (t < 1) frame = requestAnimationFrame(tick);
  };
  frame = requestAnimationFrame(tick);
  return () => cancelAnimationFrame(frame);
}
