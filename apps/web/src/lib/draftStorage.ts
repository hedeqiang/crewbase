import type { Quote } from "../api/types";

type Drafts = { drafts: Record<string, string>; replyTo: Record<string, Quote | undefined> };

// The original browser-local text drafts belong to the direct owner.
// Member IDs are unique only on a particular host. Never key by a token.
export function draftStorageKey(me: { id: string; role: string }, host = "") {
  if (!host && me.role === "owner") return "drafts";
  return "drafts." + JSON.stringify([host, me.id]);
}

export function encodeDrafts({ drafts, replyTo }: Drafts) {
  const keep = Object.entries(drafts).filter(([, text]) => text.trim()).slice(-50);
  return JSON.stringify(Object.fromEntries(keep.map(([key, text]) => {
    const reply = replyTo[key];
    return [key, reply ? { text, reply } : text];
  })));
}

export function decodeDrafts(raw: string | null): Drafts {
  const drafts: Drafts["drafts"] = {};
  const replyTo: Drafts["replyTo"] = {};
  try {
    const saved = JSON.parse(raw ?? "{}");
    if (saved && typeof saved === "object" && !Array.isArray(saved)) {
      for (const [key, value] of Object.entries(saved).slice(-50)) {
        if (key === "__proto__") continue;
        if (typeof value === "string") {
          drafts[key] = value;
        } else if (value && typeof value === "object" && "text" in value && typeof value.text === "string" && "reply" in value) {
          const q = value.reply as Quote;
          if (!Number.isSafeInteger(q?.seq) || q.seq <= 0 || typeof q.who !== "string" || typeof q.text !== "string") continue;
          drafts[key] = value.text;
          replyTo[key] = { seq: q.seq, who: q.who, text: q.text };
        }
      }
    }
  } catch {
    // Ignore malformed local storage.
  }
  return { drafts, replyTo };
}
