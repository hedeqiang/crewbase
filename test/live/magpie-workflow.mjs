// Use the same editor operations and save payload as the Web UI, then
// deliver an incident through the hook issued before the edits.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { addBranch, removeNode, workflowDefinition } from "../../apps/web/src/components/settings/wfsteps.ts";

const { base, token, workflow, code } = JSON.parse(readFileSync(0, "utf8"));
assert.equal(new URL(base).hostname, "127.0.0.1");
const url = base + "/api/workflows/" + workflow.id;
const headers = { Authorization: "Bearer " + token, "Content-Type": "application/json" };

async function save(w, expected = 200) {
  const draft = workflowDefinition(w);
  for (const field of ["job", "secret", "hook", "participants", "created"]) assert.ok(!(field in draft), field);
  const res = await fetch(url, { method: "PUT", headers, body: JSON.stringify(draft) });
  assert.equal(res.status, expected);
  const saved = await res.json();
  assert.ok(!saved.secret);
  return saved;
}

const [report] = workflow.steps;
const { steps } = addBranch(workflow.steps, 0);
steps[0].timeout = "90s";
steps[0].parallel[0].timeout = "0";
steps[0].parallel[1].agent = report.agent;
const group = await save({ ...workflow, steps });
assert.deepEqual(group.steps[0].parallel[0], report);
await save({ ...workflow, name: "Outdated" }, 409);
const current = await (await fetch(url, { headers })).json();
assert.equal(current.updated, group.updated);
assert.equal(current.name, workflow.name);
const more = addBranch(current.steps, 0);
const pair = removeNode(more.steps, more.ref);
const single = removeNode(pair, { stage: 0, branch: 1 });
const edited = await save({ ...current, steps: single });
assert.deepEqual(edited.steps, [{ ...report, timeout: "90s" }]);
assert.equal(edited.hook, workflow.hook);
const response = await fetch(base + edited.hook, {
  method: "POST",
  headers: { "X-Crewbase-Secret": workflow.secret, "Content-Type": "application/json" },
  body: JSON.stringify({ input: code }),
});
assert.equal(response.status, 200);
await response.text();
console.log("Web workflow edits preserved checks and timeout, rejected a stale save and delivered the original hook");
