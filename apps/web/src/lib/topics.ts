// Explicit topics (话题) and messages someone answered "in topic" gather replies
// in their own thread. The main feed shows one card per topic.
//
// The daemon marks where things go (features/channel):
//  - message/user `topic: true`: this message opens a topic (its seq is the root);
//  - message/user `thread: n`: posted inside topic n;
//  - turn/start `thread: n`: the agent works in topic n until its turn/end,
//    and everything it records in between belongs there (agents' turns
//    interleave in the log, so the open topic is kept per agent).
// Logs without these fields split into nothing: the main feed is the log.

import type { SessionEvent } from "../api/types";

/** A topic's composer key (its draft, quote, options and suggestion). */
export const topicKey = (session: string, root: number) => `${session}#t${root}`;

/** Use the same first line in the topic pane and the channel index. */
export function topicTitle(root?: SessionEvent): string {
  const text = root?.type === "message/assistant" ? textOf(root.data ?? {}).text : root?.data?.text;
  return typeof text === "string" ? text.trim().split(/\r?\n/, 1)[0].trim() : "";
}

/** Inputs the daemon writes on a person's or agent's behalf (projection.ts). */
const INJECTED = /^\[(handover|reassigned|resumed|Approved|Not approved|Approval not given|Crewbase restarted)\]/;
const BG_FROM = new Set(["delegation", "job", "followup", "heartbeat"]);
const QUIET_HEARTBEAT = /^NO_NUDGE[\s.。!！]*$/i;

/** Someone in a topic: an agent (its id) or a person (their name, "" = you). */
export type TopicPerson = { agent: string } | { human: string };

/** A message in a topic as its card quotes it. */
export interface TopicReply {
  seq: number;
  /** the agent that wrote it; unset for a person */
  agent?: string;
  /** the person's name ("" or unset: you) */
  from?: string;
  text: string;
  time: string;
}

export interface TopicInfo {
  root: number;
  /** what opened it: a person's message, or an agent's reply answered in topic */
  rootKind: "user" | "agent";
  /** the agent of an agent root */
  rootAgent?: string;
  /** the root opened it (sent as a topic): its delivery is the topic's.
   *  Unset for a message answered in topic later, delivered in the main feed. */
  opened: boolean;
  /** messages in it, not counting the root (people's messages and agents' answers) */
  replies: number;
  /** who wrote in it, in the order they first did */
  people: TopicPerson[];
  /** the latest message (unset until someone replies) */
  last?: TopicReply;
  /** Preview the three newest visible replies, in conversation order. */
  recent: TopicReply[];
  /** agents whose turn in it is open */
  working: string[];
  /** pending input id → agent, including handovers waiting for a turn */
  queued: Map<string, string>;
  /** Default recipients after the latest human message or handover. */
  agents: string[];
  /** approval cards waiting in it */
  waiting: number;
  /** agents whose latest turn in it failed, with nothing in it since */
  failed: string[];
}

export interface TopicSplit {
  /** what the main feed shows: everything outside topics (roots included).
   *  The log itself while no topic took anything from it. */
  main: SessionEvent[];
  topics: ReadonlyMap<number, TopicInfo>;
  /** event seq → its topic's root, for events inside a topic */
  threadOf: ReadonlyMap<number, number>;
  /** each topic's events, its root first */
  events: ReadonlyMap<number, SessionEvent[]>;
  /** agent → the topic its open turn works in */
  busy: ReadonlyMap<string, number>;
  /** an approval's call → the topic it was asked in */
  approvals?: ReadonlyMap<string, number>;
}

interface SplitState {
  first: SessionEvent;
  last: SessionEvent;
  len: number;
  diverted: boolean;
  main: SessionEvent[];
  topics: Map<number, TopicInfo>;
  events: Map<number, SessionEvent[]>;
  threadOf: Map<number, number>;
  busy: Map<string, number>;
  /** user and assistant messages by seq: what a topic can start from */
  msgs: Map<number, SessionEvent>;
  /** input id → its topic */
  inputs: Map<string, number>;
  /** approval call id → its topic */
  approvals: Map<string, number>;
  /** sub-agent runs (their child session) → the topic that started them */
  subs: Map<string, number>;
  out: TopicSplit;
}

const cache = new WeakMap<SessionEvent, SplitState>();
const EMPTY: SessionEvent[] = [];

export function textOf(d: { message?: { parts?: { type: string; text?: string }[] } }): { text: string; narration: boolean } {
  let text = "";
  let narration = false;
  for (const p of d.message?.parts ?? []) {
    if (p.type === "text" && p.text) text += p.text;
    else if (p.type === "tool_call") narration = true;
  }
  return { text, narration };
}

function recipients(d: { to?: unknown; also?: unknown }): string[] {
  const out: string[] = [];
  for (const id of [d.to, ...(Array.isArray(d.also) ? d.also : [])]) if (typeof id === "string" && id && !out.includes(id)) out.push(id);
  return out;
}

const samePerson = (a: TopicPerson, b: TopicPerson) => ("agent" in a ? "agent" in b && a.agent === b.agent : "human" in b && a.human === b.human);

function fresh(events: SessionEvent[]): SplitState {
  const st: SplitState = {
    first: events[0],
    last: events[0],
    len: 0,
    diverted: false,
    main: events,
    topics: new Map(),
    events: new Map(),
    threadOf: new Map(),
    busy: new Map(),
    msgs: new Map(),
    inputs: new Map(),
    approvals: new Map(),
    subs: new Map(),
    out: { main: events, topics: new Map(), threadOf: new Map(), events: new Map(), busy: new Map() },
  };
  return st;
}

function advance(st: SplitState, events: SessionEvent[]) {
  // What was published stays as it was: copy each array, map and topic on
  // its first change in this batch.
  const owned = new Set<object>();
  const own = <T extends object>(v: T): T => (owned.add(v), v);
  let topicsDirty = false;
  let eventsDirty = false;
  let threadDirty = false;
  let busyDirty = false;
  const topics = () => {
    if (!topicsDirty) {
      st.topics = own(new Map(st.topics));
      topicsDirty = true;
    }
    return st.topics;
  };
  const info = (root: number): TopicInfo => {
    const cur = st.topics.get(root)!;
    if (owned.has(cur)) return cur;
    const next = own({ ...cur, people: cur.people.slice(), working: cur.working.slice(), queued: new Map(cur.queued), agents: cur.agents.slice() });
    topics().set(root, next);
    return next;
  };
  const topicEvents = (root: number): SessionEvent[] => {
    if (!eventsDirty) {
      st.events = new Map(st.events);
      eventsDirty = true;
    }
    const cur = st.events.get(root) ?? EMPTY;
    if (owned.has(cur)) return cur;
    const next = own(cur.slice());
    st.events.set(root, next);
    return next;
  };
  const mainEvents = (): SessionEvent[] => {
    if (!owned.has(st.main)) st.main = own(st.main.slice());
    return st.main;
  };
  const setThread = (seq: number, root: number) => {
    if (!threadDirty) {
      st.threadOf = new Map(st.threadOf);
      threadDirty = true;
    }
    st.threadOf.set(seq, root);
  };
  const setBusy = (agent: string, root: number | undefined) => {
    if (st.busy.get(agent) === root) return;
    if (!busyDirty) {
      st.busy = new Map(st.busy);
      busyDirty = true;
    }
    if (root === undefined) st.busy.delete(agent);
    else st.busy.set(agent, root);
  };
  const ensure = (root: number) => {
    if (st.topics.has(root)) return;
    const r = st.msgs.get(root);
    const agentRoot = r?.type === "message/assistant";
    const it: TopicInfo = own({
      root,
      rootKind: agentRoot ? "agent" : "user",
      rootAgent: agentRoot ? r?.agent : undefined,
      opened: !agentRoot && !!r?.data?.topic,
      replies: 0,
      people: [],
      recent: [],
      working: [],
      queued: new Map(),
      failed: [],
      agents: agentRoot ? (r?.agent ? [r.agent] : []) : recipients(r?.data ?? {}),
      waiting: 0,
    });
    topics().set(root, it);
    const list = topicEvents(root);
    if (r) list.push(r);
  };
  const addPerson = (it: TopicInfo, p: TopicPerson) => {
    if (!it.people.some((x) => samePerson(x, p))) it.people.push(p);
  };
  // the root of the topic a message belongs to (posting to a message that
  // is itself in a topic goes to that topic's root, as the daemon does)
  const norm = (n: number) => st.threadOf.get(n) ?? n;
  const threadIn = (d: { thread?: unknown }) => (typeof d.thread === "number" && d.thread > 0 ? norm(d.thread) : undefined);

  for (let i = st.len; i < events.length; i++) {
    const e = events[i];
    const d = e.data ?? {};
    const agent = e.agent ?? "";
    let root: number | undefined;
    switch (e.type) {
      case "message/reaction":
      case "message/pin":
        // shown wherever their message is: the conversation keeps one list
        break;
      case "message/user":
        // a person's message is where they posted it (one claimed for an
        // agent busy in a topic still belongs to the main feed)
        root = threadIn(d);
        break;
      case "turn/start": {
        root = threadIn(d);
        if (!agent) break;
        // a turn left open (no turn/end) works there no more
        const was = st.busy.get(agent);
        if (was !== undefined && was !== root && st.topics.has(was)) {
          const prev = info(was);
          prev.working = prev.working.filter((x) => x !== agent);
        }
        setBusy(agent, root);
        break;
      }
      case "input/queued":
      case "input/claimed":
      case "input/cancelled":
        root = st.inputs.get(d.id) ?? (d.joined ? st.inputs.get(d.joined) : undefined);
        // background work (a job, a delegation, a follow-up, a decided
        // approval) reports back in the topic it was started in
        if (root === undefined && e.type === "input/queued") {
          root = threadIn(d);
          if (root !== undefined && typeof d.id === "string" && d.id) st.inputs.set(d.id, root);
        }
        break;
      case "subagent/reviewed":
      case "subagent/finished":
        // a helper may answer after its caller's turn: it reports where it was sent
        if (typeof d.childSession === "string" && st.subs.has(d.childSession)) {
          const at = st.subs.get(d.childSession)!;
          root = at > 0 ? at : undefined;
        } else root = agent ? st.busy.get(agent) : undefined;
        break;
      case "approval/decided":
        root = threadIn(d) ?? st.approvals.get(d.callId) ?? (agent ? st.busy.get(agent) : undefined);
        break;
      case "turn/end":
        root = st.inputs.get(d.input) ?? st.busy.get(agent);
        break;
      case "notice":
        root = threadIn(d) ?? (d.rejectedInput ? st.inputs.get(d.rejectedInput) : undefined) ?? (agent ? st.busy.get(agent) : undefined);
        break;
      default:
        root = threadIn(d) ?? (agent ? st.busy.get(agent) : undefined);
        if (root === undefined && e.type === "channel/handover" && typeof d.from === "string") root = st.busy.get(d.from);
        break;
    }
    if (e.type === "message/user" || e.type === "message/assistant") st.msgs.set(e.seq, e);
    // a topic opened with a root this log never had: it goes in the main feed
    if (root !== undefined && root === e.seq) root = undefined;

    if (root === undefined) {
      if (st.diverted) mainEvents().push(e);
      // started in the main feed (0): its answer is shown there too
      if (e.type === "subagent/spawned" && typeof d.childSession === "string" && d.childSession) st.subs.set(d.childSession, 0);
      if (e.type === "message/user" && d.topic) {
        ensure(e.seq);
        for (const id of Object.values(d.inputs ?? {})) if (typeof id === "string" && id) st.inputs.set(id, e.seq);
      }
    } else {
      if (!st.diverted) {
        st.main = own(events.slice(0, i));
        st.diverted = true;
      }
      ensure(root);
      setThread(e.seq, root);
      topicEvents(root).push(e);
      const it = info(root);
      switch (e.type) {
        case "message/user": {
          for (const id of Object.values(d.inputs ?? {})) if (typeof id === "string" && id) st.inputs.set(id, root);
          // Internal reports arrive on claim, sometimes after a newer @.
          const text = String(d.text ?? "");
          if (d.inputId || INJECTED.test(text) || (BG_FROM.has(d.from ?? "") && /^\[[^\]]+\]/.test(text))) break;
          const to = recipients(d);
          if (to.length) it.agents = to;
          it.replies++;
          it.last = { seq: e.seq, from: d.from || undefined, text, time: e.time };
          it.recent = [...it.recent, it.last].slice(-3);
          addPerson(it, { human: d.from ?? "" });
          break;
        }
        case "message/assistant": {
          if (d.arena) break;
          const { text, narration } = textOf(d);
          if (!text.trim() || QUIET_HEARTBEAT.test(text.trim())) break;
          addPerson(it, { agent });
          if (narration) break;
          it.replies++;
          it.last = { seq: e.seq, agent, text, time: e.time };
          it.recent = [...it.recent, it.last].slice(-3);
          break;
        }
        case "channel/handover":
          if (typeof d.to === "string" && d.to) it.agents = [d.to];
          break;
        case "input/queued":
          if (agent && d.id) it.queued.set(d.id, agent);
          break;
        case "input/claimed":
        case "input/cancelled":
          it.queued.delete(d.id);
          break;
        case "notice":
          if (d.rejectedInput) {
            it.queued.delete(d.rejectedInput);
            if (agent && !it.failed.includes(agent)) it.failed = [...it.failed, agent];
          }
          break;
        case "turn/start":
          it.queued.delete(d.input);
          if (agent && !it.working.includes(agent)) it.working.push(agent);
          if (agent) it.failed = it.failed.filter((x) => x !== agent);
          break;
        case "turn/end":
          it.queued.delete(d.input);
          if (agent) {
            it.working = it.working.filter((x) => x !== agent);
            if (["failed", "rejected", "blocked"].includes(d.status) && !it.failed.includes(agent)) it.failed = [...it.failed, agent];
          }
          break;
        case "subagent/spawned":
          if (typeof d.childSession === "string" && d.childSession) st.subs.set(d.childSession, root);
          break;
        case "approval/asked":
          if (d.callId) st.approvals.set(d.callId, root);
          it.waiting++;
          break;
        case "approval/decided":
          if (st.approvals.delete(d.callId)) it.waiting = Math.max(0, it.waiting - 1);
          break;
      }
    }
    if (e.type === "turn/end" && agent && st.busy.get(agent) === root) setBusy(agent, undefined);
  }
  st.len = events.length;
  st.last = events[events.length - 1];
  const main = st.diverted ? st.main : events;
  const out = st.out;
  if (main !== out.main || topicsDirty || eventsDirty || threadDirty || busyDirty)
    st.out = { main, topics: st.topics, threadOf: st.threadOf, events: st.events, busy: st.busy, approvals: st.approvals };
}

/** Splits a channel's log into its main feed and its topics. Incremental:
 *  a log that grew from one seen before continues from where that stopped,
 *  and what did not change keeps its identity (feeds re-render less). */
export function splitTopics(events: SessionEvent[]): TopicSplit {
  if (events.length === 0) return { main: events, topics: new Map(), threadOf: new Map(), events: new Map(), busy: new Map() };
  let st = cache.get(events[0]);
  if (!st || st.len > events.length || events[st.len - 1] !== st.last) {
    st = fresh(events);
    cache.set(events[0], st);
  }
  if (st.len < events.length || (!st.diverted && st.out.main !== events)) advance(st, events);
  return st.out;
}

/** The topic a message belongs to: its root, or the message itself. */
export function topicRoot(split: TopicSplit | null | undefined, seq: number): number {
  return split?.threadOf.get(seq) ?? seq;
}

/** Where a message without @ in a topic goes (the daemon decides; this is
 *  the preview): the topic's current agents, else the channel's owner. */
export function topicRecipients(info: TopicInfo | undefined, owner: string): string[] {
  return info?.agents.length ? info.agents : owner ? [owner] : [];
}
