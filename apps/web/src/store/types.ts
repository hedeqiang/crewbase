import type {
  AchievementUnlockEvent,
  AgentView,
  ApprovalRequest,
  Attachment,
  BrowserState,
  ChannelView,
  ComputerState,
  LocalAgentInfo,
  ModelRef,
  ModelsResponse,
  Nudge,
  PreviewInfo,
  Quote,
  SessionEvent,
  SessionMeta,
  SessionSummary,
  SystemInfo,
  TeamView,
  UIContribution,
} from "../api";
import type { Lang } from "../i18n";
import type { ActiveTools } from "../lib/agentActivity";
import type { ComposerDraft } from "../lib/composerDraft";
import type { StreamBuf } from "../lib/streamBuffer";
import type { Suggestions } from "../lib/suggestions";

export type View = "chat" | "newAgent" | "settings" | "desk";
/** The pages of the 工作台 (the list's foot): used every day, so not in settings. */
export type DeskPage = "library" | "auto" | "memory" | "achievements" | "office";
/** Built-in tabs, or `ui:<key>` for a plugin's sidebar-right.tab. */
export type PanelTab =
  | "new"
  | "task"
  | "schedule"
  | "files"
  | "code"
  | "terminal"
  | "preview"
  | "library"
  | "docs"
  | "agent"
  | `ui:${string}`;
export type Theme = "system" | "light" | "dark";
export type Bubbles = "neutral" | "tint" | "solid";
export type ArtifactApp = "artideck" | "openArtifact";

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

export interface LiveModel {
  ref: ModelRef;
  time: string;
  /** the agent's first model (provider/model) when it ran on ref */
  first: string;
  /** a failover moved it there (the router keeps it until a new task) */
  switched?: boolean;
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
