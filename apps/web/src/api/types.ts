// The API's shared shapes: agents, sessions and events, approvals, models
// and quota, context, files and changes, settings, the desktop bridge,
// routines and workflows, MCP, plugins and the vault, the browser, usage.

export type Mode = "ask" | "sandbox" | "host" | "read-only";
export type Status = "idle" | "running" | "waiting" | "paused" | "failed";
export type WorktreeMode = "" | "isolated" | "shared";

export interface LocalAgentInfo {
  id: string;
  name: string;
  vendor: string;
  binary: string;
  installed: boolean;
  enabled: boolean;
  path?: string;
  customPath?: string;
  loginHint?: string;
  website?: string;
}

export interface ModelRef {
  provider: string;
  model: string;
  effort?: string;
}

/** A file saved in an agent workspace (POST /api/agents/{id}/uploads). */
export interface Attachment {
  path: string;
  name: string;
  mime: string;
  size: number;
  sha256?: string;
}

export interface Input {
  acceptanceCriteria?: string[];
  deliverables?: string[];
  id: string;
  session: string;
  text: string;
  from?: string;
  model?: ModelRef;
  front?: boolean;
  logged?: boolean;
  thread?: number;
  resumed?: boolean;
  /** 排队: waits for the running turn to end (else it joins it at the next step) */
  queue?: boolean;
  queued: string;
}

export interface AgentView {
  primary?: boolean;
  introducing?: boolean;
  /** set by the web store only: the daemon's name while an English interface
   *  shows its own wording for the seeded primary (lib/primaryAgent.ts) */
  serverName?: string;
  id: string;
  /** session a running or waiting status concerns */
  statusSession?: string;
  name: string;
  role?: string;
  instructions?: string;
  models: ModelRef[] | null;
  mode: Mode | "";
  modeUntil?: string;
  color?: string;
  shape?: string;
  face?: string;
  /** avatar style: unset = the crew character (color/shape/face), "vendor" = a model vendor's mark */
  avatar?: string;
  /** with avatar "vendor": unset = follow the model in use, else an icon key (ProviderMark) */
  vendor?: string;
  folder?: string;
  host?: string;
  created: string;
  session: string;
  status: Status;
  detail?: string;
  paused: boolean;
  queue: Input[];
  /** project folder the agent works in (unset = its own workspace) */
  sharedWorkspace?: string;
  team?: string;
  workspace: string;
  effectiveMode: Mode;
  projectInstructions?: string[];
  nativeTools?: string[] | null;
  /** when deferred tools are held back: "" auto | "always" | "never" */
  toolSearch?: string;
  /** Per-agent auto-compaction percentage, absent for automatic. */
  compactAt?: number;
  /** deferred tools or groups loaded from the start */
  alwaysLoad?: string[] | null;
  /** connectors (by name) the agent may use; unset/null = every connector its scope allows */
  connectors?: string[] | null;
  /** "chat" for a blank chat (no persona, instructions or memory) */
  kind?: string;
  /** installed local CLI runtime ("codex" | "antigravity" | "claude-code") */
  localAgent?: string;
  /** original repository folder when sharedWorkspace points at an isolated worktree */
  projectRoot?: string;
  worktreeId?: string;
  worktreeBranch?: string;
  worktreeMode?: WorktreeMode;
  /** a sub-agent made for one delegated task (lives in its parent's task panel, not in the list) */
  ephemeral?: boolean;
  parent?: string;
}

export interface SessionMeta {
  id: string;
  title?: string;
  kind: "agent" | "channel" | "im" | string;
  imPlatform?: string;
  imChatType?: "private" | "group";
  agents?: string[];
  folder?: string;
  /** channel or IM conversation's team ("" / unset = the default team) */
  team?: string;
  parent?: string;
  parentSeq?: number;
  topic?: string;
  created: string;
}

export type TeamVisibility = "public" | "private";
export interface TeamView {
  id: string;
  name: string;
  color?: string;
  visibility: TeamVisibility;
  people: { id: string; role: "lead" | "member" | "viewer" }[];
  created: string;
  default: boolean;
  agents: number;
  /** blank chats (not counted in agents) */
  chats?: number;
  channels: number;
  defaultMode?: "" | "ask" | "sandbox" | "read-only";
  tokens: number;
  /** for the person asking */
  myRole: "" | "lead" | "member" | "viewer";
  canAct: boolean;
  canManage: boolean;
}
export type TeamRole = "lead" | "member" | "viewer";

export const DEFAULT_TEAM = "default";
/** The team an agent or channel belongs to. */
export const teamOf = (x?: { team?: string }) => x?.team || DEFAULT_TEAM;

interface LastLine {
  type: string;
  text: string;
  agent?: string;
  time: string;
}
export interface SessionSummary extends SessionMeta {
  updated: string;
  last?: LastLine;
  events: number;
  /** the last event the person has seen (any device) */
  read?: number;
  /** replies after it */
  unread?: number;
}

export interface ChannelView extends SessionMeta {
  owner: string;
  state: "active" | "paused" | "archived" | string;
  members: string[];
  settings: { handoverConfirm: boolean; template?: string };
}

export interface SessionEvent {
  v: number;
  seq: number;
  time: string;
  session: string;
  type: string;
  agent?: string;
  // the daemon's per-type JSON payload; projection.ts reads it by event type
  // eslint-disable-next-line @typescript-eslint/no-explicit-any -- untyped per-type payload, narrowed by projection.ts
  data?: any;
}

export interface ToolCall {
  id: string;
  name: string;
  args: unknown;
}
export interface LibraryReference {
  team: string;
  id: number;
  created: string;
  name: string;
  sha256: string;
  digest: string;
  from: number;
  to: number;
  heading?: string;
}

export interface LibraryEvidence extends LibraryReference {
  text: string;
  archived: boolean;
}

export interface ToolResult {
  data?: unknown;
  callId: string;
  name?: string;
  content: string;
  isError?: boolean;
  /** workspace images the tool showed the model (e.g. a window screenshot) */
  attachments?: Attachment[];
}
export interface Part {
  type: "text" | "thinking" | "tool_call" | "tool_result" | "citation" | "server_tool" | string;
  text?: string;
  meta?: Record<string, string>;
  toolCall?: ToolCall;
  toolResult?: ToolResult;
}
export interface ApprovalRequest {
  ssh?: string;
  callId: string;
  session: string;
  agent: string;
  tool: string;
  category: string;
  summary: string;
  reason: string;
  /** longer context shown on demand (e.g. what a workflow gate passes on) */
  preview?: string;
  asked: string;
  rememberable: boolean;
  confirmRemember: boolean;
  /** an MCP server asking the person mid-call (MCP elicitation): a form or a
   *  link to open; parent is the tool call it belongs to */
  elicit?: Elicitation;
  parent?: string;
}

interface ElicitQuestionOption {
  label: string;
  description?: string;
  recommended?: boolean;
}

export interface ElicitQuestion {
  id: string;
  header?: string;
  question: string;
  multiSelect?: boolean;
  options: ElicitQuestionOption[];
}

interface ElicitPlan {
  title: string;
  summary?: string;
  files?: string[];
  steps: string[];
  risks?: string[];
}

/** What an MCP server or built-in tool asks for (features/mcp/elicit.go, features/toolsbasic/secrets.go, features/toolsbasic/ask_user.go, features/taskboard/plan_review.go). */
export interface Elicitation {
  workRevision?: string;
  server: string;
  mode: "form" | "url" | "secret" | "question" | "plan";
  message: string;
  /** form: a flat JSON Schema (strings, numbers, booleans, enums) */
  schema?: ElicitSchema;
  url?: string;
  /** secret: suggested vault secret name, optional env hint, and whether it already exists */
  secretName?: string;
  envHint?: string;
  exists?: boolean;
  masked?: string;
  /** question: structured multiple-choice questions from the agent (mode "question") */
  questions?: ElicitQuestion[];
  /** plan: structured implementation plan review from the agent (mode "plan") */
  plan?: ElicitPlan;
}
export interface ElicitSchema {
  type?: "object";
  properties?: Record<string, ElicitField>;
  required?: string[];
}
export interface ElicitField {
  type?: "string" | "number" | "integer" | "boolean" | "array";
  title?: string;
  description?: string;
  format?: "email" | "uri" | "date" | "date-time" | string;
  minLength?: number;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
  enum?: string[];
  oneOf?: { const: string; title?: string }[];
  minItems?: number;
  maxItems?: number;
  items?: { type?: string; enum?: string[]; anyOf?: { const: string; title?: string }[] };
  default?: unknown;
}

export interface ModelInfo {
  id: string;
  provider: string;
  name?: string;
  contextWindow: number;
  capabilities?: string[];
  /** What the model produces: chat (default), image or video. */
  kind?: ModelKind | string;
  enabled: boolean;
  /** most tokens one reply may have, when known */
  maxOutput?: number;
  /** API list price (USD per million tokens; image: per image), from the model catalog */
  pricing?: ModelPricing;
  /** reasoning levels it takes; null/absent = not known (all offered), [] = none */
  efforts?: string[] | null;
}
export interface ModelPricing {
  input?: number;
  output?: number;
  cacheRead?: number;
  cacheWrite?: number;
  image?: number;
  source?: string;
}
export type ModelKind = "chat" | "image" | "video" | "embedding";
export interface Quota {
  known: boolean;
  remaining: number;
  resetsAt?: string;
  /** the allowance remaining is of, e.g. "codex · 7 days" */
  label?: string;
  windows?: { label: string; remaining: number; resetsAt?: string }[];
  /** the accounts behind a gateway, by vendor, with every allowance */
  accounts?: QuotaAccount[];
}
export interface QuotaAccount {
  vendor: string;
  vendorName?: string;
  account?: string;
  plan?: string;
  /** a prepaid account's balance as the vendor shows it */
  balance?: string;
  windows?: QuotaAccountWindow[];
}
export interface QuotaAccountWindow {
  name: string;
  /** share used, 0..1 */
  used: number;
  spent?: number;
  limit?: number;
  unit?: string;
  /** the vendor's own text for an allowance without a share */
  display?: string;
  text?: boolean;
  resetsAt?: string;
}
export interface ProviderView {
  id: string;
  kind: "api" | "local" | "gateway" | string;
  endpoint?: string;
  version?: string;
  supportsEmbed?: boolean;
  models: ModelInfo[];
  quota?: Quota;
  /** each model's own allowance (a gateway's models draw on different
   *  accounts); present = the provider reports per model, absent key = none */
  modelQuota?: Record<string, Quota>;
  error?: string;
}
export interface ProviderCheckInput {
  model?: string;
  probe?: "auto" | "list" | "chat" | "embed";
}
export interface ProviderCheckResult {
  ok: boolean;
  provider: string;
  kind?: string;
  endpoint?: string;
  version?: string;
  supportsEmbed?: boolean;
  listOk: boolean;
  listMs?: number;
  modelCount: number;
  counts?: Record<string, number>;
  probeOk?: boolean;
  probeKind?: "list" | "chat" | "embedding" | string;
  probeModel?: string;
  ttftMs?: number;
  latencyMs: number;
  embedDim?: number;
  reply?: string;
  error?: string;
  checkedAt: string;
}
export interface ModelSwitches {
  provider: string;
  /** every model of the provider; enabled = its switch */
  models: ModelInfo[];
}
export interface ModelsResponse {
  providers: ProviderView[];
  switches?: number;
}

export interface StreamChunk {
  agent: string;
  session: string;
  chunk: { type: string; text?: string; toolCall?: ToolCall };
}

interface ContextSegment {
  key: "system" | "memory" | "tools" | "skills" | "toolio" | "messages" | "free" | string;
  label: string;
  tokens: number;
}
export interface ContextBreakdown {
  agent: string;
  session: string;
  model: ModelRef;
  window: number;
  threshold: number;
  /** Zero follows the loop setting. Older daemons omit this field. */
  compactAt?: number;
  deferred?: ContextItem[];
  /** the provider's count when known (see counted), else estimated */
  used: number;
  /** sum of the estimated segments (what auto-compaction acts on) */
  estimated: number;
  free: number;
  percent: number;
  overThreshold: boolean;
  segments: ContextSegment[];
  compactions: number;
  /** used is the provider's count of the last request (plus what was added since) */
  counted?: boolean;
  /** segments and items come from the request the agent loop actually sent */
  recorded?: boolean;
  /** prompt cache of the last request, when the provider reported cache fields */
  cache?: ContextCache;
  /** requests left before auto-compaction at the average growth; 0 / absent = unknown */
  headroom?: number;
  /** blocks of the context map; per kind they add up to the segment */
  items?: ContextItem[];
}
interface ContextCache {
  /** every input token of the request, cache reads and writes included */
  input: number;
  read: number;
  write: number;
  hitPercent: number;
}
export interface ContextItem {
  id: string;
  /** a segment key: system | memory | skills | tools | toolio | messages | other */
  kind: string;
  label: string;
  mcp?: boolean;
  /** tools: MCP server / tool group; tool calls: an argument preview; messages: the role */
  group?: string;
  tokens: number;
  /** a roll-up ("N more") of count items */
  count?: number;
}
interface ContextItemPart {
  title: "text" | "description" | "parameters" | "arguments" | "result" | "items" | string;
  format: "markdown" | "json" | "text" | string;
  text: string;
}
export interface ContextItemContent extends ContextItem {
  parts: ContextItemPart[];
  truncated?: boolean;
}

/** A page shown in the right panel's 预览 tab (features/preview Opened). */
export interface PreviewInfo {
  title: string;
  /** for kind "path" possibly stale (a stopped server): reopen the path */
  url: string;
  kind: "path" | "url";
  /** workspace-relative file or folder */
  path?: string;
  agent?: string;
  source: string;
  call?: string;
  time: string;
}

/** A visual reply in the conversation (show_page, features/preview/page.go). */
/** A message found by ⌘K search (features/console/search.go). */
export interface SearchHit {
  session: string;
  seq: number;
  agent?: string;
  from?: string;
  snippet: string;
  time: string;
}

/** A message replied to (回复): its seq, who wrote it, an excerpt. */
export interface Quote {
  seq: number;
  who: string;
  text: string;
}

export interface PageShown {
  title: string;
  path: string;
  url: string;
  agent?: string;
  call?: string;
  checked: boolean;
  notes?: string[];
  time: string;
}

export interface FileEntry {
  name: string;
  dir: boolean;
  size: number;
  modified: string;
  /** a folder with an index.html (it can be previewed) */
  index?: boolean;
  /** a folder with a package.json: an app run by its dev server */
  project?: boolean;
}
/** 文件 › 改动 (features/console/changes.go) */
export interface FileChange {
  path: string;
  from?: string;
  status: "added" | "modified" | "deleted" | "renamed";
  added: number;
  removed: number;
  binary?: boolean;
  large?: boolean;
  updated?: string;
}
export interface ChangesView {
  source: "git" | "tracked";
  branch?: string;
  files: FileChange[];
  added: number;
  removed: number;
  more?: boolean;
}
interface DiffLine {
  t: " " | "-" | "+";
  o?: number;
  n?: number;
  s: string;
}
export interface Hunk {
  oldStart: number;
  oldLines: number;
  newStart: number;
  newLines: number;
  lines: DiffLine[];
}
/** 这一轮改了哪些文件 (features/console/snapshots.go) */
export interface TurnSummary {
  turn: string;
  files: number;
  added: number;
  removed: number;
  undone?: boolean;
  /** of files: the images / videos it generated (shown in the conversation) */
  media?: number;
}
export interface TurnChanges {
  turn: string;
  at: string;
  files: FileChange[];
  added: number;
  removed: number;
  partial?: boolean;
  restorable: boolean;
  undone?: string;
  later?: string[];
}
export interface FileDiff extends FileChange {
  hunks: Hunk[];
}
export interface FileContent {
  path: string;
  size: number;
  content?: string;
  binary?: boolean;
  tooLarge?: boolean;
}

export interface RememberedChoice {
  agent: string;
  category: string;
  at: string;
  overridden?: boolean;
}

export interface Settings {
  defaultMode: "read-only" | "sandbox" | string;
  defaultModels: string[];
  /** How the person is called in the UI (empty = "你"). */
  displayName?: string;
  /** Do-not-disturb until this RFC 3339 time; "" = off. */
  dndUntil?: string;
  /** Settings › 通知: only cells the person changed, plus quiet hours. */
  notify?: NotifyPrefs | null;
  /** Folders created from the list (kept while empty). */
  folders?: string[];
  /** 预测下一句: suggest the next message after a turn (absent = on). */
  promptSuggestions?: boolean | null;
}

export interface QuietHours {
  on: boolean;
  start: string; // "HH:MM"
  end: string;
}

export interface NotifyPrefs {
  matrix?: Record<string, Record<string, boolean>>;
  quiet: QuietHours;
}

/** Interface slots (GET /api/ui). Declarative: rendered by us, as text. */
export interface UIField {
  label: string;
  value: string;
  href?: string;
  mono?: boolean;
}

export interface UIPanel {
  sections: { title?: string; text?: string; fields?: UIField[] }[];
  empty?: string;
}

export interface UIContribution {
  slot: "conversation.node" | "sidebar-right.tab" | "settings.card" | "palette.command" | "composer.action";
  key: string;
  title?: string;
  desc?: string;
  titleEn?: string;
  descEn?: string;
  icon?: string;
  order?: number;
  owner: string;
  card?: { title: string; tone?: "info" | "ok" | "warn" | "error"; icon?: string; fields?: UIField[] };
  confirm?: string;
}

/** 导入角色模板 (POST /api/agents/import[/preview]). Data is base64. */
export interface ImportSource {
  files?: { path: string; data: string }[];
  zip?: string;
  text?: string;
}

export interface RoleTemplate {
  format: "hermes" | "markdown" | "json" | "text";
  name: string;
  role?: string;
  instructions: string;
  skills: { name: string; description?: string; files: string[] }[];
  skipped: { path: string; reason: string }[];
}

export interface ImportOptions {
  name?: string;
  role?: string;
  folder?: string;
  mode?: string;
  color?: string;
  shape?: string;
  face?: string;
  modelRefs?: string[];
}

/** GET /api/notify: effective state for every kind × connected channel. */
export interface NotifyState {
  kinds: string[];
  channels: string[];
  matrix: Record<string, Record<string, boolean>>;
  quiet: QuietHours;
  quietNow: boolean;
  dndUntil?: string;
}

/** GET /api/system */
export interface SystemInfo {
  version?: string;
  startedAt?: string;
  hostname?: string;
  os?: string;
  arch?: string;
  dataDir?: string;
}

export interface NativeStream<T> {
  send: (value: T) => Promise<void>;
  close: () => void;
  done: Promise<void>;
}

export type TerminalTarget = { agent: string; remote?: string; session?: string; terminal?: string; path?: string };
export type TerminalBox = { x: number; y: number; w: number; h: number; dark: boolean };
export type TerminalCommand = { op: "layout"; box: TerminalBox; focus?: boolean } | { op: "clear" | "interrupt"; focus: true } | { op: "find" };
export type TerminalNotice = TerminalStatus & { type: "status" | "exit" | "error" | "unavailable"; error?: string };
export type ReplyDelta = { text: string; replace?: boolean };
export type WorkspaceEditor = { id: string; name: string; folders: boolean };

/** Injected by the Crewbase desktop shell (MyGo window). Absent in a browser. */
interface CrewbaseDesktop {
  readReply?: (initial: string, live: boolean) => NativeStream<ReplyDelta>;
  panelFind?: boolean;
  panelTerminal?: (target: TerminalTarget, mode: "start" | "resume" | "restart", notify: (event: TerminalNotice) => void) => NativeStream<TerminalCommand>;
  /** Returns null on cancel. The caller retains ownership of saving and version checks. */
  editDocument?: (doc: { path: string; text: string; mode: "save" | "draft" | "compare"; original?: string }) => Promise<string | null>;
  workspaceEditors?: () => Promise<WorkspaceEditor[]>;
  saveRemoteText?: (name: string, text: string) => Promise<void>;
  workspaceFileAction?: (request: { agent: string; path: string; action: "reveal" | "save" | "open"; editor?: string }) => Promise<void>;
  /** Resolves after the native terminal window has closed. */
  openTerminal?: (target: TerminalTarget) => Promise<void>;
  openMachine?: (machine: import("../lib/machines").Machine) => Promise<void>;
  version?: string;
  platform?: "darwin" | "windows" | "linux";
  quit?: () => void;
  openExternal?: (url: string) => void;
  setBadge?: (n: number) => void;
  workbenchReady?: () => void;
  setStudioBall?: (visible: boolean, reducedMotion: boolean) => Promise<boolean>;
  openStudio?: () => Promise<void>;
  studioActive?: () => Promise<boolean>;
  studioScene?: (frame: import("../components/office/studio").StudioScene) => Promise<void>;
  onStudioRequest?: (fn: (request: import("../components/office/studio").StudioRequest) => void) => () => void;
  /** Native folder chooser; resolves to "" when cancelled. */
  pickFolder?: (start?: string) => Promise<string>;
  /** closing the window keeps the app running (Settings › 通用) */
  keepRunning?: () => Promise<boolean>;
  setKeepRunning?: (on: boolean) => Promise<boolean>;
  /** in-place updates: the state now, and every change of it (returns off) */
  updateState?: () => Promise<DesktopUpdateState>;
  onUpdate?: (fn: (st: DesktopUpdateState) => void) => () => void;
  /** checks now, in place (no window); a version found downloads when autoDownload is on */
  checkForUpdates?: () => void;
  /** downloads the version found, or retries what failed */
  downloadUpdate?: () => void;
  /** relaunches into the update once it is ready (agents stop first) */
  restartToUpdate?: () => Promise<void>;
  setAutoUpdate?: (on: boolean) => Promise<DesktopUpdateState>;
  setLanguage?: (l: "zh" | "en") => void;
  /** macOS permissions the app uses (Settings › 通用 › 系统权限) */
  permissions?: () => Promise<DesktopPermission[]>;
  requestPermission?: (id: string) => Promise<DesktopPermission[]>;
  openPermissionSettings?: (id: string) => void;
  /** Built-in MyGo 1.0 native side-panel browser controls */
  openInBuiltInBrowser?: (url: string) => Promise<void>;
  toggleBuiltInBrowser?: () => Promise<boolean>;
  builtInBrowserOpen?: () => Promise<boolean>;
  openLinksIn?: () => Promise<"builtin" | "external">;
  setOpenLinksIn?: (v: "builtin" | "external") => Promise<"builtin" | "external">;
  onBrowserContext?: (fn: (ctx: BrowserContextPayload) => void) => () => void;
}

interface BrowserContextPayload {
  url: string;
  title: string;
  selection?: string;
  errors?: string[];
  screenshot?: string; // base64 PNG
}

/** Computer use (features/computertools): GET /api/computer. */
type ComputerPerm = "allow" | "ask" | "block";
interface ComputerLive {
  agent: string;
  app: string;
  appName?: string;
  action: string;
  foreground?: boolean;
  paused?: boolean;
  since: string;
}
export interface ComputerState {
  live: ComputerLive[];
  stoppedAll: boolean;
  stopped: string[];
}
interface ComputerApp {
  id: string;
  name: string;
  running: boolean;
  blocked?: boolean;
  browser?: boolean;
  /** agent → allow | block ("ask" is the default and not listed) */
  perms: Record<string, ComputerPerm>;
}
interface ComputerBlocked {
  id: string;
  name: string;
  group: string;
  key: string;
  blocked: boolean;
}
interface ArtifactRuntime {
  enabled: boolean;
  installed: string[];
  version?: string;
  latest?: string;
  node: { path?: string; version?: string; ok: boolean; problem?: string };
  running: boolean;
  error?: string;
  home: string;
  homeUrl?: string;
  tools?: string[];
  sessions: number;
  busy?: string;
}

export interface OpenArtifactStatus extends ArtifactRuntime {
  daemon?: string;
}

export interface ArtideckStatus extends ArtifactRuntime {
  workflow: boolean;
  serverVersion?: string;
  externalUrl?: string;
  artifacts: number;
}

export function installedVersion(st: ArtifactRuntime | null) {
  return st?.version && st.installed.includes(st.version) ? st.version : undefined;
}

/** Settings › Lark / Feishu CLI (features/lark). */
export interface LarkAuthInfo {
  configured: boolean;
  brand?: string;
  appId?: string;
  identity?: string;
  loggedIn: boolean;
  userName?: string;
  openId?: string;
  scopesCount?: number;
  verified?: boolean;
  verifyError?: string;
  note?: string;
}

interface LarkIMGatewayOption {
  id: string;
  appId: string;
  region: string;
  brand: string;
}

interface LarkPendingFlow {
  kind: string;
  verificationUrl?: string;
  userCode?: string;
  deviceCode?: string;
  message?: string;
  error?: string;
  done?: boolean;
  startedAt?: number;
}

type LarkEventState = "ready" | "missing" | "blocked" | "unknown";

export interface LarkStatus {
  eventChecks?: { messages: LarkEventState; cards: LarkEventState };
  enabled: boolean;
  installed: boolean;
  managed: boolean;
  binaryPath?: string;
  version?: string;
  latest?: string;
  busy?: string;
  error?: string;
  auth: LarkAuthInfo;
  skillsCount: number;
  tools?: string[];
  imGateways?: LarkIMGatewayOption[];
  pendingFlow?: LarkPendingFlow;
}

/** An artifact a turn made (open-artifact/artifact or artideck/artifact). */
export interface ArtifactCardInfo {
  url: string;
  title?: string;
  type?: string;
  root?: string;
  viewUrl?: string;
  externalUrl?: string;
  action?: string;
  agent?: string;
  source?: string;
}

export interface ComputerOverview {
  available: boolean;
  platform: string;
  enabled: boolean;
  permissions: { accessibility: boolean; screenRecording: boolean };
  apps: ComputerApp[];
  blocks: { default: ComputerBlocked[]; user: ComputerBlocked[]; unblocked: string[] };
  state: ComputerState;
  appsError?: string;
}

export interface DesktopPermission {
  id: "notifications" | "microphone" | "full-disk-access" | "accessibility" | "screen-recording";
  status: "granted" | "denied" | "restricted" | "not-determined" | "unknown";
  canRequest: boolean;
}

/** The desktop app's update, pushed by the shell (apps/desktop/updates.go). */
export interface DesktopUpdateState {
  state: "disabled" | "idle" | "checking" | "available" | "downloading" | "ready" | "error";
  /** the running version */
  current: string;
  /** the new version */
  version?: string;
  /** its release notes, Markdown */
  notes?: string;
  /** 0…1 while downloading; 1 while it is unpacked */
  progress: number;
  downloaded?: number;
  total?: number;
  error?: string;
  errorDuring?: "check" | "download";
  /** the person asked for the last check */
  user?: boolean;
  /** the last check found nothing newer */
  upToDate?: boolean;
  autoDownload: boolean;
  lastCheck?: string;
}

export interface UpdateInfo {
  current: string;
  latest?: string;
  available: boolean;
  url?: string;
  notes?: string;
  checked?: string;
  error?: string;
  enabled: boolean;
}

interface MobileHostProfile {
  id: string;
  name: string;
  mode: "lan" | "relay";
  url: string;
  hostId?: string;
  deviceId?: string;
  deviceName?: string;
  tier?: string;
  addedAt: string;
  lastConnectedAt?: string;
}

export interface MobileState {
  connected: boolean;
  online: boolean;
  metered: boolean;
  activeHost?: MobileHostProfile;
  hosts: MobileHostProfile[];
  biometricLock: boolean;
  biometricAvailable?: string;
  latencyMs?: number;
  platform: string;
  version: string;
}

interface CrewbaseMobile {
  version: string;
  platform: string;
  isMobileApp: boolean;
  state: () => Promise<MobileState>;
  openHosts: () => Promise<void>;
  openScanner: () => Promise<void>;
  switchHost: (id: string) => Promise<MobileState>;
  removeHost: (id: string) => Promise<MobileState>;
  pair: (link: string, deviceName?: string) => Promise<MobileState>;
  connectDirect: (name: string, url: string, token: string) => Promise<MobileState>;
  haptic: (kind?: "light" | "medium" | "heavy" | "selection" | "success" | "warning" | "error") => void;
  share: (text: string, url?: string) => Promise<void>;
  openExternal: (url: string) => Promise<void>;
  setTheme: (mode: "light" | "dark" | "system") => void;
  setBadge: (n: number) => void;
  setBiometricLock: (on: boolean) => Promise<MobileState>;
  onState: (fn: (st: MobileState) => void) => () => void;
}

declare global {
  interface Window {
    crewbaseDesktop?: CrewbaseDesktop;
    crewbaseMobile?: CrewbaseMobile;
  }
}

export function desktop(): CrewbaseDesktop | undefined {
  return typeof window !== "undefined" ? window.crewbaseDesktop : undefined;
}

export function mobile(): CrewbaseMobile | undefined {
  return typeof window !== "undefined" ? window.crewbaseMobile : undefined;
}

/** Open a URL outside the app: desktop or mobile native browser, or a new tab. */
export function openExternal(url: string) {
  const d = desktop();
  if (d?.openExternal) {
    d.openExternal(url);
    return;
  }
  const m = mobile();
  if (m?.openExternal) {
    void m.openExternal(url);
    return;
  }
  window.open(url, "_blank", "noopener,noreferrer");
}
export interface TaskRoute {
  task: string;
  model: string;
}

export type MissPolicy = "skip" | "ask" | "latest";
export interface TriggerState {
  missPolicy?: MissPolicy;
  miss?: { at: string; state: "skipped" | "expired" | "pending" | "replayed"; token?: string };
  scheduleError?: string;
}
export interface Routine extends TriggerState {
  /** provider/model[@effort]. Empty follows routine routing and the agent's settings. */
  model?: string;
  id: string;
  name: string;
  agent: string;
  prompt: string;
  schedule: string;
  mode: string;
  session: string;
  enabled: boolean;
  secret?: string;
  nextRun?: string;
  lastRun?: string;
  /** "agent": set up by the agent in a conversation (origin) */
  by?: string;
  origin?: string;
}
export interface RoutineDelivery {
  channel: string;
  status: "sent" | "muted" | "denied" | "failed";
  reason?: "target" | "policy";
  code?: number;
  sent: number;
  total: number;
}
export interface RoutineRun {
  routine: string;
  key: string;
  input: string;
  status: "running" | "quiet" | "attention" | "incomplete" | "failed" | string;
  summary?: string;
  deliveries?: RoutineDelivery[];
  started: string;
  ended?: string;
}
export interface Brief {
  time: string;
  needsYou: ApprovalRequest[] | null;
  attention: RoutineRun[] | null;
  failedAgents: { agent: string; name: string; detail: string }[] | null;
  folded: number;
}

/** A / pick sent with a message: a skill, a family of tools, or an MCP
 *  prompt template ("<server>/<prompt>", filled in with args). */
export interface SlashPick {
  kind: "skill" | "tools" | "prompt" | "plan";
  name: string;
  args?: Record<string, string>;
}
export interface PromptInfo {
  server: string;
  name: string;
  title?: string;
  description?: string;
  args?: { name: string; description?: string; required?: boolean }[];
}

export interface WfStep {
  id: string;
  name?: string;
  kind: "agent" | "parallel" | "approval" | string;
  agent?: string;
  prompt?: string;
  acceptanceCriteria?: string[];
  deliverables?: string[];
  mode?: string;
  /** how long an agent step may run, a Go duration ("45m", "2h"); empty: the
   *  default (30m). On a parallel step: the default of its sub-steps.
   *  Approval steps take none. */
  timeout?: string;
  parallel?: WfStep[];
  approval?: { summary?: string };
}
export interface Workflow extends TriggerState {
  id: string;
  name: string;
  description?: string;
  trigger: string;
  steps: WfStep[];
  created?: string;
  updated?: string;
  hook?: string;
  secret?: string;
  nextRun?: string;
  lastRun?: string;
}
/** 做成技能: a SKILL.md drafted from a stretch of conversation (POST …/skill-draft). */
export interface SkillDraft {
  name: string;
  description: string;
  /** the whole SKILL.md: front matter and body */
  content: string;
  model?: string;
  from: number;
  upto: number;
}

/** 从对话生成例行流程: a draft routine / workflow (POST …/automation-draft). */
export interface AutoDraft {
  kind: "routine" | "workflow";
  both?: boolean;
  routine: Routine;
  workflow: Workflow;
  task: string;
  quiet: string;
  tools?: string[];
  scheduleGuessed?: boolean;
  scheduleWhy?: string;
  model?: string;
  from: number;
  upto: number;
}

interface WfStepView {
  truncated?: boolean;
  id: string;
  group?: string;
  kind: string;
  agent?: string;
  status: string;
  output?: string;
  error?: string;
  reused?: boolean;
  started?: string;
  ended?: string;
}
export interface WfRun {
  definition?: Workflow;
  id: string;
  workflow: string;
  name: string;
  status: string;
  trigger?: string;
  input?: string;
  rerunOf?: string;
  fromStep?: string;
  output?: string;
  error?: string;
  started: string;
  ended?: string;
  steps: WfStepView[];
}

export interface McpStatus {
  state: "connecting" | "ready" | "error" | "disabled" | string;
  tools: number;
  error?: string;
  pid?: number;
  enforcement?: string;
  since?: string;
  refreshError?: string;
  /** state "login": where the person signs in (OAuth servers) */
  loginUrl?: string;
  /** what the server says it is when it connects */
  version?: string;
  /** skills the server publishes (MCP skills extension) */
  skills?: number;
  /** the server runs long calls as tasks (MCP tasks extension) */
  tasks?: boolean;
}
/** A skill an MCP server publishes (names and descriptions only). */
export interface McpSkill {
  server: string;
  uri: string;
  name: string;
  description?: string;
  files: number;
  size: number;
  dynamic?: boolean;
  invalid?: string;
  collides?: boolean;
}
export interface McpServer {
  idleSeconds?: number;
  alwaysLoad?: boolean;
  name: string;
  transport: "stdio" | "http" | string;
  command?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  scope: string;
  enabled: boolean;
  trust?: string;
  source?: string;
  oauth?: { clientId?: string; clientSecret?: string };
  /** which of the server's tools are registered (globs); unset = all */
  tools?: McpToolFilter | null;
  status: McpStatus;
}
export interface McpToolFilter {
  include?: string[];
  exclude?: string[];
}
export interface McpTool {
  name: string;
  original: string;
  description?: string;
  category: string;
  /** the server's tool filter lets it through */
  enabled?: boolean;
  schemaSize?: number;
  /** input schema over ~8k characters */
  large?: boolean;
}
/** A connector agents can be given (GET /api/connectors). */
export interface ConnectorInfo {
  name: string;
  label?: string;
  kind: "mcp" | "builtin" | string;
  scope: string;
  tools: number;
}

export interface Permissions {
  services?: string[];
  events?: string[];
  network?: string[];
  credentials?: string[];
  files?: string[];
  subprocess?: boolean;
  /** runs without the sandbox (the manifest opted out, or a person allowed it) */
  unsandboxed?: boolean;
}
/** A vault entry (Settings › 保管库): never its value. */
export interface VaultItem {
  id: string;
  ref: string;
  masked: string;
  kind: "provider" | "model" | "mcp" | "mcp-login" | "im" | "secret" | "app";
  target?: string;
  key?: string;
  /** an app's entry: app "agentdocs", role admin / session / agent:<name> */
  app?: string;
  role?: string;
  /** deleting it breaks something that runs now */
  inUse?: boolean;
  created: string;
  updated: string;
}
export interface PluginView {
  name: string;
  version: string;
  description?: string;
  author?: string;
  repo?: string;
  source: string;
  sourceKind: string;
  installedAt: string;
  dir: string;
  sandbox: boolean;
  requested: Permissions;
  grant?: { version: string; permissions: Permissions; trustFutureVersions: boolean; approvedAt: string };
  approved: boolean;
  needsApproval?: string[];
  enabled: boolean;
  state: string;
  error?: string;
  process?: { state: string; pid?: number; restarts: number; tools?: string[]; enforcement: string; limits?: string[] };
  integrity?: string;
  /** set only when a trusted publisher signature was verified */
  publisher?: { id: string; name: string };
}
export interface MarketEntry {
  name: string;
  description: string;
  version: string;
  source: string;
  permissions: Permissions;
  author?: string;
  repo?: string;
  installed?: string;
}

export interface BrowserState {
  agent: string;
  running: boolean;
  url?: string;
  title?: string;
  takenOverBy?: string;
  /** true when the takeover is held by this client */
  mine?: boolean;
  since?: string;
  headless: boolean;
  view?: "frames" | "window" | string;
  /** a takeover moved to a desktop window (back to headless on hand-back) */
  window?: boolean;
  /** the takeover can move to a desktop window */
  canWindow?: boolean;
  /** …and this client runs where that window would open */
  windowHere?: boolean;
  /** true when local Chrome is available for seamless OAuth handoff */
  chromeAvailable?: boolean;
  /** Active browser engine ("builtin" | "chrome") */
  engine?: string;
  tabCount?: number;
  stepLabel?: string;
  streamable?: boolean;
}
export interface BrowserDomainRule {
  pattern: string;
  action: "allow" | "ask" | "deny";
}
export interface BrowserRulesConfig {
  mode: "open" | "allowlist";
  executeRules: BrowserDomainRule[];
  downloadRules: BrowserDomainRule[];
}
export interface BrowserSettings {
  engine: "builtin" | "chrome" | string;
  availableEngines: string[];
  profileMode: "per-agent" | "shared" | string;
  sidePanelOpen: boolean;
  rules: BrowserRulesConfig;
}
export interface BrowserStepRecord {
  id: string;
  seq: number;
  agent: string;
  action: string;
  summary: string;
  url?: string;
  title?: string;
  x?: number;
  y?: number;
  errors?: string[];
  durationMs: number;
  at: string;
  hasFrame: boolean;
}
export interface Screenshot {
  mime: string;
  data: string;
  width: number;
  height: number;
  url?: string;
  title?: string;
}
export type BrowserInput =
  | { type: "click"; x: number; y: number }
  | { type: "key"; text: string }
  | { type: "navigate"; url: string }
  | { type: "scroll"; dy: number };

/** One model's use (features/usage ModelShare). */
export interface ModelUse {
  model: string;
  provider: string;
  kind: string;
  tokens: number;
  input: number;
  output: number;
  messages: number;
  spentUsd: number;
  savedUsd: number;
  /** some tokens had no known price */
  unpriced?: boolean;
}

export interface UsageStats {
  byPurpose?: { name: string; calls: number; failed: number; unknown: number; estimated: number; unpriced: number; tokens: number; cacheRead: number; cacheWrite: number; spentUsd: number }[];
  from: string;
  tokens: number;
  inputTokens: number;
  outputTokens: number;
  messages: number;
  peakDay?: string;
  peakTokens: number;
  days: Record<string, number>;
  /** each day's spend */
  daysUsd?: Record<string, number>;
  byProvider: { provider: string; kind: string; tokens: number }[];
  byAgent: { agent: string; name: string; model: string; tokens: number; messages: number; spentUsd: number; models: ModelUse[]; deleted?: boolean }[];
  /** every model's use, most used first */
  byModel: ModelUse[];
  switches: number;
  interventions: number;
  /** estimated API spend (direct keys and gateways) */
  spentUsd: number;
  /** part of spentUsd that went through a gateway such as magpie */
  gatewayUsd?: number;
  reference: { input: number; output: number };
  kinds: Record<string, number>;
  /** images / videos generated per provider (billed by the provider per item) */
  generated?: { provider: string; images: number; videos: number }[];
}

// ---- Long-Horizon Autonomous Execution (features/goals)

interface GoalBudget {
  maxUsd?: number;
  maxTokens?: number;
  maxMinutes?: number;
}

interface GoalCheckpoint {
  round: number;
  summary: string;
  completedCriteria?: string[];
  verified?: boolean;
  tokens?: number;
  usd?: number;
  at: string;
}

export interface Goal {
  evidence?: string[];
  session: string;
  agent: string;
  objective: string;
  maxRounds: number;
  budget?: GoalBudget;
  criteria?: string[];
  verify?: string;
  status: "active" | "paused" | "blocked" | "complete" | string;
  rounds: number;
  blockedReason?: string;
  blockedDetail?: string;
  summary?: string;
  verified?: boolean;
  completedCriteria?: string[];
  checkpoints?: GoalCheckpoint[];
  spentTokens?: number;
  spentUsd?: number;
  elapsedSec?: number;
  setSeq?: number;
  authorized: boolean;
  setAt: string;
  updatedAt: string;
}

export interface SetGoalInput {
  objective: string;
  maxRounds?: number;
  agent?: string;
  budget?: GoalBudget;
  criteria?: string[];
  verify?: string;
  authorize?: boolean;
  kickoff?: boolean;
}

// ---- Semantic Hybrid Memory (features/memory/semantic.go)

interface SemanticConfig {
  enabled: boolean;
  model: string;
  alpha: number;
  autoIndex: boolean;
  endpoint?: string;
  apiKeyRef?: string;
}

interface SemanticStatus {
  mode: "neural" | "local" | string;
  model: string;
  dim: number;
  indexed: number;
  byModel: Record<string, number>;
  reindexing: boolean;
  reindexFailed?: boolean;
  providers?: string[];
}

interface SemanticModelOption {
  ref: string;
  provider: string;
  model: string;
  name?: string;
  kind: "local" | "api" | "gateway" | string;
  mode: "local" | "neural" | string;
}

export interface SemanticInfo {
  config: SemanticConfig;
  status: SemanticStatus;
  availableModels: SemanticModelOption[];
}

export interface SemanticTestResult {
  ok: boolean;
  mode: string;
  model: string;
  dim: number;
  ms: number;
  error?: string;
}

export interface HybridMemoryHit {
  kind: "memory" | "message" | string;
  agent?: string;
  session?: string;
  seq: number;
  role?: string;
  time?: string;
  text: string;
  snippet: string;
  score: number;
  matchMode: "hybrid" | "semantic" | "lexical" | string;
}

// ---- Contextual Proactive Heartbeat & Nudges (features/heartbeat)

export interface HeartbeatAgentConfig {
  enabled?: boolean;
  intervalMin?: number;
  checklist?: string;
}

export interface HeartbeatConfig {
  enabled: boolean;
  defaultIntervalMin: number;
  maxNudgesPerDay: number;
  respectQuietHours: boolean;
  agents?: Record<string, HeartbeatAgentConfig>;
}

interface HeartbeatAgentStatus {
  agent: string;
  enabled: boolean;
  intervalMin: number;
  checklist?: string;
  lastPulse?: string;
  lastOutcome?: string;
  lastSignals?: string[];
  nextPulse?: string;
}

export interface Nudge {
  id: string;
  agent: string;
  session: string;
  title: string;
  body: string;
  signals?: string[];
  time: string;
  status: "unread" | "seen" | "dismissed" | "snoozed" | "acted" | string;
  snoozeUntil?: string;
}

export interface HeartbeatSnapshot {
  config: HeartbeatConfig;
  agents: HeartbeatAgentStatus[];
  nudges: Nudge[];
  unread: number;
  nudgesToday: number;
  quietNow: boolean;
}

export interface HeartbeatPulseResult {
  ok: boolean;
  outcome: string;
  signals: string[];
}

// ---- Declarative Lifecycle Hooks (features/hooks)

export type HookEvent = "PreToolUse" | "PostToolUse" | "Stop";

interface HookRunInfo {
  at: string;
  exitCode: number;
  blocked?: boolean;
  durationMs: number;
  output?: string;
  tool?: string;
  error?: string;
}

export interface LifecycleHook {
  id: string;
  name: string;
  description?: string;
  event: HookEvent;
  matcher?: string;
  agent?: string;
  command: string;
  timeoutSec: number;
  enabled: boolean;
  createdAt: string;
  updatedAt: string;
  lastRun?: HookRunInfo;
}

export interface LifecycleHookInput {
  name?: string;
  description?: string;
  event?: HookEvent;
  matcher?: string;
  agent?: string;
  command?: string;
  timeoutSec?: number;
  enabled?: boolean;
}

export interface HookRunResult {
  exitCode: number;
  blocked?: boolean;
  durationMs: number;
  stdout: string;
  stderr: string;
  error?: string;
}

// ---- Interactive PTY Terminal (features/terminal)

export interface TerminalStatus {
  running: boolean;
  pid?: number;
  cwd?: string;
  shell?: string;
  buffer?: string;
}
