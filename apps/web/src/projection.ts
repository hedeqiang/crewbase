// Projects a session's event log into conversation feed items.

import { parseRef } from "./api";
import type { ApprovalRequest, ArtifactCardInfo, Attachment, Elicitation, ModelRef, Part, PageShown, PreviewInfo, Quote, SessionEvent, ToolCall, ToolResult } from "./api";

export interface Step {
  call: ToolCall;
  result?: ToolResult;
  time: string;
  /** when its result came (tool/result) */
  doneAt?: string;
  /** An approval card is waiting for this call. */
  awaiting?: boolean;
  /** what it waits for is a server's question, not an approval */
  asking?: boolean;
  /** How the approval card for this call was answered (shown on the step). */
  decision?: Decision;
  /** Structured elicitation attached to this call (e.g. ask_user once answered). */
  elicit?: Elicitation;
  /** delegate: the sub-agent run it started (its session) */
  sub?: string;
  /** computer_*: what it did in the app, from computer/action events */
  computer?: ComputerAction[];
  /** where it stands while it runs (tool/progress, e.g. an MCP task's status) */
  progress?: string;
}

/** One computer/action event (features/computertools ActionLog). */
export interface ComputerAction {
  app: string;
  appName?: string;
  action: string;
  element?: number;
  elementName?: string;
  keys?: string;
  menu?: string[];
  text?: string;
  foreground?: boolean;
  step?: number;
  steps?: number;
  ok: boolean;
  error?: string;
  /** workspace path of the screenshot the model asked for */
  screenshot?: string;
}

/** A sub-agent run started from this conversation (subagent/spawned). */
export interface SubRun {
  callId?: string;
  taskId?: string;
  boardRoot?: string;
  parent?: string;
  parentSession?: string;
  revision?: { previous?: string; reviewSeq?: number; mode: string; briefSeq: number };
  ephemeral?: boolean;
  reviews?: { seq: number; note?: string; member: string; name: string; decision: "accepted" | "returned"; time: string }[];
  receipt?: { answerSeq?: number; calls: number; tokens: number; toolCalls: number; usd: number; unpriced: number; estimated?: boolean; branch?: string; worktree?: string };
  session: string;
  child: string;
  task: string;
  provider: string;
  started: string;
  finished?: string;
  stop?: string;
  diagnostic?: string;
}

export interface Decision {
  outcome: "allowed-once" | "rejected" | "cancelled" | "unavailable" | string;
  message?: string;
  remember?: boolean;
  by?: string;
  values?: Record<string, unknown>;
}

/** Token counts of one model call, as recorded (core/llm Usage). */
export interface Usage {
  input: number;
  output: number;
  cacheRead?: number;
  cacheWrite?: number;
}

/** One model call of a turn: its model, usage and how long it took
 *  (step/start to message/assistant; unset when the log has no start). */
export interface TurnStep {
  model?: ModelRef;
  usage: Usage;
  ms?: number;
}

export type AgentItem = Extract<FeedItem, { k: "agent" }>;

/** A piece of a turn: a model message (narration when it came with tool
 *  calls) or a run of tool steps. */
export type TurnPart =
  | { k: "msg"; it: AgentItem; narration: boolean }
  | { k: "steps"; id: string; steps: Step[] }
  /** preview_open showed a page in the right panel (preview/opened) */
  | { k: "preview"; id: string; p: PreviewInfo }
  /** an artifact the turn made or changed (open-artifact/artifact) */
  | { k: "artifact"; id: string; a: ArtifactCardInfo }
  /** show_page: a page as (part of) the answer (page/shown) */
  | { k: "page"; id: string; p: PageShown }
  /** images / a video it generated (features/media): the answer itself */
  | { k: "media"; id: string; m: MediaItem };

/** What a finished turn used, on the last reply of the turn. */
export interface TurnStats {
  steps: TurnStep[];
  status: string;
}

export type MediaItem = Extract<FeedItem, { k: "media" }>;

export type FeedItem = (
  | { k: "time"; id: string; time: string }
  | { k: "user"; id: string; seq: number; text: string; from?: string; time: string; to?: string; receipts?: ChannelReceipt[]; attachments?: Attachment[]; reply?: Quote; use?: { kind: string; name: string }[] }
  | {
      k: "agent";
      id: string;
      agent: string;
      text: string;
      thinking: string;
      /** how long the model call that wrote it took (ms) */
      tookMs?: number;
      model?: ModelRef;
      time: string;
      citations: Citation[];
      searches: string[];
      refusal: boolean;
      /** set on the turn's last reply once the turn ended */
      stats?: TurnStats;
      /** seq of the first user message of this reply's turn */
      turnFrom?: number;
      /** the turn's input id (its workspace snapshot: files it changed) */
      turnInput?: string;
      /** when the turn ended */
      turnEnded?: string;
      /** text of the messages this turn answers (their links have cards) */
      asked?: string;
    }
  | { k: "handover"; id: string; from: string; to: string; note: string; files: string[]; time: string }
  | { k: "owner"; id: string; owner: string; prev?: string; by?: string; reason: string }
  | { k: "chstate"; id: string; state: string; by?: string }
  | { k: "steps"; id: string; agent: string; steps: Step[] }
  /** One agent's turn (or the part of it after an interruption): what it
   *  said and did, in order, under one name. Text that came with a tool
   *  call is narration; the text the turn ended with is the answer. */
  | {
      k: "turn";
      id: string;
      agent: string;
      time: string;
      parts: TurnPart[];
      open: boolean;
      /** a new agent introducing itself; starters: its example requests,
       *  offered until the person says something */
      greeting?: boolean;
      starters?: boolean;
    }
  /** A result that came back to the agent on its own (a sub-agent's work,
   *  a background command, a follow-up): shown as a compact card, not as
   *  a message from the person. */
  | { k: "bg"; id: string; kind: BgKind; ok: boolean; revision?: SubRun; who?: string; task?: string; title: string; body: string; time: string; sub?: string }
  | { k: "approval"; id: string; req: ApprovalRequest; decided?: Decision; call?: ToolCall; time: string }
  | { k: "switch"; id: string; agent: string; from: ModelRef; to: ModelRef; reason: string; detail?: string }
  | { k: "mode"; id: string; agent: string; to: string; until?: string }
  | { k: "compact"; id: string; summary: string; before: number; after: number }
  | {
      k: "goal";
      id: string;
      event: "set" | "checkpoint" | "status" | "cleared";
      agent?: string;
      objective?: string;
      maxRounds?: number;
      status?: string;
      round?: number;
      code?: string;
      reason?: string;
      summary?: string;
      verified?: boolean;
      criteriaCount?: number;
      completedCount?: number;
      tokens?: number;
      usd?: number;
      authorized?: boolean;
      time: string;
    }
  | { k: "sys"; id: string; tone: "info" | "error" | "muted"; text: string; key?: string; vars?: Record<string, string> }
  /** Images / a video an agent generated (features/media). */
  | {
      k: "media";
      id: string;
      agent: string;
      kind: "image" | "video";
      files: MediaFile[];
      prompt: string;
      model: string;
      call?: string;
      /** every call whose images are in it (several, side by side) */
      calls?: string[];
      job?: string;
      /** pending: a video still being made */
      status: "pending" | "done" | "failed";
      spec?: { seconds?: number; aspect?: string; resolution?: string };
      error?: string;
      time: string;
    }
  /** A plugin's event rendered by its conversation.node card. */
  | { k: "plugin"; id: string; type: string; data: unknown; time: string }
  /** 模型擂台: one task, several models side by side (features/arena). */
  | ArenaItem
) & {
  /** Hidden from the model by a later history/rewind (regenerate, edit):
   *  still shown, collapsed, so the record stays complete. */
  superseded?: Rewind;
};

/** One model's run in an arena (arena/run, arena/result). */
export interface ArenaRun {
  model: ModelRef;
  /** the ephemeral agent answering, and its session (live output) */
  child?: string;
  session?: string;
  started?: string;
  result?: { status: string; error?: string; answer?: string; ms: number; calls: number; input: number; output: number; cacheRead?: number; costUsd: number; priced: boolean; time: string };
}

/** An arena (arena/started and what followed it). */
export interface ArenaItem {
  k: "arena";
  id: string;
  arena: string;
  task: string;
  category: string;
  /** the conversation's agent; in a channel the member per model */
  agent: string;
  members?: string[];
  runs: ArenaRun[];
  /** the picked run */
  picked?: number;
  time: string;
}

/** A history/rewind: events with from <= seq < at no longer reach the
 *  agent's model (core/session RewindData). */
export interface Rewind {
  from: number;
  at: number;
  agent: string;
  reason: string;
}

export interface MediaFile {
  path: string;
  mime: string;
  size: number;
  /** what it was made from (when the images of a reply came from several prompts) */
  prompt?: string;
}

export interface Citation {
  title: string;
  url: string;
}

/** Inputs the daemon writes on a person's or agent's behalf in channels. */
// notes Crewbase writes to an agent as if from the user (handover, approvals decided while parked, …)
const INJECTED = /^\[(handover|reassigned|resumed|Approved|Not approved|Approval not given|Crewbase restarted)\]/;

/** Emoji on one message: each with who put it there ("" = you, else an
 *  agent id or a team member's name), oldest first. */
export type Reactions = Record<string, { emoji: string; who: string[] }[]>;

export interface Projection {
  items: FeedItem[];
  /** message seq → its reactions (message/reaction) */
  reactions: Reactions;
  /** pinned messages, newest pin first (message/pin) */
  pins: number[];
  /** Last step/start numbers per agent. */
  context: Record<string, { tokens: number; window: number; model?: ModelRef }>;
  /** Last model used per agent (step/start or message/assistant). */
  lastModel: Record<string, ModelRef>;
  /** Per agent: the model this conversation fell over to and keeps until
   *  a new task (features/router: no switching back mid-task). */
  stuck: Record<string, ModelRef>;
  /** Agents whose turn is open (turn/start without turn/end). */
  openTurns: Set<string>;
  /** Sub-agent runs started here, oldest first. */
  subruns: SubRun[];
  /** Per agent: the latest compaction's uptoSeq. History up to it is a
   *  summary now, so it cannot be resent from. */
  compactedUpto: Record<string, number>;
  /** Per agent: the last finished turn (its reply item and first user
   *  message), when nothing came after it: what regenerate resends. */
  lastTurn: Record<string, { item: string; from: number }>;
}

const GAP_MS = 15 * 60 * 1000;

function textOf(parts: Part[] | null | undefined, type: string): string {
  return (parts ?? [])
    .filter((p) => p.type === type && p.text)
    .map((p) => p.text)
    .join("");
}

export type BgKind = "delegation" | "job" | "followup" | "heartbeat";
const BG_FROM = new Set<string>(["delegation", "job", "followup", "heartbeat"]);
const QUIET_HEARTBEAT = /^NO_NUDGE[\s.。!！]*$/i;

function cleanJobBody(body: string): string {
  return body
    .replace(/\n*If this is part of your active plan,[\s\S]*$/i, "")
    .replace(/\n*Report the failure reason to the user\.[\s\S]*$/i, "")
    .replace(/;\s*do not retry it unchanged\./gi, ".")
    .replace(/;\s*call job_output to inspect/gi, "")
    .trim();
}

/** Splits a background result's text ("[Delegation result] d1 (researcher) completed:\n\n…")
 *  into what the card shows, stripping agent-only instructions. */
function parseBg(from: BgKind, text: string, tasks: Map<string, { task: string; callId: string }>): Omit<Extract<FeedItem, { k: "bg" }>, "k" | "id" | "time"> {
  const nl = text.indexOf("\n");
  const first = (nl < 0 ? text : text.slice(0, nl)).trim();
  const body = (nl < 0 ? "" : text.slice(nl + 1)).trim();
  const head = first.replace(/^\[[^\]]*\]\s*/, "").replace(/[：:]\s*$/, "");
  if (from === "delegation") {
    // "<id> (<who>) <completed|failed>" or "<id>（<who>）<完成|没有完成>"
    const m = /^(\S+?)\s*[（(]([^）)]*)[）)]\s*(.*)$/.exec(head);
    const id = m?.[1] ?? "";
    const who = m && m[2] !== "a sub-agent" ? m[2] : undefined;
    return { kind: from, ok: !/没有完成|failed|not/i.test(m?.[3] ?? head), who, task: tasks.get(id)?.task, title: head, body };
  }
  if (from === "followup") {
    // the note is the paragraph after the header; the instructions that follow are for the agent
    const note = body.split(/\n\s*\n/)[0]?.trim() ?? "";
    return { kind: from, ok: true, title: note || head, body: "" };
  }
  if (from === "heartbeat") {
    const clean = body.replace(/\n*(?:Requirements|要求)[：:]\n[\s\S]*$/i, "").trim();
    const firstSig = clean.split("\n").find((l) => l.trim().startsWith("- "))?.trim().slice(2).trim() ?? "";
    return { kind: from, ok: true, title: firstSig || head, body: clean };
  }
  return { kind: from, ok: !/失败|failed|timed out|exited\s+[1-9]/i.test(first), title: head, body: cleanJobBody(body) };
}

export type ReceiptState = "unconfirmed" | "queued" | "accepted" | "running" | "waiting" | "completed" | "failed" | "cancelled" | "interrupted" | "rejected";
export type ChannelReceipt = { agent: string; status: ReceiptState };
type ReceiptRow = { agent: string; input: string; seq: number; index: number };

type TurnItem = Extract<FeedItem, { k: "turn" }>;
type ApprovalItem = Extract<FeedItem, { k: "approval" }>;
type OpenTurn = {
  waiting?: Set<string>;
  from?: number;
  input?: string;
  steps: TurnStep[];
  lastRef?: { turnId: string; msgId: string };
  stepAt?: number;
};

interface IncrementalState {
  first: SessionEvent;
  last: SessionEvent;
  len: number;
  rawItems: FeedItem[];
  lastOutItems: FeedItem[];
  context: Projection["context"];
  lastModel: Projection["lastModel"];
  stuck: Projection["stuck"];
  openTurns: Set<string>;
  subruns: SubRun[];
  lastHelpers: SubRun[];
  compactedUpto: Record<string, number>;
  lastTurn: Projection["lastTurn"];
  reactions: Reactions;
  pins: number[];
  steps: Map<string, Step>;
  stepMeta: Map<string, { turnId: string; partId: string }>;
  calls: Map<string, ToolCall>;
  delegated: Map<string, { task: string; callId: string }>;
  subOf: Map<string, SubRun>;
  pendingDelegate: string[];
  approvals: Map<string, ApprovalItem>;
  mediaById: Map<string, MediaItem>;
  mediaOwner: Map<string, string | null>;
  videoJobs: Map<string, string>;
  lastMediaId: string | null;
  lastTime: number;
  seenState: boolean;
  rewinds: Rewind[];
  turns: Map<string, OpenTurn>;
  askedBy: Map<string, string>;
  pendingFrom: Map<string, number>;
  receiptRows: Map<string, ReceiptRow[]>;
  cur: Map<string, string>;
  turnById: Map<string, TurnItem>;
  greeting: Set<string>;
  greetedIds: string[];
  arenas: Map<string, ArenaItem>;
  arenaSessions: Set<string>;
}

const projCache = new WeakMap<SessionEvent[], Map<string, Projection>>();
const incCache = new WeakMap<SessionEvent, Map<string, IncrementalState>>();

function createState(events: SessionEvent[]): IncrementalState {
  const rewinds: Rewind[] = [];
  for (const e of events)
    if (e.type === "history/rewind" && e.data?.from > 0 && e.data.from < e.seq)
      rewinds.push({ from: e.data.from, at: e.seq, agent: e.agent ?? "", reason: e.data.reason ?? "" });
  const rawItems: FeedItem[] = [];
  const subruns: SubRun[] = [];
  return {
    first: events[0],
    last: events[events.length - 1],
    len: 0,
    rawItems,
    lastOutItems: rawItems,
    context: {},
    lastModel: {},
    stuck: {},
    openTurns: new Set<string>(),
    subruns,
    lastHelpers: subruns,
    compactedUpto: {},
    lastTurn: {},
    reactions: {},
    pins: [],
    steps: new Map(),
    stepMeta: new Map(),
    calls: new Map(),
    delegated: new Map(),
    subOf: new Map(),
    pendingDelegate: [],
    approvals: new Map(),
    mediaById: new Map(),
    mediaOwner: new Map(),
    videoJobs: new Map(),
    lastMediaId: null,
    lastTime: 0,
    seenState: false,
    rewinds,
    turns: new Map(),
    askedBy: new Map(),
    pendingFrom: new Map(),
    receiptRows: new Map(),
    cur: new Map(),
    turnById: new Map(),
    greeting: new Set(),
    greetedIds: [],
    arenas: new Map(),
    arenaSessions: new Set(),
  };
}

function advanceState(
  st: IncrementalState,
  events: SessionEvent[],
  startIdx: number,
  cards: ReadonlySet<string> | undefined,
  fresh: boolean,
): Projection {
  // Objects allocated during this delta (or during a fresh full projection) can be
  // mutated in place without cloning; anything from an earlier snapshot is COW-cloned first.
  const owned = new Set<object>();
  if (fresh) {
    owned.add(st.rawItems);
    owned.add(st.context);
    owned.add(st.lastModel);
    owned.add(st.stuck);
    owned.add(st.openTurns);
    owned.add(st.subruns);
    owned.add(st.compactedUpto);
    owned.add(st.lastTurn);
    owned.add(st.reactions);
    owned.add(st.pins);
  }
  let itemsMutated = fresh;
  let subrunsDirty = fresh;

  const cowItems = () => {
    itemsMutated = true;
    if (!owned.has(st.rawItems)) {
      st.rawItems = st.rawItems.slice();
      owned.add(st.rawItems);
    }
    return st.rawItems;
  };
  const cowContext = () => {
    if (!owned.has(st.context)) {
      st.context = { ...st.context };
      owned.add(st.context);
    }
    return st.context;
  };
  const cowLastModel = () => {
    if (!owned.has(st.lastModel)) {
      st.lastModel = { ...st.lastModel };
      owned.add(st.lastModel);
    }
    return st.lastModel;
  };
  const cowStuck = () => {
    if (!owned.has(st.stuck)) {
      st.stuck = { ...st.stuck };
      owned.add(st.stuck);
    }
    return st.stuck;
  };
  const cowOpenTurns = () => {
    if (!owned.has(st.openTurns)) {
      st.openTurns = new Set(st.openTurns);
      owned.add(st.openTurns);
    }
    return st.openTurns;
  };
  const cowSubruns = () => {
    subrunsDirty = true;
    if (!owned.has(st.subruns)) {
      st.subruns = st.subruns.slice();
      owned.add(st.subruns);
    }
    return st.subruns;
  };
  const cowCompactedUpto = () => {
    if (!owned.has(st.compactedUpto)) {
      st.compactedUpto = { ...st.compactedUpto };
      owned.add(st.compactedUpto);
    }
    return st.compactedUpto;
  };
  const cowLastTurn = () => {
    if (!owned.has(st.lastTurn)) {
      st.lastTurn = { ...st.lastTurn };
      owned.add(st.lastTurn);
    }
    return st.lastTurn;
  };
  const cowReactions = () => {
    if (!owned.has(st.reactions)) {
      st.reactions = { ...st.reactions };
      owned.add(st.reactions);
    }
    return st.reactions;
  };

  const cowTurnById = (turnId: string): TurnItem | undefined => {
    const old = st.turnById.get(turnId);
    if (!old) return undefined;
    if (owned.has(old)) return old;
    const arr = cowItems();
    const idx = arr.lastIndexOf(old);
    const parts = old.parts.slice();
    const next: TurnItem = { ...old, parts };
    owned.add(next);
    owned.add(parts);
    if (idx >= 0) arr[idx] = next;
    st.turnById.set(turnId, next);
    return next;
  };

  const cowStep = (callId: string): Step | undefined => {
    const old = st.steps.get(callId);
    if (!old) return undefined;
    if (owned.has(old)) return old;
    const meta = st.stepMeta.get(callId);
    if (!meta) return undefined;
    const turn = cowTurnById(meta.turnId);
    if (!turn) return undefined;
    let pIdx = -1;
    for (let i = turn.parts.length - 1; i >= 0; i--) {
      const p = turn.parts[i];
      if (p.k === "steps" && p.id === meta.partId) {
        pIdx = i;
        break;
      }
    }
    if (pIdx < 0) return undefined;
    let part = turn.parts[pIdx] as Extract<TurnPart, { k: "steps" }>;
    if (!owned.has(part)) {
      const stepsCopy = part.steps.slice();
      part = { ...part, steps: stepsCopy };
      owned.add(part);
      owned.add(stepsCopy);
      turn.parts[pIdx] = part;
    }
    const sIdx = part.steps.lastIndexOf(old);
    const next: Step = { ...old };
    owned.add(next);
    if (sIdx >= 0) part.steps[sIdx] = next;
    st.steps.set(callId, next);
    return next;
  };

  const cowArena = (arenaId: string): ArenaItem | undefined => {
    const old = st.arenas.get(arenaId);
    if (!old) return undefined;
    if (owned.has(old)) return old;
    const arr = cowItems();
    const idx = arr.lastIndexOf(old);
    const runs = old.runs.slice();
    const next: ArenaItem = { ...old, runs };
    owned.add(next);
    owned.add(runs);
    if (idx >= 0) arr[idx] = next;
    st.arenas.set(arenaId, next);
    return next;
  };

  const cowArenaRun = (arenaId: string, index: number): ArenaRun | undefined => {
    const a = cowArena(arenaId);
    const old = a?.runs[index];
    if (!a || !old) return undefined;
    if (owned.has(old)) return old;
    const next: ArenaRun = { ...old };
    owned.add(next);
    a.runs[index] = next;
    return next;
  };

  const cowMedia = (mediaId: string): MediaItem | undefined => {
    const old = st.mediaById.get(mediaId);
    if (!old) return undefined;
    if (owned.has(old)) return old;
    const files = old.files.slice();
    const calls = old.calls ? old.calls.slice() : undefined;
    const next: MediaItem = calls ? { ...old, files, calls } : { ...old, files };
    owned.add(next);
    owned.add(files);
    if (calls) owned.add(calls);
    st.mediaById.set(mediaId, next);
    const turnId = st.mediaOwner.get(mediaId);
    if (turnId) {
      const turn = cowTurnById(turnId);
      if (turn) {
        for (let i = turn.parts.length - 1; i >= 0; i--) {
          const p = turn.parts[i];
          if (p.k === "media" && p.m === old) {
            const np: TurnPart = { ...p, m: next };
            owned.add(np);
            turn.parts[i] = np;
            break;
          }
        }
      }
    } else {
      const arr = cowItems();
      const idx = arr.lastIndexOf(old);
      if (idx >= 0) arr[idx] = next;
    }
    return next;
  };

  const runForTask = (title: string, task?: string) => {
    const call = st.delegated.get(title.split(/[（(\s]/, 1)[0]);
    const exact = call && st.steps.get(call.callId)?.sub;
    if (exact) return st.subOf.get(exact);
    if (!task) return undefined;
    const k = task.trim().slice(0, 60);
    // Only link legacy events when the match is unambiguous.
    const matches = st.subruns.filter((r) => !r.callId && r.task.trim().slice(0, 60) === k);
    return matches.length === 1 ? matches[0] : undefined;
  };

  // something else came into the conversation: an agent's later output
  // starts a new item below it rather than growing one above it
  // an item left behind is closed: the agent's live output (its stream)
  // shows in the newest one only
  const breakTurns = (agent?: string) => {
    if (agent === undefined) {
      for (const tid of st.cur.values()) {
        const curTurn = st.turnById.get(tid);
        if (curTurn && curTurn.open) {
          const nt = cowTurnById(tid);
          if (nt) nt.open = false;
        }
      }
      st.cur.clear();
    } else {
      const tid = st.cur.get(agent);
      if (tid) {
        const curTurn = st.turnById.get(tid);
        if (curTurn && curTurn.open) {
          const nt = cowTurnById(tid);
          if (nt) nt.open = false;
        }
        st.cur.delete(agent);
      }
    }
  };

  const push = (it: FeedItem, time: string) => {
    const arr = cowItems();
    const ts = new Date(time).getTime();
    // the widest rewind covering it: an edit further back takes in an
    // earlier regenerate, and shows as one run
    let sup: Rewind | undefined;
    for (const r of st.rewinds) if (Number(it.id) >= r.from && Number(it.id) < r.at && (!sup || r.from < sup.from || (r.from === sup.from && r.at > sup.at))) sup = r;
    if (sup) it.superseded = sup;
    if (!st.lastTime || ts - st.lastTime > GAP_MS) {
      // a time with nothing after it (the item that set it went away, as
      // a superseded model choice does) gives way to this one
      if (arr[arr.length - 1]?.k === "time") arr.pop();
      arr.push({ k: "time", id: "t" + it.id, time, superseded: sup });
    }
    st.lastTime = ts;
    arr.push(it);
    // a line or card between: the agent's next output starts a new item
    // (a pending approval card is the exception: it leaves once answered)
    if (it.k !== "turn" && it.k !== "approval") {
      const ag = (it as { agent?: string }).agent;
      breakTurns(ag);
    }
  };

  const turnFor = (agent: string, id: string, time: string): TurnItem => {
    const existingId = st.cur.get(agent);
    if (existingId) return cowTurnById(existingId)!;
    const parts: TurnPart[] = [];
    const t: TurnItem = { k: "turn", id, agent, time, parts, open: true };
    owned.add(t);
    owned.add(parts);
    if (st.greeting.has(agent)) {
      t.greeting = t.starters = true;
      st.greetedIds.push(id);
    }
    st.cur.set(agent, id);
    st.turnById.set(id, t);
    push(t, time);
    return t;
  };

  // Only link events by a recorded input ID. One turn may absorb several
  // channel posts. Keep the original ID for an individual pre-step rejection.
  const track = (input: string, row: ReceiptRow) => {
    const rows = st.receiptRows.get(input);
    if (rows) rows.push(row);
    else st.receiptRows.set(input, [row]);
  };
  const receipt = (agent: string, input: string, status: ReceiptState, joined?: string) => {
    const rows = st.receiptRows.get(input);
    if (!rows || rows[0].agent !== agent) return;
    const done = status === "completed" || status === "failed" || status === "cancelled" || status === "rejected";
    for (const row of rows) {
      // Removing a finished approval card may have shifted the user's row.
      if (st.rawItems[row.index]?.id !== String(row.seq)) row.index = st.rawItems.findIndex((it) => it.id === String(row.seq));
      const it = st.rawItems[row.index];
      if (it?.k !== "user" || !it.receipts || !st.receiptRows.has(row.input)) continue;
      const receipts = it.receipts.map((r) => r.agent === agent ? { ...r, status } : r);
      cowItems()[row.index] = { ...it, receipts };
      if (joined && joined !== input) track(joined, row);
      if (done && row.input !== input) st.receiptRows.delete(row.input);
    }
    if (done) st.receiptRows.delete(input);
  };

  for (let i = startIdx; i < events.length; i++) {
    const e = events[i];
    const d = e.data ?? {};
    const id = String(e.seq);
    switch (e.type) {
      case "arena/started": {
        const runs: ArenaRun[] = (d.models ?? []).map((m: string) => {
          const r: ArenaRun = { model: parseRef(m) ?? { provider: "", model: m } };
          owned.add(r);
          return r;
        });
        const it: ArenaItem = { k: "arena", id, arena: d.id, task: d.task ?? "", category: d.category ?? "other", agent: d.agent ?? "", members: d.members, runs, time: e.time };
        owned.add(it);
        owned.add(runs);
        st.arenas.set(d.id, it);
        push(it, e.time);
        break;
      }
      case "arena/run": {
        const r = cowArenaRun(d.id, d.index);
        // (again: a run started over replaces the one before)
        if (r) Object.assign(r, { child: d.child, session: d.childSession, started: e.time, result: undefined });
        if (d.childSession && !st.arenaSessions.has(d.childSession)) {
          st.arenaSessions.add(d.childSession);
          subrunsDirty = true;
        }
        break;
      }
      case "arena/result": {
        const r = cowArenaRun(d.id, d.index);
        if (r) r.result = { status: d.status, error: d.error, answer: d.answer, ms: d.ms ?? 0, calls: d.calls ?? 0, input: d.input ?? 0, output: d.output ?? 0, cacheRead: d.cacheRead, costUsd: d.costUsd ?? 0, priced: !!d.priced, time: e.time };
        break;
      }
      case "arena/picked": {
        const a = cowArena(d.id);
        if (a) a.picked = d.index;
        break;
      }
      case "message/reaction": {
        const key = String(d.target ?? "");
        const who = e.agent || d.from || "";
        if (!key || !d.emoji) break;
        const reactions = cowReactions();
        let list = reactions[key];
        if (!list) {
          list = [];
          owned.add(list);
          reactions[key] = list;
        } else if (!owned.has(list)) {
          list = list.slice();
          owned.add(list);
          reactions[key] = list;
        }
        const rIdx = list.findIndex((x) => x.emoji === d.emoji);
        if (d.remove) {
          if (rIdx >= 0) {
            let r = list[rIdx];
            const nextWho = r.who.filter((w) => w !== who);
            owned.add(nextWho);
            if (!owned.has(r)) {
              r = { emoji: r.emoji, who: nextWho };
              owned.add(r);
              list[rIdx] = r;
            } else {
              r.who = nextWho;
            }
          }
          const filtered = list.filter((x) => x.who.length > 0);
          owned.add(filtered);
          reactions[key] = filtered;
        } else {
          if (rIdx < 0) {
            const whoArr = [who];
            const r = { emoji: d.emoji, who: whoArr };
            owned.add(whoArr);
            owned.add(r);
            list.push(r);
          } else {
            let r = list[rIdx];
            if (!r.who.includes(who)) {
              if (!owned.has(r)) {
                const whoArr = [...r.who, who];
                r = { emoji: r.emoji, who: whoArr };
                owned.add(whoArr);
                owned.add(r);
                list[rIdx] = r;
              } else {
                if (!owned.has(r.who)) {
                  r.who = [...r.who];
                  owned.add(r.who);
                }
                r.who.push(who);
              }
            }
          }
        }
        break;
      }
      case "message/pin": {
        const n = Number(d.target);
        if (!n) break;
        const nextPins = st.pins.filter((x) => x !== n);
        if (!d.remove) nextPins.unshift(n);
        st.pins = nextPins;
        owned.add(nextPins);
        break;
      }
      case "input/queued":
        receipt(e.agent ?? "", d.id, "queued");
        break;
      case "input/claimed": {
        const ag = e.agent ?? "";
        const running = d.joined && st.turns.get(ag)?.input === d.joined;
        receipt(ag, d.id, running ? "running" : "accepted", d.joined);
        break;
      }
      case "input/cancelled":
        receipt(e.agent ?? "", d.id, "cancelled");
        break;
      case "message/user": {
        if (Object.keys(st.lastTurn).length > 0) {
          st.lastTurn = {};
          owned.add(st.lastTurn);
        }
        if (st.greetedIds.length > 0) {
          for (const gid of st.greetedIds) {
            const g = st.turnById.get(gid);
            if (g && g.starters !== false) {
              const ng = cowTurnById(gid);
              if (ng) ng.starters = false;
            }
          }
          st.greetedIds.length = 0;
        }
        // a message joined into a running turn belongs to that turn
        for (const to of [d.to ?? "", ...((d.also as string[] | undefined) ?? [])]) if (!st.pendingFrom.has(to) && !st.turns.has(to)) st.pendingFrom.set(to, e.seq);
        if (INJECTED.test(d.text ?? "")) break;
        breakTurns();
        if (BG_FROM.has(d.from ?? "") && /^\[[^\]]+\]/.test(d.text ?? "")) {
          const bg = parseBg(d.from as BgKind, d.text ?? "", st.delegated);
          push({ k: "bg", id, time: e.time, ...bg, sub: bg.kind === "delegation" ? runForTask(bg.title, bg.task)?.session : undefined }, e.time);
          break;
        }
        const receipts: ChannelReceipt[] = [];
        if (d.inputs) {
          for (const agent of [d.to, ...(d.also ?? [])]) {
            const input = d.inputs[agent];
            if (typeof input !== "string" || !input) continue;
            // Single-recipient posts are logged at claim time. Fan-out posts
            // appear before the individual queue writes, which can still fail.
            const running = st.turns.get(agent)?.input === input;
            receipts.push({ agent, status: running ? "running" : d.also?.length ? "unconfirmed" : "accepted" });
          }
        }
        push({ k: "user", id, seq: e.seq, receipts: receipts.length ? receipts : undefined, text: d.text ?? "", from: d.from, time: e.time, to: d.to, attachments: d.attachments, reply: d.reply?.seq ? d.reply : undefined, use: Array.isArray(d.use) && d.use.length ? d.use.map((u: { kind?: unknown; name?: unknown }) => ({ kind: String(u.kind), name: String(u.name) })) : undefined }, e.time);
        for (const { agent } of receipts) {
          const input = d.inputs[agent];
          track(input, { agent, input, seq: e.seq, index: st.rawItems.length - 1 });
        }
        for (const to of [d.to ?? "", ...((d.also as string[] | undefined) ?? [])]) st.askedBy.set(to, (st.askedBy.get(to) ?? "") + "\n" + (d.text ?? ""));
        break;
      }
      case "message/assistant": {
        // an arena's picked answer: its card shows it
        if (d.arena) break;
        const parts: Part[] = d.message?.parts ?? [];
        if (d.model?.provider) cowLastModel()[e.agent ?? ""] = d.model;
        const text = textOf(parts, "text");
        const thinking = textOf(parts, "thinking");
        const citations: Citation[] = [];
        const seen = new Set<string>();
        for (const p of parts) {
          const url = p.meta?.url;
          if (p.type === "citation" && typeof url === "string" && /^https?:\/\//i.test(url) && !seen.has(url)) {
            seen.add(url);
            citations.push({ title: p.text || url, url });
          }
        }
        const searches = parts.filter((p) => p.type === "server_tool" && p.text).map((p) => p.text as string);
        const refusal = d.stop === "refusal";
        const turn = st.turns.get(e.agent ?? "");
        if (turn) {
          const ts = new Date(e.time).getTime();
          const u = d.usage ?? {};
          turn.steps.push({
            model: d.model?.provider ? d.model : undefined,
            usage: { input: u.input ?? 0, output: u.output ?? 0, cacheRead: u.cacheRead, cacheWrite: u.cacheWrite },
            ms: turn.stepAt !== undefined && ts >= turn.stepAt ? ts - turn.stepAt : undefined,
          });
          turn.stepAt = undefined;
        }
        if (QUIET_HEARTBEAT.test(text.trim()) && !parts.some((p) => p.type === "tool_call") && !citations.length && !searches.length && !refusal) {
          // Silent proactive heartbeat check: suppress both the NO_NUDGE sentinel
          // and its immediately preceding heartbeat trigger card so quiet checks
          // never clutter the conversation feed.
          const last = st.rawItems[st.rawItems.length - 1];
          if (last?.k === "bg" && last.kind === "heartbeat") {
            const arr = cowItems();
            arr.pop();
            if (arr.length > 0 && arr[arr.length - 1].k === "time") {
              arr.pop();
            }
            const prev = arr[arr.length - 1];
            const prevTime = prev && "time" in prev ? (prev as { time?: string }).time : undefined;
            st.lastTime = prevTime ? new Date(prevTime).getTime() : 0;
          }
          break;
        }
        if (text || thinking || citations.length || searches.length || refusal) {
          const it: AgentItem = { k: "agent", id, agent: e.agent ?? "", text, thinking, model: d.model, time: e.time, citations, searches, refusal, // the call's whole time: only thinking time when it wrote no reply text
            tookMs: text ? undefined : turn?.steps[turn.steps.length - 1]?.ms };
          owned.add(it);
          const narration = parts.some((p) => p.type === "tool_call");
          const tu = turnFor(e.agent ?? "", id, e.time);
          const msgPart: TurnPart = { k: "msg", it, narration };
          owned.add(msgPart);
          tu.parts.push(msgPart);
          if (turn) turn.lastRef = { turnId: tu.id, msgId: id };
        }
        break;
      }
      case "subagent/spawned": {
        const r: SubRun = {
          revision: d.revision, ephemeral: d.ephemeral,
          callId: d.callId, taskId: d.taskId, boardRoot: d.boardRoot, parent: d.parent, parentSession: d.parentSession,
          session: d.childSession, child: d.child, task: d.task ?? "", provider: d.provider ?? "", started: e.time,
        };
        if (r.session) {
          owned.add(r);
          cowSubruns().push(r);
          st.subOf.set(r.session, r);
          // Background runs may start out of order. Only old logs lack call IDs.
          const i = r.callId ? st.pendingDelegate.indexOf(r.callId) : 0;
          const cid = i >= 0 ? st.pendingDelegate.splice(i, 1)[0] : undefined;
          if (cid) {
            const step = cowStep(cid);
            if (step) step.sub = r.session;
          }
        }
        break;
      }
      case "subagent/reviewed":
      case "subagent/finished": {
        let r = st.subOf.get(d.childSession);
        if (r) {
          if (!owned.has(r)) {
            const arr = cowSubruns();
            const idx = arr.lastIndexOf(r);
            r = { ...r };
            owned.add(r);
            if (idx >= 0) arr[idx] = r;
            st.subOf.set(d.childSession, r);
          } else {
            subrunsDirty = true;
          }
          if (e.type === "subagent/reviewed") {
            if (r.stop === "completed" && d.member && ["accepted", "returned"].includes(d.decision)) {
              r.reviews = [...(r.reviews ?? []).filter((v) => v.member !== d.member), { seq: e.seq, note: d.note, member: d.member, name: d.name, decision: d.decision, time: e.time }];
              if (r.revision?.previous) {
                for (let i = st.rawItems.length - 1; i >= 0; i--) {
                  const it = st.rawItems[i];
                  if (it.k === "bg" && it.revision && it.sub === r.session) {
                    cowItems()[i] = { ...it, revision: r };
                    break;
                  }
                }
              }
            }
            break;
          }
          Object.assign(r, { finished: e.time, stop: d.stopReason, diagnostic: d.diagnostic, receipt: d.receipt });
          // A human-requested revision doesn't generate a new model turn
          // for the parent. Link to its result without copying the answer.
          if (r.revision?.previous && r.parentSession === e.session) {
            push({ k: "bg", id, kind: "delegation", revision: r, ok: r.stop === "completed",
              title: "", task: r.task, body: "", sub: r.session, time: e.time }, e.time);
          }
        }
        break;
      }
      case "tool/call": {
        const call: ToolCall = d.call ?? { id: id, name: "?", args: null };
        st.calls.set(call.id, call);
        const step: Step = { call, time: e.time };
        owned.add(step);
        st.steps.set(call.id, step);
        if (call.name === "delegate") st.pendingDelegate.push(call.id);
        const tt = turnFor(e.agent ?? "", id, e.time);
        const lastPart = tt.parts[tt.parts.length - 1];
        if (lastPart?.k === "steps") {
          if (!owned.has(lastPart)) {
            const stepsCopy = [...lastPart.steps, step];
            const np: TurnPart = { ...lastPart, steps: stepsCopy };
            owned.add(np);
            owned.add(stepsCopy);
            tt.parts[tt.parts.length - 1] = np;
            st.stepMeta.set(call.id, { turnId: tt.id, partId: np.id });
          } else {
            lastPart.steps.push(step);
            st.stepMeta.set(call.id, { turnId: tt.id, partId: lastPart.id });
          }
        } else {
          const stepsArr = [step];
          const np: TurnPart = { k: "steps", id, steps: stepsArr };
          owned.add(np);
          owned.add(stepsArr);
          tt.parts.push(np);
          st.stepMeta.set(call.id, { turnId: tt.id, partId: id });
        }
        break;
      }
      case "tool/result": {
        const r: ToolResult = d;
        const step = cowStep(r.callId);
        if (step) {
          step.result = r;
          step.doneAt = e.time;
        }
        const name = r.name ?? st.calls.get(r.callId)?.name;
        if (name === "delegate" && r.isError) st.pendingDelegate = st.pendingDelegate.filter((id) => id !== r.callId);
        // a background delegation: remember its task for the result card
        const dm = /Delegated as (\S+?)\b/.exec(r.content ?? "");
        if (dm && name === "delegate") {
          const a = st.calls.get(r.callId)?.args;
          const task = typeof a === "string" ? (() => { try { return JSON.parse(a).task; } catch { return ""; } })() : (a as { task?: unknown } | null | undefined)?.task;
          if (task) st.delegated.set(dm[1], { task: String(task), callId: r.callId });
        }
        if (name && cards?.has("tool:" + name)) {
          let result: unknown;
          try {
            result = JSON.parse(r.content);
          } catch {
            result = { text: r.content };
          }
          push({ k: "plugin", id, type: "tool:" + name, data: { args: st.calls.get(r.callId)?.args ?? {}, result, isError: !!r.isError }, time: e.time }, e.time);
        }
        break;
      }
      case "approval/asked": {
        const req: ApprovalRequest = { ...d, session: d.session ?? e.session, agent: d.agent ?? e.agent ?? "" };
        const it: ApprovalItem = { k: "approval", id, req, call: st.calls.get(req.callId), time: e.time };
        owned.add(it);
        st.approvals.set(req.callId, it);
        const turn = st.turns.get(req.agent);
        if (turn?.input && st.receiptRows.has(turn.input)) {
          (turn.waiting ??= new Set()).add(req.callId);
          receipt(req.agent, turn.input, "waiting");
        }
        // a server's question waits on the call it belongs to
        const step = cowStep(req.parent || req.callId);
        if (step) {
          step.awaiting = true;
          step.asking = !!req.elicit;
        }
        push(it, e.time);
        break;
      }
      case "approval/decided": {
        const oldIt = st.approvals.get(d.callId);
        const ag = oldIt?.req.agent ?? e.agent ?? "";
        const turn = st.turns.get(ag);
        if (turn?.input && turn.waiting?.delete(d.callId) && !turn.waiting.size) receipt(ag, turn.input, "running");
        const dec: Decision = { outcome: d.outcome, message: d.message, remember: d.remember, by: d.by, values: d.values };
        // a question stays in the feed, saying how it was answered; the
        // call it belongs to carries on (no decision of its own)
        if (oldIt?.req.elicit) {
          const ps = oldIt.req.parent ? cowStep(oldIt.req.parent) : undefined;
          // ask_user and plan_propose fold inline into their own timeline step once answered so they
          // never linger below the agent's follow-up reply in the same turn.
          if ((oldIt.req.elicit.mode === "question" || oldIt.req.elicit.mode === "plan") && ps) {
            ps.awaiting = ps.asking = false;
            ps.elicit = oldIt.req.elicit;
            ps.decision = dec;
            const arr = cowItems();
            const at = arr.lastIndexOf(oldIt);
            if (at >= 0) arr.splice(at, 1);
            if (!owned.has(oldIt)) {
              const nextIt: ApprovalItem = { ...oldIt, decided: dec };
              owned.add(nextIt);
              st.approvals.set(d.callId, nextIt);
            } else {
              oldIt.decided = dec;
            }
            break;
          }
          let it = oldIt;
          if (!owned.has(it)) {
            const arr = cowItems();
            const idx = arr.lastIndexOf(it);
            it = { ...it, decided: dec };
            owned.add(it);
            if (idx >= 0) arr[idx] = it;
            st.approvals.set(d.callId, it);
          } else {
            it.decided = dec;
          }
          if (ps) ps.awaiting = ps.asking = false;
          break;
        }
        const step = cowStep(d.callId);
        if (step) {
          step.awaiting = false;
          step.decision = dec;
          // the answer shows on the tool step itself; the card leaves the feed
          if (oldIt) {
            const arr = cowItems();
            const at = arr.lastIndexOf(oldIt);
            if (at >= 0) arr.splice(at, 1);
            if (!owned.has(oldIt)) {
              const nextIt: ApprovalItem = { ...oldIt, decided: dec };
              owned.add(nextIt);
              st.approvals.set(d.callId, nextIt);
            } else {
              oldIt.decided = dec;
            }
          }
        } else if (oldIt) {
          let it = oldIt;
          if (!owned.has(it)) {
            const arr = cowItems();
            const idx = arr.lastIndexOf(it);
            it = { ...it, decided: dec };
            owned.add(it);
            if (idx >= 0) arr[idx] = it;
            st.approvals.set(d.callId, it);
          } else {
            it.decided = dec;
          }
        }
        break;
      }
      case "im/brief_delivered": {
        const approval = st.approvals.get(d.callId);
        if (approval?.req.tool === "feishu_brief" && approval.decided?.outcome === "allowed-once" && d.messageId && d.chat) {
          push({ k: "sys", id, tone: "info", text: "", key: "appr.briefReceipt", vars: { chat: d.chat, message: d.messageId } }, e.time);
        }
        break;
      }
      case "model/chosen": {
        // choices in a row (nothing said in between): only the last counts
        let k = st.rawItems.length - 1;
        while (k >= 0 && st.rawItems[k].k === "time") k--;
        const prev = st.rawItems[k];
        if (prev?.k === "sys" && prev.key === "chat.modelChosen" && prev.vars?.agent === (e.agent ?? "")) {
          cowItems().splice(k, 1);
        }
        push({ k: "sys", id, tone: "muted", text: "", key: "chat.modelChosen", vars: { agent: e.agent ?? "", to: d.to ? `${d.to.provider}/${d.to.model}` : "" } }, e.time);
        if (d.to) cowLastModel()[e.agent ?? ""] = d.to;
        if ((e.agent ?? "") in st.stuck) delete cowStuck()[e.agent ?? ""];
        break;
      }
      case "model/switched":
        push({ k: "switch", id, agent: e.agent ?? "", from: d.from, to: d.to, reason: d.reason ?? "", detail: d.detail }, e.time);
        if (d.to) cowLastModel()[e.agent ?? ""] = d.to;
        // the conversation keeps it until a new task (features/router stuck)
        if (d.to) cowStuck()[e.agent ?? ""] = d.to;
        break;
      case "mode/changed":
        push({ k: "mode", id, agent: e.agent ?? "", to: d.to, until: d.until && !String(d.until).startsWith("0001") ? d.until : undefined }, e.time);
        break;
      case "compaction/summary":
        if (e.agent) {
          if (e.agent in st.stuck) delete cowStuck()[e.agent];
        } else if (Object.keys(st.stuck).length > 0) {
          st.stuck = {};
          owned.add(st.stuck);
        }
        push({ k: "compact", id, summary: d.summary ?? "", before: d.tokensBefore ?? 0, after: d.tokensAfter ?? 0 }, e.time);
        // the footer's context figure follows the compaction until the next step
        if (d.tokensAfter && st.context[e.agent ?? ""]) cowContext()[e.agent ?? ""] = { ...st.context[e.agent ?? ""], tokens: d.tokensAfter };
        if (d.uptoSeq) cowCompactedUpto()[e.agent ?? ""] = d.uptoSeq;
        break;
      case "turn/start": {
        const ag = e.agent ?? "";
        receipt(ag, d.input, "running");
        breakTurns(ag);
        if (!st.openTurns.has(ag)) cowOpenTurns().add(ag);
        if (ag in st.lastTurn) delete cowLastTurn()[ag];
        if (d.tag === "greeting") st.greeting.add(ag);
        else st.greeting.delete(ag);
        st.turns.set(ag, { from: st.pendingFrom.get(ag) ?? st.pendingFrom.get(""), input: d.input, steps: [] });
        st.pendingFrom.delete(ag);
        st.pendingFrom.delete("");
        break;
      }
      case "turn/end": {
        const ag = e.agent ?? "";
        if (st.openTurns.has(ag)) cowOpenTurns().delete(ag);
        st.greeting.delete(ag);
        const answered = st.askedBy.get(ag);
        breakTurns(ag);
        const turn = st.turns.get(ag);
        const input = d.input ?? turn?.input;
        const failed = ["failed", "blocked", "incomplete", "refused"].includes(d.status);
        const state = failed ? "failed" : ["waiting_user", "waiting_approval"].includes(d.status) ? "waiting" : d.status;
        if (input && ["completed", "failed", "cancelled", "interrupted", "rejected", "waiting"].includes(state)) receipt(ag, input, state);
        st.turns.delete(ag);
        if (turn?.lastRef) {
          const tu = cowTurnById(turn.lastRef.turnId);
          if (tu) {
            for (let pi = tu.parts.length - 1; pi >= 0; pi--) {
              const p = tu.parts[pi];
              if (p.k === "msg" && p.it.id === turn.lastRef.msgId) {
                let it = p.it;
                if (!owned.has(it)) {
                  it = { ...it };
                  owned.add(it);
                  const np: TurnPart = { ...p, it };
                  owned.add(np);
                  tu.parts[pi] = np;
                }
                it.asked = (answered ?? "") + (st.askedBy.get("") ?? "");
                st.askedBy.delete(ag);
                st.askedBy.delete("");
                it.stats = { steps: turn.steps, status: d.status ?? "" };
                it.turnFrom = turn.from;
                it.turnInput = turn.input;
                it.turnEnded = e.time;
                if (turn.from !== undefined) cowLastTurn()[ag] = { item: it.id, from: turn.from };
                break;
              }
            }
          }
        }
        if (failed) {
          push({ k: "sys", id, tone: "error", text: d.error ?? "", key: "chat.turnFailed", vars: { error: d.error ?? "" } }, e.time);
          // a failed turn can be retried from its first message (when it has
          // no reply to regenerate, the error row offers it)
          if (turn?.from !== undefined && !turn.lastRef) cowLastTurn()[ag] = { item: id, from: turn.from };
        }
        else if (d.status === "cancelled") push({ k: "sys", id, tone: "muted", text: "", key: "chat.turnCancelled" }, e.time);
        break;
      }
      case "turn/error":
        push({ k: "sys", id, tone: "error", text: d.error ?? d.text ?? JSON.stringify(d) }, e.time);
        break;
      case "step/start":
        cowContext()[e.agent ?? ""] = { tokens: d.contextTokens ?? 0, window: d.contextWindow ?? 0, model: d.model };
        if (d.model?.provider) cowLastModel()[e.agent ?? ""] = d.model;
        {
          const turn = st.turns.get(e.agent ?? "");
          if (turn) turn.stepAt = new Date(e.time).getTime();
        }
        break;
      case "channel/handover":
        push({ k: "handover", id, from: d.from ?? e.agent ?? "", to: d.to ?? "", note: d.note ?? "", files: d.files ?? [], time: e.time }, e.time);
        break;
      case "channel/owner":
        // created: implied by the channel; handover: shown by channel/handover.
        if (d.reason === "assigned" || d.reason === "reassigned") {
          push({ k: "owner", id, owner: d.owner, prev: d.prev, by: d.by, reason: d.reason }, e.time);
        }
        break;
      case "channel/state":
        if (st.seenState) {
          const prev = st.rawItems[st.rawItems.length - 1];
          // Archive stops first: show one line, not "stopped" + "archived".
          if (d.state === "archived" && prev?.k === "chstate" && prev.state === "paused") cowItems().pop();
          push({ k: "chstate", id, state: d.state, by: d.by }, e.time);
        }
        st.seenState = true;
        break;
      case "page/shown": {
        if (!d.path) break;
        const tu = turnFor(e.agent ?? "", id, e.time);
        // a new version of the same page replaces the one shown before
        const nextParts = tu.parts.filter((x) => !(x.k === "page" && x.p.path === d.path));
        nextParts.push({ k: "page", id, p: { ...d, agent: d.agent || e.agent, time: d.time || e.time } });
        owned.add(nextParts);
        tu.parts = nextParts;
        break;
      }
      case "open-artifact/artifact":
      case "artideck/artifact": {
        if (!d.url) break;
        const tu = turnFor(e.agent ?? "", id, e.time);
        // one card per artifact in a turn, where it was last changed
        const nextParts = tu.parts.filter((x) => !(x.k === "artifact" && x.a.url === d.url));
        nextParts.push({ k: "artifact", id, a: { ...d, agent: d.agent || e.agent } });
        owned.add(nextParts);
        tu.parts = nextParts;
        break;
      }
      case "preview/opened":
        if (d.url) turnFor(e.agent ?? "", id, e.time).parts.push({ k: "preview", id, p: { ...d, agent: d.agent || e.agent, time: d.time || e.time } });
        break;
      case "tool/progress": {
        const step = d.callId ? cowStep(d.callId) : undefined;
        if (step) step.progress = d.text || undefined;
        break;
      }
      case "computer/action": {
        const step = d.call ? cowStep(d.call) : undefined;
        if (step) {
          if (!step.computer) {
            step.computer = [d as ComputerAction];
            owned.add(step.computer);
          } else if (owned.has(step.computer)) {
            step.computer.push(d as ComputerAction);
          } else {
            step.computer = [...step.computer, d as ComputerAction];
            owned.add(step.computer);
          }
        }
        break;
      }
      case "media/generated": {
        const f: MediaFile = { path: d.path ?? "", mime: d.mime ?? "", size: d.size ?? 0, prompt: d.prompt ?? "" };
        const jobId = d.job ? st.videoJobs.get(d.job) : undefined;
        if (jobId) {
          const job = cowMedia(jobId);
          if (job) {
            job.files = [f];
            owned.add(job.files);
            job.status = "done";
          }
          break;
        }
        // the images of one call, and of the calls of one reply (four
        // variations made side by side), show together
        const ag = e.agent ?? "";
        const tu0Id = st.cur.get(ag);
        const tu0 = tu0Id ? st.turnById.get(tu0Id) : undefined;
        const prev = tu0?.parts[tu0.parts.length - 1];
        const lastMedia = st.lastMediaId ? st.mediaById.get(st.lastMediaId) : null;
        const joins =
          lastMedia && lastMedia.kind === "image" && d.kind === "image" &&
          ((d.call && lastMedia.call === d.call) || (tu0 && tu0.parts.some((p) => p.k === "media" && p.m === lastMedia) && (prev?.k === "steps" || (prev?.k === "media" && prev.m === lastMedia))));
        if (joins && st.lastMediaId) {
          const lm = cowMedia(st.lastMediaId);
          if (lm) {
            lm.files.push(f);
            if (d.call && !lm.calls?.includes(d.call)) {
              if (!lm.calls) {
                lm.calls = [d.call];
                owned.add(lm.calls);
              } else {
                lm.calls.push(d.call);
              }
            }
          }
          // keep the pictures where the first ones are: the steps after them stay below
          break;
        }
        const files = [f];
        const callsArr = d.call ? [d.call] : [];
        const m: MediaItem = { k: "media", id, agent: ag, kind: d.kind === "video" ? "video" : "image", files, prompt: d.prompt ?? "", model: d.model ?? "", call: d.call, calls: callsArr, job: d.job, status: "done", time: e.time };
        owned.add(m);
        owned.add(files);
        owned.add(callsArr);
        st.mediaById.set(id, m);
        st.lastMediaId = id;
        // in the turn that made them, where the call ran (its step line is
        // not shown: the pictures are what it did)
        if (tu0Id) {
          const tu = cowTurnById(tu0Id)!;
          st.mediaOwner.set(id, tu.id);
          const mp: TurnPart = { k: "media", id, m };
          owned.add(mp);
          tu.parts.push(mp);
        } else {
          st.mediaOwner.set(id, null);
          push(m, e.time);
        }
        break;
      }
      case "media/video-job": {
        const jobId = st.videoJobs.get(d.job);
        if (d.status === "started" && !jobId) {
          const files: MediaFile[] = [];
          const m: MediaItem = {
            k: "media",
            id,
            agent: e.agent ?? "",
            kind: "video",
            files,
            prompt: d.prompt ?? "",
            model: d.model ?? "",
            job: d.job,
            status: "pending",
            spec: { seconds: d.seconds, aspect: d.aspect, resolution: d.resolution },
            time: e.time,
          };
          owned.add(m);
          owned.add(files);
          st.mediaById.set(id, m);
          st.mediaOwner.set(id, null);
          st.videoJobs.set(d.job, id);
          push(m, e.time);
        } else if (jobId && d.status === "failed") {
          const it = cowMedia(jobId);
          if (it) {
            it.status = "failed";
            it.error = d.error ?? "";
          }
        } else if (jobId && d.status === "done") {
          const curM = st.mediaById.get(jobId);
          if (curM && curM.files.length) {
            const it = cowMedia(jobId);
            if (it) it.status = "done";
          }
        }
        break;
      }
      case "notice":
        if (d.rejectedInput) receipt(e.agent ?? "", d.rejectedInput, "rejected");
        push({ k: "sys", id, tone: "info", text: d.text ?? "" }, e.time);
        break;
      case "queue/paused":
        push({ k: "sys", id, tone: "muted", text: "", key: "chat.paused" }, e.time);
        break;
      case "queue/resumed":
        push({ k: "sys", id, tone: "muted", text: "", key: "chat.resumed" }, e.time);
        break;
      case "goal/set":
        push(
          {
            k: "goal",
            id,
            event: "set",
            agent: d.agent || e.agent,
            objective: d.objective ?? "",
            maxRounds: typeof d.maxRounds === "number" ? d.maxRounds : undefined,
            criteriaCount: Array.isArray(d.criteria) ? d.criteria.length : 0,
            time: e.time,
          },
          e.time,
        );
        break;
      case "goal/checkpoint":
        push(
          {
            k: "goal",
            id,
            event: "checkpoint",
            agent: e.agent,
            round: typeof d.round === "number" ? d.round : undefined,
            summary: d.summary ?? "",
            completedCount: Array.isArray(d.completedCriteria) ? d.completedCriteria.length : 0,
            verified: !!d.verified,
            tokens: typeof d.tokens === "number" && d.tokens > 0 ? d.tokens : undefined,
            usd: typeof d.usd === "number" && d.usd > 0 ? d.usd : undefined,
            time: e.time,
          },
          e.time,
        );
        break;
      case "goal/status":
        push(
          {
            k: "goal",
            id,
            event: "status",
            agent: e.agent,
            status: d.status ?? "",
            round: typeof d.rounds === "number" ? d.rounds : undefined,
            code: d.code || undefined,
            reason: d.reason || undefined,
            summary: d.summary || undefined,
            verified: !!d.verified,
            completedCount: Array.isArray(d.completedCriteria) ? d.completedCriteria.length : 0,
            authorized: typeof d.authorized === "boolean" ? d.authorized : undefined,
            time: e.time,
          },
          e.time,
        );
        break;
      case "goal/cleared":
        push({ k: "goal", id, event: "cleared", agent: e.agent, time: e.time }, e.time);
        break;
      default:
        // session/created, session/meta, input/*, step/end, agent/inject, approval/policy: not shown
        if (cards?.has(e.type)) push({ k: "plugin", id, type: e.type, data: d, time: e.time }, e.time);
        break;
    }
  }

  // a time divider closing the conversation stands for nothing (trim on output, keep rawItems intact)
  if (itemsMutated) {
    let end = st.rawItems.length;
    while (end > 0 && st.rawItems[end - 1].k === "time") end--;
    st.lastOutItems = end === st.rawItems.length ? st.rawItems : st.rawItems.slice(0, end);
  }
  // an arena's runs are its card's columns, not helpers being waited for
  if (subrunsDirty) {
    st.lastHelpers = st.arenaSessions.size ? st.subruns.filter((r) => !st.arenaSessions.has(r.session)) : st.subruns;
  }
  st.len = events.length;
  st.last = events[events.length - 1];
  return {
    items: st.lastOutItems,
    context: st.context,
    lastModel: st.lastModel,
    stuck: st.stuck,
    openTurns: st.openTurns,
    subruns: st.lastHelpers,
    compactedUpto: st.compactedUpto,
    lastTurn: st.lastTurn,
    reactions: st.reactions,
    pins: st.pins,
  };
}

/** `cards` are event types plugins render (conversation.node keys). */
export function project(events: SessionEvent[], cards?: ReadonlySet<string>): Projection {
  const cacheKey = cards && cards.size > 0 ? [...cards].sort().join("\0") : "";
  let byKey = projCache.get(events);
  const hit = byKey?.get(cacheKey);
  if (hit) return hit;

  let state: IncrementalState | undefined;
  let startIdx = 0;
  let fresh = true;

  if (events.length > 1) {
    // Check recent tail positions (index len-2 first for single-event SSE append,
    // up to 64 events back for batched appends).
    const minIdx = Math.max(0, events.length - 65);
    for (let idx = events.length - 2; idx >= minIdx; idx--) {
      const prevMap = incCache.get(events[idx]);
      const cand = prevMap?.get(cacheKey);
      if (cand && cand.len === idx + 1 && cand.first === events[0] && cand.last === events[idx]) {
        let hasRewind = false;
        for (let j = cand.len; j < events.length; j++) {
          if (events[j].type === "history/rewind") {
            hasRewind = true;
            break;
          }
        }
        if (!hasRewind) {
          // Move ownership of IncrementalState forward to the new tail event
          // so any future branch from events[idx] never mutates shared state.
          prevMap!.delete(cacheKey);
          state = cand;
          startIdx = cand.len;
          fresh = false;
        }
        break;
      }
    }
  }

  if (!state) state = createState(events);
  const result = advanceState(state, events, startIdx, cards, fresh);

  if (events.length > 0) {
    const tail = events[events.length - 1];
    let tailMap = incCache.get(tail);
    if (!tailMap) {
      tailMap = new Map();
      incCache.set(tail, tailMap);
    }
    tailMap.set(cacheKey, state);
  }

  if (!byKey) {
    byKey = new Map();
    projCache.set(events, byKey);
  }
  byKey.set(cacheKey, result);
  return result;
}

/** Last text message in the log (for list snippets). */
export function lastSnippet(events: SessionEvent[] | undefined): { text: string; time: string } | null {
  if (!events) return null;
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i];
    if (e.type === "message/user" && !BG_FROM.has(e.data?.from ?? "") && !INJECTED.test(e.data?.text ?? "")) return { text: e.data?.text ?? "", time: e.time };
    if (e.type === "message/assistant") {
      const t = textOf(e.data?.message?.parts, "text");
      if (t && !QUIET_HEARTBEAT.test(t.trim())) return { text: t, time: e.time };
    }
  }
  return null;
}

/** Best-effort one-line rendering of tool arguments. */
export function argsPreview(raw: unknown): string {
  if (raw == null) return "";
  let args: unknown = raw;
  if (typeof raw === "string") {
    try {
      args = JSON.parse(raw);
    } catch {
      return raw;
    }
  }
  if (args == null) return "";
  if (typeof args !== "object") return String(args);
  const o = args as Record<string, unknown>;
  for (const k of ["command", "cmd", "task", "prompt", "path", "url", "query", "queries", "file", "pattern", "title", "name", "emoji", "text", "note", "id"]) {
    const v = o[k];
    if (typeof v === "string") return v;
    if (Array.isArray(v)) return v.join(" ");
  }
  // never the raw object: its first short text value, or nothing
  for (const v of Object.values(o)) if (typeof v === "string" && v.length <= 120 && !/[<{]/.test(v)) return v;
  return "";
}

export function argsFull(args: unknown): string {
  if (args == null) return "";
  if (typeof args === "string") {
    try {
      return JSON.stringify(JSON.parse(args), null, 2);
    } catch {
      return args;
    }
  }
  return JSON.stringify(args, null, 2);
}
