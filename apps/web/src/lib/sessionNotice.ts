import type { SessionEvent } from "../api/types";
import { MODEL_UNAVAILABLE, NO_MODEL, modelFailureReason } from "../format";
import { t } from "../i18n";
import { turnErrorKey } from "./turnError";

// Check only the current agent's turn. The log covers slow retries, reconnects
// and interleaved channel turns without keeping a second list of seen events.
function alreadyNotified(log: readonly SessionEvent[], ev: SessionEvent, type: string) {
  for (let i = log.length - 2; i >= 0; i--) {
    const prev = log[i];
    if (prev.agent !== ev.agent) continue;
    if (prev.type === type) return true;
    if (prev.type === "turn/start" || prev.type === "turn/end") break;
    if (type === "model/switched" && prev.type === "model/chosen") break;
  }
  return false;
}

function brief(text: string) {
  const line = text.trim().replace(/\s+/g, " ");
  return line.length > 160 ? line.slice(0, 159) + "…" : line;
}

function failure(status: string, error: string) {
  if (MODEL_UNAVAILABLE.test(error)) return t("chat.modelUnavailableErr");
  if (NO_MODEL.test(error)) return t("chat.noModelErr");
  const key = status === "blocked" ? "chat.turnBlocked" : status === "incomplete" ? "chat.turnIncomplete" : status === "refused" ? "chat.turnRefused" : "chat.turnFailed";
  const reason = turnErrorKey(error);
  return t(key, { error: reason ? t(reason) : brief(error) || t("err.unknown") });
}

type Notice = { text: string; kind?: "error" };

/** Called only for the latest accepted push in the open chat. Manual settings
 *  confirm at the control, so their session events must stay silent here. */
export function sessionNotice(log: readonly SessionEvent[], { agentName, channel }: { agentName?: string; channel?: boolean } = {}): Notice | undefined {
  const ev = log.at(-1);
  if (!ev) return;
  const d = ev.data ?? {};
  switch (ev.type) {
    case "model/switched":
      if (!ev.agent || alreadyNotified(log, ev, ev.type)) return;
      // The next model can also fail. The reply footer shows the final one.
      return { text: t("chat.modelSwitched", { agent: agentName || ev.agent, reason: modelFailureReason(d.reason) }) };
    case "queue/paused":
      return { text: t("chat.paused") };
    case "queue/resumed":
      return { text: t("chat.resumed") };
    case "notice":
      if (d.text) return { text: brief(String(d.text)), kind: d.rejectedInput ? "error" : undefined };
      return;
    case "turn/error":
    case "turn/end":
      if (ev.type === "turn/end") {
        if (d.status === "cancelled") return channel ? undefined : { text: t("chat.turnCancelled") };
        if (d.status === "blocked" && (d.verification || d.error)) return; // stays in the feed (projection.ts)
        if (!["failed", "blocked", "incomplete", "refused"].includes(d.status)) return;
      }
      if (alreadyNotified(log, ev, "turn/error")) return;
      return { text: failure(d.status, String(d.error || d.text || "")), kind: "error" };
  }
}
