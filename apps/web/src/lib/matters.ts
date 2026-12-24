export type ReportState = {
  report?: "waiting" | "queued" | "delivered" | "failed";
  replySeq?: number;
  issue?: string;
};

type Entry = ReportState & {
  id: string;
  session: string;
  matter?: string;
  version?: number;
  status: string;
  goal?: string;
  title: string;
  background?: boolean;
  hold?: boolean;
};

export const stages = ["progress", "attention", "delivered", "cancelled"] as const;
export type Stage = (typeof stages)[number];
export const executing = ({ status }: Pick<Entry, "status">) => ["running", "reviewing", "queued"].includes(status);

// Jobs arrive newest first. An earlier rejected revision remains inspectable
// but must never mark a later accepted version blocked.
export function groupMatters<T extends Entry>(jobs: T[]) {
  const groups = new Map<string, T[]>();
  for (const job of jobs) {
    const key = JSON.stringify([job.session, job.matter || job.id]);
    const rows = groups.get(key) ?? [];
    rows.push(job);
    groups.set(key, rows);
  }
  return [...groups].map(([key, history]) => {
    const version = Math.max(...history.map((j) => j.version ?? 1));
    const current = history.filter((j) => (j.version ?? 1) === version).reverse();
    const past = history.filter((j) => (j.version ?? 1) !== version);
    const completed = current.filter((j) => j.status === "completed").length;
    const stoppable = current.some((j) => j.background && executing(j));
    const pending = current.some((j) => j.background && j.status === "completed" && j.report !== "failed" &&
      (j.report !== "delivered" || !j.replySeq));
    const stage: Stage = current.some((j) => ["blocked", "failed", "interrupted"].includes(j.status) || (j.status !== "cancelled" && j.report === "failed")) ? "attention"
      : current.some(executing) || pending ? "progress" : completed === current.length ? "delivered" : "cancelled";
    return {
      key, current, past, stage, completed, pending, version, stoppable, hold: current.some((j) => j.hold),
      title: current[0].goal || current[0].title,
    };
  }).sort((a, b) => stages.indexOf(a.stage) - stages.indexOf(b.stage));
}
