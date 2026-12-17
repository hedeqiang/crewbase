import type { BoardView, SessionEvent, TaskView } from "../api";
import type { SubRun } from "../projection";

// Never count model replies or reviews as completed tasks.
export function boardProgress(tasks: TaskView[]) {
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
  return duration(ms);
}

function duration(ms: number) {
  if (!Number.isFinite(ms) || ms < 0) return "";
  if (ms < 1000) return ms + "ms";
  if (ms < 60000) return (ms / 1000).toFixed(1) + "s";
  return Math.floor(ms / 60000) + "m " + Math.floor((ms % 60000) / 1000) + "s";
}

// The displayed spawn summary may be truncated. Only expand the exact
// delegate call bound to this delivery, never a same-named board task.
export function deliveryBrief(events: SessionEvent[], run: SubRun) {
  if (!run.revision) return run.task;
  const event = events.find((e) => e.seq === run.revision?.briefSeq && e.session === run.parentSession &&
    e.agent === run.parent && e.type === "tool/call");
  const call = event?.data?.call;
  return call?.name === "delegate" && typeof call.args?.task === "string" ? call.args.task as string : run.task;
}

// Only an explicit previous-child link can join two versions. Different
// agents can independently investigate the same board task in parallel.
export function deliveryChains(runs: SubRun[]) {
  const bySession = new Map<string, SubRun[]>();
  const groups: SubRun[][] = [];
  for (const run of runs) {
    const prior = run.revision?.previous;
    const group = prior ? bySession.get(prior) : undefined;
    const last = group?.at(-1);
    if (group && last && last.session === prior && last.parentSession === run.parentSession &&
        last.parent === run.parent && last.boardRoot === run.boardRoot && last.taskId === run.taskId &&
        last.revision?.briefSeq === run.revision?.briefSeq) {
      group.push(run);
      bySession.set(run.session, group);
    } else {
      const chain = [run];
      bySession.set(run.session, chain);
      groups.push(chain);
    }
  }
  return groups;
}

export function deliveryTotals(chain: SubRun[]) {
  let tokens = 0, usd = 0, active = 0;
  let partial = false;
  for (const run of chain) {
    const ms = run.finished ? Date.parse(run.finished) - Date.parse(run.started) : NaN;
    if (Number.isFinite(ms) && ms >= 0) active += ms;
    else partial = true;
    if (!run.receipt || run.receipt.unpriced) partial = true;
    tokens += run.receipt?.tokens ?? 0;
    usd += run.receipt?.usd ?? 0;
  }
  const last = chain.at(-1);
  const end = last && reviewState(last) === "accepted" ? last.reviews?.at(-1)?.time : last?.finished;
  const elapsed = end && chain.length ? duration(Date.parse(end) - Date.parse(chain[0].started)) : "";
  return { tokens, usd, active: duration(active), elapsed, partial };
}

export type StepDelivery = {
  status: string;
  attempts: number;
  reviewed: boolean;
  reviewOutcome?: "passed" | "revised" | "blocked";
  durationMs?: number;
  evidence?: string[];
};

export function stepDelivery(job: StepDelivery) {
  // Older records only say that a review occurred. During a retry the
  // previous verdict and evidence don't describe the current attempt.
  const working = job.status === "running" || job.status === "queued";
  const review = working || job.status === "reviewing" ? undefined :
    job.reviewOutcome ?? (job.reviewed ? "reviewed" : undefined);

  // Only show the verifier's match types and event numbers. Don't echo
  // tool names, arguments, paths or free-form evidence from older records.
  const evidence = new Set<string>();
  if (!working) {
    for (const item of job.evidence ?? []) {
      if (item === "answer:matched" || item === "json:matched") evidence.add(item);
      else {
        const event = /^[\w.-]+#([1-9]\d*)$/.exec(item);
        if (event) evidence.add(event[1]);
      }
    }
  }
  return { review, elapsed: duration(job.durationMs ?? NaN), evidence: [...evidence] } as const;
}
