import type { TemplateKey } from "./agentTemplates";

export type ChannelRole = TemplateKey | "protocol" | "onchain" | "governance";

export const channelTemplates = [
  { id: "dev", roles: ["architect", "frontend", "backend", "tester"] },
  { id: "blockchain", roles: ["protocol", "onchain", "governance"] },
  { id: "research", roles: ["researcher", "watch", "data"] },
  { id: "product", roles: ["pm", "userresearch", "uiux"] },
  { id: "content", roles: ["writer", "visual", "social"] },
  { id: "ops", roles: ["sre", "oncall", "incident"] },
] as const satisfies readonly { id: string; roles: readonly ChannelRole[] }[];

export type ChannelTemplate = (typeof channelTemplates)[number];

export function channelTemplate(id?: string) {
  return channelTemplates.find((tpl) => tpl.id === id);
}

export function toggleMember<T>(members: T[], key: T) {
  return members.includes(key) ? members.filter((m) => m !== key) : [...members, key];
}

export function makeOwner<T>(members: T[], key: T) {
  return [key, ...members.filter((m) => m !== key)];
}

/** Agent names double as @mentions, so keep them distinct within the team. */
export function availableName(base: string, taken: Set<string>) {
  let name = base;
  for (let n = 2; taken.has(name.toLowerCase()); n++) name = base + "-" + n;
  return name;
}
