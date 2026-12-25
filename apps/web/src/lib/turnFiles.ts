import type { FeedItem } from "../projection";

// Keep the same scope as the old reply action, including verification-only
// turns. A reply's sequence number is also the origin of a published file.
export function turnOrigins(items: FeedItem[], agent: string) {
  const origins = new Map<string, { ended: string; seq?: number }>();
  function add(item: FeedItem) {
    if (item.superseded) return;
    if (item.k === "agent" && item.agent === agent && item.stats && item.turnInput && item.turnEnded) {
      origins.set(item.turnInput, { ended: item.turnEnded, seq: Number(item.id) });
    } else if (item.k === "sys" && item.verification && item.turnInput && item.ended && !origins.has(item.turnInput)) {
      origins.set(item.turnInput, { ended: item.ended });
    }
  }
  for (const item of items) {
    if (item.k !== "turn") add(item);
    else if (item.agent === agent && !item.superseded) {
      for (const part of item.parts) if (part.k === "msg") add(part.it);
    }
  }
  return origins;
}
