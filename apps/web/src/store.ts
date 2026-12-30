import { emptyComposer, type ComposerDraft } from "./lib/composerDraft";
// Global client state: a tiny external store (useSyncExternalStore) holding
// server data (agents, sessions, approvals, models, session event logs,
// live stream buffers) and UI state. Server data is only ever refreshed from
// the REST API or applied from SSE pushes; the conversation is a projection
// of the session events.

import { useMemo, useRef, useSyncExternalStore } from "react";
import {
  API,
  DEFAULT_TEAM,
  desktop,
  installedVersion,
  type ArtideckStatus,
  type OpenArtifactStatus,
  teamOf,
  type TeamView,
  type AgentView,
  type Attachment,
  type ApprovalRequest,
  type BrowserState,
  type ComputerState,
  type ChannelView,
  type SessionSummary,
  type ModelsResponse,
  type LocalAgentInfo,
  type ModelRef,
  type SessionEvent,
  type SessionMeta,
  type StreamChunk,
  type SystemInfo,
  type UIContribution,
  type PreviewInfo,
  type Nudge,
  type AchievementUnlockEvent,
  getToken,
  unauthorized,
  type Quote,
} from "./api";
import { savedRelay, tunnelEvents, viaRelay } from "./tunnel";
import { observeTurnEnd } from "./lib/turnCompletions";
import { notifyApprovals } from "./companion";
import { getLang, loadLang, setLang as setLangRaw, t, type Lang } from "./i18n";
import { localAgentLabel, modelKind, setUserProviders } from "./format";
import { argsPreview } from "./projection";
import { agentActivity, workElsewhere, restoreTools, updateTools, type ActiveTools, type Activity } from "./lib/agentActivity";
import { errMsg } from "./lib/errors";
import { localizePrimaries } from "./lib/primaryAgent";
import { createSessionSync } from "./lib/sessionSync";
import { sharedEvents, streamKey } from "./lib/sharedEvents";
import { sessionNotice } from "./lib/sessionNotice";
import { createStreamBuffer, type StreamBuf } from "./lib/streamBuffer";
import { applySuggestion, settleSuggestion, syncSuggestions, type Suggestion, type Suggestions } from "./lib/suggestions";
import { decodeDrafts, draftStorageKey, encodeDrafts } from "./lib/draftStorage";

export type View = "chat" | "newAgent" | "settings" | "desk";
/** The pages of the 工作台 (the list's foot): used every day, so not in settings. */
export type DeskPage = "library" | "auto" | "memory" | "achievements" | "office";
/** Built-in tabs, or `ui:<key>` for a plugin's sidebar-right.tab. */
export type PanelTab = "new" | "task" | "schedule" | "files" | "code" | "terminal" | "preview" | "library" | "docs" | "agent" | `ui:${string}`;
export type Theme = "system" | "light" | "dark";
export type SettingsSection =
  | "general"
  | "profile"
  | "vault"
  | "notify"
  | "keys"
  | "models"
  | "market"
  | "docs"
  | "artifacts"
  | "artideck"
  | "computer"
  | "browser"
  | "webhooks"
  | "datasources"
  | "proxy"
  | "git"
  | "hooks"
  | "hosts"
  | "teams"
  | "im"
  | "team";

const SETTINGS_SECTIONS: ReadonlySet<string> = new Set<SettingsSection>([
  "general",
  "profile",
  "vault",
  "notify",
  "keys",
  "models",
  "market",
  "docs",
  "artifacts",
  "artideck",
  "computer",
  "browser",
  "webhooks",
  "datasources",
  "proxy",
  "git",
  "hooks",
  "hosts",
  "teams",
  "im",
  "team",
]);

export function isSettingsSection(v: string | undefined): v is SettingsSection {
  return !!v && SETTINGS_SECTIONS.has(v);
}

/** A file picked in the composer, uploading or ready to send. */
export interface PendingFile {
  id: number;
  name: string;
  size: number;
  mime: string;
  state: "up" | "ok" | "err";
  att?: Attachment;
  error?: string;
  agent: string;
  upload: (signal: AbortSignal) => Promise<Attachment>;
  controller?: AbortController;
  /** Local preview URL, available even before upload completes. */
  preview?: string;
}

export interface Me {
  id: string;
  name: string;
  role: "owner" | "admin" | "member" | "viewer";
  approve: string[];
}

export type ToastKind = "info" | "success" | "error";

export interface Toast {
  id: number;
  text: string;
  kind: ToastKind;
  /** how long it stays (ms) while not hovered */
  ms: number;
}

export interface Profile {
  displayName: string;
  /** default model order for new agents (GET /api/settings) */
  defaultModels?: string[];
  dndUntil: string;
  system: SystemInfo | null;
  /** 预测下一句 is on (Settings › 通用; default yes) */
  promptSuggestions?: boolean;
}

export interface State {
  authed: boolean | null; // null = checking
  /** What this client may do: "desktop" (full control) or "mobile"
   *  (view, approve, send) — paired phones (GET /api/whoami). */
  tier: "desktop" | "mobile" | "viewer";
  /** Who is using this client (GET /api/me): the owner or a team member. */
  me: Me | null;
  /** Bumped per board root on SSE "board.changed". */
  boardTick: Record<string, number>;
  /** a git change somewhere (features/git): the 代码 panel asks again */
  gitTick: number;
  /** a webhook change (an endpoint, a delivery): the Webhook page asks again */
  webhookTick: number;
  /** Bumped on SSE "goals.changed" */
  goalsTick: number;
  /** Bumped on SSE "memory.changed" */
  scheduleTick: number;
  memoryTick: number;
  /** Bumped on SSE "achievement.unlocked" */
  achTick: number;
  /** Queued celebration toasts for newly unlocked / upgraded badges */
  achToasts: { key: string; event: AchievementUnlockEvent }[];
  /** Bumped on SSE "heartbeat.changed" */
  heartbeatTick: number;
  /** Proactive nudges from heartbeat engine (newest first) */
  nudges: Nudge[];
  /** Count of unread proactive nudges */
  unreadNudges: number;
  /** Member to pair a device for when 主机与设备 opens (from 成员与角色). */
  pairFor: string | null;
  /** Sub-tab a deep link asks a settings page to open (e.g. market/mcp). */
  settingsTab: string | null;
  /** Folders created from the list; kept even while empty (settings.json). */
  savedFolders: string[];
  /** teams on this host, and the one the sidebar shows */
  teams: TeamView[];
  team: string;
  /** Interface slot contributions from plugins (GET /api/ui). */
  ui: UIContribution[];
  connected: boolean;
  agents: Record<string, AgentView>;
  /** The model each agent last ran on, from any conversation's events
   *  (a reply, a failover, a pick), with the first model of its order at
   *  the time: a vendor avatar follows it while that order holds. */
  liveModel: Record<string, LiveModel>;
  /** the agent list has arrived once (until then nothing is "empty") */
  agentsLoaded: boolean;
  /** the conversation list has arrived once */
  sessionsLoaded: boolean;
  /** on a phone: the list of settings sections is the page (no section open) */
  settingsList: boolean;
  /** the address has been followed (router.ts startRouter) */
  routed: boolean;
  sessions: Record<string, SessionMeta>;
  approvals: ApprovalRequest[];
  models: ModelsResponse | null;
  localAgents: LocalAgentInfo[];
  /** the 连接模型 dialog is open (from the welcome page, composer or an error) */
  connecting: boolean;
  summaries: Record<string, SessionSummary>;
  channels: Record<string, ChannelView>;
  browser: Record<string, BrowserState>; // agent id → browser state
  /** who operates which app now (features/computertools); null until known */
  computer: ComputerState | null;
  newChannel: boolean;
  /** folder new things are created in (the folder's + / menu), once */
  createIn: string;
  modelsTab: "providers" | "routing" | "catalog";
  /** File to open in the right panel's 文件 tab. */
  fileOpen: string | null;
  /** A reply can reopen the same file while its diff is visible. */
  fileOpenN: number;
  /** Only a flag. Unsaved file contents stay in the mounted editor. */
  fileDirty: boolean;
  /** the 文档库 document shown on the library page */
  libOpen: number | null;
  /** A page to show in the right panel's 预览 tab (n bumps per request). */
  previewOpen: { session: string; item: PreviewInfo; n: number } | null;
  /** Bumped on SSE "mcp" pushes so settings pages can refetch. */
  mcpTick: number;
  /** add-on updates waiting (插件与技能 badges) */
  addonUpdates: number;
  /** the connected Open Agent Docs server (null: none) */
  agentDocs: { url: string; workspace?: string; local: boolean } | null;
  /** Open Artifact is installed and on (Settings lists its library) */
  openArtifact: boolean;
  artideck: boolean;
  /** the docs page shown in the right panel's 文档 tab (null: the docs home) */
  docsOpen: string | null;
  events: Record<string, SessionEvent[]>;
  /** Agent → unfinished tool calls, including concurrent calls. */
  doing: ActiveTools;
  loadErr: Record<string, string>;
  streams: Record<string, StreamBuf>; // key `${session}|${agent}`
  view: View;
  current: string | null; // session id
  /** Fallback when the active conversation is deleted. Most recent last. */
  recentSessions: string[];
  /** Profile bits from GET /api/settings and /api/system (may be absent on older daemons). */
  profile: Profile;
  settings: SettingsSection;
  /** the 工作台 page shown while view is "desk" */
  desk: DeskPage;
  memoryTarget?: { agent?: string; input?: string; pending?: boolean };
  listOpen: boolean;
  panelOpen: boolean;
  panelTab: PanelTab;
  reviewTarget?: { agent: string; id: string };
  /** a sub-agent run (its session) shown in the right panel */
  subView: string | null;
  theme: Theme;
  /** your bubbles: neutral grey, or the agent's (channel's) colour, light or solid */
  bubbles: Bubbles;
  /** cards under links in messages (设置 › 通用), per browser */
  linkCards: boolean;
  /** Movable studio companion, per browser. */
  studioShortcut: boolean;
  /** 预测下一句: each composer's suggested next message (lib/suggestions) */
  suggestions: Suggestions;
  lang: Lang;
  palette: boolean;
  overrides: Record<string, string | null>; // agentId → model ref for next messages
  composers: Record<string, ComposerDraft>;
  drafts: Record<string, string>; // session → unsent text
  attach: Record<string, PendingFile[]>; // session → files picked for the next message
  replyTo: Record<string, Quote | undefined>; // session → the message the next one answers (回复)
  /** channel session → the topic (话题, its root seq) open beside its feed */
  openTopic: Record<string, number | undefined>;
  /** a message to scroll to and flash once its conversation shows it (search) */
  jump: { session: string; seq: number; pane?: number } | null;
  hostConfirm: string | null; // agent id awaiting host-mode confirm
  toasts: Toast[];
}

// The model chosen in a chat's composer survives a reload (per browser).
function loadOverrides(): Record<string, string | null> {
  try {
    const v = JSON.parse(localStorage.getItem("crewbase.modelOverrides") || "{}");
    return v && typeof v === "object" ? v : {};
  } catch {
    return {};
  }
}

/** Remembers (or clears) the composer's model choice for an agent. */
export function setModelOverride(agentId: string, ref: string | null) {
  setState((s) => {
    const overrides = { ...s.overrides, [agentId]: ref };
    if (ref === null) delete overrides[agentId];
    try {
      localStorage.setItem("crewbase.modelOverrides", JSON.stringify(overrides));
    } catch {
      /* private window: kept for this tab */
    }
    return { overrides };
  });
}

const LS = {
  get(k: string): string | null {
    try {
      return localStorage.getItem("crewbase." + k);
    } catch {
      return null;
    }
  },
  set(k: string, v: string | null) {
    try {
      if (v === null) localStorage.removeItem("crewbase." + k);
      else localStorage.setItem("crewbase." + k, v);
    } catch {
      /* ignore */
    }
  },
};

const narrow = () => window.matchMedia("(max-width: 820px)").matches;
const midWidth = () => window.matchMedia("(max-width: 1100px)").matches;

const HIST_MAX = 30;

const MODELS_CACHE = "crewbase.models";

function cachedModels(): ModelsResponse | null {
  try {
    const v = JSON.parse(localStorage.getItem(MODELS_CACHE) || "null");
    return v && Array.isArray(v.providers) ? v : null;
  } catch {
    return null;
  }
}

// Unsent text stays when the app reloads (kept a moment after typing).
let draftKey: string | undefined;
let draftTimer: ReturnType<typeof setTimeout> | undefined;
function flushDrafts() {
  if (draftTimer === undefined) return;
  clearTimeout(draftTimer);
  draftTimer = undefined;
  if (draftKey) LS.set(draftKey, encodeDrafts(state));
}
if (typeof window !== "undefined") window.addEventListener?.("pagehide", flushDrafts);

let state: State = {
  authed: null,
  tier: "desktop",
  me: null,
  boardTick: {},
  gitTick: 0,
  webhookTick: 0,
  goalsTick: 0,
  scheduleTick: 0,
  memoryTick: 0,
  achTick: 0,
  achToasts: [],
  heartbeatTick: 0,
  nudges: [],
  unreadNudges: 0,
  pairFor: null,
  settingsTab: null,
  connected: false,
  agents: {},
  liveModel: {},
  agentsLoaded: false,
  sessionsLoaded: false,
  routed: false,
  settingsList: false,
  sessions: {},
  approvals: [],
  // the last list this browser saw: the welcome page and pickers show it at
  // once instead of "looking for models", and refreshModels replaces it
  models: cachedModels(),
  localAgents: [],
  connecting: false,
  summaries: {},
  channels: {},
  browser: {},
  computer: null,
  newChannel: false,
  createIn: "",
  modelsTab: "providers",
  fileOpen: null,
  fileOpenN: 0,
  fileDirty: false,
  libOpen: null,
  previewOpen: null,
  mcpTick: 0,
  addonUpdates: 0,
  agentDocs: null,
  openArtifact: false,
  artideck: false,
  docsOpen: null,
  events: {},
  loadErr: {},
  streams: {},
  // the address says where a reload lands: settings shows its own page
  // (and loading) at once, not a conversation's
  view: typeof location !== "undefined" && location.hash.startsWith("#/settings") ? "settings" : typeof location !== "undefined" && location.hash.startsWith("#/new-agent") ? "newAgent" : typeof location !== "undefined" && location.hash.startsWith("#/desk") ? "desk" : "chat",
  current: LS.get("current"),
  recentSessions: LS.get("current") ? [LS.get("current")!] : [],
  profile: { displayName: "", dndUntil: "", system: null },
  savedFolders: [],
  teams: [],
  team: loadTeam(),
  ui: [],
  settings: ((): SettingsSection => {
    const m = typeof location !== "undefined" ? /^#\/settings\/([\w-]+)/.exec(location.hash)?.[1] : undefined;
    return isSettingsSection(m) ? m : "general";
  })(),
  desk: ((typeof location !== "undefined" && /^#\/desk\/(library|auto|memory|achievements|office)\b/.exec(location.hash)?.[1]) || "library") as DeskPage,
  listOpen: !narrow() || !LS.get("current"),
  panelOpen: !midWidth() && LS.get("panel") !== "0",
  panelTab: "agent",
  subView: null,
  theme: ((): Theme => {
    const v = LS.get("theme");
    return v === "light" || v === "dark" ? v : "system";
  })(),
  bubbles: ((): Bubbles => {
    const v = LS.get("bubbles");
    return v === "neutral" || v === "solid" ? v : "tint";
  })(),
  linkCards: LS.get("linkCards") !== "off",
  studioShortcut: LS.get("studioShortcut") !== "off",
  suggestions: {},
  lang: getLang(),
  palette: false,
  overrides: loadOverrides(),
  composers: {},
  drafts: {},
  attach: {},
  replyTo: {},
  openTopic: {},
  doing: {},
  jump: null,
  hostConfirm: null,
  toasts: [],
};

const subs = new Set<() => void>();
const streamSubs = new Set<() => void>();
const doingSubs = new Set<() => void>();
const liveModelSubs = new Set<() => void>();
const draftSubs = new Set<() => void>();

const noopSub = () => () => {};

function subOf(set: Set<() => void>) {
  return (f: () => void): (() => void) => {
    set.add(f);
    return () => set.delete(f);
  };
}

const subscribeStreams = subOf(streamSubs);
const subscribeDoing = subOf(doingSubs);

export function subscribeActivity(listener: () => void) {
  const offStreams = subscribeStreams(listener);
  const offDoing = subscribeDoing(listener);
  return () => { offStreams(); offDoing(); };
}

const subscribeLiveModel = subOf(liveModelSubs);
const subscribeDrafts = subOf(draftSubs);

export function getState(): State {
  return state;
}

/** Calls f after every non-ephemeral change (the router follows the store with it). */
export function subscribe(f: () => void): () => void {
  subs.add(f);
  return () => subs.delete(f);
}

/** a laptop beside something else (960–1100px): the side panel sits next to
 *  the conversation, and the list folds away while it is open */
const besideWidth = () => window.matchMedia("(min-width: 961px) and (max-width: 1100px)").matches;
let listFoldedForPanel = false;

const EPHEMERAL_KEYS = new Set<string>(["streams", "doing", "liveModel", "drafts"]);

export function setState(patch: Partial<State> | ((s: State) => Partial<State>)) {
  let p = typeof patch === "function" ? patch(state) : patch;
  const keys = Object.keys(p);
  if (keys.length === 0) return;
  if ("panelOpen" in p && p.panelOpen !== state.panelOpen && typeof window !== "undefined" && besideWidth()) {
    if (p.panelOpen && state.listOpen && !("listOpen" in p)) {
      p = { ...p, listOpen: false };
      listFoldedForPanel = true;
    } else if (!p.panelOpen && listFoldedForPanel && !("listOpen" in p)) {
      p = { ...p, listOpen: true };
      listFoldedForPanel = false;
    }
  }
  if ("listOpen" in p && p.listOpen) listFoldedForPanel = false;
  // every way an agent arrives (lists, patches, events) passes here: the
  // seeded primary assistant reads in the interface language
  if (p.agents && p.agents !== state.agents && getLang() === "en") {
    const agents = localizePrimaries(p.agents, { name: t("primary.defaultName"), role: t("primary.defaultRole"), companion: t("primary.companion") });
    if (agents !== p.agents) p = { ...p, agents };
  }
  state = { ...state, ...p };
  if ("current" in p) LS.set("current", state.current);
  if (draftKey && ("drafts" in p || "replyTo" in p)) {
    clearTimeout(draftTimer);
    draftTimer = setTimeout(flushDrafts, 400);
  }
  // First-run routing can tuck the profile away without changing a saved preference.
  if ("panelOpen" in p && !midWidth()) {
    const meeting = !state.routed && Object.values(state.agents).some((a) => a.primary && a.introducing && a.session === state.current);
    if (!meeting) LS.set("panel", state.panelOpen ? "1" : "0");
  }
  let notifyMain = false;
  for (const k of keys) {
    if (!EPHEMERAL_KEYS.has(k)) {
      notifyMain = true;
      break;
    }
  }
  if (notifyMain) subs.forEach((f) => f());
  if ("streams" in p) streamSubs.forEach((f) => f());
  if ("doing" in p) doingSubs.forEach((f) => f());
  if ("liveModel" in p) liveModelSubs.forEach((f) => f());
  if ("drafts" in p) draftSubs.forEach((f) => f());
}

export function useStore<T>(sel: (s: State) => T): T {
  return useSyncExternalStore(subscribe, () => sel(state));
}

export function useStream(key: string): StreamBuf | undefined {
  return useSyncExternalStore(key ? subscribeStreams : noopSub, () => (key ? state.streams[key] : undefined));
}

const EMPTY_STREAMS: [string, StreamBuf][] = [];

export function useSessionStreams(sessionId: string): [string, StreamBuf][] {
  const cache = useRef<{ src: Record<string, StreamBuf> | null; sid: string; val: [string, StreamBuf][] }>({
    src: null,
    sid: sessionId,
    val: EMPTY_STREAMS,
  });
  return useSyncExternalStore(subscribeStreams, () => {
    const c = cache.current;
    if (c.src === state.streams && c.sid === sessionId) return c.val;
    const prefix = sessionId + "|";
    const next: [string, StreamBuf][] = [];
    for (const k in state.streams) {
      if (k.startsWith(prefix)) next.push([k, state.streams[k]]);
    }
    if (
      c.sid === sessionId &&
      next.length === c.val.length &&
      next.every(([k, v], i) => c.val[i][0] === k && c.val[i][1] === v)
    ) {
      c.src = state.streams;
      return c.val;
    }
    const out = next.length ? next : EMPTY_STREAMS;
    cache.current = { src: state.streams, sid: sessionId, val: out };
    return out;
  });
}

export function useAgentDoing(agentId?: string) {
  return useSyncExternalStore(agentId ? subscribeDoing : noopSub, () => agentId ? state.doing[agentId]?.calls.at(-1) : undefined);
}

// Subscribe to the transition into writing, never to each token of the reply.
export function useAgentActivity(agent?: Pick<AgentView, "id" | "status" | "statusSession" | "session" | "paused">): Activity {
  const pending = useStore((s) => !!agent && s.approvals.some((a) => a.agent === agent.id));
  const running = agent?.status === "running";
  const key = running ? (agent.statusSession || agent.session) + "|" + agent.id : "";
  const writing = useSyncExternalStore(key ? subscribeStreams : noopSub, () => !!key && !!state.streams[key]?.text);
  const executing = useSyncExternalStore(key ? subscribeDoing : noopSub, () => {
    const tools = running && state.doing[agent.id];
    return !!tools && tools.calls.length > 0 && (!agent.statusSession || tools.session === agent.statusSession);
  });
  return agent ? agentActivity(agent, pending, executing, writing) : "idle";
}

export function useLiveModelState(agentId?: string): LiveModel | undefined {
  return useSyncExternalStore(agentId ? subscribeLiveModel : noopSub, () => (agentId ? state.liveModel[agentId] : undefined));
}

export function useDraft(sessionId: string): string {
  return useSyncExternalStore(subscribeDrafts, () => state.drafts[sessionId] ?? "");
}

// Only a draft appearing or disappearing affects the channel's topic list.
// Typing into an existing draft should not rebuild the list on each key.
export function useTopicDrafts(session: string) {
  const prefix = session + "#t";
  const textRoots = useSyncExternalStore(subscribeDrafts, () => Object.keys(state.drafts)
    .filter((k) => k.startsWith(prefix) && state.drafts[k]?.trim())
    .map((k) => k.slice(prefix.length)).join(","));
  const replies = useStore((s) => s.replyTo);
  const composers = useStore((s) => s.composers);
  return useMemo(() => {
    const roots = new Set(textRoots ? textRoots.split(",").map(Number) : []);
    for (const k in replies) if (k.startsWith(prefix) && replies[k]) roots.add(Number(k.slice(prefix.length)));
    for (const k in composers) if (k.startsWith(prefix) && composers[k]?.picks.length) roots.add(Number(k.slice(prefix.length)));
    return roots;
  }, [prefix, textRoots, replies, composers]);
}

export function useHasDraft(key: string) {
  const text = useSyncExternalStore(key ? subscribeDrafts : noopSub, () => !!state.drafts[key]?.trim());
  const extras = useStore((s) => !!(s.replyTo[key] || s.composers[key]?.picks.length));
  return text || extras;
}

const omit = <T,>(m: Record<string, T>, k: string): Record<string, T> => {
  if (!(k in m)) return m;
  const { [k]: _, ...rest } = m;
  return rest;
};

export function updateComposer(session: string, change: (prev: ComposerDraft) => ComposerDraft) {
  setState((s) => {
    const next = change(s.composers[session] ?? emptyComposer);
    const composers = !next.sending && !next.mode && !next.picks.length
      ? omit(s.composers, session)
      : { ...s.composers, [session]: next };
    return { composers };
  });
}

export function setDraftState(sessionId: string, value: string) {
  setState((s) => (s.drafts[sessionId] === value ? {} : { drafts: { ...s.drafts, [sessionId]: value } }));
}

// ---------------------------------------------------------------- UI actions

let toastId = 0;
/** 回复: the next message in session answers q (null: not any more). */
export function setReply(session: string, q: Quote | null) {
  setState((s) => ({ replyTo: { ...s.replyTo, [session]: q ?? undefined } }));
}

/** Opens the topic (话题) whose root is root beside the channel's feed
 *  (null: closes it). */
export function setOpenTopic(session: string, root: number | null) {
  setState((s) => (s.openTopic[session] === (root ?? undefined) ? {} : { openTopic: { ...s.openTopic, [session]: root ?? undefined } }));
}

/** A topic composer's key for its draft and 回复 (the main one's is the session). */
export { topicKey } from "./lib/topics";

/** A short notice at the top of the window. Errors stay longer (and are
 *  announced at once); every toast can be dismissed and pauses while hovered
 *  (the timer lives in the Toasts view in App.tsx). */
export function toast(text: string, kind: ToastKind = "info") {
  const id = ++toastId;
  const ms = kind === "error" ? 8000 : 3200;
  setState((s) => ({
    toasts: [...s.toasts.filter((x) => x.text !== text), { id, text, kind, ms }].slice(-4),
  }));
}

/** An error toast for whatever a failed call threw (see errMsg). */
export function toastError(e: unknown) {
  toast(errMsg(e), "error");
}

export function dismissToast(id: number) {
  setState((s) => (s.toasts.some((x) => x.id === id) ? { toasts: s.toasts.filter((x) => x.id !== id) } : {}));
}

// <html data-theme> always holds the resolved scheme ("light" | "dark"), so the
// stylesheets carry each dark override once, under :root[data-theme="dark"].
// index.html sets it before first paint; while the preference is "system" it
// follows prefers-color-scheme live.
let systemDark: MediaQueryList | null = null;
const followSystem = () => {
  document.documentElement.dataset.theme = systemDark?.matches ? "dark" : "light";
};

export function applyTheme(t: Theme) {
  systemDark ??= window.matchMedia?.("(prefers-color-scheme: dark)") ?? null;
  systemDark?.removeEventListener?.("change", followSystem);
  if (t === "system") {
    followSystem();
    systemDark?.addEventListener?.("change", followSystem);
  } else document.documentElement.dataset.theme = t;
  try {
    window.crewbaseMobile?.setTheme?.(t);
  } catch {
    /* ignore outside mobile shell */
  }
}

export type Bubbles = "neutral" | "tint" | "solid";

export function setBubbles(b: Bubbles) {
  LS.set("bubbles", b);
  setState({ bubbles: b });
}

/** Takes in suggested next messages from the daemon. */
export function receiveSuggestions(list: Suggestion[]) {
  setState((s) => {
    let next = s.suggestions;
    for (const sg of list) next = applySuggestion(next, sg);
    return next === s.suggestions ? {} : { suggestions: next };
  });
}

/** Only the latest read for a session can publish its snapshot. */
const suggestionReads = new Map<string, symbol>();
export async function loadSuggestions(session: string) {
  const token = getToken();
  if (!token) return;
  const request = Symbol();
  suggestionReads.set(session, request);
  const before = state.suggestions;
  try {
    const r = await API.suggestions(session);
    if (suggestionReads.get(session) !== request || token !== getToken()) return;
    const next = syncSuggestions(state.suggestions, before, session, r.items ?? []);
    if (next !== state.suggestions) setState({ suggestions: next });
  } catch {
    // A failed read says nothing about the current suggestions.
  } finally {
    if (suggestionReads.get(session) === request) suggestionReads.delete(session);
  }
}

/** The person took or dismissed a composer's suggestion. */
export function settleSuggestionOf(key: string) {
  setState((s) => {
    const next = settleSuggestion(s.suggestions, key);
    return next === s.suggestions ? {} : { suggestions: next };
  });
}

/** 预测下一句 on or off (kept by the daemon, which stops guessing). */
export async function setPromptSuggestions(on: boolean) {
  const r = await API.patchSettings({ promptSuggestions: on ? null : false });
  setState((s) => ({ profile: { ...s.profile, promptSuggestions: r.promptSuggestions !== false } }));
}

export function setLinkCards(on: boolean) {
  LS.set("linkCards", on ? null : "off");
  setState({ linkCards: on });
}

export function setStudioShortcut(on: boolean) {
  LS.set("studioShortcut", on ? null : "off");
  setState({ studioShortcut: on });
}

export function setTheme(t: Theme) {
  LS.set("theme", t === "system" ? null : t);
  applyTheme(t);
  setState({ theme: t });
}

export async function setLang(l: Lang) {
  await loadLang(l);
  setLangRaw(l);
  setState({ lang: l });
  // plugin entries, team names and the seeded primary assistant have
  // per-language wording
  void refreshUI();
  void refreshTeams();
  void refreshAgents().catch(() => {});
}

export function openAgentWork(agent: AgentView) {
  const work = workElsewhere(agent, state.sessions);
  if (work?.kind === "subagent" && work.parent) {
    openSession(work.parent);
    openSubRun(work.id);
  } else {
    openSession(work?.id ?? agent.session);
  }
}

export function openSession(id: string) {
  setState((s) => ({
    view: "chat",
    current: id,
    recentSessions: [...s.recentSessions.filter((x) => x !== id), id].slice(-HIST_MAX),
    listOpen: narrow() ? false : s.listOpen,
    palette: false,
    subView: id === s.current ? s.subView : null,
    fileOpen: id === s.current ? s.fileOpen : null,
  }));
}

/** ⌘[ / ⌘]: back and forward through the places shown (router.ts). */
export function goHistory(dir: -1 | 1) {
  history.go(dir);
}

/** Opens settings at sec; with no section, a phone shows the list of
 *  sections first. */
export function openSettings(sec?: SettingsSection, tab: string | null = null) {
  setState({ view: "settings", settings: sec ?? "general", settingsTab: tab, settingsList: !sec && narrow(), palette: false, listOpen: narrow() ? false : state.listOpen });
}

/** Opens a page of the 工作台 (文档库, 自动化) in the main column,
 *  beside the conversation list. */
export function openDesk(page: DeskPage, memoryTarget?: State["memoryTarget"]) {
  const open = page === "office" && desktop()?.openStudio;
  if (open) {
    setState({ palette: false });
    void open().catch(toastError);
    return;
  }
  setState({ view: "desk", desk: page, memoryTarget, palette: false, listOpen: narrow() ? false : state.listOpen });
}

export const isChat = (a?: AgentView) => a?.kind === "chat";


/** The name the daemon gives a chat before anything else names it. */
const CHAT_DEFAULT_NAME = "新对话";

/** What a chat is called: its name (the daemon renames a chat after its
 *  generated topic, and a name the person gave it stays), else the topic
 *  while it still has the default name. */
export const chatTitle = (a: AgentView, topic?: string) =>
  a.name && a.name !== CHAT_DEFAULT_NAME
    ? a.name
    : topic || (a.localAgent ? `${localAgentLabel(a.localAgent)} · ${t("chat.newTitle")}` : a.name === CHAT_DEFAULT_NAME ? t("chat.newTitle") : a.name);

// a function declaration (hoisted): the initial state reads it at load
function teamKey() {
  return "crewbase.team";
}

function loadTeam(): string {
  try {
    return localStorage.getItem(teamKey()) || DEFAULT_TEAM;
  } catch {
    return DEFAULT_TEAM;
  }
}

/** Shows another team in the sidebar (new agents, chats and channels go there). */
export function switchTeam(id: string) {
  try {
    localStorage.setItem(teamKey(), id);
  } catch {
    /* private mode */
  }
  setState((s) => {
    // a conversation of another team closes
    const meta = s.current ? s.sessions[s.current] : undefined;
    const owner = meta?.kind === "channel" || meta?.kind === "im" ? meta : Object.values(s.agents).find((a) => a.session === s.current);
    const keep = !!owner && teamOf(owner) === id;
    return { team: id, current: keep ? s.current : null, view: s.view === "settings" || s.view === "desk" ? s.view : "chat" };
  });
}

/** A new agent's run mode in the team on screen: ask when the team
 *  starts its agents in ask mode, else m. */
export function teamMode<M extends string>(m: M): M | "ask" {
  const tm = state.teams.find((x) => x.id === state.team);
  return tm?.defaultMode === "ask" || tm?.defaultMode === "read-only" ? "ask" : m;
}

/** The team new things are created in ("" = default, as the API stores it). */
export function currentTeam(): string | undefined {
  return state.team === DEFAULT_TEAM ? undefined : state.team;
}

/** Refresh the active list and missed-task counts together after an error. */
export function refreshSchedules() {
  setState((s) => ({ scheduleTick: s.scheduleTick + 1 }));
}

export type ArtifactApp = "artideck" | "openArtifact";

export function updateArtifactApp(app: ArtifactApp, status: ArtideckStatus | OpenArtifactStatus) {
  const on = status.enabled && !!installedVersion(status);
  if (state[app] !== on) setState({ [app]: on });
}

async function refreshArtifactApp(app: ArtifactApp) {
  try {
    updateArtifactApp(app, await API[app]());
  } catch {
    // This daemon may not serve desktop apps.
  }
}

export async function refreshAgentDocs() {
  try {
    const d = await API.agentDocs();
    setState({ agentDocs: d.connected ? { url: d.settings.url, workspace: d.settings.workspaceName, local: !!d.local?.running } : null });
  } catch {
    /* an older server */
  }
}

/** Whether href is a page of the connected docs server. */
export function isDocsLink(href: string): boolean {
  const d = state.agentDocs;
  if (!d) return false;
  try {
    return new URL(href).origin === new URL(d.url).origin;
  } catch {
    return false;
  }
}

/** The docs can be shown inside Crewbase: same host as this page, so the
 *  docs' sign-in cookie is a same-site one. */
export function docsEmbeddable(): boolean {
  const d = state.agentDocs;
  if (!d || typeof location === "undefined") return false;
  try {
    return new URL(d.url).hostname === location.hostname;
  } catch {
    return false;
  }
}

/** Opens a docs page (or the docs home) in the right panel. */
export function openDocs(href?: string) {
  setState({ panelOpen: true, panelTab: "docs", docsOpen: href ?? null });
}

export async function refreshAddonUpdates() {
  if (state.tier !== "desktop") return; // managing add-ons is the desktop's
  try {
    const u = await API.addonUpdates();
    setState({ addonUpdates: u.items.length });
  } catch {
    /* an older server: no reminders */
  }
}

export async function refreshTeams() {
  try {
    const r = await API.teams();
    // the default team's original name follows the interface language
    const teams = r.teams.map((x) => (x.default && x.name === "我的团队" ? { ...x, name: t("teams.defaultName") } : x));
    setState((s) => ({ teams, team: teams.some((x) => x.id === s.team) ? s.team : DEFAULT_TEAM }));
  } catch {
    /* an older daemon: no teams */
  }
}

/** Shows a page in the right panel's 预览 tab (the panel opens too). */
export function openPreview(session: string, item: PreviewInfo) {
  setState((s) => ({ panelOpen: true, panelTab: "preview", previewOpen: { session, item, n: (s.previewOpen?.n ?? 0) + 1 } }));
}

/** Opens a sub-agent's run in the right panel (the panel opens too). */
export function openSubRun(session: string) {
  setState({ subView: session, panelOpen: true, panelTab: "task" });
  void loadSession(session);
}

// the new chat being created, so a second 新对话 / ⌘N in the meantime opens
// it instead of creating another
let creatingChat: Promise<void> | null = null;

export async function newChat(folder?: string, draft?: string, localAgent?: string) {
  if (creatingChat) return creatingChat;
  creatingChat = newChatOnce(folder, draft, localAgent).finally(() => {
    creatingChat = null;
  });
  return creatingChat;
}

async function newChatOnce(folder?: string, draft?: string, localAgent?: string) {
  const apiReady = (state.models?.providers ?? []).some((p) => (p.models ?? []).some((m) => m.enabled !== false && modelKind(m) === "chat"));
  const fallbackLocal = !apiReady ? state.localAgents.find((x) => x.installed && x.enabled)?.id : undefined;
  const wantLocal = localAgent ?? fallbackLocal;
  // an untouched new chat in the same place is reused: ⌘N twice does not
  // leave a row of empty "新对话"s behind
  const blank = Object.values(state.agents).find(
    (a) =>
      a.kind === "chat" &&
      teamOf(a) === state.team &&
      (a.folder ?? "") === (folder ?? "") &&
      (a.localAgent || "") === (wantLocal || "") &&
      a.status !== "running" &&
      a.queue.length === 0 &&
      // no summary yet means nothing was said in it
      !state.drafts[a.session]?.trim() &&
      !state.composers[a.session] &&
      !state.attach[a.session]?.length &&
      !state.replyTo[a.session] &&
      !state.summaries[a.session]?.last,
  );
  if (blank) {
    setState({ palette: false, view: "chat" });
    if (draft) setDraftState(blank.session, draft);
    openSession(blank.session);
    return;
  }
  try {
    const a = await API.createAgent({ kind: "chat", team: currentTeam(), folder: folder || undefined, localAgent: wantLocal || undefined });
    setState((s) => ({ agents: { ...s.agents, [a.id]: a }, palette: false, view: "chat" }));
    if (draft) setDraftState(a.session, draft);
    await refreshSessions();
    openSession(a.session);
  } catch (e) {
    toast(t("chat.newFailed", { error: errMsg(e) }), "error");
  }
}

/** The team's 文档库 page. */
export function openLibrary(item?: number) {
  openDesk("library");
  setState({ libOpen: item ?? null });
}

export function openNewAgent(folder = "") {
  setState({ view: "newAgent", palette: false, createIn: folder, listOpen: narrow() ? false : state.listOpen });
}

// ---------------------------------------------------------------- server sync

/** The agent a session talks to: the agent itself, or a channel's owner. */
export function sessionAgent(sessionId: string | null): AgentView | undefined {
  return agentOfSession(sessionId, state);
}

/** sessionAgent over the given slices (for components: memoize on exactly these). */
export function agentOfSession(sessionId: string | null, s: Pick<State, "sessions" | "channels" | "agents">): AgentView | undefined {
  if (!sessionId) return undefined;
  const meta = s.sessions[sessionId];
  const ch = s.channels[sessionId];
  if (ch) return s.agents[ch.owner] ?? s.agents[ch.members?.[0] ?? ""];
  const id = meta?.agents?.[0];
  if (id && s.agents[id]) return s.agents[id];
  return Object.values(s.agents).find((a) => a.session === sessionId);
}

export async function refreshAgents() {
  const r = await API.agents();
  const agents: Record<string, AgentView> = {};
  for (const a of r.agents) agents[a.id] = a;
  setState({ agents, agentsLoaded: true });
}

let sessionsGen = 0;

export async function refreshSessions() {
  const gen = ++sessionsGen;
  const r = await API.sessions();
  if (gen !== sessionsGen) return;
  const sessions: Record<string, SessionMeta> = {};
  for (const m of r.sessions) sessions[m.id] = m;
  setState((s) => ({
    sessions,
    sessionsLoaded: true,
    recentSessions: s.recentSessions.filter((id) => sessions[id]),
    current: s.current && sessions[s.current] ? s.current : null,
  }));
}

export async function refreshSummaries() {
  try {
    const r = await API.summaries();
    const summaries: Record<string, SessionSummary> = {};
    for (const m of r.sessions ?? []) summaries[m.id] = m;
    setState({ summaries });
  } catch {
    /* older daemon: fall back to local snippets */
  }
}

export async function refreshChannels() {
  try {
    const r = await API.channels();
    const channels: Record<string, ChannelView> = {};
    for (const c of r.channels ?? []) channels[c.id] = c;
    setState({ channels });
  } catch {
    /* ignore */
  }
}

export async function refreshChannel(id: string) {
  try {
    const c = await API.channel(id);
    setState((s) => ({ channels: { ...s.channels, [id]: c } }));
  } catch {
    /* ignore */
  }
}

// A channel-wide stop can cancel several turns. In channels the action
// itself confirms once, while direct chats confirm on the actual turn end.
export async function stopAgent(agent: AgentView) {
  const session = agent.statusSession || agent.session;
  const confirmsInChat = state.view === "chat" && state.current === session && state.sessions[session]?.kind !== "channel" && state.connected;
  try {
    await API.action(agent.id, "stop");
    if (!confirmsInChat) toast(t("keys.stopped", { name: agent.name }));
  } catch (e) {
    toastError(e);
  }
}

export function openNewChannel(folder = "") {
  setState({ newChannel: true, palette: false, createIn: folder });
}

const readTimers = new Map<string, number>();
/** The person has seen session up to seq: the list's badge goes at once,
 *  the daemon hears it a moment later (any device then shows it read). */
export function markRead(session: string, seq: number) {
  const sm = state.summaries[session];
  if (sm && (sm.unread || (sm.read ?? 0) < seq)) setState((s) => ({ summaries: { ...s.summaries, [session]: { ...sm, unread: 0, read: Math.max(sm.read ?? 0, seq) } } }));
  const prev = readTimers.get(session);
  if (prev !== undefined) window.clearTimeout(prev);
  readTimers.set(
    session,
    window.setTimeout(() => {
      readTimers.delete(session);
      void API.markRead(session, seq).catch(() => {});
    }, 500),
  );
}

let sumTimer: number | undefined;
/** Debounced summary refresh (snippets, order, topics). */
export function scheduleSummaries(ms = 600) {
  window.clearTimeout(sumTimer);
  sumTimer = window.setTimeout(() => void refreshSummaries(), ms);
}

let approvalRead = 0;
export async function refreshApprovals() {
  const read = ++approvalRead;
  try {
    const r = await API.approvals();
    if (read !== approvalRead) return;
    setState({ approvals: r.pending ?? [] });
    notifyApprovals(r.pending ?? [], (id) => state.agents[id]?.name ?? id);
  } catch {
    /* ignore */
  }
}

export async function refreshNudges() {
  try {
    const r = await API.nudges();
    setState({ nudges: r.nudges ?? [], unreadNudges: r.unread ?? 0 });
  } catch {
    /* older daemon without heartbeat */
  }
}

/** Whether any model (or enabled local CLI agent) can answer: null while loading. */
export function hasModels(s: State = state): boolean | null {
  if (s.localAgents.some((a) => a.installed && a.enabled)) return true;
  if (!s.models) return null;
  return (s.models.providers ?? []).some((p) => (p.models ?? []).some((m) => m.enabled !== false && modelKind(m) === "chat"));
}

export async function refreshLocalAgents() {
  try {
    const r = await API.localAgents();
    setState({ localAgents: r.agents ?? [] });
  } catch {
    /* headless server without local-agent-api */
  }
}

export const openConnect = () => setState({ connecting: true });

// 额度 is read lazily by the daemon (a gateway asks its vendors, which takes
// seconds): the list fetched at start may come before it. Fetch again
// shortly after, then every few minutes while the window is shown.
let modelsInitTimer: number | undefined;
let modelsInterval: number | undefined;
function tickModels() {
  if (modelsInterval !== undefined || !getToken()) return;
  modelsInitTimer = window.setTimeout(() => {
    modelsInitTimer = undefined;
    if (getToken()) void refreshModels();
  }, 8_000);
  modelsInterval = window.setInterval(() => {
    if (!getToken()) {
      stopModelsTick();
      return;
    }
    if (document.visibilityState === "visible") void refreshModels();
  }, 180_000);
}
function stopModelsTick() {
  if (modelsInitTimer !== undefined) {
    window.clearTimeout(modelsInitTimer);
    modelsInitTimer = undefined;
  }
  if (modelsInterval !== undefined) {
    window.clearInterval(modelsInterval);
    modelsInterval = undefined;
  }
}

export async function refreshModels() {
  if (typeof window !== "undefined") tickModels();
  try {
    // names and icons of providers added from the UI (older daemons lack
    // the route), fetched alongside the models rather than before them
    const [up, r] = await Promise.all([API.providers().catch(() => null), API.models()]);
    if (up) setUserProviders(up.providers ?? []);
    setState({ models: r });
    try {
      localStorage.setItem(MODELS_CACHE, JSON.stringify(r));
    } catch {
      /* private window or full: not kept */
    }
  } catch {
    /* ignore */
  }
}

const streamBuffer = createStreamBuffer((update) => setState((s) => ({ streams: update(s.streams) })));

const sessionSync = createSessionSync({
  read: (id) => state.events[id],
  fetch: (id, since) => API.events(id, since),
  fail: (id, error) => setState((s) => ({ loadErr: { ...s.loadErr, [id]: errMsg(error) } })),
  append(id, added, meta) {
    setState((s) => {
      const cur = s.events[id];
      const logs = added.length || !cur ? { ...s.events, [id]: [...(cur ?? []), ...added] } : s.events;
      if (!meta) return { events: logs };
      const streams = streamBuffer.settle(s.streams, id, added);
      const doing = added.length ? restoreTools(s.doing, id, logs[id], s.agents, argsPreview) : s.doing;
      return {
        events: sessionSync.prune(logs, s.current, s.subView),
        sessions: { ...s.sessions, [id]: meta },
        loadErr: omit(s.loadErr, id),
        ...(streams !== s.streams ? { streams } : {}),
        ...(doing !== s.doing ? { doing } : {}),
      };
    });
    if (meta && added.length) noteLiveModels(added);
    // Only accepted live pushes have no metadata. Never toast a history load
    // or a gap repair. Manual picks and mode changes confirm at the control.
    if (!meta && state.view === "chat" && state.current === id) {
      const notice = sessionNotice(state.events[id], {
        agentName: state.agents[added[0].agent ?? ""]?.name,
        channel: state.sessions[id]?.kind === "channel",
      });
      if (notice) toast(notice.text, notice.kind);
    }
  },
});

export const loadSession = sessionSync.load;

// A delete response and its event can arrive in either order.
export function forgetAgent(id: string) {
  const agent = state.agents[id];
  if (agent) forgetSession(agent.session, id);
}

// An IM conversation has its own log. Return to the same agent's desktop
// chat only if the deleted conversation is open and the agent is still here.
export function forgetIMSession(id: string) {
  const m = state.sessions[id];
  if (m?.kind !== "im") return;
  const a = sessionAgent(id);
  const home = a && teamOf(a) === state.team && state.sessions[a.session] ? a.session : undefined;
  forgetSession(id, undefined, home);
}

export function forgetSession(id: string, agent?: string, replacement?: string) {
  sessionSync.forget(id);
  suggestionReads.delete(id);
  const withoutSession = <T,>(items: Record<string, T>) =>
    Object.fromEntries(Object.entries(items).filter(([key]) => key !== id && !key.startsWith(id + "#t")));
  const timer = readTimers.get(id);
  if (timer !== undefined) {
    window.clearTimeout(timer);
    readTimers.delete(id);
  }
  for (const file of state.attach[id] ?? []) {
    file.controller?.abort();
    if (file.preview) URL.revokeObjectURL(file.preview);
  }
  setState((s) => {
    const recentSessions = s.recentSessions.filter((x) => x !== id);
    if (replacement && s.current === id && !recentSessions.includes(replacement)) recentSessions.push(replacement);
    return {
      ...(agent && {
        agents: omit(s.agents, agent),
        browser: omit(s.browser, agent),
        doing: omit(s.doing, agent),
        liveModel: omit(s.liveModel, agent),
      }),
      recentSessions,
      current: s.current === id ? replacement ?? recentSessions.at(-1) ?? null : s.current,
      ...(s.current === id && { fileOpen: null }),
      subView: s.subView === id || s.current === id ? null : s.subView,
      channels: omit(s.channels, id),
      events: omit(s.events, id),
      sessions: omit(s.sessions, id),
      summaries: omit(s.summaries, id),
      drafts: withoutSession(s.drafts),
      composers: withoutSession(s.composers),
      replyTo: withoutSession(s.replyTo),
      suggestions: withoutSession(s.suggestions),
      openTopic: omit(s.openTopic, id),
      loadErr: omit(s.loadErr, id),
      attach: omit(s.attach, id),
      streams: streamBuffer.discard(s.streams, (key) => key.startsWith(id + "|") || (!!agent && key.endsWith("|" + agent))),
    };
  });
}

export async function refreshProfile() {
  const [st, sys] = await Promise.allSettled([API.settings(), API.system()]);
  setState((s) => ({
    profile: {
      displayName: st.status === "fulfilled" ? st.value.displayName ?? "" : s.profile.displayName,
      dndUntil: st.status === "fulfilled" ? st.value.dndUntil ?? "" : s.profile.dndUntil,
      defaultModels: st.status === "fulfilled" ? (st.value as { defaultModels?: string[] }).defaultModels : s.profile.defaultModels,
      system: sys.status === "fulfilled" ? sys.value : s.profile.system,
      promptSuggestions: st.status === "fulfilled" ? st.value.promptSuggestions !== false : s.profile.promptSuggestions,
    },
    savedFolders: st.status === "fulfilled" ? st.value.folders ?? [] : s.savedFolders,
  }));
}

/** Every folder name: saved ones (possibly empty) and those in use. */
export function useFolders(): string[] {
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const saved = useStore((s) => s.savedFolders);
  return useMemo(
    () =>
      [...new Set([...saved, ...Object.values(agents).map((a) => a.folder), ...Object.values(sessions).map((m) => (m.kind === "agent" ? "" : m.folder))].filter(Boolean) as string[])].sort(
        (a, b) => a.localeCompare(b),
      ),
    [agents, sessions, saved],
  );
}

export async function patchProfile(b: { displayName?: string; dndUntil?: string }) {
  const prev = state.profile;
  setState((s) => ({ profile: { ...s.profile, ...b } }));
  try {
    const r = await API.patchSettings(b);
    setState((s) => ({ profile: { ...s.profile, displayName: r.displayName ?? s.profile.displayName, dndUntil: r.dndUntil ?? s.profile.dndUntil } }));
  } catch (e) {
    setState({ profile: prev });
    toastError(e);
  }
}

/** The name shown for the person ("你" when unset). */
export function myName(p: Profile): string {
  // a team member's device shows that member, not the host owner's profile
  const me = state.me;
  if (me && me.role !== "owner" && me.name) return me.name;
  return p.displayName.trim() || t("common.you");
}

/** Whether do-not-disturb is on right now. */
export function dndActive(p: Profile, now = Date.now()): boolean {
  return !!p.dndUntil && new Date(p.dndUntil).getTime() > now;
}

export async function refreshUI() {
  try {
    const r = await API.ui();
    setState((s) => {
      // plugins may word their entries in English too
      const en = getLang() === "en";
      const ui = (r.contributions ?? []).map((c) => (en ? { ...c, title: c.titleEn || c.title, desc: c.descEn || c.desc } : c));
      // a plugin tab that went away falls back to the task tab
      const gone = s.panelTab.startsWith("ui:") && !ui.some((c) => c.slot === "sidebar-right.tab" && "ui:" + c.key === s.panelTab);
      return gone ? { ui, panelTab: "task" } : { ui };
    });
  } catch {
    /* older daemon without the ui service */
  }
}

export async function refreshTier() {
  const token = getToken();
  const [w, m] = await Promise.allSettled([API.whoami(), API.me()]);
  if (!token || token !== getToken()) return;
  if (w.status === "fulfilled") setState({ tier: w.value.tier === "desktop" ? "desktop" : w.value.tier === "viewer" ? "viewer" : "mobile" });
  if (m.status !== "fulfilled") return;
  const me = m.value;
  const host = viaRelay() ? savedRelay()?.key : "";
  const key = host === undefined ? undefined : draftStorageKey(me, host);
  if (draftKey === key) {
    setState({ me });
    return;
  }
  flushDrafts();
  const saved = decodeDrafts(key ? LS.get(key) : null);
  if (!draftKey) {
    // Someone may already be typing while the first /me is in flight.
    for (const k in state.drafts) delete saved.replyTo[k];
    Object.assign(saved.drafts, state.drafts);
    Object.assign(saved.replyTo, state.replyTo);
  }
  draftKey = key;
  setState({ me, ...saved });
}

/** Whether this person may approve an action of category. */
export function canApprove(me: Me | null, category: string): boolean {
  return category === "question" || !me || me.role === "owner" || me.approve.includes(category);
}

/** Phones (and other mobile-tier devices) may not manage things. */
export const canManage = (s: State = state) => s.tier === "desktop";

// a resync whose reads have not been sent yet: a resync asked for now
// (the event stream's hello right after the page's first one) joins it,
// as its reads will see everything up to now anyway
let resyncPending: Promise<void> | null = null;

export function resync(): Promise<void> {
  if (resyncPending) return resyncPending;
  const p = resyncNow();
  resyncPending = p;
  return p;
}

async function resyncNow() {
  const token = getToken();
  await refreshTier();
  if (token !== getToken()) return;
  resyncPending = null;
  await Promise.allSettled([
    refreshAgents(),
    refreshSessions(),
    refreshApprovals(),
    refreshModels(),
    refreshLocalAgents(),
    refreshSummaries(),
    refreshChannels(),
    refreshProfile(),
    refreshUI(),
    refreshTeams(),
    refreshAddonUpdates(),
    refreshAgentDocs(),
    refreshArtifactApp("openArtifact"),
    refreshArtifactApp("artideck"),
    refreshNudges(),
  ]);
  // first run on a phone: the list is empty, the welcome steps matter
  if (narrow() && state.listOpen && Object.keys(state.agents).length === 0) setState({ listOpen: false });
  // Pending chunks may not have reached the screen before disconnect.
  setState((s) => {
    const streams = streamBuffer.discard(s.streams, (key) => s.agents[key.slice(key.indexOf("|") + 1)]?.status !== "running");
    return streams === s.streams ? {} : { streams };
  });
  if (state.current) {
    void loadSession(state.current);
    if (state.profile.promptSuggestions !== false) void loadSuggestions(state.current);
  }
  if (state.subView && state.subView !== state.current) void loadSession(state.subView);
}

export interface LiveModel {
  ref: ModelRef;
  time: string;
  /** the agent's first model (provider/model) when it ran on ref */
  first: string;
  /** a failover moved it there (the router keeps it until a new task) */
  switched?: boolean;
}

const LIVE_TYPES = new Set(["message/assistant", "model/switched", "model/chosen"]);

/** Notes, from session events, which model each agent is running on. */
function noteLiveModels(evs: SessionEvent[]) {
  let next: Record<string, LiveModel> | null = null;
  for (const ev of evs) {
    if (!ev.agent || !LIVE_TYPES.has(ev.type)) continue;
    const a = state.agents[ev.agent];
    const first = a?.models?.[0];
    if (!first) continue;
    const cur = (next ?? state.liveModel)[ev.agent];
    if (cur && cur.time > ev.time) continue;
    const d = ev.data ?? {};
    const ref: ModelRef | undefined = ev.type === "message/assistant" ? d.model : d.to;
    if (!ref?.provider) continue;
    next ??= { ...state.liveModel };
    next[ev.agent] = { ref: { provider: ref.provider, model: ref.model }, time: ev.time, first: `${first.provider}/${first.model}`, switched: ev.type === "model/switched" || (ev.type === "message/assistant" && !!cur?.switched && cur.ref.provider === ref.provider && cur.ref.model === ref.model) };
  }
  if (next) setState({ liveModel: next });
}

const SUMMARY_TYPES = new Set(["message/user", "message/assistant", "approval/asked", "session/meta"]);

function applySessionEvent(ev: SessionEvent) {
  observeTurnEnd(ev);
  // The stream can arrive before the clear response, or in another window.
  if (ev.type === "session/meta" && ev.data?.deleted && (ev.data.replacedBy || ev.data.kind === "im")) {
    if (ev.data.kind === "im") forgetIMSession(ev.session);
    else forgetSession(ev.session, undefined, ev.data.replacedBy);
    void refreshSessions();
    scheduleSummaries();
    return;
  }
  // a queued input that was claimed or cancelled leaves the queue on
  // screen at once, whatever agent.updated says or when it comes
  if ((ev.type === "input/claimed" || ev.type === "input/cancelled") && ev.agent && ev.data?.id) dropQueued(ev.agent, ev.data.id);
  if (!state.sessions[ev.session]) void refreshSessions();
  if (SUMMARY_TYPES.has(ev.type)) scheduleSummaries();
  if (LIVE_TYPES.has(ev.type)) noteLiveModels([ev]);
  if (ev.type.startsWith("channel/")) void refreshChannel(ev.session);
  if (ev.type === "session/meta") void refreshSessions();
  if (ev.type === "turn/end" || ev.type === "message/assistant" || ev.type === "tool/call") {
    setState((s) => {
      const streams = streamBuffer.settle(s.streams, ev.session, [ev]);
      return streams === s.streams ? {} : { streams };
    });
  }
  const doing = updateTools(state.doing, ev, argsPreview);
  if (doing !== state.doing) setState({ doing });
  // an agent opened a preview in the conversation on screen: show it, on
  // the desktop (the only device that can), unless a channel topic is open
  // beside the feed (the preview's card in the feed still opens it)
  if (ev.type === "preview/opened" && ev.data?.url && ev.session === state.current && state.tier === "desktop" && state.openTopic[ev.session] === undefined)
    openPreview(ev.session, { ...ev.data, agent: ev.data.agent || ev.agent });
  sessionSync.receive(ev);
}

/** Takes an input out of an agent's queue as shown. */
export function dropQueued(agent: string, id: string) {
  setState((s) => {
    const a = s.agents[agent];
    if (!a || !a.queue.some((q) => q.id === id)) return {};
    return { agents: { ...s.agents, [agent]: { ...a, queue: a.queue.filter((q) => q.id !== id) } } };
  });
}

/** Reads an agent again from the daemon (its queue as it really is). */
export async function refreshAgent(id: string) {
  try {
    const a = await API.agent(id);
    setState((s) => ({ agents: { ...s.agents, [a.id]: a } }));
  } catch {
    /* gone: agent.deleted says so */
  }
}

// ---------------------------------------------------------------- SSE

let es: { close(): void } | null = null;
let retry = 0;
let retryTimer: number | undefined;

export function connectEvents() {
  if (es) es.close();
  window.clearTimeout(retryTimer);
  const tok = getToken();
  if (!tok) return;
  // each handler names the shape of its event's data (the daemon's JSON)
  const handlers = new Map<string, (d: unknown) => void>();
  const on = <T,>(type: string, fn: (d: T) => void) => handlers.set(type, fn as (d: unknown) => void);
  const dispatch = (type: string, data: string) => {
    try {
      handlers.get(type)?.(JSON.parse(data));
    } catch {
      /* ignore malformed */
    }
  };
  if (viaRelay()) {
    // EventSource cannot go through the tunnel: read the stream ourselves
    const stop = tunnelEvents("/api/events", tok, dispatch, (status) => {
      if (status === 401) {
        unauthorized();
        return;
      }
      setState({ connected: false });
      retry = Math.min(retry + 1, 6);
      retryTimer = window.setTimeout(() => getToken() && connectEvents(), 500 * 2 ** retry);
    });
    es = { close: stop };
  }
  on("hello", () => {
    retry = 0;
    setState({ connected: true });
    void resync();
  });
  on("notify", (n: { kind: string; desktopOnly?: boolean; title: string }) => {
    if (n.desktopOnly && n.kind === "routine" && n.title) toast(n.title);
  });
  on("session.event", (d: SessionEvent) => applySessionEvent(d));
  on("suggestion", (d: Suggestion) => {
    if (getToken() === tok) receiveSuggestions([d]);
  });
  on("agent.status", (d: { agent: string; status: AgentView["status"]; detail?: string; session?: string }) => {
    const before = state.agents[d.agent];
    setState((s) => {
      const a = s.agents[d.agent];
      if (!a) return {};
      return {
        agents: { ...s.agents, [d.agent]: { ...a, status: d.status, detail: d.detail, statusSession: d.session } },
        ...(s.doing[d.agent] && d.status !== "running" && d.status !== "waiting" ? { doing: omit(s.doing, d.agent) } : {}),
      };
    });
    // the daemon drops events for a client that falls behind (a long
    // streamed reply): when an agent settles, read it again so its queue
    // is not left showing work that is done
    if (before && d.status !== "running" && before.queue.length > 0)
      void API.agent(d.agent).then(
        (a) => setState((s) => ({ agents: { ...s.agents, [a.id]: a } })),
        () => {},
      );
  });
  on("primary.changed", () => window.dispatchEvent(new Event("primary.changed")));
  on("control.changed", () => {
    void refreshSessions();
    void refreshChannels();
    window.dispatchEvent(new Event("control.changed"));
  });
  on("agent.updated", (d: AgentView) => {
    const isNew = !state.agents[d.id];
    setState((s) => ({ agents: { ...s.agents, [d.id]: d } }));
    if (isNew || !state.sessions[d.session]) void refreshSessions();
  });
  on("agent.deleted", (d: { id: string }) => forgetAgent(d.id));
  on<StreamChunk>("agent.stream", streamBuffer.push);
  on("approvals.changed", () => void refreshApprovals());
  on("channel.owner", (d: { channel: string }) => void refreshChannel(d.channel));
  on("browser.state", (d: BrowserState) =>
    setState((s) => {
      const prev = s.browser[d.agent];
      const merged: BrowserState = {
        ...d,
        ...(prev?.chromeAvailable && d.chromeAvailable === undefined ? { chromeAvailable: prev.chromeAvailable } : {}),
        ...(prev?.windowHere && d.windowHere === undefined ? { windowHere: prev.windowHere } : {}),
        ...(prev?.mine && d.mine === undefined && d.takenOverBy && d.takenOverBy === prev.takenOverBy ? { mine: true } : {}),
      };
      return { browser: { ...s.browser, [d.agent]: merged } };
    }),
  );
  on("computer.state", (d: ComputerState) => setState({ computer: d }));
  on("mcp", () => setState((s) => ({ mcpTick: s.mcpTick + 1 })));
  on("addons.updates", (d: { count: number }) => setState({ addonUpdates: d.count ?? 0 }));
  on("models.changed", () => void refreshModels());
  on("ui.changed", () => void refreshUI());
  on("members.changed", () => void refreshTier());
  on("teams.changed", () => void refreshTeams());
  on("git.changed", () => setState((s) => ({ gitTick: s.gitTick + 1 })));
  on("webhooks.changed", () => setState((s) => ({ webhookTick: s.webhookTick + 1 })));
  on("goals.changed", () => setState((s) => ({ goalsTick: s.goalsTick + 1 })));
  on("schedule.changed", refreshSchedules);
  on("memory.changed", () => setState((s) => ({ memoryTick: s.memoryTick + 1 })));
  on("achievement.unlocked", (d: AchievementUnlockEvent) => {
    setState((s) => {
      const inDnd = !!(s.profile.dndUntil && new Date(s.profile.dndUntil).getTime() > Date.now());
      // badges are the host owner's: a team member's device does not celebrate them
      if (s.me && s.me.role !== "owner") return { achTick: s.achTick + 1 };
      const key = `${d.kind ?? "badge"}:${d.badgeId ?? d.setId ?? d.questId ?? ""}:${d.newTier}:${Date.now()}:${s.achToasts.length}`;
      const nextToasts = inDnd ? s.achToasts : [...s.achToasts.slice(-4), { key, event: d }];
      return {
        achTick: s.achTick + 1,
        achToasts: nextToasts,
      };
    });
  });
  on("heartbeat.changed", () => {
    setState((s) => ({ heartbeatTick: s.heartbeatTick + 1 }));
    void refreshNudges();
  });
  on("board.changed", (d: { root: string }) => setState((s) => ({ boardTick: { ...s.boardTick, [d.root]: (s.boardTick[d.root] ?? 0) + 1 } })));
  if (viaRelay()) return;
  es = sharedEvents({
    key: streamKey(tok),
    open: () => new EventSource(`/api/events?token=${encodeURIComponent(tok)}`),
    types: [...handlers.keys()],
    on: dispatch,
    onDown: (gaveUp) => {
      setState({ connected: false });
      if (!gaveUp) return;
      // Browser gave up (e.g. daemon restarted or token rejected): retry with backoff.
      retry = Math.min(retry + 1, 6);
      window.clearTimeout(retryTimer);
      retryTimer = window.setTimeout(async () => {
        try {
          await API.health();
        } catch {
          /* still down or unauthorized: health() triggers the 401 handler */
        }
        if (getToken()) connectEvents();
      }, 500 * 2 ** retry);
    },
  });
}

export function dismissAchToast(...keys: string[]) {
  setState((s) => ({ achToasts: s.achToasts.filter((x) => !keys.includes(x.key)) }));
}

export function disconnectEvents() {
  es?.close();
  es = null;
  window.clearTimeout(retryTimer);
  stopModelsTick();
  sessionSync.disconnect();
  resyncPending = null;
  flushDrafts();
  draftKey = undefined;
  suggestionReads.clear();
  setState((s) => ({
    streams: streamBuffer.discard(s.streams, () => true),
    doing: {},
    me: null, drafts: {}, replyTo: {}, composers: {}, suggestions: {}, openTopic: {},
  }));
  for (const tm of readTimers.values()) window.clearTimeout(tm);
  readTimers.clear();
}
