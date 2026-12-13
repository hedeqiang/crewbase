import type { BoardView } from "../api";
import type { SubRun } from "../projection";

// Never count model replies or reviews as completed tasks.
export function boardProgress(tasks: readonly { status: string }[]) {
  if (!tasks.length) return null;
  const done = tasks.filter((x) => x.status === "done").length;
  const blocked = tasks.filter((x) => x.status === "blocked").length;
  const state = done === tasks.length ? "complete" : done ? "partial" : blocked ? "blocked" : tasks.some((x) => x.status === "doing") ? "doing" : "todo";
  return { state, done, blocked, total: tasks.length } as const;
}

export function reviewState(r: SubRun) {
  const accepted = r.reviews?.some((v) => v.decision === "accepted");
  const returned = r.reviews?.some((v) => v.decision === "returned");
  return accepted && returned ? "mixed" : accepted ? "accepted" : returned ? "returned" : "pending";
}

export function linkedTask(board: BoardView | null, run: SubRun) {
  if (!board || board.root !== run.boardRoot || !run.taskId) return undefined;
  return board.tasks.find((x) => x.id === run.taskId);
}

// A failed attempt need not have changed the board. Use its current waiting
// edges so a finished task, or a dependency removed later, clears the warning.
export function affectedTasks(board: BoardView | null, run: SubRun) {
  const task = linkedTask(board, run);
  if (!board || !task || task.status === "done" || !run.finished || (run.stop === "completed" && task.status !== "blocked")) return [];
  const seen = new Set([task.id]);
  for (const id of seen) {
    for (const x of board.tasks) {
      if (x.status !== "done" && x.waiting?.includes(id)) seen.add(x.id);
    }
  }
  return board.tasks.filter((x) => x.id !== task.id && seen.has(x.id));
}

export function elapsedRun(r: SubRun) {
  const ms = r.finished ? Date.parse(r.finished) - Date.parse(r.started) : NaN;
  if (!Number.isFinite(ms) || ms < 0) return "";
  if (ms < 1000) return ms + "ms";
  if (ms < 60000) return (ms / 1000).toFixed(1) + "s";
  return Math.floor(ms / 60000) + "m " + Math.floor((ms % 60000) / 1000) + "s";
}
