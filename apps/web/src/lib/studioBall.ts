export type Point = { x: number; y: number };
export type Dock = { side: "left" | "right"; y: number };

export function readDock(value: string | null): Dock {
  try {
    const dock = JSON.parse(value ?? "null");
    if ((dock?.side === "left" || dock?.side === "right") && Number.isFinite(dock.y) && dock.y >= 0 && dock.y <= 1) {
      return { side: dock.side, y: dock.y };
    }
  } catch { /* start at the default edge */ }
  return { side: "right", y: 1 };
}

export function dockAt(at: Point, range: Point, last: Dock): Dock {
  return {
    side: range.x > 0 ? (at.x < range.x / 2 ? "left" : "right") : last.side,
    y: range.y > 0 ? Math.min(1, Math.max(0, at.y / range.y)) : last.y,
  };
}
