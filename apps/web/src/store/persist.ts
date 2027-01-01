import { DEFAULT_TEAM, type ModelsResponse } from "../api";
import { getLang } from "../i18n";
import { encodeDrafts } from "../lib/draftStorage";
import { isSettingsSection, type Bubbles, type DeskPage, type SettingsSection, type State, type Theme } from "./types";

export const LS = {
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

export const narrow = () => window.matchMedia("(max-width: 820px)").matches;
export const midWidth = () => window.matchMedia("(max-width: 1100px)").matches;
/** a laptop beside something else (960–1100px): the side panel sits next to
 *  the conversation, and the list folds away while it is open */
export const besideWidth = () => window.matchMedia("(min-width: 961px) and (max-width: 1100px)").matches;

export const HIST_MAX = 30;
export const MODELS_CACHE = "crewbase.models";

export function omit<T>(m: Record<string, T>, k: string): Record<string, T> {
  if (!(k in m)) return m;
  const { [k]: _, ...rest } = m;
  return rest;
}

// The model chosen in a chat's composer survives a reload (per browser).
export function loadOverrides(): Record<string, string | null> {
  try {
    const v = JSON.parse(localStorage.getItem("crewbase.modelOverrides") || "{}");
    return v && typeof v === "object" ? v : {};
  } catch {
    return {};
  }
}

export function saveOverrides(overrides: Record<string, string | null>) {
  try {
    localStorage.setItem("crewbase.modelOverrides", JSON.stringify(overrides));
  } catch {
    /* private window: kept for this tab */
  }
}

export function cachedModels(): ModelsResponse | null {
  try {
    const v = JSON.parse(localStorage.getItem(MODELS_CACHE) || "null");
    return v && Array.isArray(v.providers) ? v : null;
  } catch {
    return null;
  }
}

export function saveCachedModels(r: ModelsResponse) {
  try {
    localStorage.setItem(MODELS_CACHE, JSON.stringify(r));
  } catch {
    /* private window or full: not kept */
  }
}

function teamKey() {
  return "crewbase.team";
}

export function loadTeam(): string {
  try {
    return localStorage.getItem(teamKey()) || DEFAULT_TEAM;
  } catch {
    return DEFAULT_TEAM;
  }
}

export function saveTeam(id: string) {
  try {
    localStorage.setItem(teamKey(), id);
  } catch {
    /* private mode */
  }
}

// Unsent text stays when the app reloads (kept a moment after typing).
let draftKey: string | undefined;
let draftTimer: ReturnType<typeof setTimeout> | undefined;

export function getDraftKey(): string | undefined {
  return draftKey;
}

export function setDraftKey(key: string | undefined) {
  draftKey = key;
}

export function flushDrafts(readState: () => State) {
  if (draftTimer === undefined) return;
  clearTimeout(draftTimer);
  draftTimer = undefined;
  if (draftKey) LS.set(draftKey, encodeDrafts(readState()));
}

export function scheduleDraftFlush(readState: () => State) {
  if (!draftKey) return;
  clearTimeout(draftTimer);
  draftTimer = setTimeout(() => flushDrafts(readState), 400);
}

export function createInitialState(): State {
  const current = LS.get("current");
  return {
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
    view:
      typeof location !== "undefined" && location.hash.startsWith("#/settings")
        ? "settings"
        : typeof location !== "undefined" && location.hash.startsWith("#/new-agent")
          ? "newAgent"
          : typeof location !== "undefined" && location.hash.startsWith("#/desk")
            ? "desk"
            : "chat",
    current,
    recentSessions: current ? [current] : [],
    profile: { displayName: "", dndUntil: "", system: null },
    savedFolders: [],
    teams: [],
    team: loadTeam(),
    ui: [],
    settings: ((): SettingsSection => {
      const m = typeof location !== "undefined" ? /^#\/settings\/([\w-]+)/.exec(location.hash)?.[1] : undefined;
      return isSettingsSection(m) ? m : "general";
    })(),
    desk: ((typeof location !== "undefined" && /^#\/desk\/(library|auto|memory|achievements|office)\b/.exec(location.hash)?.[1]) ||
      "library") as DeskPage,
    listOpen: !narrow() || !current,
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
}
