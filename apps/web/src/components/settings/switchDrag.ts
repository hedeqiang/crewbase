type Point = { clientX: number; clientY: number };

/** Lock the first deliberate direction so scrolling across a switch never
 *  turns into a toggle. The travel equals the track width minus its height. */
export function switchDrag({ clientX: x, clientY: y }: Point, checked: boolean, travel: number) {
  let axis: "x" | "y" | undefined;
  return (point: Point) => {
    const dx = point.clientX - x;
    const dy = point.clientY - y;
    if (!axis) {
      if (Math.max(Math.abs(dx), Math.abs(dy)) < 6) return "tap";
      axis = Math.abs(dx) > Math.abs(dy) ? "x" : "y";
    }
    if (axis === "y") return "scroll";
    const offset = Math.max(0, Math.min(travel, (checked ? travel : 0) + dx));
    return { offset, on: offset * 2 === travel ? checked : offset * 2 > travel };
  };
}
