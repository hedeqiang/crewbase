import type { SessionEvent, StreamChunk } from "../api/types";

export interface StreamBuf {
  text: string;
  thinking: string;
}

type Streams = Record<string, StreamBuf>;

// A terminal event supersedes both the text on screen and any chunks
// waiting for the next frame. Always discard the two together.
export function createStreamBuffer(commit: (update: (prev: Streams) => Streams) => void) {
  const pending = new Map<string, StreamBuf>();
  let frame: number | undefined;

  function flush() {
    frame = undefined;
    if (!pending.size) return;
    commit((prev) => {
      const next = { ...prev };
      for (const [key, delta] of pending) {
        const old = prev[key];
        next[key] = { text: (old?.text ?? "") + delta.text, thinking: (old?.thinking ?? "") + delta.thinking };
      }
      pending.clear();
      return next;
    });
  }

  function push({ session, agent, chunk }: StreamChunk) {
    if ((chunk.type !== "text" && chunk.type !== "thinking") || !chunk.text) return;
    const key = session + "|" + agent;
    const delta = pending.get(key) ?? { text: "", thinking: "" };
    delta[chunk.type] += chunk.text;
    pending.set(key, delta);
    if (frame !== undefined) return;
    if (typeof requestAnimationFrame === "function") frame = requestAnimationFrame(flush);
    else flush();
  }

  function discard(streams: Streams, match: (key: string) => boolean): Streams {
    for (const key of pending.keys()) if (match(key)) pending.delete(key);
    if (!pending.size && frame !== undefined) {
      cancelAnimationFrame(frame);
      frame = undefined;
    }
    let next = streams;
    for (const key of Object.keys(streams)) {
      if (!match(key)) continue;
      if (next === streams) next = { ...streams };
      delete next[key];
    }
    return next;
  }

  function settle(streams: Streams, id: string, events: SessionEvent[]): Streams {
    const ended = new Set<string>();
    const prefix = id + "|";
    for (const ev of events) {
      if (ev.type !== "message/assistant" && ev.type !== "turn/end" && ev.type !== "tool/call") continue;
      if (!ev.agent) return discard(streams, (key) => key.startsWith(prefix));
      ended.add(prefix + ev.agent);
    }
    return ended.size ? discard(streams, (key) => ended.has(key)) : streams;
  }

  return { push, discard, settle };
}
