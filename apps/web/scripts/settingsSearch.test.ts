import assert from "node:assert/strict";
import test from "node:test";
import { catalog } from "../src/i18n.catalog.ts";
import { marketResults } from "../src/components/settings/extensions/marketResults.ts";

test("settings keywords cover visible control names in both languages", () => {
  for (const lang of ["zh", "en"] as const) {
    const labels = catalog(lang);
    const controls = {
      "set.kw.general": ["set.appearance", "set.bubbles", "set.linkCards", "set.studioShortcut", "set.suggest", "mode.sandbox", "mode.ask", "set.defaultModels", "set.license"],
      "set.kw.agentPermissions": ["set.agentPermissions", "appr.always", "set.revoke"],
      "set.kw.models": ["set.providers", "set.routing", "mcat.tab", "set.addProvider"],
      "set.kw.notify": ["nt.when"],
    } as const;
    for (const key of Object.keys(controls) as (keyof typeof controls)[]) {
      const keywords = labels[key]!.toLowerCase().split(",");
      for (const control of controls[key]) {
        const name = labels[control]!;
        assert.ok(keywords.some((word) => word.includes(name.toLowerCase())), `${key} misses ${name}`);
      }
    }
  }
});

test("an app match counts in All and Connectors even when another tab is selected", () => {
  const apps = { kind: "mcp", rows: ["飞书 / Lark CLI"] } as const;
  const sections = [apps, { kind: "mcp", rows: [] } as const];
  for (const kind of ["all", "mcp", "skill"] as const) {
    const { counts, shown } = marketResults(sections, kind);
    assert.deepEqual(counts, { all: 1, mcp: 1, skill: 0, plugin: 0 });
    assert.deepEqual(shown, kind === "skill" ? [] : [apps]);
  }
});

test("a skill library match remains visible without any individual skill matches", () => {
  const library = { kind: "skill", rows: ["library"] } as const;
  const sections = [{ kind: "skill", rows: [] } as const, library, { kind: "plugin", rows: ["plugin"] } as const];
  assert.deepEqual(marketResults(sections, "all").shown, sections.slice(1));
  assert.deepEqual(marketResults(sections, "skill"), {
    counts: { all: 2, mcp: 0, skill: 1, plugin: 1 }, shown: [library],
  });
});
