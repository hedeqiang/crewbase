import test from "node:test";
import assert from "node:assert/strict";
import { catalog } from "../src/i18n.catalog.ts";
import { channelTemplate } from "../src/lib/channelTemplates.ts";
import { eligibleMembers, makeOwner, toggleMember } from "../src/lib/channelMembers.ts";
import type { AgentView } from "../src/api/types.ts";

test("existing channels retain their localized openers and manual channels have no template", () => {
  assert.equal(channelTemplate(), undefined);
  assert.equal(channelTemplate("unknown"), undefined);
  for (const id of ["dev", "blockchain", "research", "product", "content", "ops"] as const) {
    assert.equal(channelTemplate(id)?.id, id);
    for (const lang of ["zh", "en"] as const) {
      const strings = catalog(lang);
      for (const key of ["desc", "first", "second"] as const) assert.ok(strings[`nc.${id}.${key}`]);
      assert.ok(strings["nc.manual.first"] && strings["nc.manual.second"]);
    }
  }
});

test("only persistent agents in the current team can be picked as channel members", () => {
  const agents = {
    bravo: { name: "Bravo" }, alpha: { name: "Alpha", team: "default" },
    primary: { primary: true }, chat: { kind: "chat" }, temp: { ephemeral: true },
    other: { name: "Other", team: "design" },
  } as Record<string, AgentView>;
  assert.deepEqual(eligibleMembers(agents, "default"), [agents.alpha, agents.bravo]);
  assert.deepEqual(eligibleMembers(agents, "design"), [agents.other]);
  assert.deepEqual(eligibleMembers(agents, "empty"), []);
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
