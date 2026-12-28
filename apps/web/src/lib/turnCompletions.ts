import type { SessionEvent } from "../api/types";

// The live stream can cover sessions that have never been opened. Never replay
// history or expose event contents to the office.
type Listener = (agent: string) => void;
const listeners = new Set<Listener>();
const latest = new Map<string, number>();

export function onTurnCompleted(fn: Listener) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
    if (!listeners.size) latest.clear();
  };
}

export function observeTurnEnd(ev: SessionEvent) {
  if (!listeners.size || ev.type !== "turn/end" || !ev.agent || ev.data?.status !== "completed") return;
  if ((latest.get(ev.session) ?? -1) >= ev.seq) return;
  latest.set(ev.session, ev.seq);
  for (const fn of listeners) fn(ev.agent);
}
