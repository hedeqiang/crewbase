import type { ApprovalRequest } from "../api";

// Providers can reuse a call id after reconnect or across conversations.
export function approvalKey(r: Pick<ApprovalRequest, "session" | "callId" | "asked" | "elicit">) {
  return JSON.stringify([r.session, r.callId, r.asked, r.elicit?.workRevision, r.elicit?.questions?.map((q) => q.id)]);
}
