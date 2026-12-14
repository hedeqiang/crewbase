import { teamOf, type AgentView } from "../api/types";

export const LEAD_TEMPLATE = { key: "lead", cat: "general", color: "#3b32c4", shape: "hex", face: "smile", mode: "sandbox", instr: true } as const;

// A previous private bot and its records stay with their owner. Display names
// are editable, so they must never decide whose history is shown.
export function workAgent(s: { agents: Record<string, AgentView>; team: string }) {
  const members = Object.values(s.agents).filter((a) => !a.ephemeral && teamOf(a) === s.team);
  return members.find((a) => a.kind === "assistant") ?? members.find((a) => !a.kind && a.template === LEAD_TEMPLATE.key);
}
