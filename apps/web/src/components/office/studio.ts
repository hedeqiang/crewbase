import type { Lang } from "../../i18n";
import type { AgentView, ApprovalRequest } from "../../api/types";
import { agentActivity } from "../../lib/agentActivity.ts";
import { liveMember, zones, type Area, type Member } from "./layout.ts";

// Whitelist scene fields. In particular, the queue and tool calls can contain
// private task text, and the studio only needs their state.
export function studioMember(a: AgentView, color: string, approval: ApprovalRequest | undefined,
  executing: boolean, writing: boolean): Member {
  const { id, name, role, session, status } = liveMember(a, color, approval);
  const agent = { id, shape: a.shape, face: a.face, session: a.session, status: a.status, statusSession: a.statusSession,
    paused: a.paused, introducing: a.introducing, queue: { length: a.queue?.length ?? 0 } };
  return { id, name, role, color, session, status, agent, activity: agentActivity(a, !!approval, executing, writing) };
}

// Only restore persistent room views, never a transient interaction.
export function savedView(view?: string): Area {
  return zones.find(zone => zone === view) ?? "all";
}

export type StudioScene = {
  team: string; lang: Lang; connected: boolean;
  members: Member[];
  completed?: { id: string };
};
export type StudioRequest = { action: "ready" | "closed" | "create" | "open" | "draft"; session?: string; text?: string };
export type StudioState = { pinned: boolean; view: string; suspended: boolean };
export type StudioCommand = "ready" | "pin" | "view" | "open" | "create" | "draft";
export interface StudioBridge {
  command: (action: StudioCommand, session?: string, text?: string) => Promise<StudioState>;
  onState: (receive: (state: StudioState) => void) => () => void;
  onScene: (receive: (scene: StudioScene) => void) => () => void;
}
declare global {
  interface Window {
    crewbaseStudio?: StudioBridge;
  }
}

export type WindowControls = StudioState & { togglePin: () => void; remember: (view: string) => void };
