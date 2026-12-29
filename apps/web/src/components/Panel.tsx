import "../styles/panel-tabs.css";
import { baseName, initialTabs, makeTab, sshTabs, type SessionTabState, type WorkbenchTab } from "../lib/panelTabs";
import { FileGlyph, FileName } from "../lib/fileicons";
import { useSSH } from "../lib/ssh";
import { BoardProgress, DeliveryAnswer, DeliveryDiff, DeliveryHistory, DeliverySummary, ReviewDelivery } from "./Delivery";
import { deliveryChains, elapsedRun } from "../lib/delivery";
import { WorkTasks } from "./Working";
import { Suspense, useCallback, useEffect, useEffectEvent, useLayoutEffect, useMemo, useState, useRef, type ReactNode, type PointerEvent as ReactPointerEvent } from "react";
import { lazyRetry } from "../lib/chunks";
import { Activity, Archive, Check, ChevronLeft, ChevronRight, CircleMinus, CircleX, CornerDownRight, Folder, ListOrdered, Network, Pause, Play, Plus, Puzzle, Settings2, Shuffle, Square, UserPlus, UserRound, Users, X } from "lucide-react";
import { PanelLabel } from "./PanelLabel";
import { ModeIcon } from "./conversation/composerParts";
import { eligibleMembers } from "../lib/channelMembers";
import { API, teamOf, type AgentView, type BoardView, type ChannelView } from "../api";
import { t } from "../i18n";
import { activeModel, detailLabel, effortLabel, hhmm, modeLabel, modelLabel, pillTone, statusLabel, until } from "../format";
import { project, type SubRun } from "../projection";
import { AgentWorkLink } from "./AgentSessions";
import { imRow } from "../lib/imSessions";
import { agentOfSession, docsEmbeddable, openSession, openSubRun, type PanelTab, refreshChannel, sessionAgent, setState, stopAgent, toast, toastError, useStore } from "../store";
import { scheduleCount, useSchedule } from "./scheduleUtil";
import { Avatar } from "./Avatar";
import { Popover, useMenu } from "./Popover";
import { ProviderMark } from "./ProviderMark";
import { shortPath, SubFeed } from "./Conversation";
import { PanelView, SlotIcon, useSlot } from "./UISlots";
import { confirmDialog } from "./Confirm";
import { PanelIcon } from "./PanelIcon";
import { PanelNewTab } from "./PanelNewTab";
import { TerminalActions } from "./TerminalActions";

// tabs that are not the first one seen, loaded when opened (with what
// they pull in: settings pages, the library, code review, file viewer)
const RemoteWorkspace = lazyRetry(() => import("./RemoteWorkspace"));
const RemoteChanges = lazyRetry(() => import("./RemoteChanges"));
const FilesTab = lazyRetry(() => import("./Files").then((m) => ({ default: m.FilesTab })));
const CodeTab = lazyRetry(() => import("./Code").then((m) => ({ default: m.CodeTab })));
const TerminalTab = lazyRetry(() => import("./TerminalTab").then((m) => ({ default: m.TerminalTab })));
const LibraryTab = lazyRetry(() => import("./Library").then((m) => ({ default: m.LibraryTab })));
const DocsTab = lazyRetry(() => import("./settings/AgentDocs").then((m) => ({ default: m.DocsTab })));
const PreviewTab = lazyRetry(() => import("./PreviewTab").then((m) => ({ default: m.PreviewTab })));
const ScheduleTab = lazyRetry(() => import("./Schedule").then((m) => ({ default: m.ScheduleTab })));
const AgentTab = lazyRetry(() => import("./PanelAgentTab").then((m) => ({ default: m.AgentTab })));
const TaskBoard = lazyRetry(() => import("./TaskBoard").then((m) => ({ default: m.TaskBoard })));

/** /tmp/uiaudit/root/workspaces/kai → /tmp/…/workspaces/kai: the start and
 *  the end, which say where it is and what it is */
function midPath(p: string) {
  const parts = p.split("/");
  if (p.length <= 34 || parts.length <= 4) return p;
  return [parts[0], parts[1], "…", ...parts.slice(-2)].join("/");
}

const SESSION_TABS_MAX = 80;
const sessionTabsCache = new Map<string, SessionTabState>();

function saveSessionTabs(key: string, st: SessionTabState) {
  if (!sessionTabsCache.has(key) && sessionTabsCache.size >= SESSION_TABS_MAX) {
    const oldest = sessionTabsCache.keys().next().value;
    if (oldest !== undefined) sessionTabsCache.delete(oldest);
  }
  sessionTabsCache.set(key, st);
}

function sanitizeKind(k: PanelTab, plainChat: boolean, localAgent: boolean, desktopTier: boolean, docsOn: boolean): PanelTab {
  if (
    (!desktopTier && (k === "files" || k === "terminal")) ||
    (plainChat && (k === "files" || k === "code" || k === "terminal" || k === "library" || k === "schedule" || k === "docs")) ||
    (localAgent && k === "schedule") ||
    (k === "docs" && !docsOn)
  ) {
    return "agent";
  }
  return k;
}

export function Panel() {
  const current = useStore((s) => s.current);
  const tab = useStore((s) => s.panelTab);
  const localFile = useStore((s) => s.fileOpen);
  const previewOpen = useStore((s) => s.previewOpen);
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const channels = useStore((s) => s.channels);
  const agent = useMemo(() => agentOfSession(current, { agents, sessions, channels }), [current, agents, sessions, channels]);
  const channel = current ? channels[current] : undefined;
  const pluginTabs = useSlot("sidebar-right.tab");
  const subView = useStore((s) => s.subView);
  const sched = useSchedule(agent);
  const docsOn = useStore((s) => !!s.agentDocs) && docsEmbeddable();
  const desktopTier = useStore((s) => s.tier === "desktop");
  const nSched = scheduleCount(sched);
  const tabsRef = useRef<HTMLDivElement>(null);

  const sessionKey = current ?? agent?.session ?? "";
  const remote = useSSH(sessionKey);
  const scope = remote ? "ssh:" + JSON.stringify([sessionKey, remote.id]) : "local:" + sessionKey;
  const fileOpen = remote ? null : localFile;
  const chat = agent?.kind === "chat" && !agent?.localAgent;
  const hasLocal = !!agent?.localAgent;
  const view: PanelTab = sanitizeKind(tab, !!chat, hasLocal, desktopTier, docsOn);

  const [tabState, setTabState] = useState<SessionTabState>(() =>
    sessionTabsCache.get(scope) ?? initialTabs(view, fileOpen, !!remote),
  );

  // Do not mount the previous workspace's active view (especially a local
  // terminal) against a new session or a changed SSH binding, even briefly.
  const [loadedScope, setLoadedScope] = useState(scope);
  const switching = loadedScope !== scope;
  const restoreTabs = useEffectEvent(() => {
    const cached = sessionTabsCache.get(scope);
    const fallback = remote ? "files" : view === "terminal" && loadedScope.startsWith("ssh:") ? "agent" : view;
    const next = cached ?? initialTabs(fallback, fileOpen, !!remote);
    const act = next.tabs.find((x) => x.id === next.activeId) ?? next.tabs[0];
    setTabState(next);
    setLoadedScope(scope);
    if (act.kind !== tab || (act.kind === "files" && (act.file ?? null) !== localFile)) {
      setState({ panelTab: act.kind, ...(act.kind === "files" ? { fileOpen: act.file ?? null } : {}) });
    }
  });
  useLayoutEffect(() => {
    if (switching) restoreTabs();
  }, [scope, switching]);

  const tabStateRef = useRef(tabState);
  tabStateRef.current = tabState;

  const commitTabs = useCallback(
    (updater: (prev: SessionTabState) => SessionTabState) => {
      setTabState((prev) => {
        const next = updater(prev);
        tabStateRef.current = next;
        saveSessionTabs(scope, next);
        return next;
      });
    },
    [scope],
  );

  // Sync external store changes (chat links, file clicks, previews, TodoBar, shortcuts) into the tab bar
  // (previewN: the same preview opened again still selects its tab)
  const previewN = previewOpen?.n;
  const previewTitle = previewOpen?.session === sessionKey ? previewOpen.item.title : undefined;
  useEffect(() => {
    if (!agent || switching) return;
    commitTabs((prev) => {
      const targetFile = view === "files" && fileOpen ? fileOpen : undefined;
      const targetTitle = view === "preview" ? previewTitle : undefined;
      const cur = prev.tabs.find((x) => x.id === prev.activeId);
      if (cur && cur.kind === view && (view !== "files" || !targetFile || !cur.file || cur.file === targetFile)) {
        if (targetTitle && cur.title !== targetTitle) {
          return { ...prev, tabs: prev.tabs.map((x) => (x.id === cur.id ? { ...x, title: targetTitle } : x)) };
        }
        return prev;
      }
      const match = prev.tabs.find((x) => (view === "files" && targetFile ? x.kind === "files" && x.file === targetFile : x.kind === view && (view !== "files" || !x.file)));
      if (match) {
        // Drop an active empty "new" tab if we're jumping straight to an existing tab
        const dropNew = cur?.kind === "new" && prev.tabs.length > 1;
        const tabs = (dropNew ? prev.tabs.filter((x) => x.id !== cur.id) : prev.tabs).map((x) =>
          x.id === match.id && targetTitle ? { ...x, title: targetTitle } : x,
        );
        return { tabs, activeId: match.id };
      }
      const created = makeTab(view, { file: targetFile, title: targetTitle });
      if (cur?.kind === "new") {
        return { tabs: prev.tabs.map((x) => (x.id === cur.id ? created : x)), activeId: created.id };
      }
      return { tabs: [...prev.tabs, created], activeId: created.id };
    });
  }, [view, fileOpen, previewN, previewTitle, agent, commitTabs, switching]);

  // Filter out any tabs that became unavailable (e.g. plugin unloaded or chat mode)
  const validTabs = useMemo(() => {
    const pluginKeys = new Set(pluginTabs.map((c) => "ui:" + c.key));
    return tabState.tabs.filter((item) => {
      if (item.kind.startsWith("ui:")) return pluginKeys.has(item.kind);
      return sanitizeKind(item.kind, !!chat, hasLocal, desktopTier, docsOn) === item.kind;
    });
  }, [tabState.tabs, pluginTabs, chat, hasLocal, desktopTier, docsOn]);

  const listOpen = useStore((s) => s.listOpen);
  const activeTab = validTabs.find((x) => x.id === tabState.activeId) ?? validTabs[0] ?? { id: "new:0", kind: "new" as PanelTab };
  const activeView: PanelTab = activeTab.kind;
  const sshWorkspace = !!remote && (activeView === "files" || activeView === "terminal");
  const pw = usePanelWidth(sshWorkspace ? "ssh" : widthKey(activeView), listOpen);
  const terminalMenu = useMenu();
  const { setOpen: setTerminalMenuOpen } = terminalMenu;
  useEffect(() => () => setTerminalMenuOpen(false), [scope, activeTab.id, setTerminalMenuOpen]);

  // Keep active tab scrolled into view
  useEffect(() => {
    const el = tabsRef.current?.querySelector<HTMLElement>(`[data-tid="${CSS.escape(activeTab.id)}"]`);
    el?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [activeTab.id, agent?.id]);

  const activateTab = useCallback(
    (item: WorkbenchTab) => {
      commitTabs((prev) => ({ ...prev, activeId: item.id }));
      setState({
        panelTab: item.kind,
        ...(item.kind === "files" ? { fileOpen: item.file ?? null } : {}),
      });
    },
    [commitTabs],
  );

  const openFromNewTab = useCallback(
    (kind: Exclude<PanelTab, "new">, opts?: { file?: string }) => {
      const targetFile = kind === "files" ? opts?.file : undefined;
      commitTabs((prev) => {
        const cur = prev.tabs.find((x) => x.id === prev.activeId);
        const match = prev.tabs.find((x) => (kind === "files" && targetFile ? x.kind === "files" && x.file === targetFile : x.kind === kind && (kind !== "files" || !x.file)));
        if (match) {
          const tabs = cur?.kind === "new" && prev.tabs.length > 1 ? prev.tabs.filter((x) => x.id !== cur.id) : prev.tabs;
          return { tabs, activeId: match.id };
        }
        const created = makeTab(kind, { file: targetFile });
        if (cur?.kind === "new") {
          return { tabs: prev.tabs.map((x) => (x.id === cur.id ? created : x)), activeId: created.id };
        }
        return { tabs: [...prev.tabs, created], activeId: created.id };
      });
      setState({
        panelTab: kind,
        ...(kind === "files" ? { fileOpen: targetFile ?? null } : {}),
      });
    },
    [commitTabs],
  );

  const addNewTab = useCallback(() => {
    commitTabs((prev) => {
      const existingNew = prev.tabs.find((x) => x.kind === "new");
      if (existingNew) return { ...prev, activeId: existingNew.id };
      const created = makeTab("new");
      return { tabs: [...prev.tabs, created], activeId: created.id };
    });
    setState({ panelTab: "new" });
  }, [commitTabs]);

  const closeTab = useCallback(
    (id: string) => {
      const prev = tabStateRef.current;
      const idx = prev.tabs.findIndex((x) => x.id === id);
      if (idx < 0) return;
      const rest = prev.tabs.filter((x) => x.id !== id);
      if (rest.length === 0) {
        const fresh = makeTab("new");
        commitTabs(() => ({ tabs: [fresh], activeId: fresh.id }));
        setState({ panelTab: "new" });
        return;
      }
      const nextActive = prev.activeId !== id ? (rest.find((x) => x.id === prev.activeId) ?? rest[0]) : rest[Math.min(idx, rest.length - 1)];
      commitTabs(() => ({ tabs: rest, activeId: nextActive.id }));
      if (prev.activeId === id) {
        setState({
          panelTab: nextActive.kind,
          ...(nextActive.kind === "files" ? { fileOpen: nextActive.file ?? null } : {}),
        });
      }
    },
    [commitTabs],
  );

  if (!agent || switching) return null;

  const pluginTab = activeView.startsWith("ui:") ? pluginTabs.find((c) => "ui:" + c.key === activeView) : undefined;
  const tabMeta = (item: WorkbenchTab): { icon: ReactNode; label: string; title: string } => {
    switch (item.kind) {
      case "new":
        return { icon: <PanelIcon tool="new" />, label: t("panel.newTab"), title: t("panel.newTab") };
      case "agent": {
        const full = agent.kind === "chat" ? t("chat.settingsTab") : t("panel.agentOf", { name: agent.name || t("panel.agent") });
        return {
          icon: agent.kind === "chat" ? <PanelIcon tool="agent" /> : <Avatar agent={agent} size={15} />,
          label: agent.kind === "chat" ? t("chat.settingsTab") : agent.name || t("panel.agent"),
          title: full,
        };
      }
      case "task":
        return { icon: <PanelIcon tool="task" />, label: t("panel.task"), title: t("panel.task") };
      case "schedule":
        return { icon: <PanelIcon tool="schedule" />, label: t("sched.tab"), title: t("sched.tab") };
      case "files":
        return {
          icon: item.file ? <FileGlyph path={item.file} /> : <PanelIcon tool="files" />,
          label: item.file ? baseName(item.file) : t(remote ? "run.files" : "panel.files"),
          title: item.file || t(remote ? "run.files" : "panel.files"),
        };
      case "code":
        return { icon: <PanelIcon tool="code" />, label: t("panel.code"), title: t("panel.code") };
      case "terminal":
        return { icon: <PanelIcon tool="terminal" />, label: t("panel.terminal"), title: t("panel.terminal") };
      case "preview":
        return { icon: <PanelIcon tool="preview" />, label: item.title || t("panel.preview"), title: item.title || t("panel.preview") };
      case "library":
        return { icon: <PanelIcon tool="library" />, label: t("lib.title"), title: t("lib.title") };
      case "docs":
        return { icon: <PanelIcon tool="docs" />, label: t("adx.tab"), title: t("adx.tab") };
      default: {
        const pc = pluginTabs.find((c) => "ui:" + c.key === item.kind);
        const lbl = pc?.title || item.kind.slice(3);
        return { icon: pc?.icon ? <SlotIcon name={pc.icon} size={16} /> : <Puzzle size={16} />, label: lbl, title: lbl };
      }
    }
  };

  return (
    <aside
      className={
        "panel" +
        (activeView === "preview" || activeView === "docs"
          ? " wide"
          : activeView === "files" || activeView === "code" || activeView === "terminal"
            ? " files-wide"
            : activeView === "new"
              ? " new-wide"
              : "")
      }
      data-ssh={!!remote || undefined}
      style={{ width: pw.width }}
      data-resizing={pw.dragging || undefined}
    >
      {/* drag the edge to widen or narrow the panel; each tab group keeps its width */}
      <div
        className="presize"
        role="separator"
        tabIndex={0}
        aria-orientation="vertical"
        aria-label={t("panel.resize")}
        aria-valuemin={MIN_W}
        aria-valuemax={pw.max}
        aria-valuenow={pw.width}
        title={t("panel.resizeTip")}
        onPointerDown={pw.start}
        onDoubleClick={pw.reset}
        onKeyDown={(e) => {
          const step = e.shiftKey ? 64 : 24;
          if (e.key === "ArrowLeft") {
            e.preventDefault();
            pw.step(step);
          } else if (e.key === "ArrowRight") {
            e.preventDefault();
            pw.step(-step);
          } else if (e.key === "Home") {
            e.preventDefault();
            pw.reset();
          }
        }}
      />
      <div className="ptabs">
        <div className="ptabsc" role="tablist" ref={tabsRef}>
          {validTabs.map((item) => {
            const m = tabMeta(item);
            const active = item.id === activeTab.id;
            const terminal = active && !remote && item.kind === "terminal";
            const closable = !(validTabs.length === 1 && item.kind === "new") && !(remote && sshTabs.includes(item.kind));
            return (
              <div
                key={item.id}
                data-tid={item.id}
                data-tab={item.kind}
                className={"wtab" + (active ? " on" : "")}
                onMouseDown={(e) => {
                  if (e.button === 1 && closable) {
                    e.preventDefault();
                    closeTab(item.id);
                  }
                }}
              >
                <button
                  type="button"
                  role="tab"
                  className="wtab-main"
                  aria-selected={active}
                  ref={terminal ? terminalMenu.ref : undefined}
                  aria-haspopup={terminal ? "menu" : undefined}
                  aria-expanded={terminal ? terminalMenu.open : undefined}
                  title={terminal ? t("term.actions") : m.title}
                  onClick={terminal ? terminalMenu.toggle : () => activateTab(item)}
                  onContextMenu={terminal ? (e) => {
                    e.preventDefault();
                    setTerminalMenuOpen(true);
                  } : undefined}
                >
                  <span className="wtab-ic" aria-hidden>
                    {m.icon}
                  </span>
                  {item.file ? <FileName className="wtab-lbl" name={m.label} /> : <span className="wtab-lbl">{m.label}</span>}
                  {item.kind === "schedule" && nSched > 0 && <span className="wtab-cnt">{nSched > 9 ? "9+" : nSched}</span>}
                </button>
                {closable && (
                  <button
                    type="button"
                    className="wtab-x"
                    aria-label={t("panel.closeTab")}
                    title={t("panel.closeTab")}
                    onClick={() => closeTab(item.id)}
                  >
                    <X size={13} />
                  </button>
                )}
              </div>
            );
          })}
        </div>
        <button type="button" className="ix wtab-add" aria-label={t("panel.addTab")} title={t("panel.addTab")} onClick={addNewTab}>
          <Plus size={18} />
        </button>
      </div>
      {remote && (
        <Suspense fallback={sshWorkspace ? <span className="spin" /> : null}>
          <RemoteWorkspace
            key={scope}
            remote={remote}
            session={sessionKey}
            visible={sshWorkspace}
            full={activeView === "terminal"}
            setFull={(full) => openFromNewTab(full ? "terminal" : "files")}
          />
        </Suspense>
      )}
      {!sshWorkspace && <div className={remote && activeView === "code" ? "pbody ssh-code" : "pbody"}>
        {activeView === "new" && (
          <PanelNewTab
            key={"new:" + sessionKey + ":" + activeTab.id}
            agent={agent}
            session={sessionKey}
            chat={chat}
            ssh={!!remote}
            desktopTier={desktopTier}
            docsOn={docsOn}
            nSched={nSched}
            pluginTabs={pluginTabs}
            onOpenTab={openFromNewTab}
          />
        )}
        {subView && activeView === "task" ? (
          <SubRunView key={subView} session={subView} parentSession={current ?? agent.session} />
        ) : (
          <>
            {/* siblings: keys must differ (in a channel current is the channel id) */}
            {activeView === "task" && (channel ? <ChannelTask key={"ch:" + channel.id} channel={channel} /> : <TaskTab agent={agent} workspace={remote?.dir ?? agent.workspace} />)}
            {activeView === "task" && agent.kind === "chat" && <SubRuns session={current ?? agent.session} board={null} />}
            {activeView === "task" && agent.kind !== "chat" && (
              <Suspense fallback={null}>
                <TaskBoard key={"board:" + (current ?? agent.session)} session={current ?? agent.session}>
                  {(board) => <><BoardProgress board={board} /><SubRuns session={current ?? agent.session} board={board} /></>}
                </TaskBoard>
              </Suspense>
            )}
          </>
        )}
        <Suspense fallback={null}>
          {!remote && activeView === "files" && (
            <FilesTab
              agent={agent}
              standaloneFile={activeTab.file}
              onRevealTree={activeTab.file ? () => openFromNewTab("files") : undefined}
            />
          )}
          {activeView === "code" && remote && <RemoteChanges key={scope + ":" + (remote.revision ?? 0)} remote={remote} session={sessionKey} />}
          {activeView === "code" && !remote && <CodeTab key={"code:" + agent.id} agent={agent} session={channel ? agent.session : current ?? agent.session} />}
          {!remote && activeView === "terminal" && (
            <TerminalTab key={"term:" + agent.id} agent={agent} renderToolbar={(controls) => (
              <Popover anchor={terminalMenu.anchor} open={terminalMenu.open} onClose={terminalMenu.close} width={234}>
                <div className="mlbl" title={controls.cwd}>
                  {controls.label}
                  {controls.cwd && <span className="term-location mono">{baseName(controls.cwd)}</span>}
                </div>
                <TerminalActions controls={controls} onClose={terminalMenu.close} />
              </Popover>
            )} />
          )}
          {activeView === "library" && <LibraryTab />}
          {activeView === "docs" && <DocsTab />}
          {activeView === "preview" && <PreviewTab key={"prv:" + (current ?? agent.session)} session={current ?? agent.session} />}
          {activeView === "schedule" && <ScheduleTab key={"sched:" + agent.id} agent={agent} data={sched} />}
          {activeView === "agent" && <AgentTab ssh={!!remote} key={"agent:" + agent.id} agent={agent} sessionId={current ?? agent.session} />}
        </Suspense>
        {pluginTab && (
          <div className="uitab">
            <div className="uitabh">
              <span className="small muted">{t("ui.from", { owner: pluginTab.owner })}</span>
            </div>
            <PanelView key={pluginTab.key + (current ?? "")} c={pluginTab} session={current ?? agent.session} />
          </div>
        )}
      </div>}
    </aside>
  );
}

function ChannelTask({ channel }: { channel: ChannelView }) {
  const agents = useStore((s) => s.agents);
  const models = useStore((s) => s.models);
  const owner = agents[channel.owner];
  const re = useMenu();
  const addM = useMenu();
  const [busy, setBusy] = useState(false);
  const archived = channel.state === "archived";
  const run = async (fn: () => Promise<unknown>, ok?: string) => {
    setBusy(true);
    try {
      await fn();
      if (ok) toast(ok);
      await refreshChannel(channel.id);
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  const others = eligibleMembers(agents, teamOf(channel)).filter((a) => !channel.members.includes(a.id));
  const m = owner ? activeModel(models, owner) : null;
  const chQueue = (a: AgentView) => a.queue.filter((q) => q.session === channel.id);
  // Stop only means something while a member is working or has queued work here.
  const working = channel.members.some((id) => {
    const a = agents[id];
    return !!a && (a.status === "running" || a.status === "waiting" || chQueue(a).length > 0);
  });

  return (
    <>
      <div className="psec"><PanelLabel icon={UserRound}>{t("ch.ownerSec")}</PanelLabel></div>
      <div className={"ownerban" + (channel.state === "paused" ? " paused" : "") + (archived ? " arch" : "")}>
        <div className="oh">
          <Avatar agent={owner} size={34} status />
          <div className="g">
            <span className="small">{t("ch.owner")}</span>
            <b>{owner?.name ?? channel.owner}</b>
          </div>
          <span className={"pill " + (archived ? "" : channel.state === "paused" ? "" : owner ? pillTone(owner.status) : "")}>
            {archived ? t("ch.archived") : channel.state === "paused" ? t("ch.paused") : owner ? statusLabel(owner.status) : "—"}
          </span>
        </div>
        {owner?.detail && <div className="small od">{detailLabel(owner.detail)}</div>}
        {m && (
          <div className="small od">
            <ProviderMark provider={m.provider} model={m.model} size={12} /> {modelLabel(models, m)}
          </div>
        )}
        <div className="acts">
          {channel.state === "paused" ? (
            <button className="btn" type="button" disabled={busy || archived} onClick={() => run(() => API.channelAction(channel.id, "resume"), t("ch.resumedToast"))}>
              <Play size={15} />
              {t("panel.resume")}
            </button>
          ) : (
            <button className="btn" type="button" disabled={busy || archived || !working} onClick={() => run(() => API.channelAction(channel.id, "stop"), t("ch.stoppedToast"))}>
              <Square size={14} />
              {t("panel.stop")}
            </button>
          )}
          <button className="btn" type="button" ref={re.ref} disabled={busy || archived || channel.members.length < 2} onClick={re.toggle} aria-haspopup="menu">
            <Shuffle size={15} />
            {t("ch.reassign")}
          </button>
          <button
            className="btn ghost"
            type="button"
            disabled={busy || archived}
            onClick={async () => (await confirmDialog({ text: t("ch.archiveConfirm", { name: channel.title || channel.id }), danger: false })) && run(() => API.channelAction(channel.id, "archive"), t("ch.archivedToast"))}
          >
            <Archive size={15} />
            {t("ch.archive")}
          </button>
        </div>
      </div>

      <div className="psec"><PanelLabel icon={Users}>{t("ch.members", { n: channel.members.length })}</PanelLabel></div>
      {channel.members.map((id) => {
        const a = agents[id];
        const q = a ? chQueue(a) : [];
        return (
          <div className="qi mem" key={id}>
            <Avatar agent={a} size={24} status />
            <span className="g">
              <b>{a?.name ?? id}</b>
              <span className="small pn-blk">
                {id === channel.owner ? t("ch.owner") + " · " : ""}
                {a ? statusLabel(a.status) : "—"}
                {a ? ` · ${t("ch.queueLen", { n: q.length })}` : ""}
              </span>
              {q.map((x) => (
                <span key={x.id} className="qt small" style={{ display: "block" }}>
                  {x.text}
                </span>
              ))}
            </span>
          </div>
        );
      })}
      {!archived && (
        <button className="btn ghost addm pn-mt6" type="button" ref={addM.ref} onClick={addM.toggle} disabled={others.length === 0} title={others.length === 0 ? t("ch.noOthers") : undefined}>
          <UserPlus size={16} />
          {t("ch.addMember")}
        </button>
      )}
      {!archived && others.length === 0 && (
        <p className="small muted pn-note0">
          {t("ch.noOthers")}
        </p>
      )}

      <div className="psec"><PanelLabel icon={Settings2}>{t("ch.settings")}</PanelLabel></div>
      <div className="tglist">
        <div className="tgrow">
          <span className="g">
            <b>{t("ch.handoverConfirm")}</b>
            <span>{t("ch.handoverConfirmDesc")}</span>
          </span>
          <button
            className="tg"
            type="button"
            role="switch"
            aria-checked={channel.settings?.handoverConfirm ?? false}
            aria-label={t("ch.handoverConfirm")}
            disabled={busy || archived}
            onClick={() => run(() => API.patchChannel(channel.id, { handoverConfirm: !channel.settings?.handoverConfirm }))}
          />
        </div>
      </div>

      <Popover anchor={re.anchor} open={re.open} onClose={re.close} width={280}>
        <div className="mlbl">{t("ch.reassignTo")}</div>
        {channel.members
          .filter((id) => id !== channel.owner)
          .map((id) => {
            const a = agents[id];
            return (
              <button
                key={id}
                className="mi"
                type="button"
                onClick={() => {
                  re.close();
                  void run(() => API.reassign(channel.id, id), t("ch.reassignedToast", { name: a?.name ?? id }));
                }}
              >
                <Avatar agent={a} size={22} status />
                <span className="g">
                  {a?.name ?? id}
                  <span>
                    {a ? statusLabel(a.status) : ""} · {t("ch.queueLen", { n: a?.queue.length ?? 0 })}
                  </span>
                </span>
              </button>
            );
          })}
        <hr />
        <p className="small pn-mnote">
          {t("ch.reassignNote")}
        </p>
      </Popover>
      <Popover anchor={addM.anchor} open={addM.open} onClose={addM.close} width={260}>
        {others.map((a) => (
          <button
            key={a.id}
            className="mi"
            type="button"
            onClick={() => {
              addM.close();
              void run(() => API.addMember(channel.id, a.id), t("ch.memberAdded", { name: a.name }));
            }}
          >
            <Avatar agent={a} size={22} />
            <span className="g">
              {a.name}
              <span>{a.role || a.id}</span>
            </span>
          </button>
        ))}
      </Popover>
    </>
  );
}

/** The sub-agents this conversation started: what each was asked, how it
 *  went; click one to see its whole run. */
function SubRuns({ session, board }: { session: string; board: BoardView | null }) {
  const events = useStore((s) => s.events[session]);
  const runs = useMemo(() => project(events ?? []).subruns, [events]);
  const agents = useStore((s) => s.agents);
  const chains = useMemo(() => deliveryChains(runs).reverse(), [runs]);
  if (runs.length === 0) return null;
  const receipts = runs.flatMap((r) => r.receipt ? [r.receipt] : []);
  const total = receipts.reduce((s, r) => s + r.usd, 0);
  const partial = receipts.length !== runs.length || receipts.some((r) => r.unpriced > 0);
  return (
    <>
      <div className="psec"><PanelLabel icon={Network}>{t("sub.title", { n: chains.length })}</PanelLabel></div>
      {!!receipts.length && <p className="small muted">{t("sub.spend", { cost: "$" + total.toFixed(5) })}{partial && " · " + t("sub.partial")}</p>}
      <div className="subruns">
        {chains.map((versions) => {
          const r = versions[versions.length - 1];
          return (
            <button key={r.session} className="subrun" type="button" onClick={() => openSubRun(r.session)}>
              <span className="srst">{runIcon(r)}</span>
              <span className="g">
                <span className="srtask">{r.task || t("sub.noTask")}</span>
                <span className="small muted">
                  {versions.length > 1 && t("sub.version", { n: versions.length }) + " · "}
                  {agents[r.child]?.name ?? r.child} · {runState(r)} · {hhmm(r.started)}
                  {r.provider && r.provider !== "local" ? " · " + r.provider : ""}
                </span>
                <DeliverySummary run={r} board={board} />
              </span>
              <ChevronRight size={14} className="muted" />
            </button>
          );
        })}
      </div>
    </>
  );
}

const runIcon = (r: SubRun) =>
  !r.finished ? <span className="spin sm" /> : r.stop === "completed" ? <Check size={15} className="okc" /> : r.stop === "cancelled" ? <CircleMinus size={15} className="muted" /> : <CircleX size={15} className="errc" />;
const runState = (r: SubRun) => t(!r.finished ? "sub.running" : r.stop === "completed" ? "sub.done" : r.stop === "cancelled" ? "sub.cancelled" : "sub.failed");

/** One sub-agent run, in the panel: what it was asked and everything it did. */
function SubRunView({ session, parentSession }: { session: string; parentSession: string }) {
  const parentEvents = useStore((s) => s.events[parentSession]);
  const chain = useMemo(() => deliveryChains(project(parentEvents ?? []).subruns).find((group) => group.some((r) => r.session === session)) ?? [], [parentEvents, session]);
  const run = chain.find((r) => r.session === session);
  const agents = useStore((s) => s.agents);
  const parent = sessionAgent(parentSession);
  return (
    <div className="subview">
      <div className="subhead">
        <button className="ix" type="button" aria-label={t("ap.back")} onClick={() => setState({ subView: null })}>
          <ChevronLeft size={15} />
        </button>
        <span className="g">
          <b>{t(run?.revision ? "sub.delivery" : "sub.run")}</b>
          {run && (
            <span className="small muted">
              {run.taskId && "#" + run.taskId + " · "}{runState(run)} · {hhmm(run.started)} {elapsedRun(run)}
            </span>
          )}
        </span>
        {run && <span className="srst">{runIcon(run)}</span>}
      </div>
      {run && <DeliveryHistory run={run} chain={chain} />}
      {run?.revision && <DeliveryAnswer run={run} />}
      {run?.receipt && <div className="small muted" style={{ overflowWrap: "anywhere" }}>
        <b>{agents[run.child]?.name ?? run.child}</b> · {t("sub.calls", { calls: run.receipt.calls, tools: run.receipt.toolCalls })}
        <div>{run.receipt.estimated && "≈ "}{run.receipt.tokens} tokens · {run.receipt.unpriced ? t("sub.partial") : "$" + run.receipt.usd.toFixed(5)}</div>
        {run.receipt.worktree && <div>{t("sub.worktree")} · <code>{run.receipt.worktree}</code> · <code>{run.receipt.branch}</code></div>}
      </div>}
      {run?.receipt?.worktree && run.parent && <DeliveryDiff agent={run.parent} worktree={run.receipt.worktree} />}
      {run?.diagnostic && run.stop !== "completed" && <p className="small errt">{run.diagnostic}</p>}
      {run && <ReviewDelivery run={run} parent={parentSession} latest={chain[chain.length - 1]} />}
      {run?.revision && (run.revision.previous || run.receipt?.answerSeq) ? (
        <details className="delivery-trace">
          <summary>{t("sub.viewRun")}</summary>
          <SubFeed sessionId={session} child={run.child} parent={parent} />
        </details>
      ) : <SubFeed sessionId={session} child={run?.child ?? ""} parent={parent} />}
    </div>
  );
}

function TaskTab({ agent, workspace }: { agent: AgentView; workspace: string }) {
  const models = useStore((s) => s.models);
  const sessions = useStore((s) => s.sessions);
  const summaries = useStore((s) => s.summaries);
  const m = activeModel(models, agent);
  const chat = agent.kind === "chat";
  const act = async (a: "stop" | "pause" | "resume") => {
    if (a === "stop") return stopAgent(agent);
    try {
      await API.action(agent.id, a);
    } catch (e) {
      toastError(e);
    }
  };
  const cancel = async (id: string) => {
    try {
      await API.cancelInput(agent.id, id);
    } catch (e) {
      toastError(e);
    }
  };
  return (
    <>
      <div className="psec"><PanelLabel icon={Activity}>{t("panel.overview")}</PanelLabel></div>
      <AgentWorkLink agent={agent} />
      <div className="taskcard">
        <dl className="kv">
          <dt>{t("panel.status")}</dt>
          <dd>
            {/* waiting for an approval: one pill that says so, not 等你处理 + 等你批准 */}
            <span className={"pill " + pillTone(agent.status)}>{agent.status === "waiting" && agent.detail ? detailLabel(agent.detail) : statusLabel(agent.status)}</span>
            {agent.detail && agent.status !== "waiting" && <span className="small">{detailLabel(agent.detail)}</span>}
          </dd>
          <dt>{t("panel.model")}</dt>
          <dd>
            {m ? (
              <>
                <ProviderMark provider={m.provider} model={m.model} />
                <span className="ml">
                  {modelLabel(models, m)}
                  {m.effort ? ` · ${effortLabel(m.effort)}` : ""}
                </span>
              </>
            ) : (
              "—"
            )}
          </dd>
          {agent.kind !== "chat" && (
            <>
              <dt>{t("panel.mode")}</dt>
              <dd>
                <ModeIcon mode={agent.effectiveMode} size={15} />{modeLabel(agent.effectiveMode)}
                {agent.effectiveMode === "host" && agent.modeUntil && <span className="small">{t("chat.modeUntil", { time: until(agent.modeUntil) }).replace(/^，/, "")}</span>}
              </dd>
              <dt>{t("panel.dir")}</dt>
              <dd className="mono ddpath" title={workspace}>
                <Folder size={15} /><span>{midPath(shortPath(workspace))}</span>
              </dd>
            </>
          )}
        </dl>
        {/* only what applies now: Stop while it works; pause when work waits
            in the queue (resume while paused) */}
        {(() => {
          const busy = agent.status === "running" || agent.status === "waiting";
          const pause = !chat && (agent.paused || agent.queue.length > 0 || busy);
          if (!busy && !pause) return null;
          return (
            <div className="acts">
              {busy && (
                <button className="btn" type="button" onClick={() => act("stop")}>
                  <Square size={14} />
                  {t("panel.stop")}
                </button>
              )}
              {pause &&
                (agent.paused ? (
                  <button className="btn" type="button" onClick={() => act("resume")}>
                    <Play size={15} />
                    {t("panel.resume")}
                  </button>
                ) : (
                  <button className="btn" type="button" onClick={() => act("pause")}>
                    <Pause size={15} />
                    {t("panel.pause")}
                  </button>
                ))}
            </div>
          );
        })()}
      </div>
      {(!chat || agent.queue.length > 0) && (
        <div className="psec"><PanelLabel icon={ListOrdered}>{chat ? t("chat.queue", { n: agent.queue.length }) : t("panel.queue", { name: agent.name, n: agent.queue.length })}</PanelLabel></div>
      )}
      {chat && agent.queue.length === 0 ? null : agent.queue.length === 0 ? (
        <p className="small pn-m0">
          {t("panel.queueEmpty")}
        </p>
      ) : (
        agent.queue.map((q, i) => (
          <div className="qi" key={q.id}>
            <span className="n">{i + 1}</span>
            <span className="g">
              {sessions[q.session]?.kind === "im" ? (
                <button type="button" className="linkbtn qt" onClick={() => openSession(q.session)}>
                  {imRow(sessions[q.session], summaries[q.session], agent).label} · {t("im.openSource")}
                </button>
              ) : <span className="qt">{q.text}</span>}
              <span className="small pn-blk">
                {i === 0 ? t("panel.queueNext") : ""}
                {q.model ? `${i === 0 ? " · " : ""}${modelLabel(models, q.model)}` : ""}
              </span>
            </span>
            {(!agent.statusSession || agent.statusSession === q.session) && sessions[q.session]?.kind !== "im" && !q.acceptanceCriteria?.length && !q.deliverables?.length && (agent.status === "running" || agent.status === "waiting") && (
              <button
                className="ix"
                type="button"
                aria-label={t("steer.now")}
                title={t("steer.nowTitle")}
                onClick={() =>
                  void API.steer(agent.id, q.id).then(
                    () => toast(t("steer.sent", { name: agent.name })),
                    (e) => toastError(e),
                  )
                }
              >
                <CornerDownRight size={16} />
              </button>
            )}
            <button className="ix" type="button" aria-label={t("panel.queueCancel")} title={t("panel.queueCancel")} onClick={() => cancel(q.id)}>
              <X size={13} />
            </button>
          </div>
        ))
      )}
      {!chat && <WorkTasks agent={agent} />}
    </>
  );
}

/** The width groups: the narrow tabs share one, new tab has a spacious
 *  workbench width, files / code / terminal another, preview / docs a third. */
type WidthKey = "ssh" | "narrow" | "new" | "files" | "preview";
const DEFAULT_W: Record<WidthKey, number> = { ssh: 450, narrow: 380, new: 560, files: 720, preview: 640 };
const MIN_W = 300;

function widthKey(tab: string): WidthKey {
  if (tab === "files" || tab === "code" || tab === "terminal") return "files";
  if (tab === "preview" || tab === "docs") return "preview";
  if (tab === "new") return "new";
  return "narrow";
}

function readWidths(): Partial<Record<WidthKey, number>> {
  try {
    return JSON.parse(localStorage.getItem("crewbase.panelWidths") || "{}");
  } catch {
    return {};
  }
}

/** The panel's width for a tab group: the one dragged to last time, else
 *  its default, never more than the window leaves for the conversation. */
function usePanelWidth(key: WidthKey, listOpen: boolean) {
  const [saved, setSaved] = useState(readWidths);
  const [drag, setDrag] = useState<number | null>(null);
  const [win, setWin] = useState(() => window.innerWidth);
  useEffect(() => {
    const on = () => setWin(window.innerWidth);
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, []);
  // the conversation keeps at least 440px beside the list (its input box stays comfortable)
  const max = Math.max(MIN_W, win - (listOpen ? 264 : 0) - 440);
  const clamp = (w: number) => Math.round(Math.min(max, Math.max(MIN_W, w)));
  const width = clamp(drag ?? saved[key] ?? DEFAULT_W[key]);
  const store = (w: number | undefined) => {
    const next = { ...readWidths() };
    if (w === undefined) delete next[key];
    else next[key] = w;
    try {
      localStorage.setItem("crewbase.panelWidths", JSON.stringify(next));
    } catch {
      /* storage unavailable: the width lasts until reload */
    }
    setSaved(next);
  };
  const cleanupRef = useRef<(() => void) | null>(null);
  useEffect(() => () => cleanupRef.current?.(), []);
  const start = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    cleanupRef.current?.();
    const x0 = e.clientX, w0 = width;
    let last = w0;
    const move = (ev: PointerEvent) => {
      last = clamp(w0 + (x0 - ev.clientX));
      setDrag(last);
    };
    const cleanup = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", cancel);
      document.body.classList.remove("col-resizing");
      cleanupRef.current = null;
    };
    const up = () => {
      cleanup();
      setDrag(null);
      store(last);
    };
    const cancel = () => {
      cleanup();
      setDrag(null);
    };
    cleanupRef.current = cleanup;
    document.body.classList.add("col-resizing");
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", cancel);
  };
  return { width, max, dragging: drag !== null, start, step: (delta: number) => store(clamp(width + delta)), reset: () => store(undefined) };
}
