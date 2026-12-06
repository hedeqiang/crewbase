import type { AgentView } from "../api";

/** Detail of a waiting agent that asks a person to take over its browser. */
export function takeoverReason(a?: AgentView): string | null {
  if (!a || a.status !== "waiting" || !a.detail?.startsWith("takeover:")) return null;
  return a.detail.slice("takeover:".length) || "login";
}
