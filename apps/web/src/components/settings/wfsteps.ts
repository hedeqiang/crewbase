// Pure operations on a workflow's steps. A stage is one serial step; an
// agent stage with several agents runs them in parallel (the backend's
// "parallel" step). Everything maps 1:1 to Workflow.steps.

import type { WfStep, Workflow } from "../../api";

// Only send editable fields and the version the user started from. A view
// may also contain a one-time secret, runtime state and bound identities.
export function workflowDefinition(w: Workflow): Workflow {
  return {
    id: w.id,
    updated: w.updated,
    name: w.name.trim(),
    description: w.description?.trim() || undefined,
    trigger: w.trigger,
    missPolicy: w.missPolicy,
    steps: w.steps.map(stepDefinition),
  };
}

/** Keep edits made while the request was in flight. Always take the saved
 *  id and version so the next save updates that exact revision. */
export function draftAfterSave(submitted: Workflow, current: Workflow, saved: Workflow): Workflow {
  if (current === submitted) return saved;
  return {
    ...saved,
    name: current.name === submitted.name ? saved.name : current.name,
    description: current.description === submitted.description ? saved.description : current.description,
    trigger: current.trigger === submitted.trigger ? saved.trigger : current.trigger,
    missPolicy: current.trigger === submitted.trigger && current.missPolicy === submitted.missPolicy
      ? saved.missPolicy : current.missPolicy,
    steps: current.steps === submitted.steps ? saved.steps : current.steps,
  };
}

function stepDefinition(s: WfStep): WfStep {
  const { id, name, kind } = s;
  if (kind === "approval") return { id, name, kind, approval: s.approval };
  const timeout = explicitTimeout(s);
  if (kind === "parallel") return { id, name, kind, timeout, parallel: s.parallel?.map(stepDefinition) };
  return {
    id, name, kind: "agent", timeout,
    agent: s.agent, prompt: s.prompt, mode: s.mode || undefined,
    acceptanceCriteria: s.acceptanceCriteria, deliverables: s.deliverables,
  };
}

/** Position of a node: stage index, and branch index for parallel stages. */
export interface NodeRef {
  stage: number;
  branch?: number;
}

/** Keep display and validation in sync with the workflow engine's tplRe. */
export function stepTokens(text: string) {
  return text.matchAll(/\{\{\s*(input|prev|steps\.([A-Za-z0-9_-]+))\s*\}\}/g);
}

function* references(node: WfStep) {
  const text = node.kind === "approval" ? node.approval?.summary : node.prompt;
  for (const [, , id] of stepTokens(text ?? "")) {
    if (id) yield id; // input and prev are supplied by the engine
  }
}

/** Only completed stages have results. This also rules out cycles and
 *  references between siblings in a parallel stage. */
export function invalidStepReference(steps: WfStep[]) {
  const stages = new Map<string, number>();
  for (const [i, s] of steps.entries()) {
    stages.set(s.id, i);
    for (const b of s.parallel ?? []) stages.set(b.id, i);
  }
  for (const [stage, s] of steps.entries()) {
    const nodes = s.kind === "parallel" ? s.parallel ?? [] : [s];
    for (const [branch, node] of nodes.entries()) {
      for (const id of references(node)) {
        const source = stages.get(id);
        if (source === undefined || source >= stage) {
          const at: NodeRef = s.kind === "parallel" ? { stage, branch } : { stage };
          return { at, id, source };
        }
      }
    }
  }
  return null;
}

function allIds(steps: WfStep[]): Set<string> {
  const ids = new Set<string>();
  for (const step of steps) {
    for (const node of [step, ...(step.parallel ?? [])]) {
      ids.add(node.id);
      // Don't silently reconnect a reference to a deleted step.
      for (const id of references(node)) ids.add(id);
    }
  }
  return ids;
}

export function freshId(steps: WfStep[], base: string): string {
  const ids = allIds(steps);
  for (let i = 1; ; i++) if (!ids.has(base + i)) return base + i;
}

/** The agent nodes of a stage (one for an agent step, n for parallel). */
export function agentsOf(s: WfStep): WfStep[] {
  if (s.kind === "parallel") return s.parallel ?? [];
  if (s.kind === "agent") return [s];
  return [];
}

// Go treats a zero duration like an omitted timeout, including in a group.
function explicitTimeout(step: WfStep): string | undefined {
  const value = step.timeout?.trim();
  return value && /[1-9]/.test(value) ? value : undefined;
}

/** Normalises a stage after edits: 1 branch → agent step, n → parallel. */
function stageOf(id: string, source: WfStep, nodes: WfStep[]): WfStep {
  const timeout = source.kind === "parallel" ? source.timeout : undefined;
  if (nodes.length === 1) {
    const n = nodes[0];
    return { ...n, kind: "agent", timeout: explicitTimeout(n) || timeout };
  }
  return { id, name: source.name, timeout, kind: "parallel", parallel: nodes.map((n) => ({ ...n, kind: "agent" })) };
}

export function nodeAt(steps: WfStep[], r: NodeRef): WfStep | undefined {
  const s = steps[r.stage];
  if (!s) return undefined;
  return r.branch === undefined ? s : (s.parallel ?? [])[r.branch];
}

/** Removes a node; a parallel stage left with one branch becomes an agent step. */
export function removeNode(steps: WfStep[], r: NodeRef): WfStep[] {
  const s = steps[r.stage];
  if (!s) return steps;
  if (s.kind === "parallel" && r.branch !== undefined) {
    const rest = (s.parallel ?? []).filter((_, i) => i !== r.branch);
    if (rest.length === 0) return steps.filter((_, i) => i !== r.stage);
    return steps.map((x, i) => (i === r.stage ? stageOf(s.id, s, rest) : x));
  }
  return steps.filter((_, i) => i !== r.stage);
}

/** Inserts a new step of kind at stage index `at`. */
export function insertStep(steps: WfStep[], at: number, kind: "agent" | "approval" | "parallel"): { steps: WfStep[]; ref: NodeRef } {
  let st: WfStep;
  if (kind === "approval") st = { id: freshId(steps, "approve"), kind: "approval", approval: { summary: "" } };
  else if (kind === "parallel") {
    const id = freshId(steps, "group");
    const a = freshId(steps, "step");
    const b = freshId([...steps, { id: a, kind: "agent" }], "step");
    st = { id, kind: "parallel", parallel: [{ id: a, kind: "agent", agent: "", prompt: "{{prev}}" }, { id: b, kind: "agent", agent: "", prompt: "{{prev}}" }] };
  } else st = { id: freshId(steps, "step"), kind: "agent", agent: "", prompt: at === 0 ? "{{input}}" : "{{prev}}" };
  const out = [...steps.slice(0, at), st, ...steps.slice(at)];
  return { steps: out, ref: { stage: at, branch: kind === "parallel" ? 0 : undefined } };
}

/** Adds a parallel branch to an agent stage. */
export function addBranch(steps: WfStep[], stage: number): { steps: WfStep[]; ref: NodeRef } {
  const s = steps[stage];
  const nodes = agentsOf(s);
  const n: WfStep = { id: freshId(steps, "step"), kind: "agent", agent: "", prompt: nodes[0]?.prompt ?? "{{prev}}" };
  const out = steps.map((x, i) => (i === stage ? stageOf(s.kind === "parallel" ? s.id : freshId(steps, "group"), s, [...nodes, n]) : x));
  return { steps: out, ref: { stage, branch: nodes.length } };
}

/** Moves a node: to a gap (a new stage before index `gap`) or into an agent stage (parallel). */
export function moveNode(steps: WfStep[], from: NodeRef, to: { gap: number } | { join: number }): WfStep[] {
  const original = nodeAt(steps, from);
  if (!original || ("join" in to && (to.join === from.stage || original.kind !== "agent"))) return steps;
  const src = steps[from.stage];
  const node = src.kind === "parallel" && !explicitTimeout(original) ? { ...original, timeout: src.timeout } : original;
  const leavesStage = from.branch === undefined || (src.parallel ?? []).length <= 1;
  let rest = removeNode(steps, from);
  const shift = (i: number) => (leavesStage && i > from.stage ? i - 1 : i);
  if ("gap" in to) {
    const at = shift(to.gap);
    return [...rest.slice(0, at), node, ...rest.slice(at)];
  }
  const target = shift(to.join);
  const ts = rest[target];
  if (!ts || ts.kind === "approval") return steps;
  const nodes = [...agentsOf(ts), { ...node, kind: "agent" }];
  rest = rest.map((x, i) => (i === target ? stageOf(ts.kind === "parallel" ? ts.id : freshId(steps, "group"), ts, nodes) : x));
  return rest;
}
