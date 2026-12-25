import { teamOf, type AgentView } from "../api/types.ts";

export function eligibleMembers(agents: Record<string, AgentView>, team: string) {
  return Object.values(agents)
    .filter((a) => a.kind !== "chat" && !a.primary && !a.ephemeral && teamOf(a) === team)
    .sort((a, b) => a.name.localeCompare(b.name));
}

export function toggleMember(members: string[], id: string) {
  return members.includes(id) ? members.filter((m) => m !== id) : [...members, id];
}

export function makeOwner(members: string[], id: string) {
  return [id, ...members.filter((m) => m !== id)];
}
