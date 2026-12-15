// The person sent something in a conversation: its feed follows to the end,
// wherever they had scrolled, so what they sent and the reply are in view
// (messages others send, from IM or a channel, do not move the feed).

type Listener = (session: string) => void;
const listeners = new Set<Listener>();

export function onOwnSend(fn: Listener): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function ownSend(session: string) {
  for (const fn of listeners) fn(session);
}
