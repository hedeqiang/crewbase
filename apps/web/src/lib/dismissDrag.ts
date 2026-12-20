/** Lock direction once, leaving taps and vertical scrolling to the browser.
 * A short flick counts only if it is still travelling outwards at release. */
export function dismissDrag(direction: -1 | 1, width: number, start: Point, takeOver?: () => number) {
  let axis: "pending" | "ignore" | "slide" = "pending";
  let origin = 0;
  let sample = start;
  let last = start;
  return (point: Point) => {
    const dx = direction * (point.clientX - start.clientX);
    const dy = Math.abs(point.clientY - start.clientY);
    if (axis === "pending" && Math.max(Math.abs(dx), dy) >= 8) {
      axis = dx > dy * 1.25 ? "slide" : "ignore";
      if (axis === "slide") origin = takeOver?.() ?? 0;
    }
    if (axis !== "slide") return axis;
    const offset = Math.min(width, Math.max(0, origin + dx));
    if (point.timeStamp - sample.timeStamp > 90) sample = last;
    const ms = point.timeStamp - sample.timeStamp;
    const speed = direction * (point.clientX - sample.clientX) / Math.max(1, ms);
    last = point;
    const flick = dx >= 42 && ms <= 100 && speed >= .65;
    return { offset, dismiss: offset >= Math.min(width * .32, 150) || flick };
  };
}

type Point = Pick<PointerEvent, "clientX" | "clientY" | "timeStamp">;
