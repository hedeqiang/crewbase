import type { Align } from "./markdown";

const quantity = /^[+-]?(?:[$€£¥￥]\s*)?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?(?:\s*(?:%|‰|万|亿|元|ms|s|[KMGT]i?B))?$/i;

/** Keep explicit Markdown alignment. Sample only the leading rows so a
 * streaming table needn't be scanned in full on every frame. */
export function tableAlignment(align: Align[], rows: string[][]): Align[] {
  return align.map((explicit, column) => {
    if (explicit) return explicit;
    let numeric = false;
    for (let i = 0; i < Math.min(rows.length, 24); i++) {
      const text = rows[i][column]?.trim();
      if (!text || /^[-—–]$/.test(text)) continue;
      const value = text.replace(/^\*\*(.*)\*\*$/, "$1");
      if (!quantity.test(value)) return undefined;
      numeric = true;
    }
    return numeric ? "right" : undefined;
  });
}

/** Advance to the first clipped column. For a column wider than the
 * viewport, page through its content rather than skipping it. Widths and
 * available space both exclude the frozen column. */
export function columnPage(widths: number[], left: number, available: number, direction: -1 | 1): number {
  const limit = Math.max(0, widths.reduce((sum, w) => sum + w, 0) - available);
  let x = 0;
  const fallback = Math.max(0, Math.min(limit, left + direction * available));
  for (const w of widths) {
    if (direction > 0 && x + w > left + available + 1) return x > left + 1 ? Math.min(x, limit) : fallback;
    if (direction < 0 && x >= left - available - 1) return x < left - 1 ? x : fallback;
    x += w;
  }
  return fallback;
}

/** Keep the same part of the first visible column when the dialog changes
 * column widths. The pinned column, if any, is outside both scroll ranges. */
export function columnOffset(from: number[], to: number[], offset: number, pinned: boolean): number {
  let dest = 0;
  for (let i = pinned ? 1 : 0; i < Math.min(from.length, to.length) && offset > 1; i++) {
    if (from[i]) dest += to[i] * Math.min(1, offset / from[i]);
    offset -= from[i];
  }
  return dest;
}
