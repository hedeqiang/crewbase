import test from "node:test";
import assert from "node:assert/strict";
import { catalog, type Key } from "../src/i18n.catalog.ts";
import {
  describeTemplate, FEATURED, installPlan, matchesTemplate, starterFor,
  TEMPLATE_CATS, TEMPLATES, templatePlan,
} from "../src/lib/agentTemplates.ts";
import { channelTemplates } from "../src/lib/channelTemplates.ts";

function translator(lang: "zh" | "en") {
  const strings = catalog(lang);
  return (key: Key) => {
    const text = strings[key];
    assert.ok(text?.trim(), lang + " " + key);
    return text!;
  };
}
const t = translator("en");
const sls = describeTemplate(TEMPLATES.find((x) => x.key === "sls")!, t);

test("the catalog covers the featured, category and channel selections in both languages", () => {
  const keys = new Set<string>(TEMPLATES.map((x) => x.key));
  assert.equal(keys.size, TEMPLATES.length);
  assert.deepEqual(new Set(TEMPLATES.map((x) => x.cat)), new Set(TEMPLATE_CATS));
  assert.equal(new Set(FEATURED).size, FEATURED.length);
  for (const key of FEATURED) assert.ok(keys.has(key));
  for (const channel of channelTemplates) {
    if (channel.id !== "blockchain") for (const role of channel.roles) assert.ok(keys.has(role), role);
  }
  for (const lang of ["zh", "en"] as const) {
    const translate = translator(lang);
    const skills = new Set<string>();
    const names = new Set<string>();
    for (const x of TEMPLATES) {
      const recipe = describeTemplate(x, translate);
      assert.ok(!names.has(recipe.name) && recipe.name.length <= 24, recipe.name);
      names.add(recipe.name);
      assert.ok(recipe.role.length <= 16, recipe.role);
      assert.ok(recipe.instructions.includes(recipe.first));
      assert.ok(recipe.instructions.includes(recipe.boundary));
      const draft = starterFor(recipe, "team-a");
      assert.deepEqual(draft.connectors, []);
      assert.equal(draft.run, false);
      const plan = templatePlan(recipe, draft, "private", "my own text", translate);
      assert.equal(plan.routine, null);
      assert.equal(plan.instructions, "my own text");
      assert.ok(plan.skills.length > 0);
      for (const { name, content } of plan.skills) {
        assert.match(name, /^[a-z][a-z-]+$/);
        assert.ok(!skills.has(name));
        skills.add(name);
        assert.ok(content.startsWith(`---\nname: ${name}\ndescription: `));
        assert.ok(content.includes(recipe.boundary));
      }
      const job = templatePlan(recipe, { ...draft, run: true }, "private", "", translate).routine;
      assert.equal(!!job, "routine" in x);
      if (job) {
        assert.equal(job.mode, "read-only");
        assert.ok(job.prompt.includes(recipe.job));
        assert.equal(job.schedule, draft.frequency === "weekly" ? "weekly fri 16:00" : "daily 09:00");
      }
    }
  }
});

test("search combines category and all keywords across languages, apps and skills", () => {
  assert.ok(matchesTemplate(sls, "  sLS   ALIYUN ", "devops"));
  assert.ok(!matchesTemplate(sls, "SLS", "dev"));
  assert.ok(!matchesTemplate(sls, "SLS nonexistent", ""));
  const project = describeTemplate(TEMPLATES.find((x) => x.key === "project")!, translator("zh"));
  assert.ok(matchesTemplate(project, "slack 项目 " + project.skills[1].title, ""));
});

test("inline setup keeps only chosen playbooks and respects device limits", () => {
  const choice = { ...starterFor(sls, "default"), skills: [sls.skills[1].name], run: true };
  for (const setup of ["inline", "shared"] as const) {
    const plan = templatePlan(sls, choice, setup, "edited", t);
    assert.deepEqual(plan.skills, []);
    assert.ok(plan.instructions.startsWith("edited"));
    assert.ok(!plan.instructions.includes(sls.skills[0].steps));
    assert.ok(plan.instructions.includes(sls.skills[1].steps));
    assert.equal(!!plan.routine, setup === "shared");
  }
  const none = templatePlan(sls, { ...choice, skills: [], run: false }, "private", "edited", t);
  assert.deepEqual(none, { skills: [], routine: null, instructions: "edited" });
});

test("setup retries only unfinished agent-scoped writes after a partial failure or lost reply", async () => {
  const choice = { ...starterFor(sls, "default"), run: true, time: "08:05" };
  const plan = templatePlan(sls, choice, "private", "edited", t);
  const saved: string[] = [];
  const routines: object[] = [];
  let interrupted = true;
  const api = {
    async agentSkills(agent: string) {
      assert.equal(agent, "one");
      return { skills: [...saved.map((name) => ({ name, source: "workspace" })), { name: sls.skills[1].name, source: "global" }] };
    },
    async saveSkill({ name, agent }: { name: string; agent?: string }) {
      assert.equal(agent, "one");
      if (saved.length && interrupted) {
        interrupted = false;
        throw new Error("interrupted");
      }
      saved.push(name);
      return { name, dir: "" };
    },
    async routines() {
      return { routines: [...routines, { ...plan.routine, agent: "two" }] };
    },
    async createRoutine(job: object) {
      routines.push(job);
      throw new Error("lost response");
    },
  } as Parameters<typeof installPlan>[0];
  await assert.rejects(installPlan(api, "", plan), /Missing agent/);
  await assert.rejects(installPlan(api, "one", plan), /interrupted/);
  assert.deepEqual(routines, []);
  await assert.rejects(installPlan(api, "one", plan, true), /lost response/);
  await installPlan(api, "one", plan, true);
  assert.deepEqual(saved, choice.skills);
  assert.deepEqual(routines, [{ ...plan.routine, agent: "one" }]);
});
