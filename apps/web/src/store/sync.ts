import {
  API,
  DEFAULT_TEAM,
  getToken,
  teamOf,
  type AgentView,
  type ChannelView,
  type ModelRef,
  type SessionEvent,
  type SessionMeta,
  type SessionSummary,
} from "../api";
import { notifyApprovals } from "../companion";
import { modelKind, setUserProviders } from "../format";
import { getLang, loadLang, setLang as setLangRaw, t, type Lang } from "../i18n";
import { restoreTools, workElsewhere } from "../lib/agentActivity";
import { decodeDrafts, draftStorageKey } from "../lib/draftStorage";
import { errMsg } from "../lib/errors";
import { sessionNotice } from "../lib/sessionNotice";
import { createSessionSync } from "../lib/sessionSync";
import { syncSuggestions } from "../lib/suggestions";
import { argsPreview } from "../projection";
import { savedRelay, viaRelay } from "../tunnel";
import { currentTeam, openSession, sessionAgent, setDraftState, updateArtifactApp } from "./actions";
import { getState, setState, streamBuffer, toast, toastError } from "./core";
import { flushDrafts, getDraftKey, LS, narrow, omit, saveCachedModels, setDraftKey } from "./persist";
import type { ArtifactApp, LiveModel } from "./types";

/** Only the latest read for a session can publish its snapshot. */
const suggestionReads = new Map<string, symbol>();

export async function loadSuggestions(session: string) {
  const token = getToken();
  if (!token) return;
  const request = Symbol();
  suggestionReads.set(session, request);
  const before = getState().suggestions;
  try {
    const r = await API.suggestions(session);
    if (suggestionReads.get(session) !== request || token !== getToken()) return;
    const cur = getState().suggestions;
    const next = syncSuggestions(cur, before, session, r.items ?? []);
    if (next !== cur) setState({ suggestions: next });
  } catch {
    // A failed read says nothing about the current suggestions.
  } finally {
    if (suggestionReads.get(session) === request) suggestionReads.delete(session);
  }
}

/** 预测下一句 on or off (kept by the daemon, which stops guessing). */
export async function setPromptSuggestions(on: boolean) {
  const r = await API.patchSettings({ promptSuggestions: on ? null : false });
  setState((s) => ({ profile: { ...s.profile, promptSuggestions: r.promptSuggestions !== false } }));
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
  const work = workElsewhere(agent, getState().sessions);
  if (work?.kind === "subagent" && work.parent) {
    openSession(work.parent);
    openSubRun(work.id);
  } else {
    openSession(work?.id ?? agent.session);
  }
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
    setState({
      agentDocs: d.connected
        ? { url: d.settings.url, workspace: d.settings.workspaceName, local: !!d.local?.running }
        : null,
    });
  } catch {
    /* an older server */
  }
}

export async function refreshAddonUpdates() {
  if (getState().tier !== "desktop") return; // managing add-ons is the desktop's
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
  const s = getState();
  const apiReady = (s.models?.providers ?? []).some((p) =>
    (p.models ?? []).some((m) => m.enabled !== false && modelKind(m) === "chat"),
  );
  const fallbackLocal = !apiReady ? s.localAgents.find((x) => x.installed && x.enabled)?.id : undefined;
  const wantLocal = localAgent ?? fallbackLocal;
  // an untouched new chat in the same place is reused: ⌘N twice does not
  // leave a row of empty "新对话"s behind
  const blank = Object.values(s.agents).find(
    (a) =>
      a.kind === "chat" &&
      teamOf(a) === s.team &&
      (a.folder ?? "") === (folder ?? "") &&
      (a.localAgent || "") === (wantLocal || "") &&
      a.status !== "running" &&
      a.queue.length === 0 &&
      // no summary yet means nothing was said in it
      !s.drafts[a.session]?.trim() &&
      !s.composers[a.session] &&
      !s.attach[a.session]?.length &&
      !s.replyTo[a.session] &&
      !s.summaries[a.session]?.last,
  );
  if (blank) {
    setState({ palette: false, view: "chat" });
    if (draft) setDraftState(blank.session, draft);
    openSession(blank.session);
    return;
  }
  try {
    const a = await API.createAgent({
      kind: "chat",
      team: currentTeam(),
      folder: folder || undefined,
      localAgent: wantLocal || undefined,
    });
    setState((st) => ({ agents: { ...st.agents, [a.id]: a }, palette: false, view: "chat" }));
    if (draft) setDraftState(a.session, draft);
    await refreshSessions();
    openSession(a.session);
  } catch (e) {
    toast(t("chat.newFailed", { error: errMsg(e) }), "error");
  }
}

let agentsGen = 0;

export async function refreshAgents() {
  const gen = ++agentsGen;
  const token = getToken();
  const r = await API.agents();
  if (gen !== agentsGen || token !== getToken()) return;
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
  const s = getState();
  const session = agent.statusSession || agent.session;
  const confirmsInChat =
    s.view === "chat" && s.current === session && s.sessions[session]?.kind !== "channel" && s.connected;
  try {
    await API.action(agent.id, "stop");
    if (!confirmsInChat) toast(t("keys.stopped", { name: agent.name }));
  } catch (e) {
    toastError(e);
  }
}

const readTimers = new Map<string, number>();

/** The person has seen session up to seq: the list's badge goes at once,
 *  the daemon hears it a moment later (any device then shows it read). */
export function markRead(session: string, seq: number) {
  const sm = getState().summaries[session];
  if (sm && (sm.unread || (sm.read ?? 0) < seq))
    setState((s) => ({
      summaries: { ...s.summaries, [session]: { ...sm, unread: 0, read: Math.max(sm.read ?? 0, seq) } },
    }));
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
    notifyApprovals(r.pending ?? [], (id) => getState().agents[id]?.name ?? id);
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

export async function refreshLocalAgents() {
  try {
    const r = await API.localAgents();
    setState({ localAgents: r.agents ?? [] });
  } catch {
    /* headless server without local-agent-api */
  }
}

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

export function stopModelsTick() {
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
    saveCachedModels(r);
  } catch {
    /* ignore */
  }
}

export const LIVE_TYPES = new Set(["message/assistant", "model/switched", "model/chosen"]);

/** Notes, from session events, which model each agent is running on. */
export function noteLiveModels(evs: SessionEvent[]) {
  const s = getState();
  let next: Record<string, LiveModel> | null = null;
  for (const ev of evs) {
    if (!ev.agent || !LIVE_TYPES.has(ev.type)) continue;
    const a = s.agents[ev.agent];
    const first = a?.models?.[0];
    if (!first) continue;
    const cur = (next ?? s.liveModel)[ev.agent];
    if (cur && cur.time > ev.time) continue;
    const d = ev.data ?? {};
    const ref: ModelRef | undefined = ev.type === "message/assistant" ? d.model : d.to;
    if (!ref?.provider) continue;
    next ??= { ...s.liveModel };
    next[ev.agent] = {
      ref: { provider: ref.provider, model: ref.model },
      time: ev.time,
      first: `${first.provider}/${first.model}`,
      switched:
        ev.type === "model/switched" ||
        (ev.type === "message/assistant" &&
          !!cur?.switched &&
          cur.ref.provider === ref.provider &&
          cur.ref.model === ref.model),
    };
  }
  if (next) setState({ liveModel: next });
}

export const sessionSync = createSessionSync({
  read: (id) => getState().events[id],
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
    const st = getState();
    if (!meta && st.view === "chat" && st.current === id) {
      const notice = sessionNotice(st.events[id], {
        agentName: st.agents[added[0].agent ?? ""]?.name,
        channel: st.sessions[id]?.kind === "channel",
      });
      if (notice) toast(notice.text, notice.kind);
    }
  },
});

export const loadSession = sessionSync.load;

// A delete response and its event can arrive in either order.
export function forgetAgent(id: string) {
  const agent = getState().agents[id];
  if (agent) forgetSession(agent.session, id);
}

// An IM conversation has its own log. Return to the same agent's desktop
// chat only if the deleted conversation is open and the agent is still here.
export function forgetIMSession(id: string) {
  const s = getState();
  const m = s.sessions[id];
  if (m?.kind !== "im") return;
  const a = sessionAgent(id);
  const home = a && teamOf(a) === s.team && s.sessions[a.session] ? a.session : undefined;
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
  for (const [key, files] of Object.entries(getState().attach)) {
    if (key !== id && !key.startsWith(id + "#t")) continue;
    for (const file of files) {
      file.controller?.abort();
      if (file.preview) URL.revokeObjectURL(file.preview);
    }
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
      attach: withoutSession(s.attach),
      streams: streamBuffer.discard(
        s.streams,
        (key) => key.startsWith(id + "|") || (!!agent && key.endsWith("|" + agent)),
      ),
    };
  });
}

export async function refreshProfile() {
  const [st, sys] = await Promise.allSettled([API.settings(), API.system()]);
  setState((s) => ({
    profile: {
      displayName: st.status === "fulfilled" ? st.value.displayName ?? "" : s.profile.displayName,
      dndUntil: st.status === "fulfilled" ? st.value.dndUntil ?? "" : s.profile.dndUntil,
      defaultModels:
        st.status === "fulfilled"
          ? (st.value as { defaultModels?: string[] }).defaultModels
          : s.profile.defaultModels,
      system: sys.status === "fulfilled" ? sys.value : s.profile.system,
      promptSuggestions: st.status === "fulfilled" ? st.value.promptSuggestions !== false : s.profile.promptSuggestions,
    },
    savedFolders: st.status === "fulfilled" ? st.value.folders ?? [] : s.savedFolders,
  }));
}

export async function patchProfile(b: { displayName?: string; dndUntil?: string }) {
  const prev = getState().profile;
  setState((s) => ({ profile: { ...s.profile, ...b } }));
  try {
    const r = await API.patchSettings(b);
    setState((s) => ({
      profile: {
        ...s.profile,
        displayName: r.displayName ?? s.profile.displayName,
        dndUntil: r.dndUntil ?? s.profile.dndUntil,
      },
    }));
  } catch (e) {
    setState((s) => ({
      profile: {
        ...s.profile,
        ...("displayName" in b ? { displayName: prev.displayName } : {}),
        ...("dndUntil" in b ? { dndUntil: prev.dndUntil } : {}),
      },
    }));
    toastError(e);
  }
}

export async function refreshUI() {
  try {
    const r = await API.ui();
    setState((s) => {
      // plugins may word their entries in English too
      const en = getLang() === "en";
      const ui = (r.contributions ?? []).map((c) =>
        en ? { ...c, title: c.titleEn || c.title, desc: c.descEn || c.desc } : c,
      );
      // a plugin tab that went away falls back to the task tab
      const gone =
        s.panelTab.startsWith("ui:") && !ui.some((c) => c.slot === "sidebar-right.tab" && "ui:" + c.key === s.panelTab);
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
  if (w.status === "fulfilled")
    setState({ tier: w.value.tier === "desktop" ? "desktop" : w.value.tier === "viewer" ? "viewer" : "mobile" });
  if (m.status !== "fulfilled") return;
  const me = m.value;
  const host = viaRelay() ? savedRelay()?.key : "";
  const key = host === undefined ? undefined : draftStorageKey(me, host);
  const prevKey = getDraftKey();
  if (prevKey === key) {
    setState({ me });
    return;
  }
  flushDrafts(getState);
  const saved = decodeDrafts(key ? LS.get(key) : null);
  if (!prevKey) {
    // Someone may already be typing while the first /me is in flight.
    const s = getState();
    for (const k in s.drafts) delete saved.replyTo[k];
    Object.assign(saved.drafts, s.drafts);
    Object.assign(saved.replyTo, s.replyTo);
  }
  setDraftKey(key);
  setState({ me, ...saved });
}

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
  const s = getState();
  // first run on a phone: the list is empty, the welcome steps matter
  if (narrow() && s.listOpen && Object.keys(s.agents).length === 0) setState({ listOpen: false });
  // Pending chunks may not have reached the screen before disconnect.
  setState((st) => {
    const streams = streamBuffer.discard(
      st.streams,
      (key) => st.agents[key.slice(key.indexOf("|") + 1)]?.status !== "running",
    );
    return streams === st.streams ? {} : { streams };
  });
  const after = getState();
  if (after.current) {
    void loadSession(after.current);
    if (after.profile.promptSuggestions !== false) void loadSuggestions(after.current);
  }
  if (after.subView && after.subView !== after.current) void loadSession(after.subView);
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

export function resetSyncState() {
  agentsGen++;
  sessionsGen++;
  approvalRead++;
  stopModelsTick();
  sessionSync.disconnect();
  resyncPending = null;
  flushDrafts(getState);
  setDraftKey(undefined);
  suggestionReads.clear();
  for (const tm of readTimers.values()) window.clearTimeout(tm);
  readTimers.clear();
}
