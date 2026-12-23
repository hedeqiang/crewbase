// One event stream for all tabs. A browser opens at most six HTTP/1.1
// connections to a host, and an EventSource holds one for as long as its tab
// is open: with a stream per tab, the sixth tab never loads. The tabs elect
// one that holds the stream (a Web Lock) and passes every event on to the
// others (a BroadcastChannel). When it closes, the next one takes over.

/** What this needs of an EventSource. */
export interface Source {
  readonly readyState: number;
  onerror: ((e: Event) => void) | null;
  addEventListener(type: string, fn: (m: MessageEvent) => void): void;
  close(): void;
}

export interface Channel {
  onmessage: ((m: MessageEvent) => void) | null;
  postMessage(data: unknown): void;
  close(): void;
}

/** What this needs of navigator.locks. */
export interface Locks {
  request(name: string, options: { signal?: AbortSignal; steal?: boolean }, hold: () => Promise<void>): Promise<unknown>;
}

export interface Tabs {
  locks?: Locks;
  channel?: (name: string) => Channel;
  hidden: () => boolean;
  /** Calls fn when this tab comes to the front; returns the undo. */
  onShow: (fn: () => void) => () => void;
}

export interface Stream {
  /** Names the stream: only tabs with the same key share it. */
  key: string;
  open: () => Source;
  types: string[];
  /** One event. "hello" also greets a tab that joins an open stream. */
  on: (type: string, data: string) => void;
  /** The stream broke. gaveUp: it will not reconnect by itself, and this
   *  tab is the one that has to open it again. */
  onDown: (gaveUp: boolean) => void;
}

type Message =
  | { t: "event"; type: string; data: string }
  | { t: "down" }
  | { t: "join"; from: string }
  | { t: "welcome"; to: string; data: string }
  | { t: "ping"; from: string }
  | { t: "pong"; to: string; open: boolean; hidden: boolean };

const CLOSED = 2;
/** How often a tab in front makes sure that the leading tab still works. */
const CHECK_EVERY = 20_000;
/** How long the leading tab may take to answer: browsers suspend tabs in
 *  the background, with the lock still held. */
const ANSWER_WITHIN = 4_000;

/** The real browser. Locks need a secure context (https or localhost). */
export function browserTabs(): Tabs {
  return {
    locks: typeof navigator === "undefined" ? undefined : (navigator.locks as Locks | undefined),
    channel: typeof BroadcastChannel === "undefined" ? undefined : (name) => new BroadcastChannel(name) as unknown as Channel,
    hidden: () => document.visibilityState === "hidden",
    onShow: (fn) => {
      const show = () => document.visibilityState === "visible" && fn();
      document.addEventListener("visibilitychange", show);
      return () => document.removeEventListener("visibilitychange", show);
    },
  };
}

/** Names a stream after its token without showing the token. */
export function streamKey(token: string): string {
  let h = 0xcbf29ce484222325n;
  for (const c of new TextEncoder().encode(token)) h = BigInt.asUintN(64, (h ^ BigInt(c)) * 0x100000001b3n);
  return h.toString(36);
}

function listen(s: Stream, on: Stream["on"], onDown: Stream["onDown"]): Source {
  const src = s.open();
  for (const type of s.types) src.addEventListener(type, (m) => on(type, m.data));
  src.onerror = () => onDown(src.readyState === CLOSED);
  return src;
}

export function sharedEvents(s: Stream, tabs: Tabs = browserTabs(), waits = { check: CHECK_EVERY, answer: ANSWER_WITHIN }): { close(): void } {
  if (!tabs.locks || !tabs.channel) return listen(s, s.on, s.onDown);
  const { locks } = tabs;
  const name = "crewbase-events-" + s.key;
  const self = Math.random().toString(36).slice(2);
  const channel = tabs.channel(name);
  const send = (m: Message) => channel.postMessage(m);
  let closed = false;
  let src: Source | null = null; // set while this tab leads
  let open = false;
  let hello = "null";
  let waiting: AbortController | null = null;
  let release = () => {};
  let unanswered: ReturnType<typeof setTimeout> | undefined;

  const lead = () => {
    clearTimeout(unanswered);
    src = listen(
      s,
      (type, data) => {
        if (type === "hello") [open, hello] = [true, data];
        send({ t: "event", type, data });
        s.on(type, data);
      },
      (gaveUp) => {
        open = false;
        send({ t: "down" });
        s.onDown(gaveUp);
      },
    );
    return new Promise<void>((done) => (release = done));
  };
  const retire = () => {
    src?.close();
    src = null;
    open = false;
  };
  const queue = (steal: boolean) => {
    waiting?.abort();
    waiting = steal ? null : new AbortController();
    const mine = waiting;
    locks
      .request(name, steal ? { steal } : { signal: mine!.signal }, () => {
        if (closed || mine?.signal.aborted) return Promise.resolve();
        return lead();
      })
      .catch(() => {
        // given up on purpose, or another tab took the lead from this one
        if (closed || mine?.signal.aborted) return;
        retire();
        queue(false);
        send({ t: "join", from: self });
      });
  };
  // A tab in front cannot rely on one the browser put to sleep.
  const check = () => {
    if (closed || src || tabs.hidden()) return;
    clearTimeout(unanswered);
    unanswered = setTimeout(() => !closed && !src && queue(true), waits.answer);
    send({ t: "ping", from: self });
  };

  channel.onmessage = ({ data: m }: { data: Message }) => {
    if (closed) return;
    if (src) {
      if (m.t === "join" && open) send({ t: "welcome", to: m.from, data: hello });
      if (m.t === "ping") send({ t: "pong", to: m.from, open, hidden: tabs.hidden() });
      return;
    }
    if (m.t === "event") s.on(m.type, m.data);
    else if (m.t === "welcome" && m.to === self) s.on("hello", m.data);
    else if (m.t === "down") {
      s.onDown(false);
      // timers of a hidden tab hardly run: do not wait for its retry
      check();
    } else if (m.t === "pong" && m.to === self && (m.open || !m.hidden)) clearTimeout(unanswered);
  };
  const stopShow = tabs.onShow(check);
  const timer = setInterval(check, waits.check);
  queue(false);
  send({ t: "join", from: self });

  return {
    close() {
      if (closed) return;
      closed = true;
      stopShow();
      clearInterval(timer);
      clearTimeout(unanswered);
      retire();
      waiting?.abort();
      release();
      channel.close();
    },
  };
}
