import { approvalKey } from "../lib/approvalIdentity";
import { Suspense, useEffect, useMemo, useState } from "react";
import { lazyRetry } from "../lib/chunks";
import { Check, ChevronDown, CornerUpLeft, GitFork, Server, ShieldCheck, Trash2, Users } from "lucide-react";
import { AgentSessions, IMSessionMenu } from "./AgentSessions";
import { imRow } from "../lib/imSessions";
import { keyLabel } from "../shortcuts";
import { SidebarIcon } from "./SidebarIcon";
import { getLang, t } from "../i18n";
import { activityLabel, ago, statusLabel } from "../format";
import { agentOfSession, chatTitle, forgetSession, isChat, openAgentWork, openSession, refreshNudges, refreshSessions, setState, toast, toastError, useAgentActivity, useStore } from "../store";
import { confirmDialog } from "./Confirm";
import { Avatar, LookAvatar } from "./Avatar";
import { usePreferredModel } from "./agentDraft";
import { ApprovalActions } from "./Approval";
import { takeoverReason } from "../lib/takeover";
import { Popover, useMenu } from "./Popover";
import { API, desktop, mobile, type MobileState, type ModelRef, type Nudge } from "../api";
import { errMsg } from "../lib/errors";

const TopicMenu = lazyRetry(() => import("./conversation/TopicMenu"));

/** Toggle for the session list; lives in the sidebar's title-bar area or, when
 *  the sidebar is hidden, at the left of the conversation header. */
export function ListToggle({ className = "" }: { className?: string }) {
  const listOpen = useStore((s) => s.listOpen);
  const label = t(listOpen ? "tb.hideList" : "tb.showList");
  return (
    <button
      className={"ib nodrag " + className}
      type="button"
      aria-label={label}
      title={label + " · " + keyLabel("toggleList")}
      aria-expanded={listOpen}
      onClick={() => setState({ listOpen: !listOpen })}
    >
      <SidebarIcon side="left" open={listOpen} />
    </button>
  );
}

/** Pending approvals + browser takeovers + unread proactive nudges: the "需要你" count. */
export function useNeedsYou() {
  const agents = useStore((s) => s.agents);
  const approvals = useStore((s) => s.approvals);
  const nudges = useStore((s) => s.nudges);
  const takeovers = useMemo(() => Object.values(agents).filter((a) => !!takeoverReason(a)), [agents]);
  const unreadNudges = useMemo(() => nudges.filter((x) => x.status === "unread"), [nudges]);
  return { approvals, takeovers, nudges: unreadNudges, n: approvals.length + takeovers.length + unreadNudges.length };
}

/** The 44px strip on top of the main column: who this conversation is with,
 *  the 需要你 pill (only when something waits) and the right-panel toggle. */
export function ConvHeader({ panelVisible, draftColor, draftShape, draftFace, draftLook }: { panelVisible: boolean; draftColor: string; draftShape: string; draftFace?: string; draftLook?: { avatar?: string; vendor?: string; model?: ModelRef | null } }) {
  const preferred = usePreferredModel();
  const current = useStore((s) => s.current);
  const view = useStore((s) => s.view);
  const sessions = useStore((s) => s.sessions);
  const agents = useStore((s) => s.agents);
  const channels = useStore((s) => s.channels);
  const summaries = useStore((s) => s.summaries);
  const tier = useStore((s) => s.tier);
  const approvals = useStore((s) => s.approvals);
  const { takeovers, nudges: unreadNudges, n } = useNeedsYou();
  const inbox = useMenu();
  const branchMenu = useMenu();
  const [nudgeBusy, setNudgeBusy] = useState<string | null>(null);
  const [delBranch, setDelBranch] = useState<string | null>(null);
  const mob = mobile();
  const [mobState, setMobState] = useState<MobileState | null>(null);

  useEffect(() => {
    if (!mob) return;
    let alive = true;
    mob.state().then((st) => {
      if (alive) setMobState(st);
    }).catch(() => {});
    const off = mob.onState((st) => {
      if (alive) setMobState(st);
    });
    return () => {
      alive = false;
      off?.();
    };
  }, [mob]);

  const actNudge = async (x: Nudge, action: "acted" | "snooze" | "dismiss", snoozeMinutes?: number) => {
    if (nudgeBusy) return;
    setNudgeBusy(x.id);
    try {
      await API.ackNudge(x.id, action, snoozeMinutes);
      void refreshNudges();
      if (action === "acted") {
        inbox.close();
        if (x.session) openSession(x.session);
      } else if (action === "snooze") {
        toast(t("hb.snoozedToast"));
      }
    } catch (e) {
      toastError(e);
    } finally {
      setNudgeBusy(null);
    }
  };

  const meta = current ? sessions[current] : undefined;
  const isChannel = meta?.kind === "channel";
  const agent = useMemo(() => agentOfSession(current, { sessions, agents, channels }), [current, sessions, agents, channels]);
  const im = meta?.kind === "im" ? imRow(meta, summaries[meta.id], agent) : null;
  const ch = current ? channels[current] : undefined;
  const owner = ch ? agents[ch.owner] : undefined;

  // Compute branch tree rooted at the original conversation so the user can
  // hop cleanly between the main thread and any forked branches.
  const branchTree = useMemo(() => {
    if (!current || !meta || meta.kind === "subagent" || meta.kind === "im") return null;
    const rootOf = (id: string) => {
      let cur = id;
      const seen = new Set<string>();
      while (sessions[cur]?.parent && !seen.has(cur)) {
        seen.add(cur);
        cur = sessions[cur].parent!;
      }
      return cur;
    };
    const rootId = rootOf(current);
    const list = Object.values(sessions)
      .filter((s) => s.id === rootId || (s.kind !== "subagent" && s.parent && rootOf(s.id) === rootId))
      .sort((a, b) => (a.id === rootId ? -1 : b.id === rootId ? 1 : b.created.localeCompare(a.created)));
    if (list.length <= 1 && !meta.parent) return null;
    return { rootId, parent: meta.parent ? sessions[meta.parent] : undefined, list };
  }, [current, meta, sessions]);

  const panelLabel = t(panelVisible ? "panel.closePanel" : "tb.showPanel");
  let state: { cls: string; text: string } | null = null;
  const phase = useAgentActivity(view === "chat" && !isChannel && !im ? agent : undefined);
  if (view === "chat" && agent && !isChannel && !im) {
    const tk = takeoverReason(agent);
    const pend = approvals.filter((r) => r.agent === agent.id);
    // only questions from servers: 等你回答
    if (phase === "failed") state = { cls: "red", text: t("hd.failed") };
    else if (pend.length) state = { cls: "amber", text: t(pend.every((r) => r.elicit) ? "el.waiting" : "hd.waitApprove") };
    else if (tk) state = { cls: "amber", text: t("hd.waitTakeover") };
    else if (phase === "waiting") state = { cls: "amber", text: agent.detail?.startsWith("approval:") ? t("hd.waitApprove") : activityLabel(phase) };
    else if (phase === "paused") state = { cls: "muted", text: t("hd.paused") };
    else if (phase !== "idle") state = { cls: "blue", text: activityLabel(phase) };
    else if (!isChat(agent)) state = { cls: "idle", text: t("status.idle") };
  }

  return (
    <header className={"chead" + (view === "chat" && !agent && !im ? " bare" : "") + (desktop() ? "" : " web")}>
      <ListToggle className="lt" />
      <div className="who">
        {view === "chat" && isChannel && (
          <>
            <span className="hash">#</span>
            <b className="nm">{meta?.title || current}</b>
            {owner && (
              <span className="ownchip">
                <Avatar agent={owner} size={16} />
                {t("hd.owner")} {owner.name}
              </span>
            )}
            {ch?.settings?.handoverConfirm && (
              <span className="ownchip confirm" title={t("ch.handoverConfirmDesc")}>
                <ShieldCheck size={12} />
                {t("ch.confirmTag")}
              </span>
            )}
          </>
        )}
        {view === "chat" && im && (
          <>
            <Avatar agent={agent} size={24} animated={!agent?.statusSession || !!im.status} />
            <span className="im-heading nm">
              <b title={im.title}>{im.title}</b>
              <span title={im.source}>{im.source}</span>
            </span>
            {im.status && <span className={"hst " + (im.status === "waiting" ? "amber" : "blue")}><i />{statusLabel(im.status)}</span>}
          </>
        )}
        {view === "chat" && !isChannel && !im && agent && (
          <>
            <Avatar agent={agent} size={24} animated />
            <b className="nm">{isChat(agent) ? chatTitle(agent, summaries[agent.session]?.topic) : agent.name}</b>
            {isChat(agent) ? (
              <span className="role">
                {agent.localAgent
                  ? agent.worktreeBranch
                    ? `${t("la.badge")} · ${agent.worktreeBranch}`
                    : t("la.badge")
                  : t("chat.blankTag")}
              </span>
            ) : (
              agent.role && <span className="role">{agent.role}</span>
            )}
            {state && (
              <span className={"hst " + state.cls}>
                <i />
                {state.text}
              </span>
            )}
            {branchTree && (
              <>
                <button
                  type="button"
                  ref={branchMenu.ref}
                  className={"forkchip nodrag" + (meta?.parent ? " on" : "")}
                  aria-haspopup="menu"
                  aria-expanded={branchMenu.open}
                  title={t("fork.switchTitle")}
                  onClick={branchMenu.toggle}
                >
                  <GitFork size={12} />
                  <span>
                    {meta?.parent
                      ? t("fork.badgeBranch")
                      : t("fork.badgeCount", { n: branchTree.list.length - 1 })}
                  </span>
                  <ChevronDown size={12} />
                </button>
                <Popover anchor={branchMenu.anchor} open={branchMenu.open} onClose={branchMenu.close} placement="bottom" align="start" className="menu forkmenu">
                  {branchTree.parent && (
                    <button
                      type="button"
                      className="mi fork-back"
                      onClick={() => {
                        branchMenu.close();
                        openSession(branchTree.parent!.id);
                      }}
                    >
                      <CornerUpLeft size={13} />
                      <span>{t("fork.backParent")}</span>
                    </button>
                  )}
                  <div className="mlbl">{t("fork.menuTitle")}</div>
                  {branchTree.list.map((s) => {
                    const isRoot = s.id === branchTree.rootId;
                    const active = s.id === current;
                    const label = isRoot
                      ? t("fork.mainThread")
                      : s.title || s.topic || summaries[s.id]?.topic || t("fork.untitled");
                    const onDelete = async () => {
                      branchMenu.close();
                      const ok = await confirmDialog({
                        text: t("fork.deleteAsk", { name: label }),
                        ok: t("fork.delete"),
                        danger: true,
                      });
                      if (!ok) return;
                      setDelBranch(s.id);
                      try {
                        await API.deleteSession(s.id);
                        if (active) {
                          const next = (s.parent && sessions[s.parent]?.id) || branchTree.rootId;
                          openSession(next);
                        }
                        forgetSession(s.id);
                        await refreshSessions();
                        toast(t("fork.deleted"));
                      } catch (e) {
                        toast(t("fork.deleteFailed", { error: errMsg(e) }), "error");
                      } finally {
                        setDelBranch(null);
                      }
                    };
                    return (
                      <div key={s.id} className="fork-row">
                        <button
                          type="button"
                          className={"mi fork-item" + (active ? " on" : "")}
                          onClick={() => {
                            branchMenu.close();
                            if (!active) openSession(s.id);
                          }}
                        >
                          <GitFork size={13} />
                          <span className="fork-mi-t">{label}</span>
                          <span className="small muted">{ago(s.created)}</span>
                          {active && <Check size={13} className="fork-ck" />}
                        </button>
                        {!isRoot && tier !== "viewer" && (
                          <button
                            type="button"
                            className="ix fork-del"
                            disabled={delBranch === s.id}
                            aria-label={t("fork.delete")}
                            title={t("fork.delete")}
                            onClick={() => void onDelete()}
                          >
                            <Trash2 size={13} />
                          </button>
                        )}
                      </div>
                    );
                  })}
                </Popover>
              </>
            )}
          </>
        )}
        {view === "newAgent" && (
          <>
            <LookAvatar look={{ color: draftColor, shape: draftShape, face: draftFace, avatar: draftLook?.avatar, vendor: draftLook?.vendor }} model={draftLook?.model ?? preferred} size={24} />
            <b className="nm">{t("tb.newAgent")}</b>
          </>
        )}
      </div>
      <div className="tr">
        {view === "chat" && !isChannel && !im && agent && <AgentSessions key={agent.id} agent={agent} />}
        {view === "chat" && im && tier === "desktop" && <IMSessionMenu key={im.id} row={im} />}
        {view === "chat" && ch && current && (
          <Suspense fallback={null}><TopicMenu key={current} session={current} /></Suspense>
        )}
        {view === "chat" && ch && (
          <button type="button" className="channel-team nodrag" title={t("ch.settings")}
            aria-label={t("ch.settings") + " · " + t("ch.members", { n: ch.members.length })}
            onClick={() => setState({ panelOpen: true, panelTab: "task", subView: null })}>
            <Users size={15} />
            {ch.members.length}
          </button>
        )}
        {mob && (
          <button
            className={"mhostchip nodrag" + (mobState?.online === false ? " off" : "")}
            type="button"
            aria-label={t("mobile.hostSwitch")}
            title={mobState?.activeHost ? `${mobState.activeHost.name} (${mobState.activeHost.url})` : t("mobile.hostSwitch")}
            onClick={() => {
              mob.haptic("selection");
              void mob.openHosts();
            }}
          >
            <i className="mdot" />
            <Server size={12} />
            <span>{mobState?.activeHost?.name || t("mobile.hostLabel")}</span>
          </button>
        )}
        {n > 0 && (
          <button className="inboxbtn nodrag" type="button" ref={inbox.ref} onClick={inbox.toggle} aria-haspopup="menu">
            {t("tb.needsYou")} <b>{n}</b>
          </button>
        )}
        <button
          className="ib nodrag panel-toggle"
          type="button"
          aria-label={panelLabel}
          title={panelLabel + " · " + keyLabel("togglePanel")}
          aria-expanded={panelVisible}
          disabled={view !== "chat" || !agent}
          onClick={() => setState({ panelOpen: !panelVisible })}
        >
          <SidebarIcon side="right" open={panelVisible} />
        </button>
      </div>
      <Popover anchor={inbox.anchor} open={inbox.open && n > 0} onClose={inbox.close} align="end" width={360} className="inboxmenu">
        <div className="mlbl">
          {t("tb.needsYou")} · {n}
        </div>
        {takeovers.map((a) => (
          <div key={"tk" + a.id} className="mi top">
            <Avatar agent={a} size={26} status />
            <span className="g">
              <b>{t("br.title", { name: a.name })}</b>
              <span>{takeoverReason(a)}</span>
              <span className="acts sm">
                <button
                  className="btn pri"
                  type="button"
                  onClick={() => {
                    inbox.close();
                    openAgentWork(a);
                  }}
                >
                  {t("tb.goTakeover")}
                </button>
              </span>
            </span>
          </div>
        ))}
        {approvals.map((r) => {
          const a = agents[r.agent];
          return (
            <div key={approvalKey(r)} className="mi top">
              <Avatar agent={a} size={26} status />
              <span className="g">
                <b>{t("appr.wants", { agent: a?.name ?? (r.agent || t("appr.workflow")), summary: r.summary || r.tool })}</b>
                <span>
                  {getLang() === "zh" ? `「${r.reason || r.category}」` : `“${r.reason || r.category}”`} · {ago(r.asked)}
                </span>
                <ApprovalActions
                  req={r}
                  small
                  extra={
                    <button
                      className="btn ghost"
                      type="button"
                      onClick={() => {
                        inbox.close();
                        openSession(r.session);
                      }}
                    >
                      {t("appr.open")}
                    </button>
                  }
                />
              </span>
            </div>
          );
        })}
        {unreadNudges.length > 0 && (
          <>
            {(takeovers.length > 0 || approvals.length > 0) && <hr />}
            <div className="mlbl">
              {t("hb.inboxTitle")} · {unreadNudges.length}
            </div>
            {unreadNudges.map((x) => {
              const a = agents[x.agent];
              const busy = nudgeBusy === x.id;
              return (
                <div key={"nd" + x.id} className="mi top">
                  <Avatar agent={a} size={26} status />
                  <span className="g">
                    <b>{x.title || a?.name || x.agent}</b>
                    <span>
                      {(a?.name ?? x.agent) + " · " + ago(x.time)}
                    </span>
                    <span className="acts sm">
                      <button className="btn pri" type="button" disabled={busy} onClick={() => void actNudge(x, "acted")}>
                        {t("hb.open")}
                      </button>
                      <button className="btn ghost" type="button" disabled={busy} onClick={() => void actNudge(x, "snooze", 60)}>
                        {t("hb.snooze1h")}
                      </button>
                      <button className="btn ghost" type="button" disabled={busy} onClick={() => void actNudge(x, "dismiss")}>
                        {t("hb.dismiss")}
                      </button>
                    </span>
                  </span>
                </div>
              );
            })}
          </>
        )}
      </Popover>
    </header>
  );
}
