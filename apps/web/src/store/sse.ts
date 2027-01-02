import {
  API,
  getToken,
  unauthorized,
  type AchievementUnlockEvent,
  type AgentView,
  type BrowserState,
  type ComputerState,
  type SessionEvent,
  type StreamChunk,
} from "../api";
import { updateTools } from "../lib/agentActivity";
import { sharedEvents, streamKey } from "../lib/sharedEvents";
import type { Suggestion } from "../lib/suggestions";
import { observeTurnEnd } from "../lib/turnCompletions";
import { argsPreview } from "../projection";
import { tunnelEvents, viaRelay } from "../tunnel";
import { dropQueued, openPreview, receiveSuggestions, refreshSchedules } from "./actions";
import { getState, setState, streamBuffer, toast } from "./core";
import { omit } from "./persist";
import {
  forgetAgent,
  forgetIMSession,
  forgetSession,
  LIVE_TYPES,
  noteLiveModels,
  refreshApprovals,
  refreshChannel,
  refreshChannels,
  refreshModels,
  refreshNudges,
  refreshSessions,
  refreshTeams,
  refreshTier,
  refreshUI,
  resetSyncState,
  resync,
  scheduleSummaries,
  sessionSync,
} from "./sync";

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
  if ((ev.type === "input/claimed" || ev.type === "input/cancelled") && ev.agent && ev.data?.id)
    dropQueued(ev.agent, ev.data.id);
  const s = getState();
  if (!s.sessions[ev.session]) void refreshSessions();
  if (SUMMARY_TYPES.has(ev.type)) scheduleSummaries();
  if (LIVE_TYPES.has(ev.type)) noteLiveModels([ev]);
  if (ev.type.startsWith("channel/")) void refreshChannel(ev.session);
  if (ev.type === "session/meta") void refreshSessions();
  if (ev.type === "turn/end" || ev.type === "message/assistant" || ev.type === "tool/call") {
    setState((st) => {
      const streams = streamBuffer.settle(st.streams, ev.session, [ev]);
      return streams === st.streams ? {} : { streams };
    });
  }
  const cur = getState();
  const doing = updateTools(cur.doing, ev, argsPreview);
  if (doing !== cur.doing) setState({ doing });
  // an agent opened a preview in the conversation on screen: show it, on
  // the desktop (the only device that can), unless a channel topic is open
  // beside the feed (the preview's card in the feed still opens it)
  if (
    ev.type === "preview/opened" &&
    ev.data?.url &&
    ev.session === cur.current &&
    cur.tier === "desktop" &&
    cur.openTopic[ev.session] === undefined
  )
    openPreview(ev.session, { ...ev.data, agent: ev.data.agent || ev.agent });
  sessionSync.receive(ev);
}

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
    const before = getState().agents[d.agent];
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
    const s = getState();
    const isNew = !s.agents[d.id];
    setState((st) => ({ agents: { ...st.agents, [d.id]: d } }));
    if (isNew || !getState().sessions[d.session]) void refreshSessions();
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
        ...(prev?.mine && d.mine === undefined && d.takenOverBy && d.takenOverBy === prev.takenOverBy
          ? { mine: true }
          : {}),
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
  on("board.changed", (d: { root: string }) =>
    setState((s) => ({ boardTick: { ...s.boardTick, [d.root]: (s.boardTick[d.root] ?? 0) + 1 } })),
  );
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

export function disconnectEvents() {
  es?.close();
  es = null;
  retry = 0;
  window.clearTimeout(retryTimer);
  retryTimer = undefined;
  resetSyncState();
  for (const files of Object.values(getState().attach)) {
    for (const file of files) {
      file.controller?.abort();
      if (file.preview) URL.revokeObjectURL(file.preview);
    }
  }
  setState((s) => ({
    connected: false,
    streams: streamBuffer.discard(s.streams, () => true),
    doing: {},
    liveModel: {},
    me: null,
    agents: {},
    agentsLoaded: false,
    sessions: {},
    sessionsLoaded: false,
    channels: {},
    summaries: {},
    events: {},
    loadErr: {},
    current: null,
    subView: null,
    recentSessions: [],
    approvals: [],
    agentDocs: null,
    docsOpen: null,
    computer: null,
    browser: {},
    attach: {},
    drafts: {},
    replyTo: {},
    composers: {},
    suggestions: {},
    openTopic: {},
  }));
}
