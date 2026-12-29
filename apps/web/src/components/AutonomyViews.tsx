import "../styles/25-autonomy.css";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  BellOff,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  HeartPulse,
  MessageSquare,
  Pause,
  Play,
  Sparkles,
  Sun,
  Target,
  Trash2,
  X,
} from "lucide-react";
import {
  API,
  type Brief,
  type Goal,
  type HeartbeatAgentConfig,
  type HeartbeatConfig,
  type HeartbeatSnapshot,
  type Nudge,
} from "../api";
import { ago, kfmt, until } from "../format";
import { t, type Key } from "../i18n";
import { openSession, openSettings, refreshNudges, toast, toastError, useStore } from "../store";
import { Avatar } from "./Avatar";
import { confirmDialog } from "./Confirm";
import { EmptyState } from "./EmptyState";
import { fmtElapsed, fmtUsd, goalBlockedCodeLabel, goalTone } from "./GoalBanner";
import { Markdown } from "./Markdown";
import { Skeleton } from "./Skeleton";
import { errMsg } from "../lib/errors";

// ---------------------------------------------------------------- Goals Dashboard

type GoalFilter = "all" | "active" | "blocked" | "complete";

export function GoalsDash({ focus }: { focus?: string }) {
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const goalsTick = useStore((s) => s.goalsTick);
  const desktopTier = useStore((s) => s.tier === "desktop");
  const [list, setList] = useState<Goal[] | null>(null);
  const [err, setErr] = useState("");
  const [filter, setFilter] = useState<GoalFilter>("all");
  const [busy, setBusy] = useState<string | null>(null);

  const load = () => {
    API.goals().then(
      (r) => {
        setList(r.goals ?? []);
        setErr("");
      },
      (e) => setErr(errMsg(e)),
    );
  };

  useEffect(() => {
    load();
  }, [goalsTick]);

  useEffect(() => {
    if (focus && list?.some((g) => g.session === focus)) {
      document.querySelector(`[data-goal="${CSS.escape(focus)}"]`)?.scrollIntoView({ block: "center" });
    }
  }, [focus, list]);

  const counts = useMemo(() => {
    const c: Record<GoalFilter, number> = { all: 0, active: 0, blocked: 0, complete: 0 };
    for (const g of list ?? []) {
      c.all++;
      if (g.status === "active" || g.status === "paused") c.active++;
      else if (g.status === "blocked") c.blocked++;
      else if (g.status === "complete") c.complete++;
    }
    return c;
  }, [list]);

  const shown = useMemo(() => {
    if (!list) return [];
    if (filter === "all") return list;
    if (filter === "active") return list.filter((g) => g.status === "active" || g.status === "paused");
    return list.filter((g) => g.status === filter);
  }, [list, filter]);

  const act = async (sid: string, fn: () => Promise<unknown>, ok?: string) => {
    if (busy) return;
    setBusy(sid);
    try {
      await fn();
      if (ok) toast(ok);
      load();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(null);
    }
  };

  const clear = async (g: Goal) => {
    if (busy) return;
    if (!(await confirmDialog({ text: t("goal.clearConfirm"), danger: true }))) return;
    await act(g.session, () => API.clearGoal(g.session), t("goal.clearedToast"));
  };

  return (
    <div className="vb">
      <div className="vsec row">
        <span>{t("goal.dashTitle")}</span>
      </div>
      <p className="small" style={{ margin: "0 0 12px" }}>
        {t("goal.dashDesc")}
      </p>

      <div className="auto-filters" role="tablist" aria-label={t("goal.dashTitle")}>
        {(["all", "active", "blocked", "complete"] as const).map((f) => (
          <button key={f} type="button" role="tab" className="chip" aria-selected={filter === f} aria-pressed={filter === f} onClick={() => setFilter(f)}>
            {t(`goal.filter.${f}` as Key)} · {counts[f]}
          </button>
        ))}
      </div>

      {err && <p className="small errt">{err}</p>}
      {!list && !err && <Skeleton kind="rows" />}
      {list?.length === 0 && <EmptyState icon={<Target size={22} />} title={t("goal.empty")} desc={t("goal.emptyDesc")} />}
      {list && list.length > 0 && shown.length === 0 && (
        <EmptyState
          icon={<Target size={22} />}
          title={t("goal.noMatches")}
          action={<button className="btn" type="button" onClick={() => setFilter("all")}>{t("goal.showAll")}</button>}
        />
      )}

      <div className="goal-list">
        {shown.map((g) => {
          const a = agents[g.agent];
          const tone = goalTone(g);
          const needsReauth = g.status === "active" && !g.authorized;
          const criteria = g.criteria ?? [];
          const doneSet = new Set((g.completedCriteria ?? []).map((c) => c.trim().toLowerCase()));
          const doneCount = criteria.filter((c) => doneSet.has(c.trim().toLowerCase())).length;
          const lastCp = g.checkpoints && g.checkpoints.length > 0 ? g.checkpoints[g.checkpoints.length - 1] : null;
          const sessTitle = sessions[g.session]?.topic || sessions[g.session]?.title;
          const isBusy = busy === g.session;

          const roundPct = g.maxRounds > 0 ? Math.min(100, Math.round((g.rounds / g.maxRounds) * 100)) : 0;
          const usdPct = g.budget?.maxUsd ? Math.min(100, Math.round(((g.spentUsd ?? 0) / g.budget.maxUsd) * 100)) : null;
          const tokPct = g.budget?.maxTokens ? Math.min(100, Math.round(((g.spentTokens ?? 0) / g.budget.maxTokens) * 100)) : null;
          const timePct = g.budget?.maxMinutes ? Math.min(100, Math.round(((g.elapsedSec ?? 0) / (g.budget.maxMinutes * 60)) * 100)) : null;

          return (
            <div key={g.session} data-goal={g.session} className={"gcard " + tone.cls}>
              <div className="gcard-h">
                <Avatar agent={a} size={30} />
                <div className="g">
                  <b>{g.objective}</b>
                  <span className="small">
                    {a?.name ?? g.agent}
                    {sessTitle ? ` · ${sessTitle}` : ""}
                    {g.updatedAt ? ` · ${ago(g.updatedAt)}` : ""}
                  </span>
                </div>
                <div className="gcard-pills">
                  <span className={"pill " + tone.pill}>{tone.label}</span>
                  {g.verified && <span className="pill ok">{t("goal.verified")}</span>}
                </div>
              </div>

              {g.status === "blocked" && (g.blockedReason || g.blockedDetail) && (
                <div className="gbar-blocked">
                  <b>{goalBlockedCodeLabel(g.blockedReason) || t("goal.st.blocked")}</b>
                  {g.blockedDetail ? ` · ${g.blockedDetail}` : ""}
                </div>
              )}

              <div className="gcard-bars">
                <div className="gcard-bar">
                  <div className="gcard-bar-top">
                    <span>{t("goal.roundsLabel")}</span>
                    <span>
                      {g.rounds} / {g.maxRounds}
                    </span>
                  </div>
                  <div className="gcard-track">
                    <i className={g.status === "complete" ? "ok" : roundPct >= 85 ? "warn" : ""} style={{ width: `${g.status === "complete" ? 100 : roundPct}%` }} />
                  </div>
                </div>

                {usdPct !== null && (
                  <div className="gcard-bar">
                    <div className="gcard-bar-top">
                      <span>{t("goal.usdLabel")}</span>
                      <span>
                        {fmtUsd(g.spentUsd ?? 0)} / {fmtUsd(g.budget!.maxUsd!)}
                      </span>
                    </div>
                    <div className="gcard-track">
                      <i className={usdPct >= 90 ? "bad" : usdPct >= 75 ? "warn" : ""} style={{ width: `${usdPct}%` }} />
                    </div>
                  </div>
                )}

                {tokPct !== null && (
                  <div className="gcard-bar">
                    <div className="gcard-bar-top">
                      <span>{t("goal.tokensLabel")}</span>
                      <span>
                        {kfmt(g.spentTokens ?? 0)} / {kfmt(g.budget!.maxTokens!)}
                      </span>
                    </div>
                    <div className="gcard-track">
                      <i className={tokPct >= 90 ? "bad" : tokPct >= 75 ? "warn" : ""} style={{ width: `${tokPct}%` }} />
                    </div>
                  </div>
                )}

                {timePct !== null && (
                  <div className="gcard-bar">
                    <div className="gcard-bar-top">
                      <span>{t("goal.timeLabel")}</span>
                      <span>
                        {fmtElapsed(g.elapsedSec ?? 0)} / {g.budget!.maxMinutes}m
                      </span>
                    </div>
                    <div className="gcard-track">
                      <i className={timePct >= 90 ? "bad" : timePct >= 75 ? "warn" : ""} style={{ width: `${timePct}%` }} />
                    </div>
                  </div>
                )}

                {criteria.length > 0 && (
                  <div className="gcard-bar">
                    <div className="gcard-bar-top">
                      <span>{t("goal.criteriaLabel")}</span>
                      <span>
                        {doneCount} / {criteria.length}
                      </span>
                    </div>
                    <div className="gcard-track">
                      <i className="ok" style={{ width: `${Math.round((doneCount / criteria.length) * 100)}%` }} />
                    </div>
                  </div>
                )}
              </div>

              {lastCp && (
                <div className="gcard-cp">
                  <span className="gbar-cp-r">#{lastCp.round}</span>
                  <span style={{ flex: 1, minWidth: 0 }}>{lastCp.summary}</span>
                  {lastCp.verified && <span className="pill ok">{t("goal.verified")}</span>}
                </div>
              )}

              <div className="acts sm">
                <button className="btn" type="button" onClick={() => openSession(g.session)}>
                  <MessageSquare size={12} />
                  {t("hb.open")}
                </button>
                {needsReauth && desktopTier && (
                  <button className="btn pri" type="button" disabled={isBusy} onClick={() => void act(g.session, () => API.authorizeGoal(g.session), t("goal.authorizedToast"))}>
                    <Play size={12} />
                    {t("goal.reauthBtn")}
                  </button>
                )}
                {g.status === "active" && g.authorized && (
                  <button className="btn ghost" type="button" disabled={isBusy} onClick={() => void act(g.session, () => API.pauseGoal(g.session), t("goal.pausedToast"))}>
                    <Pause size={12} />
                    {t("panel.pause")}
                  </button>
                )}
                {(g.status === "paused" || g.status === "blocked") && desktopTier && (
                  <button className="btn pri" type="button" disabled={isBusy} onClick={() => void act(g.session, () => API.resumeGoal(g.session), t("goal.resumedToast"))}>
                    <Play size={12} />
                    {t("panel.resume")}
                  </button>
                )}
                <span className="sp" />
                {desktopTier && (
                  <button className="ix" type="button" disabled={isBusy} aria-label={t("goal.clear")} title={t("goal.clear")} onClick={() => void clear(g)}>
                    <Trash2 size={13} />
                  </button>
                )}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

// ---------------------------------------------------------------- Heartbeat & Morning Brief Dashboard

const INTERVAL_OPTIONS = [15, 30, 60, 120, 240];

export function outcomeLabel(outcome?: string): string {
  if (!outcome) return t("hb.out.never");
  const k = `hb.out.${outcome}` as Key;
  const v = t(k);
  return v === k ? outcome : v;
}

export function outcomeTone(outcome?: string): string {
  switch (outcome) {
    case "nudged":
      return "blue";
    case "quiet":
      return "ok";
    case "triggered":
      return "amber";
    case "error":
      return "red";
    default:
      return "";
  }
}

export function HeartbeatDash({ focus }: { focus?: string }) {
  const agents = useStore((s) => s.agents);
  const heartbeatTick = useStore((s) => s.heartbeatTick);
  const desktopTier = useStore((s) => s.tier === "desktop");

  const [snap, setSnap] = useState<HeartbeatSnapshot | null>(null);
  const [brief, setBrief] = useState<{ preview: Brief; history: Brief[] } | null>(null);
  const [err, setErr] = useState("");
  const [showAllNudges, setShowAllNudges] = useState(false);
  const [showHistory, setShowHistory] = useState(false);

  // Global config form state
  const [cfg, setCfg] = useState<HeartbeatConfig | null>(null);
  const cfgDirty = useRef(false);
  const [checklists, setChecklists] = useState<Record<string, string>>({});
  const dirtyChecklistsRef = useRef<Set<string>>(new Set());
  const [busy, setBusy] = useState<string | null>(null);

  const load = () => {
    API.heartbeat().then(
      (r) => {
        setSnap(r);
        setErr("");
        if (!cfgDirty.current) {
          setCfg(r.config);
        }
        setChecklists((prev) => {
          const cls: Record<string, string> = {};
          for (const st of r.agents ?? []) {
            cls[st.agent] = dirtyChecklistsRef.current.has(st.agent) && st.agent in prev ? prev[st.agent] : (st.checklist ?? "");
          }
          return cls;
        });
      },
      (e) => setErr(errMsg(e)),
    );
    API.brief().then(
      (b) => setBrief(b),
      () => {},
    );
  };

  useEffect(() => {
    load();
  }, [heartbeatTick]);

  useEffect(() => {
    if (focus && snap?.agents?.some((a) => a.agent === focus)) {
      document.querySelector(`[data-hb-agent="${CSS.escape(focus)}"]`)?.scrollIntoView({ block: "center" });
    }
  }, [focus, snap]);

  const saveConfig = async (nextCfg: HeartbeatConfig, key = "cfg", onSuccess?: () => void) => {
    if (busy) return;
    setBusy(key);
    try {
      const res = await API.setHeartbeat(nextCfg);
      if (key === "cfg") {
        cfgDirty.current = false;
        setCfg(res.config);
      } else {
        setCfg((prev) => (cfgDirty.current && prev ? { ...prev, agents: res.config.agents } : res.config));
      }
      onSuccess?.();
      toast(t("panel.saved"));
      load();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(null);
    }
  };

  const toggleAgent = async (agentId: string, currentlyEnabled: boolean) => {
    if (!snap) return;
    const base = snap.config;
    const curAgents: Record<string, HeartbeatAgentConfig> = { ...(base.agents ?? {}) };
    curAgents[agentId] = { ...(curAgents[agentId] ?? {}), enabled: !currentlyEnabled };
    await saveConfig({ ...base, agents: curAgents }, `toggle:${agentId}`);
  };

  const saveChecklist = async (agentId: string) => {
    if (!snap) return;
    const base = snap.config;
    const curAgents: Record<string, HeartbeatAgentConfig> = { ...(base.agents ?? {}) };
    curAgents[agentId] = { ...(curAgents[agentId] ?? {}), checklist: (checklists[agentId] ?? "").trim() };
    await saveConfig({ ...base, agents: curAgents }, `cl:${agentId}`, () => {
      dirtyChecklistsRef.current.delete(agentId);
    });
  };

  const pulse = async (agentId: string) => {
    if (busy) return;
    setBusy(`pulse:${agentId}`);
    try {
      const r = await API.pulseHeartbeat(agentId);
      toast(t("hb.pulsedToast", { outcome: outcomeLabel(r.outcome) }));
      load();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(null);
    }
  };

  const ackNudge = async (n: Nudge, action: "acted" | "snooze" | "dismiss", snoozeMinutes?: number) => {
    if (busy) return;
    setBusy(`nudge:${n.id}`);
    try {
      await API.ackNudge(n.id, action, snoozeMinutes);
      void refreshNudges();
      if (action === "acted") {
        if (n.session) openSession(n.session);
      } else if (action === "snooze") {
        toast(t("hb.snoozedToast"));
      }
      load();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(null);
    }
  };

  const nudges = snap?.nudges;
  const visibleNudges = useMemo(
    () => (showAllNudges ? (nudges ?? []) : (nudges ?? []).filter((x) => x.status === "unread" || x.status === "snoozed")),
    [nudges, showAllNudges],
  );

  const preview = brief?.preview;
  const history = brief?.history ?? [];

  return (
    <div className="vb">
      {/* 1. Morning Brief Card */}
      {preview && (
        <div className="brief-card">
          <div className="brief-head">
            <Sun size={16} className="muted" />
            <b>{t("hb.briefTitle")}</b>
            {preview.time && <span className="small">· {ago(preview.time)}</span>}
            <span className="sp" />
            {history.length > 0 && (
              <button className="linkbtn" type="button" aria-expanded={showHistory} onClick={() => setShowHistory(!showHistory)}>
                {showHistory ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                {t("hb.briefHistory", { n: history.length })}
              </button>
            )}
          </div>

          <div className="brief-stats">
            <div className={"brief-stat" + ((preview.needsYou?.length ?? 0) > 0 ? " amber" : "")}>
              <b>{preview.needsYou?.length ?? 0}</b>
              <span>{t("hb.briefNeedsYou")}</span>
            </div>
            <div className={"brief-stat" + ((preview.attention?.length ?? 0) > 0 ? " amber" : "")}>
              <b>{preview.attention?.length ?? 0}</b>
              <span>{t("hb.briefAttention")}</span>
            </div>
            <div className={"brief-stat" + ((preview.failedAgents?.length ?? 0) > 0 ? " red" : "")}>
              <b>{preview.failedAgents?.length ?? 0}</b>
              <span>{t("hb.briefFailed")}</span>
            </div>
            <div className="brief-stat ok">
              <b>{preview.folded ?? 0}</b>
              <span>{t("hb.briefFolded")}</span>
            </div>
          </div>

          {(preview.needsYou?.length ?? 0) > 0 && (
            <div className="brief-items">
              {preview.needsYou!.slice(0, 5).map((r) => (
                <div key={r.callId} className="brief-item">
                  <span className="pill amber">{t("tb.needsYou")}</span>
                  <span className="g">
                    <b>{agents[r.agent]?.name ?? r.agent}</b> · {r.summary || r.tool}
                  </span>
                  {r.session && (
                    <button className="btn sm ghost" type="button" onClick={() => openSession(r.session)}>
                      {t("appr.open")}
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}

          {(preview.attention?.length ?? 0) > 0 && (
            <div className="brief-items">
              {preview.attention!.slice(0, 5).map((r) => (
                <div key={r.key + r.started} className="brief-item">
                  <span className="pill amber">{t(r.status === "incomplete" ? "auto.st.incomplete" : "auto.st.attention")}</span>
                  <span className="g">
                    <b>{r.routine}</b> · {r.summary || ago(r.started)}
                  </span>
                </div>
              ))}
            </div>
          )}

          {(preview.failedAgents?.length ?? 0) > 0 && (
            <div className="brief-items">
              {preview.failedAgents!.map((fa) => (
                <div key={fa.agent} className="brief-item">
                  <AlertTriangle size={13} className="errc" />
                  <span className="g">
                    <b>{fa.name || fa.agent}</b> · {fa.detail}
                  </span>
                  {agents[fa.agent]?.session && (
                    <button className="btn sm ghost" type="button" onClick={() => openSession(agents[fa.agent].session)}>
                      {t("appr.open")}
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}

          {showHistory && history.length > 0 && (
            <div className="brief-hist">
              {history.slice(0, 7).map((h, i) => (
                <div key={h.time + i} className="brief-item">
                  <span className="small mono">{ago(h.time)}</span>
                  <span className="g small">
                    {t("hb.briefHistRow", {
                      needs: h.needsYou?.length ?? 0,
                      att: h.attention?.length ?? 0,
                      fail: h.failedAgents?.length ?? 0,
                      fold: h.folded ?? 0,
                    })}
                  </span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* 2. Proactive Nudges Feed */}
      <div className="vsec row">
        <span>
          {t("hb.nudgesTitle")}
          {snap && snap.unread > 0 ? ` · ${snap.unread}` : ""}
        </span>
        <span className="sp" />
        <button className="linkbtn" type="button" onClick={() => setShowAllNudges(!showAllNudges)}>
          {showAllNudges ? t("hb.showUnread") : t("hb.showAll", { n: nudges?.length ?? 0 })}
        </button>
      </div>

      {err && <p className="small errt">{err}</p>}
      {!snap && !err && <Skeleton kind="rows" />}
      {snap && visibleNudges.length === 0 && (
        <EmptyState compact icon={<Sparkles size={18} />} title={t("hb.noNudges")} desc={t("hb.noNudgesDesc")} />
      )}

      {visibleNudges.length > 0 && (
        <div className="nudge-grid" style={{ marginBottom: 20 }}>
          {visibleNudges.map((n) => {
            const a = agents[n.agent];
            const isUnread = n.status === "unread";
            const isDim = n.status === "dismissed" || n.status === "acted";
            const isBusy = busy === `nudge:${n.id}`;
            return (
              <div key={n.id} className={"nudge-card" + (isUnread ? " unread" : "") + (isDim ? " dim" : "")}>
                <div className="nudge-head">
                  <Avatar agent={a} size={26} />
                  <div className="g">
                    <b>{n.title || a?.name || n.agent}</b>
                    <span className="small">
                      {a?.name ?? n.agent} · {ago(n.time)}
                      {n.status === "snoozed" && n.snoozeUntil ? ` · ${t("hb.snoozedUntil", { time: until(n.snoozeUntil) })}` : ""}
                    </span>
                  </div>
                  <span className={"pill " + (isUnread ? "blue" : n.status === "snoozed" ? "amber" : "")}>
                    {t(`hb.nst.${n.status}` as Key)}
                  </span>
                </div>

                {n.signals && n.signals.length > 0 && (
                  <div className="nudge-sigs">
                    {n.signals.map((sig, i) => (
                      <span key={i} className="nudge-sig">
                        {sig}
                      </span>
                    ))}
                  </div>
                )}

                {n.body && (
                  <div className="nudge-body mt">
                    <Markdown text={n.body} />
                  </div>
                )}

                <div className="nudge-acts">
                  <button className="btn pri" type="button" disabled={isBusy} onClick={() => void ackNudge(n, "acted")}>
                    <MessageSquare size={12} />
                    {t("hb.open")}
                  </button>
                  {n.status !== "dismissed" && n.status !== "acted" && (
                    <>
                      <button className="btn ghost" type="button" disabled={isBusy} onClick={() => void ackNudge(n, "snooze", 60)}>
                        <Clock size={12} />
                        {t("hb.snooze1h")}
                      </button>
                      <button className="btn ghost" type="button" disabled={isBusy} onClick={() => void ackNudge(n, "snooze", 240)}>
                        <Clock size={12} />
                        {t("hb.snooze4h")}
                      </button>
                      <button className="btn ghost" type="button" disabled={isBusy} onClick={() => void ackNudge(n, "dismiss")}>
                        <X size={12} />
                        {t("hb.dismiss")}
                      </button>
                    </>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* 3. Global Heartbeat Configuration (desktop only) */}
      {snap && cfg && desktopTier && (
        <>
          <div className="vsec row">
            <span>{t("hb.configTitle")}</span>
            <span className="sp" />
            {snap.quietNow && (
              <span className="pill amber">
                <BellOff size={11} /> {t("hb.quietNow")}
              </span>
            )}
            <span className="small">{t("hb.todayCount", { n: snap.nudgesToday, max: snap.config.maxNudgesPerDay })}</span>
          </div>
          <div className="hb-cfg">
            <div className="tglist">
              <div className="tgrow">
                <span className="g">
                  <b>{t("hb.enableTitle")}</b>
                  <span>{t("hb.enableDesc")}</span>
                </span>
                <button
                  className="tg"
                  type="button"
                  role="switch"
                  aria-checked={cfg.enabled}
                  aria-label={t("hb.enableTitle")}
                  onClick={() => {
                    cfgDirty.current = true;
                    setCfg({ ...cfg, enabled: !cfg.enabled });
                  }}
                />
              </div>
              <div className="tgrow">
                <span className="g">
                  <b>{t("hb.quietHoursTitle")}</b>
                  <span>
                    {t("hb.quietHoursDesc")}{" "}
                    <button className="linkbtn" type="button" onClick={() => openSettings("notify")}>
                      {t("hb.openNotify")}
                    </button>
                  </span>
                </span>
                <button
                  className="tg"
                  type="button"
                  role="switch"
                  aria-checked={cfg.respectQuietHours}
                  aria-label={t("hb.quietHoursTitle")}
                  onClick={() => {
                    cfgDirty.current = true;
                    setCfg({ ...cfg, respectQuietHours: !cfg.respectQuietHours });
                  }}
                />
              </div>
            </div>

            <div className="hb-cfg-grid">
              <div className="gdlg-field">
                <label htmlFor="hb-interval">{t("hb.intervalLabel")}</label>
                <span className="ssel sm">
                  <select
                    id="hb-interval"
                    value={cfg.defaultIntervalMin}
                    onChange={(e) => {
                      cfgDirty.current = true;
                      setCfg({ ...cfg, defaultIntervalMin: Number(e.target.value) || 60 });
                    }}
                  >
                    {INTERVAL_OPTIONS.map((m) => (
                      <option key={m} value={m}>
                        {t("hb.everyMin", { m })}
                      </option>
                    ))}
                  </select>
                </span>
              </div>
              <div className="gdlg-field">
                <label htmlFor="hb-max">{t("hb.maxNudgesLabel")}</label>
                <input
                  id="hb-max"
                  className="fi sm"
                  type="number"
                  min={1}
                  max={50}
                  value={cfg.maxNudgesPerDay}
                  onChange={(e) => {
                    cfgDirty.current = true;
                    setCfg({ ...cfg, maxNudgesPerDay: Math.max(1, Math.min(50, Math.round(Number(e.target.value) || 1))) });
                  }}
                />
              </div>
            </div>

            <div className="acts sm">
              <button className="btn pri" type="button" disabled={busy === "cfg"} onClick={() => void saveConfig({ ...cfg, agents: snap.config.agents }, "cfg")}>
                {busy === "cfg" ? <span className="spin sm" /> : null}
                {t("common.save")}
              </button>
            </div>
          </div>
        </>
      )}

      {/* 4. Per-Agent Heartbeat Monitor */}
      {snap && (
        <>
          <div className="vsec row">
            <span>{t("hb.agentsTitle")}</span>
          </div>
          {snap.agents.length === 0 ? (
            <EmptyState compact icon={<HeartPulse size={18} />} title={t("hb.noAgents")} desc={t("hb.noAgentsDesc")} />
          ) : (
            <div className="hb-agents">
              {snap.agents.map((st) => {
                const a = agents[st.agent];
                const cl = checklists[st.agent] ?? "";
                const clChanged = cl.trim() !== (st.checklist ?? "").trim();
                const isPulsing = busy === `pulse:${st.agent}`;
                const isSavingCl = busy === `cl:${st.agent}`;
                return (
                  <div key={st.agent} data-hb-agent={st.agent} className="hb-agent">
                    <div className="hb-agent-h">
                      <Avatar agent={a} size={28} />
                      <div className="g">
                        <b>{a?.name ?? st.agent}</b>
                        <div className="hb-agent-meta">
                          <span>{t("hb.everyMin", { m: st.intervalMin })}</span>
                          {st.lastPulse && <span>· {t("hb.lastPulse", { time: ago(st.lastPulse) })}</span>}
                          {st.enabled && st.nextPulse && <span>· {t("hb.nextPulse", { time: until(st.nextPulse) })}</span>}
                        </div>
                      </div>
                      <span className={"pill " + outcomeTone(st.lastOutcome)}>{outcomeLabel(st.lastOutcome)}</span>
                      {desktopTier && (
                        <button
                          className="tg"
                          type="button"
                          role="switch"
                          aria-checked={st.enabled}
                          disabled={busy === `toggle:${st.agent}`}
                          aria-label={t("hb.agentToggle", { name: a?.name ?? st.agent })}
                          onClick={() => void toggleAgent(st.agent, st.enabled)}
                        />
                      )}
                    </div>

                    {st.lastSignals && st.lastSignals.length > 0 && (
                      <div className="nudge-sigs">
                        {st.lastSignals.map((sig, i) => (
                          <span key={i} className="nudge-sig">
                            {sig}
                          </span>
                        ))}
                      </div>
                    )}

                    {desktopTier && (
                      <>
                        <textarea
                          className="fi sm"
                          rows={2}
                          value={cl}
                          placeholder={t("hb.checklistPh")}
                          aria-label={t("hb.checklistLabel")}
                          onChange={(e) => {
                            const val = e.target.value;
                            if (val === (st.checklist ?? "")) dirtyChecklistsRef.current.delete(st.agent);
                            else dirtyChecklistsRef.current.add(st.agent);
                            setChecklists((prev) => ({ ...prev, [st.agent]: val }));
                          }}
                        />
                        <div className="acts sm">
                          <button className="btn" type="button" disabled={!!busy} onClick={() => void pulse(st.agent)}>
                            {isPulsing ? <span className="spin sm" /> : <HeartPulse size={12} />}
                            {t("hb.pulseNow")}
                          </button>
                          {clChanged && (
                            <button className="btn pri" type="button" disabled={!!busy} onClick={() => void saveChecklist(st.agent)}>
                              {isSavingCl ? <span className="spin sm" /> : <CheckCircle2 size={12} />}
                              {t("hb.saveChecklist")}
                            </button>
                          )}
                        </div>
                      </>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </>
      )}
    </div>
  );
}
