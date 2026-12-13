import type { WorkItem } from "../api";
import { boardProgress } from "./delivery";

export const groups = ["focus", "open", "history"] as const;
export type Group = typeof groups[number];

export function workGroup({ status }: WorkItem): Group {
  if (["failed", "blocked", "approval", "review", "attention", "authorize", "returned", "reported"].includes(status)) return "focus";
  if (["resolved", "replied", "accepted", "cancelled", "done", "complete"].includes(status)) return "history";
  return "open";
}

export function workTone(status: string) {
  if (["blocked", "failed"].includes(status)) return "danger";
  if (["attention", "approval", "review", "reported", "authorize", "returned"].includes(status)) return "waiting";
  if (["doing", "running", "active"].includes(status)) return "running";
  if (["accepted", "complete", "done", "resolved"].includes(status)) return "done";
  return "quiet";
}

// Every board is scoped to a conversation. Numbered task IDs can repeat.
export function overview(items: WorkItem[]) {
  const tasks = new Map<string, WorkItem[]>();
  const buckets: Record<Group, WorkItem[]> = { focus: [], open: [], history: [] };
  const schedule: WorkItem[] = [];
  for (const item of items) {
    const group = workGroup(item);
    buckets[group].push(item);
    if (item.kind === "task") {
      const list = tasks.get(item.session) ?? [];
      list.push(item);
      tasks.set(item.session, list);
    }
    if (group === "open" && item.status !== "paused" && item.due && Number.isFinite(Date.parse(item.due))) schedule.push(item);
  }
  schedule.sort((a, b) => Date.parse(a.due!) - Date.parse(b.due!));
  const boards = Array.from(tasks, ([session, rows]) => {
    rows.sort((a, b) => a.id.localeCompare(b.id, undefined, { numeric: true }));
    return { session, rows, progress: boardProgress(rows)! };
  });
  // Keep completed plans in history. Never include assistant replies in the denominator.
  return { buckets, schedule, active: boards.filter((b) => b.progress.done < b.progress.total) };
}
