import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";
import type { AgentView, ModelsResponse } from "../src/api.ts";

enableTsResolve();
const { activeModel, quotaWarning } = await import("../src/format.ts");
const { getLang, loadLang } = await import("../src/i18n.ts");
await loadLang(getLang());

test("reported quota does not override the selected model, but disabled models are skipped", () => {
  const first = { provider: "first", model: "default" };
  const spare = { provider: "spare", model: "default" };
  const agent = { models: [first, spare] } as AgentView;
  const models: ModelsResponse = {
    providers: [
      { id: "first", kind: "api", models: [{ id: "default", provider: "first", contextWindow: 8192, enabled: true }], quota: { known: true, remaining: 0 } },
      { id: "spare", kind: "api", models: [] },
    ],
  };
  assert.ok(quotaWarning(models, first));
  assert.deepEqual(activeModel(models, agent), first);
  models.providers[0].models[0].enabled = false;
  assert.deepEqual(activeModel(models, agent), spare);
});

test("a gateway quota warning only applies to the model whose allowance ran out", () => {
  const quota = { known: true, remaining: 0 };
  const models: ModelsResponse = {
    providers: [{ id: "gateway", kind: "gateway", models: [], quota, modelQuota: { one: quota } }],
  };
  assert.ok(quotaWarning(models, { provider: "gateway", model: "one" }));
  assert.equal(quotaWarning(models, { provider: "gateway", model: "two" }), null);
});
