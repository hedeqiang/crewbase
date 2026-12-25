import { API, ApiError, teamOf, type AgentView } from "../api";
import { t } from "../i18n";
import type { CharacterLook } from "./avatarLooks";
import type { ChannelRole } from "./channelTemplates";

export function eligibleMembers(agents: Record<string, AgentView>, team: string) {
  return Object.values(agents)
    .filter((a) => a.kind !== "chat" && !a.primary && !a.ephemeral && teamOf(a) === team)
    .sort((a, b) => a.name.localeCompare(b.name));
}

export type MemberChoice = { id: string } | { role: ChannelRole; name: string; look: CharacterLook };

/** Keep the lead first. Only agents made for this submission are eligible
 * for cleanup, and only if we know there is no channel using them. */
export async function createWithMembers(
  channel: Omit<Parameters<typeof API.createChannel>[0], "members">,
  members: MemberChoice[],
  options: { team?: string; sharedWorkspace?: string },
  progress: (n: number) => void,
) {
  const created: AgentView[] = [];
  const ids: string[] = [];
  let submitting = false;
  try {
    for (const member of members) {
      if ("id" in member) {
        ids.push(member.id);
        continue;
      }
      const key = member.role;
      progress(created.length + 1);
      const agent = await API.createAgent({
        name: member.name,
        role: t(`tpl.${key}.role`),
        instructions: t(`tpl.${key}.instr`),
        template: key,
        ...member.look,
        folder: channel.folder,
        ...options,
      });
      created.push(agent);
      ids.push(agent.id);
    }
    submitting = true;
    const result = await API.createChannel({ ...channel, members: ids });
    return { result, created };
  } catch (e) {
    // A network error can mean the POST succeeded but its response was lost.
    if (!submitting || (e instanceof ApiError && e.status >= 400 && e.status < 500)) {
      await Promise.allSettled(created.map((a) => API.deleteAgent(a.id)));
    }
    throw e;
  }
}
