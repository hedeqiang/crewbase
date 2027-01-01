import {
  DEFAULT_TEAM,
  desktop,
  installedVersion,
  teamOf,
  type AgentView,
  type ArtideckStatus,
  type OpenArtifactStatus,
  type PreviewInfo,
  type Quote,
} from "../api";
import { localAgentLabel, modelKind } from "../format";
import { t } from "../i18n";
import { emptyComposer, type ComposerDraft } from "../lib/composerDraft";
import { applySuggestion, settleSuggestion, type Suggestion } from "../lib/suggestions";
import { getState, setState, toastError } from "./core";
import { HIST_MAX, LS, narrow, omit, saveOverrides, saveTeam } from "./persist";
import type { ArtifactApp, Bubbles, DeskPage, Me, Profile, SettingsSection, State, Theme } from "./types";

/** Remembers (or clears) the composer's model choice for an agent. */
export function setModelOverride(agentId: string, ref: string | null) {
  setState((s) => {
    const overrides = { ...s.overrides, [agentId]: ref };
    if (ref === null) delete overrides[agentId];
    saveOverrides(overrides);
    return { overrides };
  });
}

export function updateComposer(session: string, change: (prev: ComposerDraft) => ComposerDraft) {
  setState((s) => {
    const next = change(s.composers[session] ?? emptyComposer);
    const composers =
      !next.sending && !next.mode && !next.picks.length
        ? omit(s.composers, session)
        : { ...s.composers, [session]: next };
    return { composers };
  });
}

export function setDraftState(sessionId: string, value: string) {
  setState((s) => (s.drafts[sessionId] === value ? {} : { drafts: { ...s.drafts, [sessionId]: value } }));
}

/** 回复: the next message in session answers q (null: not any more). */
export function setReply(session: string, q: Quote | null) {
  setState((s) => ({ replyTo: { ...s.replyTo, [session]: q ?? undefined } }));
}

/** Opens the topic (话题) whose root is root beside the channel's feed
 *  (null: closes it). */
export function setOpenTopic(session: string, root: number | null) {
  setState((s) =>
    s.openTopic[session] === (root ?? undefined) ? {} : { openTopic: { ...s.openTopic, [session]: root ?? undefined } },
  );
}

// <html data-theme> always holds the resolved scheme ("light" | "dark"), so the
// stylesheets carry each dark override once, under :root[data-theme="dark"].
// index.html sets it before first paint; while the preference is "system" it
// follows prefers-color-scheme live.
let systemDark: MediaQueryList | null = null;
const followSystem = () => {
  document.documentElement.dataset.theme = systemDark?.matches ? "dark" : "light";
};

export function applyTheme(theme: Theme) {
  systemDark ??= window.matchMedia?.("(prefers-color-scheme: dark)") ?? null;
  systemDark?.removeEventListener?.("change", followSystem);
  if (theme === "system") {
    followSystem();
    systemDark?.addEventListener?.("change", followSystem);
  } else document.documentElement.dataset.theme = theme;
  try {
    window.crewbaseMobile?.setTheme?.(theme);
  } catch {
    /* ignore outside mobile shell */
  }
}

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

/** The person took or dismissed a composer's suggestion. */
export function settleSuggestionOf(key: string) {
  setState((s) => {
    const next = settleSuggestion(s.suggestions, key);
    return next === s.suggestions ? {} : { suggestions: next };
  });
}

export function setLinkCards(on: boolean) {
  LS.set("linkCards", on ? null : "off");
  setState({ linkCards: on });
}

export function setStudioShortcut(on: boolean) {
  LS.set("studioShortcut", on ? null : "off");
  setState({ studioShortcut: on });
}

export function setTheme(theme: Theme) {
  LS.set("theme", theme === "system" ? null : theme);
  applyTheme(theme);
  setState({ theme });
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
  setState({
    view: "settings",
    settings: sec ?? "general",
    settingsTab: tab,
    settingsList: !sec && narrow(),
    palette: false,
    listOpen: narrow() ? false : getState().listOpen,
  });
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
  setState({ view: "desk", desk: page, memoryTarget, palette: false, listOpen: narrow() ? false : getState().listOpen });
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
    : topic ||
      (a.localAgent
        ? `${localAgentLabel(a.localAgent)} · ${t("chat.newTitle")}`
        : a.name === CHAT_DEFAULT_NAME
          ? t("chat.newTitle")
          : a.name);

/** Shows another team in the sidebar (new agents, chats and channels go there). */
export function switchTeam(id: string) {
  saveTeam(id);
  setState((s) => {
    // a conversation of another team closes
    const meta = s.current ? s.sessions[s.current] : undefined;
    const owner =
      meta?.kind === "channel" || meta?.kind === "im"
        ? meta
        : Object.values(s.agents).find((a) => a.session === s.current);
    const keep = !!owner && teamOf(owner) === id;
    return {
      team: id,
      current: keep ? s.current : null,
      view: s.view === "settings" || s.view === "desk" ? s.view : "chat",
    };
  });
}

/** A new agent's run mode in the team on screen: ask when the team
 *  starts its agents in ask mode, else m. */
export function teamMode<M extends string>(m: M): M | "ask" {
  const s = getState();
  const tm = s.teams.find((x) => x.id === s.team);
  return tm?.defaultMode === "ask" || tm?.defaultMode === "read-only" ? "ask" : m;
}

/** The team new things are created in ("" = default, as the API stores it). */
export function currentTeam(): string | undefined {
  const team = getState().team;
  return team === DEFAULT_TEAM ? undefined : team;
}

/** Refresh the active list and missed-task counts together after an error. */
export function refreshSchedules() {
  setState((s) => ({ scheduleTick: s.scheduleTick + 1 }));
}

export function updateArtifactApp(app: ArtifactApp, status: ArtideckStatus | OpenArtifactStatus) {
  const on = status.enabled && !!installedVersion(status);
  if (getState()[app] !== on) setState({ [app]: on });
}

/** Whether href is a page of the connected docs server. */
export function isDocsLink(href: string): boolean {
  const d = getState().agentDocs;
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
  const d = getState().agentDocs;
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

/** Shows a page in the right panel's 预览 tab (the panel opens too). */
export function openPreview(session: string, item: PreviewInfo) {
  setState((s) => ({
    panelOpen: true,
    panelTab: "preview",
    previewOpen: { session, item, n: (s.previewOpen?.n ?? 0) + 1 },
  }));
}

/** The team's 文档库 page. */
export function openLibrary(item?: number) {
  openDesk("library");
  setState({ libOpen: item ?? null });
}

export function openNewAgent(folder = "") {
  setState({ view: "newAgent", palette: false, createIn: folder, listOpen: narrow() ? false : getState().listOpen });
}

export function openNewChannel(folder = "") {
  setState({ newChannel: true, palette: false, createIn: folder });
}

export const openConnect = () => setState({ connecting: true });

/** The agent a session talks to: the agent itself, or a channel's owner. */
export function sessionAgent(sessionId: string | null): AgentView | undefined {
  return agentOfSession(sessionId, getState());
}

/** sessionAgent over the given slices (for components: memoize on exactly these). */
export function agentOfSession(
  sessionId: string | null,
  s: Pick<State, "sessions" | "channels" | "agents">,
): AgentView | undefined {
  if (!sessionId) return undefined;
  const meta = s.sessions[sessionId];
  const ch = s.channels[sessionId];
  if (ch) return s.agents[ch.owner] ?? s.agents[ch.members?.[0] ?? ""];
  const id = meta?.agents?.[0];
  if (id && s.agents[id]) return s.agents[id];
  return Object.values(s.agents).find((a) => a.session === sessionId);
}

/** Whether any model (or enabled local CLI agent) can answer: null while loading. */
export function hasModels(s: State = getState()): boolean | null {
  if (s.localAgents.some((a) => a.installed && a.enabled)) return true;
  if (!s.models) return null;
  return (s.models.providers ?? []).some((p) => (p.models ?? []).some((m) => m.enabled !== false && modelKind(m) === "chat"));
}

/** The name shown for the person ("你" when unset). */
export function myName(p: Profile): string {
  // a team member's device shows that member, not the host owner's profile
  const me = getState().me;
  if (me && me.role !== "owner" && me.name) return me.name;
  return p.displayName.trim() || t("common.you");
}

/** Whether do-not-disturb is on right now. */
export function dndActive(p: Profile, now = Date.now()): boolean {
  return !!p.dndUntil && new Date(p.dndUntil).getTime() > now;
}

/** Whether this person may approve an action of category. */
export function canApprove(me: Me | null, category: string): boolean {
  return category === "question" || !me || me.role === "owner" || me.approve.includes(category);
}

/** Phones (and other mobile-tier devices) may not manage things. */
export const canManage = (s: State = getState()) => s.tier === "desktop";

/** Takes an input out of an agent's queue as shown. */
export function dropQueued(agent: string, id: string) {
  setState((s) => {
    const a = s.agents[agent];
    if (!a || !a.queue.some((q) => q.id === id)) return {};
    return { agents: { ...s.agents, [agent]: { ...a, queue: a.queue.filter((q) => q.id !== id) } } };
  });
}
