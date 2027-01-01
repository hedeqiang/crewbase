// Global client state: a tiny external store (useSyncExternalStore) holding
// server data (agents, sessions, approvals, models, session event logs,
// live stream buffers) and UI state. Server data is only ever refreshed from
// the REST API or applied from SSE pushes; the conversation is a projection
// of the session events.
//
// This barrel preserves 100% backward-compatible exports across domain
// submodules under ./store/*.

export type {
  ArtifactApp,
  Bubbles,
  DeskPage,
  LiveModel,
  Me,
  PanelTab,
  PendingFile,
  Profile,
  SettingsSection,
  State,
  Theme,
  Toast,
  ToastKind,
  View,
} from "./store/types";
export { isSettingsSection } from "./store/types";

export {
  dismissAchToast,
  dismissToast,
  getState,
  setState,
  subscribe,
  subscribeActivity,
  toast,
  toastError,
  useAgentActivity,
  useAgentDoing,
  useDraft,
  useFolders,
  useHasDraft,
  useLiveModelState,
  useSessionStreams,
  useStore,
  useStream,
  useTopicDrafts,
} from "./store/core";

export {
  agentOfSession,
  applyTheme,
  canApprove,
  canManage,
  chatTitle,
  currentTeam,
  dndActive,
  docsEmbeddable,
  dropQueued,
  goHistory,
  hasModels,
  isChat,
  isDocsLink,
  myName,
  openConnect,
  openDesk,
  openDocs,
  openLibrary,
  openNewAgent,
  openNewChannel,
  openPreview,
  openSession,
  openSettings,
  receiveSuggestions,
  refreshSchedules,
  sessionAgent,
  setBubbles,
  setDraftState,
  setLinkCards,
  setModelOverride,
  setOpenTopic,
  setReply,
  setStudioShortcut,
  setTheme,
  settleSuggestionOf,
  switchTeam,
  teamMode,
  updateArtifactApp,
  updateComposer,
} from "./store/actions";

export {
  forgetAgent,
  forgetIMSession,
  forgetSession,
  loadSession,
  loadSuggestions,
  markRead,
  newChat,
  openAgentWork,
  openSubRun,
  patchProfile,
  refreshAddonUpdates,
  refreshAgent,
  refreshAgentDocs,
  refreshAgents,
  refreshApprovals,
  refreshChannel,
  refreshChannels,
  refreshLocalAgents,
  refreshModels,
  refreshNudges,
  refreshProfile,
  refreshSessions,
  refreshSummaries,
  refreshTeams,
  refreshTier,
  refreshUI,
  resync,
  scheduleSummaries,
  setLang,
  setPromptSuggestions,
  stopAgent,
} from "./store/sync";

export { connectEvents, disconnectEvents } from "./store/sse";

/** A topic composer's key for its draft and 回复 (the main one's is the session). */
export { topicKey } from "./lib/topics";
