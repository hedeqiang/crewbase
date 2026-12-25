import test from "node:test";
import assert from "node:assert/strict";
import type { AgentView, DataSourceView } from "../src/api.ts";
import { enableTsResolve } from "./test-resolve.mjs";
import { accessChanges, accessDraft, accessPatch, allowed, changeMembers, filterRoster, rosterFor, selectedMembers, toggleAutomatic } from "../src/components/settings/datasources/access.ts";

enableTsResolve();

test("new and legacy unrestricted sources allow all agents until an individual is unchecked", () => {
  const fresh = accessDraft({});
  assert.deepEqual(fresh, accessDraft({ agents: [] }));
  const after = changeMembers(fresh, ["ops"], false);
  const patch = accessPatch(after);
  assert.deepEqual(patch, { agents: [], excludedAgents: ["ops"], disableAgentAccess: false });
  assert.equal(allowed({ enabled: true, ...patch }, "ops"), false);
  assert.equal(allowed({ enabled: true, ...patch }, "new-agent"), true);
  assert.deepEqual(accessDraft(patch), after);
  assert.deepEqual(changeMembers(after, ["ops"], true), fresh);
  assert.deepEqual(accessChanges(fresh, after, []), { added: [], removed: ["ops"], changed: true });
});

test("turning off automatic grants preserves existing selections, including hidden agents", () => {
  const roster = ["first", "hidden", "second"];
  const initial = accessDraft({ excludedAgents: ["hidden"] });
  const fixed = toggleAutomatic(initial, roster);
  assert.deepEqual(selectedMembers(fixed, roster), selectedMembers(initial, roster));
  assert.deepEqual(accessPatch(fixed).agents, ["first", "second"]);
  assert.deepEqual(toggleAutomatic(fixed, roster), initial);
  const empty = accessPatch(changeMembers(fixed, ["first", "second"], false));
  assert.equal(empty.disableAgentAccess, true);
  assert.equal(allowed({ ...empty, enabled: true }, "new"), false);
  assert.deepEqual(accessDraft(empty), { automatic: false, exceptions: [] });
});

test("a fixed list of every current agent is different from granting future agents access", () => {
  const ids = ["alpha", "bravo"];
  const all = accessDraft({});
  const fixed = accessDraft({ agents: ids });
  assert.deepEqual(accessChanges(all, fixed, ids), { added: [], removed: [], changed: true });
  assert.equal(accessChanges(fixed, accessDraft({ agents: [...ids].reverse() }), ids).changed, false);
  assert.equal(allowed({ enabled: true, agents: ids }, "charlie"), false);
  assert.equal(allowed({ enabled: true, agents: [] }, "charlie"), true);
  assert.equal(allowed({ enabled: false, agents: ids }, "alpha"), false);
  assert.equal(allowed({ enabled: false }, "alpha"), false);
  assert.equal(allowed({ enabled: true }, ""), false);
});

test("filtered bulk changes cover the entire matching roster and preserve unavailable IDs", () => {
  const agents = Array.from({ length: 2500 }, (_, i) => ({
    id: "agent-" + i, name: "助手 " + i, folder: i % 2 ? "研发" : "运营", role: i % 3 ? "SLS logs" : "DB",
  })) as AgentView[];
  const before = accessDraft({ agents: ["missing", "agent-0", "agent-1", "agent-1"] });
  const rows = rosterFor(agents, before.exceptions);
  assert.equal(rows.length, 2501);
  const selected = new Set(before.exceptions);
  assert.deepEqual(filterRoster(rows, " @MISSing ", "", "selected", selected), [{ id: "missing", name: "" }]);
  assert.deepEqual(filterRoster(rows, "助手 1", "研发", "selected", selected).map((r) => r.id), ["agent-1"]);
  const matches = filterRoster(rows, "sls", "研发", "unselected", selected).map((r) => r.id);
  assert.equal(matches.length, 832);
  const after = changeMembers(before, matches, true);
  assert.deepEqual(accessChanges(before, after, rows.map((r) => r.id)), { added: matches, removed: [], changed: true });
  assert.deepEqual(accessPatch(changeMembers(after, matches, false)).agents, ["missing", "agent-0", "agent-1"]);
  assert.equal(after.automatic, false);
  assert.deepEqual(accessChanges(after, before, []).removed, matches);
});

test("saving a different setting cannot restore agents revoked while a dialog was open", async (ctx) => {
  const { DataSourcesAPI } = await import("../src/api.ts");
  const { updateSource } = await import("../src/components/settings/datasources/updateSource.ts");
  const source = { id: "db", name: "Orders", driver: "sqlite", agents: ["alpha", "bravo"], updatedAt: "2026-04-05T01:02:03Z" } as DataSourceView;
  const current = { ...source, agents: ["bravo"], lastStatus: "ok" };
  ctx.mock.method(DataSourcesAPI, "get", async () => ({ datasource: current }));
  const save = ctx.mock.method(DataSourcesAPI, "update", async () => ({ datasource: current }));
  await assert.rejects(updateSource(source, { denyTables: ["audit"] }));
  await assert.rejects(updateSource({ ...source, agents: current.agents, updatedAt: "2026-04-04T01:02:03Z" }, { agents: [] }));
  assert.equal(save.mock.callCount(), 0);
  await updateSource({ ...source, agents: current.agents }, { denyTables: ["audit"] });
  assert.deepEqual(save.mock.calls[0].arguments, ["db", { ...current, denyTables: ["audit"] }]);
});
