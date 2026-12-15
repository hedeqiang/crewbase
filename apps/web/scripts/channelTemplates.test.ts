import test from "node:test";
import assert from "node:assert/strict";
import { catalog } from "../src/i18n.catalog.ts";
import { availableName, channelTemplate, channelTemplates, makeOwner, toggleMember } from "../src/lib/channelTemplates.ts";

test("built-in channels have distinct roles, localized instructions and editable starters", () => {
  const ids = new Set(channelTemplates.map((tpl) => tpl.id));
  assert.equal(ids.size, channelTemplates.length);
  for (const id of ["dev", "blockchain", "research"]) assert.ok(channelTemplate(id));
  assert.equal(channelTemplate(), undefined);
  assert.equal(channelTemplate("unknown"), undefined);
  for (const { id, roles } of channelTemplates) {
    assert.ok(roles.length >= 2);
    assert.equal(new Set(roles).size, roles.length);
    for (const lang of ["zh", "en"] as const) {
      const strings = catalog(lang);
      for (const key of ["name", "desc", "first", "second"]) assert.ok(strings[`nc.${id}.${key}`]);
      for (const role of roles) {
        for (const key of ["name", "role", "instr"]) assert.ok(strings[`tpl.${role}.${key}`]);
      }
    }
  }
});

test("changing and removing the channel owner preserves the other members' order", () => {
  const initial = ["architect", "frontend", "backend"];
  const next = makeOwner(initial, "backend");
  assert.deepEqual(next, ["backend", "architect", "frontend"]);
  assert.deepEqual(makeOwner(next, "backend"), next);
  const remaining = toggleMember(next, "backend");
  assert.deepEqual(remaining, ["architect", "frontend"]);
  assert.deepEqual(toggleMember(remaining, "backend"), initial);
});

test("repeat templates keep distinct names usable for mentions", () => {
  const taken = new Set(["architect", "architect-2", "架构师"]);
  assert.equal(availableName("Architect", taken), "Architect-3");
  assert.equal(availableName("架构师", taken), "架构师-2");
  assert.equal(availableName("测试", taken), "测试");
});
