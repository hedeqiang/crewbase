import { WorkTasks } from "./Working";
import { lazy, Suspense, useEffect, useMemo, useState, useRef, type ReactNode, type PointerEvent as ReactPointerEvent } from "react";
import { Settings2, Archive, CalendarClock, Code2, Eye, FileText, FolderTree, Library as LibraryIcon, ListChecks, Puzzle, Check, ChevronLeft, ChevronRight, CircleMinus, CircleX, Pause, Play, Shuffle, Square, Target, UserPlus, X, CornerDownRight } from "lucide-react";
import { API, type AgentView, type ChannelView } from "../api";
import { t } from "../i18n";
import { activeModel, detailLabel, effortLabel, hhmm, modeLabel, modelLabel, pillTone, statusLabel, until } from "../format";
import { project, type SubRun } from "../projection";
import { openSubRun, refreshChannel, setState, toast, useStore, sessionAgent, docsEmbeddable } from "../store";
import { scheduleCount, useSchedule } from "./scheduleUtil";
import { Avatar } from "./Avatar";
import { Popover, useMenu } from "./Popover";
import { ProviderMark } from "./ProviderMark";
import { shortPath, SubFeed } from "./Conversation";
import { PanelView, SlotIcon, useSlot } from "./UISlots";
import { confirmDialog } from "./Confirm";

// tabs that are not the first one seen, loaded when opened (with what
// they pull in: settings pages, the library, code review, file viewer)
const FilesTab = lazy(() => import("./Files").then((m) => ({ default: m.FilesTab })));
const CodeTab = lazy(() => import("./Code").then((m) => ({ default: m.CodeTab })));
const LibraryTab = lazy(() => import("./Library").then((m) => ({ default: m.LibraryTab })));
const DocsTab = lazy(() => import("./settings/AgentDocs").then((m) => ({ default: m.DocsTab })));
const PreviewTab = lazy(() => import("./PreviewTab").then((m) => ({ default: m.PreviewTab })));
const ScheduleTab = lazy(() => import("./Schedule").then((m) => ({ default: m.ScheduleTab })));
const AgentTab = lazy(() => import("./PanelAgentTab").then((m) => ({ default: m.AgentTab })));
const TaskBoard = lazy(() => import("./TaskBoard").then((m) => ({ default: m.TaskBoard })));
const GoalDialog = lazy(() => import("./GoalBanner").then((m) => ({ default: m.GoalDialog })));

/** /tmp/uiaudit/root/workspaces/kai → /tmp/…/workspaces/kai: the start and
 *  the end, which say where it is and what it is */
function midPath(p: string) {
  const parts = p.split("/");
  if (p.length <= 34 || parts.length <= 4) return p;
  return [parts[0], parts[1], "…", ...parts.slice(-2)].join("/");
}

export function Panel() {
  const current = useStore((s) => s.current);
  const tab = useStore((s) => s.panelTab);
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const channels = useStore((s) => s.channels);
  const agent = useMemo(() => sessionAgent(current), [current, agents, sessions, channels]);
  const channel = current ? channels[current] : undefined;
  const pluginTabs = useSlot("sidebar-right.tab");
  const subView = useStore((s) => s.subView);
  const sched = useSchedule(agent);
  const docsOn = useStore((s) => !!s.agentDocs) && docsEmbeddable();
  const desktopTier = useStore((s) => s.tier === "desktop");
  const nSched = scheduleCount(sched);
  const tabsRef = useRef<HTMLDivElement>(null);
  const pw = usePanelWidth(widthKey(tab));
  // the open tab stays in sight
  useEffect(() => {
    const el = tabsRef.current?.querySelector<HTMLElement>(`[data-tab="${CSS.escape(tab)}"]`);
    el?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [tab, agent?.id]);
  if (!agent) return null;
  const chat = agent.kind === "chat";
  const view: typeof tab = (!desktopTier && tab === "files") || (chat && (tab === "files" || tab === "code" || tab === "library" || tab === "schedule" || tab === "docs")) || (tab === "docs" && !docsOn) ? "task" : tab;
  // a plain chat has no workspace to browse (an HTML answer can still be previewed)
  const tabs: [typeof tab, string, ReactNode][] = [
    ["task", t("panel.task"), <ListChecks size={16} />],
    ...(chat ? [] : ([["schedule", t("sched.tab"), <CalendarClock size={16} />]] as [typeof tab, string, ReactNode][])),
    ...(chat || !desktopTier ? [] : ([["files", t("panel.files"), <FolderTree size={16} />]] as [typeof tab, string, ReactNode][])),
    ...(chat ? [] : ([["code", t("panel.code"), <Code2 size={16} />]] as [typeof tab, string, ReactNode][])),
    ["preview", t("panel.preview"), <Eye size={16} />],
    ...(chat ? [] : ([["library", t("lib.title"), <LibraryIcon size={16} />]] as [typeof tab, string, ReactNode][])),
    ...(!chat && docsOn ? ([["docs", t("adx.tab"), <FileText size={16} />]] as [typeof tab, string, ReactNode][]) : []),
    ...pluginTabs.map((c): [typeof tab, string, ReactNode] => [`ui:${c.key}`, c.title || c.key, c.icon ? <SlotIcon name={c.icon} size={16} /> : <Puzzle size={16} />]),
  ];
  // the agent's own settings: a gear at the end, not a tab named after it
  const agentTab = agent.kind === "chat" ? t("chat.settingsTab") : t("panel.agentOf", { name: agent.name || t("panel.agent") });
  const pluginTab = view.startsWith("ui:") ? pluginTabs.find((c) => "ui:" + c.key === view) : undefined;
  return (
    <aside
      className={"panel" + (view === "preview" || view === "docs" ? " wide" : view === "files" || view === "code" ? " files-wide" : "")}
      style={{ width: pw.width }}
      data-resizing={pw.dragging || undefined}
    >
      {/* drag the edge to widen or narrow the panel; each tab keeps its width */}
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
        {/* icon tabs: all fit, the name on hover */}
        <div className="ptabsc" role="tablist" ref={tabsRef}>
          {tabs.map(([k, l, ic]) => (
            <button key={k} className="ptab" type="button" role="tab" aria-selected={view === k} aria-label={l} data-tab={k} data-tip={l} onClick={() => setState({ panelTab: k })}>
              {ic}
              {k === "schedule" && nSched > 0 && <span className="ptabn">{nSched > 9 ? "9+" : nSched}</span>}
            </button>
          ))}
        </div>
        <button className={"ix ptabgear" + (view === "agent" ? " on" : "")} type="button" aria-pressed={view === "agent"} data-tab="agent" aria-label={agentTab} title={agentTab} onClick={() => setState({ panelTab: "agent" })}>
          <Settings2 size={14} />
        </button>
        <button className="ix" type="button" aria-label={t("common.close")} onClick={() => setState({ panelOpen: false })}>
          <X size={13} />
        </button>
      </div>
      <div className="pbody">
        {subView && view === "task" ? (
          <SubRunView key={subView} session={subView} parentSession={current ?? agent.session} />
        ) : (
          <>
        {/* siblings: keys must differ (in a channel current is the channel id) */}
        {view === "task" && (channel ? <ChannelTask key={"ch:" + channel.id} channel={channel} /> : <TaskTab agent={agent} />)}
        {view === "task" && <SubRuns session={current ?? agent.session} />}
        {view === "task" && agent.kind !== "chat" && (
          <Suspense fallback={null}>
            <TaskBoard key={"board:" + (current ?? agent.session)} session={current ?? agent.session} />
          </Suspense>
        )}
          </>
        )}
        <Suspense fallback={null}>
        {view === "files" && <FilesTab agent={agent} />}
        {view === "code" && <CodeTab key={"code:" + agent.id} agent={agent} session={channel ? agent.session : current ?? agent.session} />}
        {view === "library" && <LibraryTab />}
        {view === "docs" && <DocsTab />}
        {view === "preview" && <PreviewTab key={"prv:" + (current ?? agent.session)} session={current ?? agent.session} />}
        {view === "schedule" && <ScheduleTab key={"sched:" + agent.id} agent={agent} data={sched} />}
        {view === "agent" && <AgentTab key={"agent:" + agent.id} agent={agent} sessionId={current ?? agent.session} />}
        </Suspense>
        {pluginTab && (
          <div className="uitab">
            <div className="uitabh">
              <span className="small muted">{t("ui.from", { owner: pluginTab.owner })}</span>
            </div>
            <PanelView key={pluginTab.key + (current ?? "")} c={pluginTab} session={current ?? agent.session} />
          </div>
        )}
      </div>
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
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setBusy(false);
    }
  };
  const others = Object.values(agents).filter((a) => !channel.members.includes(a.id) && a.kind !== "chat");
  const m = owner ? activeModel(models, owner) : null;
  const chQueue = (a: AgentView) => a.queue.filter((q) => q.session === channel.id);
  // Stop only means something while a member is working or has queued work here.
  const working = channel.members.some((id) => {
    const a = agents[id];
    return !!a && (a.status === "running" || a.status === "waiting" || chQueue(a).length > 0);
  });

  return (
    <>
      <div className="psec">{t("ch.ownerSec")}</div>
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
              <Play size={12} />
              {t("panel.resume")}
            </button>
          ) : (
            <button className="btn" type="button" disabled={busy || archived || !working} onClick={() => run(() => API.channelAction(channel.id, "stop"), t("ch.stoppedToast"))}>
              <Square size={12} />
              {t("panel.stop")}
            </button>
          )}
          <button className="btn" type="button" ref={re.ref} disabled={busy || archived || channel.members.length < 2} onClick={re.toggle} aria-haspopup="menu">
            <Shuffle size={12} />
            {t("ch.reassign")}
          </button>
          <button
            className="btn ghost"
            type="button"
            disabled={busy || archived}
            onClick={async () => (await confirmDialog({ text: t("ch.archiveConfirm", { name: channel.title || channel.id }), danger: false })) && run(() => API.channelAction(channel.id, "archive"), t("ch.archivedToast"))}
          >
            <Archive size={12} />
            {t("ch.archive")}
          </button>
        </div>
      </div>

      <div className="psec">{t("ch.members", { n: channel.members.length })}</div>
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
                {a ? ` · ${t("ch.queueLen", { n: a.queue.length })}` : ""}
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
          <UserPlus size={13} />
          {t("ch.addMember")}
        </button>
      )}
      {!archived && others.length === 0 && (
        <p className="small muted pn-note0">
          {t("ch.noOthers")}
        </p>
      )}

      <div className="psec">{t("ch.settings")}</div>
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
function SubRuns({ session }: { session: string }) {
  const events = useStore((s) => s.events[session]);
  const runs = useMemo(() => project(events ?? []).subruns.slice().reverse(), [events]);
  if (runs.length === 0) return null;
  return (
    <>
      <div className="psec">{t("sub.title", { n: runs.length })}</div>
      <div className="subruns">
        {runs.map((r) => (
          <button key={r.session} className="subrun" type="button" onClick={() => openSubRun(r.session)}>
            <span className="srst">{runIcon(r)}</span>
            <span className="g">
              <span className="srtask">{r.task || t("sub.noTask")}</span>
              <span className="small muted">
                {runState(r)} · {hhmm(r.started)}
                {r.provider && r.provider !== "local" ? " · " + r.provider : ""}
              </span>
            </span>
            <ChevronRight size={14} className="muted" />
          </button>
        ))}
      </div>
    </>
  );
}

const runIcon = (r: SubRun) =>
  !r.finished ? <span className="spin sm" /> : r.stop === "completed" ? <Check size={13} className="okc" /> : r.stop === "cancelled" ? <CircleMinus size={13} className="muted" /> : <CircleX size={13} className="errc" />;
const runState = (r: SubRun) => t(!r.finished ? "sub.running" : r.stop === "completed" ? "sub.done" : r.stop === "cancelled" ? "sub.cancelled" : "sub.failed");

/** One sub-agent run, in the panel: what it was asked and everything it did. */
function SubRunView({ session, parentSession }: { session: string; parentSession: string }) {
  const parentEvents = useStore((s) => s.events[parentSession]);
  const run = useMemo(() => project(parentEvents ?? []).subruns.find((r) => r.session === session), [parentEvents, session]);
  useStore((s) => s.agents); // re-render when agents change
  const parent = sessionAgent(parentSession);
  return (
    <div className="subview">
      <div className="subhead">
        <button className="ix" type="button" aria-label={t("ap.back")} onClick={() => setState({ subView: null })}>
          <ChevronLeft size={15} />
        </button>
        <span className="g">
          <b>{t("sub.run")}</b>
          {run && (
            <span className="small muted">
              {runState(run)} · {hhmm(run.started)}
            </span>
          )}
        </span>
        {run && <span className="srst">{runIcon(run)}</span>}
      </div>
      {run?.diagnostic && run.stop !== "completed" && <p className="small errt">{run.diagnostic}</p>}
      <SubFeed sessionId={session} child={run?.child ?? ""} parent={parent} />
    </div>
  );
}

function TaskTab({ agent }: { agent: AgentView }) {
  const models = useStore((s) => s.models);
  const current = useStore((s) => s.current);
  const desktopTier = useStore((s) => s.tier === "desktop");
  const [goalOpen, setGoalOpen] = useState(false);
  const m = activeModel(models, agent);
  const chat = agent.kind === "chat";
  const act = async (a: "stop" | "pause" | "resume") => {
    try {
      await API.action(agent.id, a);
    } catch (e: any) {
      toast(e?.message ?? String(e));
    }
  };
  const cancel = async (id: string) => {
    try {
      await API.cancelInput(agent.id, id);
    } catch (e: any) {
      toast(e?.message ?? String(e));
    }
  };
  return (
    <>
      <div className="psec">{t("panel.overview")}</div>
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
                {modeLabel(agent.effectiveMode)}
                {agent.effectiveMode === "host" && agent.modeUntil && <span className="small">{t("chat.modeUntil", { time: until(agent.modeUntil) }).replace(/^，/, "")}</span>}
              </dd>
              <dt>{t("panel.dir")}</dt>
              <dd className="mono ddpath" title={agent.workspace}>
                {midPath(shortPath(agent.workspace))}
              </dd>
            </>
          )}
        </dl>
        {/* only what applies now: Stop while it works; pause when work waits
            in the queue (resume while paused) */}
        {(() => {
          const busy = agent.status === "running" || agent.status === "waiting";
          const pause = !chat && (agent.paused || agent.queue.length > 0 || busy);
          const showGoal = !chat && desktopTier;
          if (!busy && !pause && !showGoal) return null;
          return (
            <div className="acts">
              {busy && (
                <button className="btn" type="button" onClick={() => act("stop")}>
                  <Square size={12} />
                  {t("panel.stop")}
                </button>
              )}
              {pause &&
                (agent.paused ? (
                  <button className="btn" type="button" onClick={() => act("resume")}>
                    <Play size={12} />
                    {t("panel.resume")}
                  </button>
                ) : (
                  <button className="btn" type="button" onClick={() => act("pause")}>
                    <Pause size={12} />
                    {t("panel.pause")}
                  </button>
                ))}
              {showGoal && (
                <button className="btn ghost" type="button" onClick={() => setGoalOpen(true)}>
                  <Target size={12} />
                  {t("goal.setBtn")}
                </button>
              )}
            </div>
          );
        })()}
      </div>
      {goalOpen && (
        <Suspense fallback={null}>
          <GoalDialog sessionId={current ?? agent.session} agentId={agent.id} onClose={() => setGoalOpen(false)} />
        </Suspense>
      )}
      {(!chat || agent.queue.length > 0) && (
        <div className="psec">{chat ? t("chat.queue", { n: agent.queue.length }) : t("panel.queue", { name: agent.name, n: agent.queue.length })}</div>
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
              <span className="qt">{q.text}</span>
              <span className="small pn-blk">
                {i === 0 ? t("panel.queueNext") : ""}
                {q.model ? `${i === 0 ? " · " : ""}${modelLabel(models, q.model)}` : ""}
              </span>
            </span>
            {(agent.status === "running" || agent.status === "waiting") && (
              <button
                className="ix"
                type="button"
                aria-label={t("steer.now")}
                title={t("steer.nowTitle")}
                onClick={() =>
                  void API.steer(agent.id, q.id).then(
                    () => toast(t("steer.sent", { name: agent.name })),
                    (e) => toast(e?.message ?? String(e)),
                  )
                }
              >
                <CornerDownRight size={13} />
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

/** The width groups: the narrow tabs share one, files / code another,
 *  preview / docs a third (their defaults are the old fixed widths). */
type WidthKey = "narrow" | "files" | "preview";
const DEFAULT_W: Record<WidthKey, number> = { narrow: 330, files: 720, preview: 640 };
const MIN_W = 300;

function widthKey(tab: string): WidthKey {
  if (tab === "files" || tab === "code") return "files";
  if (tab === "preview" || tab === "docs") return "preview";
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
function usePanelWidth(key: WidthKey) {
  const [saved, setSaved] = useState(readWidths);
  const [drag, setDrag] = useState<number | null>(null);
  const [win, setWin] = useState(() => window.innerWidth);
  useEffect(() => {
    const on = () => setWin(window.innerWidth);
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, []);
  // the conversation keeps at least 520px beside the list (its input box
  // squeezes its controls below that)
  const max = Math.max(MIN_W, win - 264 - 520);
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
