import type { NativeStream, ReplyDelta } from "../api/types";

// Only one write can be pending. A slow reader gets the newest suffix
// instead of a backlog of copies of the entire message.
export function followReply(stream: NativeStream<ReplyDelta>, initial: string) {
  let sent = initial;
  let latest = initial;
  let sending = false;
  let finished = false;
  let closed = false;
  const stop = () => { closed = true; };
  void stream.done.then(stop, stop);
  async function flush() {
    if (closed || sending) return;
    sending = true;
    try {
      while (!closed && latest !== sent) {
        const next = latest;
        const delta = next.startsWith(sent) ? { text: next.slice(sent.length) } : { text: next, replace: true };
        await stream.send(delta);
        sent = next;
      }
      if (!closed && finished) {
        closed = true;
        stream.close();
      }
    } catch {
      // The native window can close while a delta is in flight.
      closed = true;
    } finally {
      sending = false;
    }
  }
  return (text: string, done: boolean) => {
    if (finished || closed) return;
    // A tool call clears the ephemeral buffer before the recorded reply arrives.
    if (text) latest = text;
    finished = done;
    void flush();
  };
}
