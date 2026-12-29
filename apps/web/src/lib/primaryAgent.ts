import type { FeedItem } from "../projection";

// Preserve legacy labels for existing assistants. New ones start with
// a neutral companion label until the owner chooses a name.
export const LEGACY_PRIMARY_ROLE = "规划、协调与验收";
export const PRIMARY_SEED = { name: "主助理", role: "本机操作、系统管理与团队调度" } as const;

type Seeded = { primary?: boolean; introducing?: boolean; name: string; role?: string; serverName?: string };
type Words = { name: string; role: string; companion?: string };

/** Returns a itself unless it is a primary agent still carrying a seeded
 *  value and words is given (the English wording; null in a Chinese
 *  interface). A replaced name keeps the daemon's in serverName: channel
 *  mentions resolve against that one. */
export function localizePrimary<T extends Seeded>(a: T, words: Words | null): T {
  if (!words || !a.primary) return a;
  const role = a.role === PRIMARY_SEED.role || a.role === LEGACY_PRIMARY_ROLE;
  if (a.name === "搭档" && words.companion) {
    return { ...a, name: words.companion, serverName: a.name, ...(role ? { role: words.role } : null) };
  }
  const name = a.name === PRIMARY_SEED.name;
  if (!name && !role) return a;
  return { ...a, ...(name ? { name: words.name, serverName: a.name } : null), ...(role ? { role: words.role } : null) };
}

/** The same for a map of agents; the map itself when nothing changes. */
export function localizePrimaries<T extends Seeded>(agents: Record<string, T>, words: Words | null): Record<string, T> {
  if (!words) return agents;
  let out = agents;
  for (const id in agents) {
    const next = localizePrimary(agents[id], words);
    if (next === agents[id]) continue;
    if (out === agents) out = { ...agents };
    out[id] = next;
  }
  return out;
}

/** The first meeting can use the whole window while the list has no
 * other conversations to reach. Temporary workers have no sidebar row. */
export function soloMeeting(s: {
  current: string | null;
  agents: Record<string, { primary?: boolean; introducing?: boolean; session: string; ephemeral?: boolean }>;
  sessions: Record<string, { kind: string }>;
}) {
  const rows = Object.values(s.agents).filter((a) => !a.ephemeral);
  return rows.length === 1 && !!rows[0].primary && !!rows[0].introducing && rows[0].session === s.current &&
    !Object.values(s.sessions).some((m) => m.kind === "channel" || m.kind === "im");
}

/** Only the first direct session may request a model-generated opening.
 * Once the owner speaks the ordinary feed takes over, even without a name. */
export function meetingView(agent: Seeded & { session: string }, sid: string, events: { type: string }[]) {
  if (!agent.primary || !agent.introducing || agent.session !== sid) return null;
  if (events.some((e) => e.type === "message/user")) return null;
  if (events.some((e) => e.type === "message/assistant")) return "greeted";
  if (events.some((e) => e.type === "turn/end" || e.type === "input/cancelled")) return "retry";
  return "new";
}

/** Use the turn's purpose, not a fixed number of messages. A real task
 * keeps its controls even when the companion still has no name. */
function meetingReply(turn: Extract<FeedItem, { k: "turn" }>) {
  if (turn.greeting) return true;
  let personalized = false;
  for (const part of turn.parts) {
    if (part.k === "msg") continue;
    if (part.k !== "steps") return false;
    for (const step of part.steps) {
      if (step.call.name !== "personalize" || step.result?.isError) return false;
      personalized = true;
    }
  }
  return personalized;
}

/** Preserve the uncluttered opening in history. A subsequent preference
 * edit in an established conversation is an ordinary reply. */
export function meetingLayout(agent: Seeded & { session: string }, sid: string, items: FeedItem[]) {
  if (!agent.primary || agent.session !== sid) return;
  const replies = new Set<string>();
  for (const it of items) {
    if (it.k !== "turn" || it.superseded) continue;
    if (meetingReply(it) && (it.greeting || agent.introducing || replies.size > 0)) replies.add(it.id);
    else if (!it.open) return { replies, composer: false };
  }
  return { replies, composer: !!agent.introducing };
}
