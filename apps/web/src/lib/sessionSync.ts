// The server may filter desktop-only events. A gap in the push stream
// requires a read, but gaps in the authoritative HTTP response are valid.
import type { SessionEvent, SessionMeta } from "../api/types";

type Logs = Record<string, SessionEvent[]>;
type Page = { meta: SessionMeta; events: SessionEvent[] };
type Flight = { done: Promise<void>; reload: boolean; through: number };

const lastSeq = (events?: SessionEvent[]) => events?.at(-1)?.seq ?? 0;

export function createSessionSync(io: {
  read: (id: string) => SessionEvent[] | undefined;
  fetch: (id: string, since: number) => Promise<Page>;
  append: (id: string, added: SessionEvent[], meta?: SessionMeta) => void;
  fail: (id: string, error: unknown) => void;
}) {
  const pending = new Map<string, Flight>();
  const recent = new Set<string>();

  function touch(id: string) {
    recent.delete(id);
    recent.add(id);
  }

  function forget(id: string) {
    recent.delete(id);
    // A late response must never repopulate a deleted or evicted log.
    pending.delete(id);
  }

  function prune(logs: Logs, current: string | null, subView: string | null): Logs {
    const inactive = [...recent].filter((id) => id !== current && id !== subView);
    const count = inactive.length - 15;
    if (count <= 0) return logs;
    const next = { ...logs };
    for (const id of inactive.slice(0, count)) {
      forget(id);
      delete next[id];
    }
    return next;
  }

  async function drain(id: string, flight: Flight) {
    try {
      do {
        flight.reload = false;
        flight.through = 0;
        const since = lastSeq(io.read(id));
        try {
          const page = await io.fetch(id, since);
          if (pending.get(id) !== flight) return;
          const last = lastSeq(io.read(id));
          const added = page.events.filter((ev) => ev.seq > last);
          touch(id);
          io.append(id, added, page.meta);
          // Pushes received during the first load can postdate its snapshot.
          // Only re-read when a newer push arrived during this request.
          if (flight.through > lastSeq(io.read(id))) flight.reload = true;
        } catch (error) {
          if (pending.get(id) === flight) io.fail(id, error);
        }
      } while (flight.reload && pending.get(id) === flight);
    } finally {
      if (pending.get(id) === flight) pending.delete(id);
    }
  }

  function load(id: string): Promise<void> {
    if (io.read(id)) touch(id);
    const active = pending.get(id);
    if (active) {
      active.reload = true;
      return active.done;
    }
    const flight: Flight = { done: Promise.resolve(), reload: false, through: 0 };
    pending.set(id, flight);
    flight.done = drain(id, flight);
    return flight.done;
  }

  function receive(ev: SessionEvent) {
    const id = ev.session;
    const log = io.read(id);
    const last = lastSeq(log);
    if (ev.seq <= last) return;
    if (log && ev.seq === last + 1) {
      touch(id);
      io.append(id, [ev]);
      return;
    }
    const active = pending.get(id);
    if (active) active.through = Math.max(active.through, ev.seq);
    else if (log) void load(id);
  }

  return {
    load,
    receive,
    prune,
    forget,
    disconnect: () => {
      pending.clear();
      recent.clear();
    },
  };
}
