import assert from "node:assert/strict";
import test from "node:test";
import type { ModelsResponse } from "../src/api/types.ts";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { parseRef, refString } = await import("../src/api.ts");
const { routineModels, routineModelPatch } = await import("../src/lib/routineModel.ts");

const cloud = { provider: "gateway", model: "vendor/chat@500k" };
const local = { provider: "local", model: "small" };
const models: ModelsResponse = {
  providers: [
    { id: cloud.provider, kind: "gateway", models: [
      { provider: cloud.provider, id: cloud.model, contextWindow: 500000, enabled: true, efforts: ["low", "high"] },
      { provider: cloud.provider, id: "disabled", contextWindow: 0, enabled: false },
      ...["image", "video", "embedding"].map((kind) => ({ provider: cloud.provider, id: kind, contextWindow: 0, enabled: true, kind })),
    ] },
    { id: local.provider, kind: "local", models: [{ provider: local.provider, id: local.model, contextWindow: 4096, enabled: true, efforts: [] }] },
  ],
};

test("model references keep gateway suffixes and separate only known reasoning levels", () => {
  for (const effort of [undefined, "minimal", "high", "ultra", "persistent"]) {
    const ref = { ...cloud, effort };
    assert.deepEqual(parseRef(refString(ref)), ref);
  }
  assert.deepEqual(parseRef("api/chat@high"), { provider: "api", model: "chat", effort: "high" });
  assert.equal(parseRef("invalid"), null);
});

test("routine choices are enabled chat models and respect local-only routing", () => {
  const value = refString({ ...cloud, effort: "high" });
  const available = routineModels(models, [cloud, local], value);
  assert.deepEqual(available.options.map((m) => m.ref), [cloud, local]);
  assert.equal(available.base, refString(cloud));
  assert.equal(available.effort, "high");
  assert.deepEqual(available.selected?.info.efforts, ["low", "high"]);
  assert.equal(routineModels(models, [], "").localOnly, false);
  for (const order of [[local], [{ provider: "offline", model: "missing" }]]) {
    const restricted = routineModels(models, order, value);
    assert.deepEqual(restricted.options.map((m) => m.ref), [local]);
    assert.equal(restricted.selected, undefined);
  }
});

test("an unavailable saved model is preserved until explicitly replaced or cleared", () => {
  const old = "gateway/disabled@high";
  assert.equal(routineModels(models, undefined, old).selected, undefined);
  assert.deepEqual(routineModelPatch(old, old), {});
  assert.deepEqual(routineModelPatch(old, ""), { model: "" });
  assert.deepEqual(routineModelPatch(old, "local/small"), { model: "local/small" });
  assert.deepEqual(routineModelPatch(undefined, ""), {});
});
