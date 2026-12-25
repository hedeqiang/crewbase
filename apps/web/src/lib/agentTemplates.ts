// Keys are also used as agent ID hints and by the channel builder.
export const TEMPLATE_CATS = ["general", "dev", "data", "devops", "product", "design", "growth", "sales", "office", "people"] as const;
export type TemplateCat = (typeof TEMPLATE_CATS)[number];

const catalog = [
  { key: "project", cat: "general", color: "#6c6cf0", shape: "hex", face: "smile", apps: ["Notion", "Linear", "Slack"], routine: "daily", extra: true },
  { key: "personal", cat: "general", color: "#ef8a45", shape: "cat", face: "eyes", apps: ["Google Calendar", "Notion"], routine: "daily" },
  { key: "researcher", cat: "general", color: "#6c6cf0", shape: "blob", face: "glasses", apps: ["Brave Search"] },
  { key: "translator", cat: "general", color: "#1fb5a8", shape: "cloud", face: "dots", apps: [] },
  { key: "weekly", cat: "office", color: "#f2b33d", shape: "ticket", face: "eyes", apps: ["Notion", "Slack"], routine: "weekly" },
  { key: "review", cat: "dev", color: "#24b07e", shape: "circle", face: "glasses", apps: ["GitHub", "GitLab"], extra: true },
  { key: "frontend", cat: "dev", color: "#3987e5", shape: "sq", face: "eyes", apps: ["Figma", "GitHub"] },
  { key: "backend", cat: "dev", color: "#8b7cf6", shape: "oct", face: "visor", apps: ["GitHub"] },
  { key: "tester", cat: "dev", color: "#ef8a45", shape: "bean", face: "cyclops", apps: ["GitHub", "Linear"] },
  { key: "architect", cat: "dev", color: "#3a4aa8", shape: "shield", face: "glasses", apps: ["Notion"] },
  { key: "techdocs", cat: "dev", color: "#2db7f5", shape: "ticket", face: "sleepy", apps: ["GitHub", "Notion"] },
  { key: "release", cat: "dev", color: "#5b8def", shape: "star", face: "smile", apps: ["GitHub", "GitLab"] },
  { key: "pr", cat: "dev", color: "#1fb5a8", shape: "pill", face: "glasses", apps: ["GitHub", "GitLab"], routine: "daily" },
  { key: "uiux", cat: "design", color: "#d651c8", shape: "flower", face: "eyes", apps: ["Figma"] },
  { key: "designqa", cat: "design", color: "#f07aa8", shape: "drop", face: "glasses", apps: ["Figma", "Linear"] },
  { key: "uxwriter", cat: "design", color: "#b8314f", shape: "pill", face: "smile", apps: ["Figma"] },
  { key: "visual", cat: "design", color: "#ef8a45", shape: "spark", face: "dots", apps: ["Figma"] },
  { key: "pm", cat: "product", color: "#6c6cf0", shape: "tri", face: "smile", apps: ["Linear", "Notion"] },
  { key: "userresearch", cat: "product", color: "#24b07e", shape: "cat", face: "eyes", apps: ["Notion"] },
  { key: "watch", cat: "product", color: "#8b7cf6", shape: "ghost", face: "cyclops", apps: ["Brave Search"], routine: "weekly" },
  { key: "data", cat: "data", color: "#2db7f5", shape: "hex", face: "glasses", apps: ["Google Sheets"] },
  { key: "metrics", cat: "data", color: "#3987e5", shape: "cloud", face: "glasses", apps: ["Google Sheets"], routine: "daily", extra: true },
  { key: "quality", cat: "data", color: "#8b7cf6", shape: "shield", face: "dots", apps: [], routine: "daily" },
  { key: "writer", cat: "growth", color: "#d651c8", shape: "bean", face: "sleepy", apps: ["Notion"] },
  { key: "social", cat: "growth", color: "#f07aa8", shape: "star", face: "dots", apps: [] },
  { key: "seo", cat: "growth", color: "#8bc34a", shape: "tri", face: "glasses", apps: ["Google Search Console", "Brave Search"], routine: "weekly" },
  { key: "community", cat: "growth", color: "#1fb5a8", shape: "cat", face: "smile", apps: ["Slack", "Discord"], routine: "daily" },
  { key: "campaign", cat: "growth", color: "#f2b33d", shape: "spark", face: "eyes", apps: ["Google Sheets"] },
  { key: "support", cat: "growth", color: "#ef8a45", shape: "cloud", face: "smile", apps: ["Zendesk", "Notion"] },
  { key: "oncall", cat: "devops", color: "#e5484d", shape: "diamond", face: "cyclops", apps: ["Sentry", "Grafana"], routine: "daily" },
  { key: "sre", cat: "devops", color: "#3a4aa8", shape: "oct", face: "visor", apps: ["Grafana"], routine: "weekly" },
  { key: "cicd", cat: "devops", color: "#1fb5a8", shape: "sq", face: "visor", apps: ["GitHub", "GitLab"], routine: "weekly" },
  { key: "security", cat: "devops", color: "#b8314f", shape: "shield", face: "sleepy", apps: ["GitHub"] },
  { key: "incident", cat: "devops", color: "#e5484d", shape: "ghost", face: "eyes", apps: ["Sentry", "Slack"], extra: true },
  { key: "cost", cat: "devops", color: "#24b07e", shape: "circle", face: "dots", apps: ["Google Sheets"], routine: "weekly" },
  { key: "sls", cat: "devops", color: "#1fb5a8", shape: "oct", face: "visor", apps: [], routine: "daily", extra: true },
  { key: "leads", cat: "sales", color: "#2db7f5", shape: "drop", face: "glasses", apps: ["HubSpot", "Brave Search"] },
  { key: "salesbrief", cat: "sales", color: "#24b07e", shape: "ticket", face: "eyes", apps: ["HubSpot", "Google Calendar"] },
  { key: "followup", cat: "sales", color: "#f07aa8", shape: "pill", face: "smile", apps: ["HubSpot", "Gmail"], routine: "daily" },
  { key: "inbox", cat: "office", color: "#ef8a45", shape: "ticket", face: "smile", apps: ["Gmail", "Outlook"], routine: "daily", extra: true },
  { key: "meeting", cat: "office", color: "#6c6cf0", shape: "bean", face: "glasses", apps: ["Notion", "Google Drive"] },
  { key: "lark", cat: "office", color: "#3987e5", shape: "ghost", face: "smile", apps: ["Lark"], routine: "daily" },
  { key: "recruiting", cat: "people", color: "#8b7cf6", shape: "flower", face: "eyes", apps: ["Google Drive"] },
  { key: "interview", cat: "people", color: "#ef8a45", shape: "star", face: "dots", apps: ["Notion"] },
  { key: "onboarding", cat: "people", color: "#24b07e", shape: "cat", face: "smile", apps: ["Notion", "Slack"] },
] as const satisfies readonly {
  key: string;
  cat: TemplateCat;
  color: string;
  shape: string;
  face: string;
  apps: readonly string[];
  routine?: "daily" | "weekly";
  extra?: true;
}[];

export type AgentTemplate = (typeof catalog)[number];
export type TemplateKey = AgentTemplate["key"];
export const TEMPLATES: readonly AgentTemplate[] = catalog;
export const FEATURED: TemplateKey[] = ["project", "sls", "inbox"];

// Only the key and explicit choices survive navigation. Display text follows
// the current locale, while the person's edited instructions remain intact.
export interface Starter {
  key: TemplateKey;
  skills: string[];
  connectors: string[];
  team: string;
  run: boolean;
  frequency: "daily" | "weekly";
  time: string;
}

type Translate = (key: import("../i18n").Key) => string;
export function describeTemplate(x: AgentTemplate, t: Translate) {
  const key = x.key;
  const name = t(`tpl.${key}.name`);
  const first = t(`tpl.${key}.first`);
  const boundary = t(`tm.bound.${x.cat}`);
  const skills = [{ name: `${key}-playbook`, title: t(`tpl.${key}.play`), steps: t(`tpl.${key}.steps`) }];
  if ("extra" in x) {
    skills.push({ name: `${key}-follow-up`, title: t(`tpl.${x.key}.extra`), steps: t(`tpl.${x.key}.extraSteps`) });
  }
  return {
    ...x, name, first, boundary, skills, role: t(`tpl.${key}.role`), summary: t(`tpl.${key}.desc`),
    category: t(`tplcat.${x.cat}`),
    instructions: [t(`tpl.${key}.instr`), t("tm.firstRule") + " " + first, boundary].join("\n\n"),
    job: "routine" in x ? t(`tm.job.${x.key}`) : "",
  };
}

export type Recipe = ReturnType<typeof describeTemplate>;

export function starterFor(x: Recipe, team: string): Starter {
  const frequency = "routine" in x ? x.routine : "daily";
  return {
    key: x.key, team, connectors: [], skills: x.skills.map((s) => s.name),
    run: false, frequency, time: frequency === "weekly" ? "16:00" : "09:00",
  };
}

export function matchesTemplate(x: Recipe, query: string, cat: TemplateCat | "") {
  if (cat && x.cat !== cat) return false;
  const haystack = [x.key, x.cat, x.category, x.name, x.summary, x.first, x.role, x.job, ...x.apps, ...x.skills.map((s) => s.title)].join(" ").toLowerCase();
  return query.trim().toLowerCase().split(/\s+/).every((part) => haystack.includes(part));
}

export function templatePlan(x: Recipe, choice: Starter, setup: "private" | "shared" | "inline", instructions: string, t: Translate) {
  const inline = setup !== "private";
  const selected = x.skills.filter((s) => choice.skills.includes(s.name));
  const skills = inline ? [] : selected.map(({ name, title, steps }) => ({
    name,
    content: `---\nname: ${name}\ndescription: ${JSON.stringify(title)}\n---\n\n# ${title}\n\n${steps}\n\n${x.boundary}\n`,
  }));
  // Schedule.Add activates on creation. Never POST a disabled proposal.
  const routine = setup !== "inline" && x.job && choice.run ? {
    name: x.job,
    prompt: [t("tm.run"), x.job, x.boundary].join("\n"),
    mode: "read-only",
    schedule: (choice.frequency === "weekly" ? "weekly fri " : "daily ") + choice.time,
  } : null;
  const text = inline ? [instructions, ...selected.map((s) => `## ${s.title}\n${s.steps}`)].join("\n\n") : instructions;
  return { instructions: text.trim(), skills, routine };
}

export type TemplatePlan = ReturnType<typeof templatePlan>;
type InstallAPI = Pick<typeof import("../api").API, "agentSkills" | "saveSkill" | "createRoutine" | "routines">;

// A response may be lost after the daemon committed a write. Reconcile on
// retry, never create a second agent or overwrite a workspace skill.
export async function installPlan(api: InstallAPI, agent: string, plan: TemplatePlan, retry = false) {
  if (!agent) throw new Error("Missing agent ID");
  const installed = retry && plan.skills.length ? (await api.agentSkills(agent)).skills : [];
  for (const skill of plan.skills) {
    if (installed.some((s) => s.name === skill.name && s.source === "workspace")) continue;
    await api.saveSkill({ ...skill, agent });
  }
  const job = plan.routine;
  if (!job) return;
  if (retry && (await api.routines()).routines.some((r) =>
    r.agent === agent && r.name === job.name && r.schedule === job.schedule && r.prompt === job.prompt && r.mode === job.mode
  )) return;
  await api.createRoutine({ ...job, agent });
}
