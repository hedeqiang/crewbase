import type { ContextBreakdown, ContextItem } from "../api/types";

export type BudgetKind = "messages" | "toolio" | "mcpTools" | "tools" | "system" | "skills" | "mcpInstructions" | "memory" | "other" | "buffer" | "free";

export interface BudgetRow {
  kind: BudgetKind;
  tokens: number;
  items: ContextItem[];
  deferred?: boolean;
}

function group(kind: string, items: ContextItem[]): BudgetRow[] {
  const mcp = kind === "tools" ? "mcpTools" : "mcpInstructions";
  const split = kind === "tools" || kind === "system";
  const groups = new Map<BudgetKind, BudgetRow>();
  for (const item of items) {
    const key = split && item.mcp ? mcp : kind as BudgetKind;
    let row = groups.get(key);
    if (!row) {
      row = { kind: key, tokens: 0, items: [] };
      groups.set(key, row);
    }
    row.tokens += item.tokens;
    row.items.push(item);
  }
  return [...groups.values()];
}

const order: BudgetKind[] = ["messages", "toolio", "mcpTools", "tools", "system", "skills", "mcpInstructions", "memory", "other"];
const byKind = (a: BudgetRow, b: BudgetRow) => order.indexOf(a.kind) - order.indexOf(b.kind);

/** Provider counts can be lower than the sum of the estimates. Reconcile
 * cumulative boundaries to the reported total without changing raw items.
 * Reserved space is only the still-unused tail beyond the trigger. */
export function contextBudget(bd: ContextBreakdown) {
  const rows: BudgetRow[] = [];
  for (const segment of bd.segments) {
    if (segment.key === "free" || !segment.tokens) continue;
    const items = (bd.items ?? []).filter((it) => it.kind === segment.key && it.tokens > 0);
    if (items.length) rows.push(...group(segment.key, items));
    else rows.push({ kind: segment.key as BudgetKind, tokens: segment.tokens, items: [] });
  }
  rows.sort(byKind);
  const total = rows.reduce((n, r) => n + r.tokens, 0);
  const scaled = total > bd.used;
  if (scaled) {
    let sum = 0, assigned = 0;
    for (const row of rows) {
      sum += row.tokens;
      const end = Math.round(sum * bd.used / total);
      row.tokens = end - assigned;
      assigned = end;
    }
  } else if (total < bd.used) {
    rows.push({ kind: "other", tokens: bd.used - total, items: [] });
  }

  const remaining = Math.max(0, bd.window - bd.used);
  const threshold = Math.floor(bd.window * bd.threshold);
  const buffer = Math.min(remaining, Math.max(0, bd.window - threshold));
  const space: BudgetRow[] = [
    { kind: "buffer", tokens: buffer, items: [] },
    { kind: "free", tokens: remaining - buffer, items: [] },
  ];
  const deferred = group("tools", bd.deferred ?? []).sort(byKind).map((row) => ({ ...row, deferred: true }));
  return { rows, space, deferred, scaled };
}

export function tokenLabel(n: number) {
  if (n < 1000) return String(n);
  const unit = n >= 1e6 ? 1e6 : 1e3;
  return (n / unit).toFixed(1).replace(/\.0$/, "") + (unit === 1e6 ? "M" : "K");
}
