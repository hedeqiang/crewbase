import assert from "node:assert/strict";
import test from "node:test";
import type { WfStep, Workflow } from "../src/api/types.ts";
import { addBranch, draftAfterSave, insertStep, invalidStepReference, moveNode, removeNode, workflowDefinition } from "../src/components/settings/wfsteps.ts";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { workflowTemplates } = await import("../src/components/settings/workflowTemplates.ts");

const agent = (id: string, prompt = "{{input}}"): WfStep => ({ id, kind: "agent", prompt });

test("a new step cannot silently replace a removed step that is still referenced", () => {
  const removed = removeNode([agent("step1"), agent("step2", "{{ steps.step1 }}")], { stage: 0 });
  const added = insertStep(removed, 0, "agent").steps;
  assert.equal(added[0].id, "step3");
  assert.deepEqual(invalidStepReference(added), { at: { stage: 1 }, id: "step1", source: undefined });
});

test("new groups, branches and approvals reserve IDs used in nested prompts and approval summaries", () => {
  const steps: WfStep[] = [
    { id: "team", kind: "parallel", parallel: [agent("a"), agent("b", "{{steps.approve1}} {{steps.step1}}")] },
    { id: "gate", kind: "approval", approval: { summary: "{{steps.group1}} {{steps.step2}}" } },
  ];
  const group = insertStep(steps, 0, "parallel").steps[0];
  assert.equal(group.id, "group2");
  assert.deepEqual(group.parallel?.map((s) => s.id), ["step3", "step4"]);
  assert.equal(insertStep(steps, 0, "approval").steps[0].id, "approve2");
  assert.equal(addBranch(steps, 0).steps[0].parallel?.[2].id, "step3");
});

test("a delayed first save keeps new edits and the server's assigned ID and version", () => {
  const sent: Workflow = { id: "", name: " Test ", trigger: "daily 08:00", steps: [agent("step1")] };
  const saved: Workflow = { ...sent, id: "w", name: "Test", missPolicy: "ask", updated: "v1" };
  const changed = { ...sent, description: "draft", trigger: "manual", steps: [agent("step1", "more")] };
  const draft = draftAfterSave(sent, changed, saved);
  assert.deepEqual(workflowDefinition(draft), workflowDefinition({ ...changed, name: "Test", id: "w", updated: "v1" }));
  assert.equal(draft.missPolicy, undefined);
  assert.notDeepEqual(workflowDefinition(draft), workflowDefinition(saved));
  const savedAgain = { ...draft, updated: "v2" };
  assert.equal(draftAfterSave(draft, draft, savedAgain), savedAgain);
  assert.deepEqual(draftAfterSave(draft, { ...draft, name: "edited" }, savedAgain), { ...savedAgain, name: "edited" });
});

test("built-in workflows use earlier results, and reordering the daily report flags the writer", () => {
  const templates = workflowTemplates();
  for (const { id, workflow } of templates) assert.equal(invalidStepReference(workflow.steps), null, id);
  const report = templates.find((t) => t.id === "daily-report")!.workflow.steps;
  const moved = moveNode(report, { stage: 0 }, { gap: 2 });
  assert.deepEqual(invalidStepReference(moved), { at: { stage: 0 }, id: "gather", source: 1 });
  assert.equal(invalidStepReference(moveNode(moved, { stage: 1 }, { gap: 0 })), null);
});

test("self references, loops and removed steps are reported on the consuming step", () => {
  const steps = [agent("a", "{{ input }} {{ steps.b }}"), agent("b", "{{prev}}")];
  assert.deepEqual(invalidStepReference(steps), { at: { stage: 0 }, id: "b", source: 1 });
  assert.deepEqual(invalidStepReference(removeNode(steps, { stage: 1 })), { at: { stage: 0 }, id: "b", source: undefined });
  assert.deepEqual(invalidStepReference([agent("a", "{{steps.a}}")]), { at: { stage: 0 }, id: "a", source: 0 });
});

test("parallel branches may reference earlier stages but not siblings or the enclosing group", () => {
  const group = (prompt: string): WfStep => ({ id: "team", kind: "parallel", parallel: [agent("a"), agent("b", prompt)] });
  for (const id of ["a", "team"]) {
    assert.deepEqual(invalidStepReference([group("{{steps." + id + "}}")]), { at: { stage: 0, branch: 1 }, id, source: 0 });
  }
  assert.equal(invalidStepReference([
    agent("pre_1-a"), group("{{steps.pre_1-a}}"), agent("end", "{{steps.team}} {{steps.a}} {{ steps.b }}"),
  ]), null);
});

test("approval summaries obey the same ordering rules as agent prompts", () => {
  const gate: WfStep = { id: "gate", kind: "approval", approval: { summary: "Approve {{steps.a}}?" } };
  assert.deepEqual(invalidStepReference([gate, agent("a")]), { at: { stage: 0 }, id: "a", source: 1 });
  assert.equal(invalidStepReference([agent("a"), gate, agent("next", "{{steps.gate}}")]), null);
});

test("dragging an entire parallel stage preserves every branch and lands in the chosen gap", () => {
  const team: WfStep = { id: "team", kind: "parallel", timeout: "1h", parallel: [agent("a"), agent("b")] };
  const steps = [team, agent("middle"), agent("end", "{{steps.a}} {{steps.team}}")];
  const moved = moveNode(steps, { stage: 0 }, { gap: 2 });
  assert.deepEqual(moved, [steps[1], team, steps[2]]);
  assert.equal(invalidStepReference(moved), null);
  assert.deepEqual(moveNode(steps, { stage: 0 }, { join: 1 }), steps);
});

test("joining two steps exposes a new sibling dependency without losing the original IDs", () => {
  const steps = [agent("group1"), agent("write", "{{steps.group1}}")];
  const joined = moveNode(steps, { stage: 0 }, { join: 1 });
  assert.notEqual(joined[0].id, "group1");
  assert.deepEqual(invalidStepReference(joined), { at: { stage: 0, branch: 0 }, id: "group1", source: 0 });
});
