import test from "node:test";
import assert from "node:assert/strict";
import { settingsProviders, type ComfyStatus } from "../src/lib/comfyUI.ts";

const status: ComfyStatus = {
  phase: "idle", installed: false, uv: true, downloaded: 0, totalBytes: 100,
  endpoint: "http://127.0.0.1:8188", model: "ltx", modelName: "LTX",
};
const live = {
  id: "comfyui", kind: "local", endpoint: status.endpoint,
  models: [{ id: "ltx", enabled: false, provider: "comfyui", contextWindow: 0 }],
};

test("ComfyUI settings remain available without registering an offline model", () => {
  const registry = [{ id: "ollama", kind: "local", models: [] }];
  for (const state of [status, { ...status, installed: true }]) {
    const { rows, managed } = settingsProviders(registry, state);
    assert.equal(managed, state);
    assert.deepEqual(rows.map((p) => p.id), ["ollama", "comfyui"]);
    assert.deepEqual(rows[1].models, []);
  }
  assert.equal(registry.length, 1);
  assert.deepEqual(settingsProviders(registry).rows, registry);
});

test("discovery reuses ComfyUI in place and preserves model switches", () => {
  for (const phase of ["running", "external"] as const) {
    const { rows } = settingsProviders([live], { ...status, phase });
    assert.deepEqual(rows, [live]);
  }
  const { rows } = settingsProviders([live], { ...status, phase: "stopping" });
  assert.deepEqual(rows[0].models, []);
  assert.equal(live.models.length, 1);
});

test("a different endpoint or custom API named comfyui keeps its own settings", () => {
  for (const provider of [{ ...live, kind: "api" }, { ...live, endpoint: "http://127.0.0.1:8099" }]) {
    const { rows, managed } = settingsProviders([provider], status);
    assert.equal(managed, undefined);
    assert.deepEqual(rows, [provider]);
  }
});
