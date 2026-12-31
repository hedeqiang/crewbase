import type { ImGroupAgents } from "../../api/admin";
import type { AgentView, ImGateway, LarkAuthInfo } from "../../api";

export function validGroupId(id: string) {
  return /^oc_[a-zA-Z0-9_-]+$/.test(id);
}

export function unrestricted(g: ImGateway) {
  return !g.chatMode && !g.briefOnly && !g.allowChats?.length;
}

// The platform directory is for names and discovery only. A bot being in
// a chat does not mean that chat is authorized to use this gateway.
export function groupIds(g: ImGateway): string[] {
  if (g.chatMode === "private") return [];
  const others = unrestricted(g) ? Object.keys(g.chatUsers ?? {}) : g.allowChats ?? [];
  return [...new Set([g.channel, ...others].filter(Boolean))];
}

export function perGroup(g: ImGateway) {
  return Object.keys(g.chatUsers ?? {}).length > 0;
}

export function groupMembers(g: ImGateway, id: string): string[] {
  if (!perGroup(g)) return g.allowUsers;
  const allowed = new Set(g.chatUsers?.[id] ?? []);
  return g.allowUsers.filter((user) => allowed.has(user));
}

// The first explicit member rule switches ALL groups to deny-by-default.
// Preserve the existing grants in every other group when making that switch.
export function groupPatch(g: ImGateway, id: string, members: string[] | null) {
  const groups = groupIds(g);
  const adding = !groups.includes(id);
  const patch: Pick<ImGateway, "allowChats" | "chatUsers"> = {};
  if (adding) patch.allowChats = [...groups, id];
  const explicit = perGroup(g);
  if (explicit || members !== null) {
    if (!adding && !explicit && unrestricted(g)) patch.allowChats = groups;
    const chatUsers = explicit ? { ...g.chatUsers } : Object.fromEntries(groups.map((chat) => [chat, g.allowUsers]));
    chatUsers[id] = (members ?? []).filter((member) => g.allowUsers.includes(member));
    patch.chatUsers = chatUsers;
  }
  return patch;
}

// A newly selected open_id must pass both the bot and group checks. Keep
// dormant grants in other groups and inherited approval rights from becoming
// active as a side effect of adding a member to this group.
export function groupAccessPatch(g: ImGateway, id: string, selected: string[]): Partial<ImGateway> {
  const members = [...new Set(selected)];
  const existing = new Set(g.allowUsers);
  const added = new Set(members.filter((user) => !existing.has(user)));
  const inherit = !perGroup(g) && !added.size && members.length === existing.size;
  const patch = groupPatch(g, id, inherit ? null : members);
  if (!added.size || !patch.chatUsers) return patch;
  for (const [chat, users] of Object.entries(patch.chatUsers)) {
    patch.chatUsers[chat] = chat === id ? members : users.filter((user) => !added.has(user));
  }
  return {
    ...patch,
    allowUsers: [...g.allowUsers, ...added],
    approvers: (g.approvers ?? g.allowUsers).filter((user) => !added.has(user)),
  };
}

export function splitMemberIds(text: string): string[] {
  return [...new Set(text.split(/[\s,，]+/).filter(Boolean))];
}

export function removeGroupPatch(g: ImGateway, id: string) {
  if (id === g.channel || !groupIds(g).includes(id)) throw new Error("Invalid group removal");
  const patch: Pick<ImGateway, "allowChats" | "chatUsers" | "primaryGroups"> = {
    allowChats: groupIds(g).filter((chat) => chat !== id),
  };
  if (perGroup(g)) {
    const chatUsers = { ...g.chatUsers };
    delete chatUsers[id];
    // An empty map would grant everyone on the bot's list access again.
    patch.chatUsers = Object.keys(chatUsers).length ? chatUsers : { [g.channel]: [] };
  }
  if (g.primaryGroups?.includes(id)) patch.primaryGroups = g.primaryGroups.filter((chat) => chat !== id);
  return patch;
}


export type ChatMode = NonNullable<ImGateway["chatMode"]>;
export type Destination = NonNullable<ImGateway["notifyTarget"]>;

export function hasPrivateChat(g: ImGateway) {
  return g.chatMode === "private" || g.chatMode === "both";
}

export function notificationTarget(mode: ChatMode | undefined, value?: Destination): Destination {
  if (value === "private") return mode === "groups" ? "off" : value;
  if (value === "off") return value;
  return mode === "private" ? "off" : "group";
}

// The CLI's open_id belongs to a single app on a single platform.
export function matchingOpenId(auth: LarkAuthInfo | null, appId: string, region?: string) {
  return auth?.appId && auth.appId === appId.trim() && (auth.brand === "lark" ? "intl" : "cn") === region ? auth.openId : undefined;
}

export type MemberRole = "none" | "chat" | "approve";

// A single role change is one write. Never grant approval by adding a
// member or leave approval behind after revoking their chat permission.
export function changeMemberRole(users: string[], approvers: string[] | undefined, id: string, role: MemberRole) {
  const next = new Set(users);
  const approvals = new Set(approvers);
  if (role === "none") next.delete(id);
  else next.add(id);
  if (role === "approve") approvals.add(id);
  else approvals.delete(id);
  return { users: [...next], approvers: approvers && [...approvals].filter((user) => next.has(user)) };
}

export function eligibleAgents(g: ImGateway, agents: AgentView[]) {
  return agents.filter((a) => !a.primary && !a.ephemeral && a.kind !== "chat" && (!g.team || (a.team || "default") === g.team));
}

export function groupDefault(g: ImGateway, rule: ImGroupAgents, agents: AgentView[]) {
  const id = rule.defaultAgent ?? g.defaultAgent;
  return id && (!rule.allowed || rule.allowed.includes(id)) ? agents.find((a) => a.id === id) : undefined;
}

// Explicit mention-only is distinct from inheriting a bot with no default.
export function groupRouting(g: ImGateway, rule: ImGroupAgents, agents: AgentView[]) {
  const ids = rule.allowed && new Set(rule.allowed);
  const available = ids ? agents.filter((a) => ids.has(a.id)) : agents;
  const count = available.length;
  const mode = !count ? "empty" : rule.defaultAgent === "" ? "manual" : count === 1 ? "single" : "smart";
  const agent = mode === "single" ? available[0] : groupDefault(g, rule, agents);
  return { mode, agent, count };
}

// Revoking a fallback must not also force the group into mention-only mode.
export function toggleGroupAgent(rule: ImGroupAgents, agents: AgentView[], id: string): ImGroupAgents {
  const allowed = new Set(rule.allowed ?? agents.map((a) => a.id));
  if (allowed.has(id)) allowed.delete(id);
  else allowed.add(id);
  if (rule.defaultAgent === id && !allowed.has(id)) return { allowed: [...allowed] };
  return { ...rule, allowed: [...allowed] };
}
