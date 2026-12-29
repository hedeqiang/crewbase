import type { AgentView, SessionEvent, SessionMeta, ToolCall } from "../api/types";

/** Only link to work in a session the caller can actually see. An agent
 * status alone is not evidence of access to that agent's current job. */
export function workElsewhere(a: Pick<AgentView, "id" | "status" | "statusSession" | "session">, sessions: Record<string, SessionMeta>) {
  if ((a.status !== "running" && a.status !== "waiting") || !a.statusSession || a.statusSession === a.session) return;
  const m = sessions[a.statusSession];
  if (!m || (m.kind !== "channel" && !m.agents?.includes(a.id))) return;
  if (m.kind === "subagent") return m.parent && sessions[m.parent] ? m : undefined;
  if (m.kind === "im" || m.kind === "channel" || m.kind === "agent" || m.kind === "routine") return m;
}

export type Activity = "idle" | "thinking" | "executing" | "writing" | "waiting" | "failed" | "paused";

export function agentActivity(agent: Pick<AgentView, "status" | "paused">, approval: boolean, tool: boolean, writing: boolean): Activity {
  if (agent.status === "failed") return "failed";
  if (approval || agent.status === "waiting") return "waiting";
  // Pausing the queue need not interrupt the current turn.
  if (agent.status !== "running") return agent.paused || agent.status === "paused" ? "paused" : "idle";
  if (tool) return "executing";
  return writing ? "writing" : "thinking";
}

type Tool = { id: string; tool: string; arg: string; time: string };
export type ActiveTools = Record<string, { session: string; seq: number; calls: Tool[] } | undefined>;
type Preview = (args: unknown) => string;

// Tool calls can finish out of order. Keep the newest unfinished call
// available to both the sidebar snippet and the avatar.
export function updateTools(prev: ActiveTools, ev: SessionEvent, preview: Preview): ActiveTools {
  const { agent, type, session, seq } = ev;
  if (!agent) return prev;
  const last = prev[agent];
  if (last?.session === session && seq <= last.seq) return prev;
  if (type === "turn/start" || type === "turn/end") {
    if (!last || (type === "turn/end" && last.session !== session)) return prev;
    const next = { ...prev };
    delete next[agent];
    return next;
  }
  let calls = last?.session === session ? last.calls : [];
  if (type === "tool/call") {
    const call: ToolCall | undefined = ev.data?.call;
    if (!call?.id || !call.name) return prev;
    const arg = preview(call.args).replace(/^cd\s+\S*\/workspaces\/[^/\s]+\/?\s*&&\s*/, "");
    calls = [...calls, { id: call.id, tool: call.name, arg, time: ev.time }];
  } else if (type === "tool/result") {
    if (!calls.some((c) => c.id === ev.data?.callId)) return prev;
    calls = calls.filter((c) => c.id !== ev.data.callId);
  } else return prev;
  return { ...prev, [agent]: { session, seq, calls } };
}

// A reload or a gap in the event stream may have missed calls or results.
// Replay only the open turn for agents working in this particular session.
export function restoreTools(prev: ActiveTools, session: string, log: SessionEvent[], agents: Record<string, AgentView>, preview: Preview) {
  let next = prev;
  for (const a of Object.values(agents)) {
    if ((a.status !== "running" && a.status !== "waiting") || (a.statusSession || a.session) !== session) continue;
    let i = log.length - 1;
    while (i >= 0 && !(log[i].agent === a.id && (log[i].type === "turn/start" || log[i].type === "turn/end"))) i--;
    const latest = next[a.id];
    if (i < 0 || (latest?.session === session && latest.seq > log[log.length - 1].seq)) continue;
    // A later push may already have advanced the cursor past a missing
    // call. Replay from scratch, then replace just this agent's entry.
    let rebuilt: ActiveTools = {};
    for (let j = i; j < log.length; j++) {
      const ev = log[j];
      if (ev.agent === a.id) rebuilt = updateTools(rebuilt, ev, preview);
    }
    if (rebuilt[a.id]) next = { ...next, [a.id]: rebuilt[a.id] };
    else if (latest?.session === session) {
      next = { ...next };
      delete next[a.id];
    }
  }
  return next;
}
