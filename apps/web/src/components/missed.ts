import type { Followup, Routine, Workflow } from "../api";
import type { TriggerState } from "../api/types";

export type MissedItem = TriggerState & {
  kind: "routines" | "workflows" | "followups";
  id: string;
  name: string;
  session?: string;
  due?: string;
  lastRun?: string;
  agents: string[];
  instructions: string[];
};

export function needsRemoval(x: MissedItem): boolean {
  return x.kind === "followups" && !!x.scheduleError && !x.miss?.token;
}

export const triggerTime = (x: MissedItem) => x.miss?.at ?? x.due ?? x.lastRun;

export function missedItems(routines: Routine[], workflows: Workflow[], followups: Followup[]): MissedItem[] {
  const out: MissedItem[] = [];
  const needs = (x: TriggerState) => !!x.scheduleError || !!x.miss?.token;
  for (const r of routines) {
    if (r.enabled && needs(r)) out.push({ ...r, kind: "routines", agents: [r.agent], instructions: [r.prompt] });
  }
  for (const w of workflows) {
    if (!needs(w)) continue;
    const steps = w.steps.flatMap((s) => s.parallel?.length ? s.parallel : [s]);
    out.push({ ...w, kind: "workflows", agents: [...new Set(steps.flatMap((s) => s.agent ? [s.agent] : []))],
      instructions: steps.map((s) => [s.name || s.id, s.agent, s.prompt || s.approval?.summary || s.kind].filter(Boolean).join(" · ")) });
  }
  for (const f of followups) {
    if (needs(f)) out.push({ ...f, kind: "followups", name: f.note, agents: [f.agent], instructions: [] });
  }
  return out.sort((a, b) => Date.parse(triggerTime(b) ?? "1970-01-01") - Date.parse(triggerTime(a) ?? "1970-01-01"));
}
