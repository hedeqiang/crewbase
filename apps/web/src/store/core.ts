import { useMemo, useRef, useSyncExternalStore } from "react";
import type { AgentView } from "../api";
import { getLang, t } from "../i18n";
import { agentActivity, type Activity } from "../lib/agentActivity";
import { errMsg } from "../lib/errors";
import { localizePrimaries } from "../lib/primaryAgent";
import { createStreamBuffer, type StreamBuf } from "../lib/streamBuffer";
import {
  besideWidth,
  createInitialState,
  flushDrafts,
  getDraftKey,
  LS,
  midWidth,
  scheduleDraftFlush,
} from "./persist";
import type { LiveModel, State, ToastKind } from "./types";

let state: State = createInitialState();

if (typeof window !== "undefined") {
  window.addEventListener?.("pagehide", () => flushDrafts(getState));
}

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
const subscribeLiveModel = subOf(liveModelSubs);
const subscribeDrafts = subOf(draftSubs);

export function subscribeActivity(listener: () => void) {
  const offStreams = subscribeStreams(listener);
  const offDoing = subscribeDoing(listener);
  return () => {
    offStreams();
    offDoing();
  };
}

export function getState(): State {
  return state;
}

/** Calls f after every non-ephemeral change (the router follows the store with it). */
export function subscribe(f: () => void): () => void {
  subs.add(f);
  return () => subs.delete(f);
}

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
    const agents = localizePrimaries(p.agents, {
      name: t("primary.defaultName"),
      role: t("primary.defaultRole"),
      companion: t("primary.companion"),
    });
    if (agents !== p.agents) p = { ...p, agents };
  }
  state = { ...state, ...p };
  if ("current" in p) LS.set("current", state.current);
  if (getDraftKey() && ("drafts" in p || "replyTo" in p)) {
    scheduleDraftFlush(getState);
  }
  // First-run routing can tuck the profile away without changing a saved preference.
  if ("panelOpen" in p && !midWidth()) {
    const meeting =
      !state.routed && Object.values(state.agents).some((a) => a.primary && a.introducing && a.session === state.current);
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

export const streamBuffer = createStreamBuffer((update) => setState((s) => ({ streams: update(s.streams) })));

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
  return useSyncExternalStore(agentId ? subscribeDoing : noopSub, () =>
    agentId ? state.doing[agentId]?.calls.at(-1) : undefined,
  );
}

// Subscribe to the transition into writing, never to each token of the reply.
export function useAgentActivity(
  agent?: Pick<AgentView, "id" | "status" | "statusSession" | "session" | "paused">,
): Activity {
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
  return useSyncExternalStore(agentId ? subscribeLiveModel : noopSub, () =>
    agentId ? state.liveModel[agentId] : undefined,
  );
}

export function useDraft(sessionId: string): string {
  return useSyncExternalStore(subscribeDrafts, () => state.drafts[sessionId] ?? "");
}

// Only a draft appearing or disappearing affects the channel's topic list.
// Typing into an existing draft should not rebuild the list on each key.
export function useTopicDrafts(session: string) {
  const prefix = session + "#t";
  const textRoots = useSyncExternalStore(subscribeDrafts, () =>
    Object.keys(state.drafts)
      .filter((k) => k.startsWith(prefix) && state.drafts[k]?.trim())
      .map((k) => k.slice(prefix.length))
      .join(","),
  );
  const replies = useStore((s) => s.replyTo);
  const composers = useStore((s) => s.composers);
  return useMemo(() => {
    const roots = new Set(textRoots ? textRoots.split(",").map(Number) : []);
    for (const k in replies) if (k.startsWith(prefix) && replies[k]) roots.add(Number(k.slice(prefix.length)));
    for (const k in composers)
      if (k.startsWith(prefix) && composers[k]?.picks.length) roots.add(Number(k.slice(prefix.length)));
    return roots;
  }, [prefix, textRoots, replies, composers]);
}

export function useHasDraft(key: string) {
  const text = useSyncExternalStore(key ? subscribeDrafts : noopSub, () => !!state.drafts[key]?.trim());
  const extras = useStore((s) => !!(s.replyTo[key] || s.composers[key]?.picks.length));
  return text || extras;
}

/** Every folder name: saved ones (possibly empty) and those in use. */
export function useFolders(): string[] {
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const saved = useStore((s) => s.savedFolders);
  return useMemo(
    () =>
      [
        ...new Set(
          [
            ...saved,
            ...Object.values(agents).map((a) => a.folder),
            ...Object.values(sessions).map((m) => (m.kind === "agent" ? "" : m.folder)),
          ].filter(Boolean) as string[],
        ),
      ].sort((a, b) => a.localeCompare(b)),
    [agents, sessions, saved],
  );
}

let toastId = 0;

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

export function dismissAchToast(...keys: string[]) {
  setState((s) => ({ achToasts: s.achToasts.filter((x) => !keys.includes(x.key)) }));
}
