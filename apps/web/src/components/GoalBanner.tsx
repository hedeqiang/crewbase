import "../styles/25-autonomy.css";
import { useEffect, useRef, useState } from "react";
import { AlertTriangle, CheckCircle2, ChevronDown, ChevronRight, Circle, Pause, Pencil, Play, ShieldAlert, Target, Trash2, X } from "lucide-react";
import { API, type Goal, type SetGoalInput } from "../api";
import { ago, kfmt } from "../format";
import { t, type Key } from "../i18n";
import { isComposing } from "../ime";
import { toast, toastError, useStore } from "../store";
import { confirmDialog } from "./Confirm";
import { Dialog } from "./Dialog";
import { errMsg } from "../lib/errors";

export function fmtUsd(v: number): string {
  if (!v) return "$0.00";
  return v < 0.1 ? `$${v.toFixed(4)}` : `$${v.toFixed(2)}`;
}

export function fmtElapsed(sec: number): string {
  const m = Math.max(0, Math.floor(sec / 60));
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  const rm = m % 60;
  return rm ? `${h}h ${rm}m` : `${h}h`;
}

export function goalBudgetPct(g: Goal): number {
  const ratios: number[] = [];
  if (g.maxRounds > 0) ratios.push(g.rounds / g.maxRounds);
  if (g.budget?.maxUsd && g.budget.maxUsd > 0) ratios.push((g.spentUsd ?? 0) / g.budget.maxUsd);
  if (g.budget?.maxTokens && g.budget.maxTokens > 0) ratios.push((g.spentTokens ?? 0) / g.budget.maxTokens);
  if (g.budget?.maxMinutes && g.budget.maxMinutes > 0) ratios.push((g.elapsedSec ?? 0) / (g.budget.maxMinutes * 60));
  if (ratios.length === 0) return 0;
  return Math.max(0, Math.min(100, Math.round(Math.max(...ratios) * 100)));
}

export function goalTone(g: Goal): { cls: string; pill: string; label: string } {
  if (g.status === "active" && !g.authorized) {
    return { cls: "reauth", pill: "amber", label: t("goal.reauth") };
  }
  switch (g.status) {
    case "active":
      return { cls: "active", pill: "blue", label: t("goal.st.active") };
    case "paused":
      return { cls: "paused", pill: "", label: t("goal.st.paused") };
    case "blocked":
      return { cls: "blocked", pill: "red", label: t("goal.st.blocked") };
    case "complete":
      return { cls: "complete", pill: "ok", label: t("goal.st.complete") };
    default:
      return { cls: "", pill: "", label: g.status };
  }
}

export function goalBlockedCodeLabel(code?: string): string {
  if (!code) return "";
  const k = `goal.code.${code}` as Key;
  const v = t(k);
  return v === k ? code : v;
}

/** Sticky bar at the top of a conversation when a long-horizon goal exists. */
export function GoalBanner({ sessionId, agentId }: { sessionId: string; agentId?: string }) {
  const goalsTick = useStore((s) => s.goalsTick);
  const desktopTier = useStore((s) => s.tier === "desktop");
  const [goal, setGoal] = useState<Goal | null>(null);
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let live = true;
    API.goal(sessionId)
      .then((r) => live && setGoal(r.goal ?? null))
      .catch(() => live && setGoal(null));
    return () => {
      live = false;
    };
  }, [sessionId, goalsTick]);

  if (!goal) {
    return editing ? <GoalDialog sessionId={sessionId} agentId={agentId} onClose={() => setEditing(false)} /> : null;
  }

  const tone = goalTone(goal);
  const budgetPct = goalBudgetPct(goal);
  const doneSet = new Set((goal.completedCriteria ?? []).map((c) => c.trim().toLowerCase()));
  const criteria = goal.criteria ?? [];
  const doneCount = criteria.filter((c) => doneSet.has(c.trim().toLowerCase())).length;
  const checkpoints = goal.checkpoints ?? [];
  const needsReauth = goal.status === "active" && !goal.authorized;

  const act = async (fn: () => Promise<unknown>, okMsg?: string) => {
    if (busy) return;
    setBusy(true);
    try {
      const res = (await fn()) as { goal?: Goal } | void;
      if (res && typeof res === "object" && "goal" in res) setGoal(res.goal ?? null);
      if (okMsg) toast(okMsg);
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  const clear = async () => {
    if (busy) return;
    if (!(await confirmDialog({ text: t("goal.clearConfirm"), danger: true }))) return;
    await act(async () => {
      await API.clearGoal(sessionId);
      setGoal(null);
    }, t("goal.clearedToast"));
  };

  return (
    <>
      <div className={"gbar " + tone.cls}>
        <div className="gbar-row">
          <span className="gbar-ic" aria-hidden>
            {needsReauth ? <ShieldAlert size={16} /> : goal.status === "blocked" ? <AlertTriangle size={16} /> : goal.status === "complete" ? <CheckCircle2 size={16} /> : <Target size={16} />}
          </span>
          <div className="gbar-main">
            <div className="gbar-top">
              <span className={"pill " + tone.pill}>{tone.label}</span>
              <span className="gbar-title" title={goal.objective}>
                {goal.objective}
              </span>
              {goal.evidence?.length ? <span className="pill ok">{t("verify.machine")}</span> : null}
              {goal.verified && <span className="pill ok">{t("goal.verified")}</span>}
            </div>
            <div className="gbar-stats">
              <span>{t("goal.roundsStat", { r: goal.rounds, max: goal.maxRounds })}</span>
              {(goal.budget?.maxUsd || (goal.spentUsd ?? 0) > 0) && (
                <span>
                  {fmtUsd(goal.spentUsd ?? 0)}
                  {goal.budget?.maxUsd ? ` / ${fmtUsd(goal.budget.maxUsd)}` : ""}
                </span>
              )}
              {(goal.budget?.maxTokens || (goal.spentTokens ?? 0) > 0) && (
                <span>
                  {kfmt(goal.spentTokens ?? 0)}
                  {goal.budget?.maxTokens ? ` / ${kfmt(goal.budget.maxTokens)}` : ""} tok
                </span>
              )}
              {(goal.budget?.maxMinutes || (goal.elapsedSec ?? 0) > 0) && (
                <span>
                  {fmtElapsed(goal.elapsedSec ?? 0)}
                  {goal.budget?.maxMinutes ? ` / ${goal.budget.maxMinutes}m` : ""}
                </span>
              )}
              <span title={t("goal.budgetHint")}>{t("goal.budgetUsed", { pct: budgetPct })}</span>
              {criteria.length > 0 && <span>{t("goal.criteriaStat", { done: doneCount, total: criteria.length })}</span>}
            </div>
            {criteria.length > 0 && <div className="gbar-prog" aria-hidden>
              <div className="gbar-bar" style={{ width: `${(doneCount / criteria.length) * 100}%` }} />
            </div>}
          </div>
          <div className="gbar-acts">
            {needsReauth && desktopTier && (
              <button className="btn pri" type="button" disabled={busy} onClick={() => void act(() => API.authorizeGoal(sessionId), t("goal.authorizedToast"))}>
                <Play size={12} />
                {t("goal.reauthBtn")}
              </button>
            )}
            {goal.status === "active" && goal.authorized && (
              <button className="btn" type="button" disabled={busy} onClick={() => void act(() => API.pauseGoal(sessionId), t("goal.pausedToast"))}>
                <Pause size={12} />
                {t("panel.pause")}
              </button>
            )}
            {(goal.status === "paused" || goal.status === "blocked") && desktopTier && (
              <button className="btn pri" type="button" disabled={busy} onClick={() => void act(() => API.resumeGoal(sessionId), t("goal.resumedToast"))}>
                <Play size={12} />
                {t("panel.resume")}
              </button>
            )}
            <button
              className="ix"
              type="button"
              aria-expanded={open}
              aria-label={open ? t("goal.hideDetails") : t("goal.showDetails")}
              title={open ? t("goal.hideDetails") : t("goal.showDetails")}
              onClick={() => setOpen(!open)}
            >
              {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
            </button>
            {desktopTier && (
              <>
                <button className="ix" type="button" disabled={busy} aria-label={t("goal.edit")} title={t("goal.edit")} onClick={() => setEditing(true)}>
                  <Pencil size={13} />
                </button>
                <button className="ix" type="button" disabled={busy} aria-label={t("goal.clear")} title={t("goal.clear")} onClick={() => void clear()}>
                  <Trash2 size={13} />
                </button>
              </>
            )}
          </div>
        </div>

        {open && (
          <div className="gbar-det">
            {goal.status === "blocked" && (goal.blockedReason || goal.blockedDetail) && (
              <div className="gbar-blocked">
                <b>{goalBlockedCodeLabel(goal.blockedReason) || t("goal.st.blocked")}</b>
                {goal.blockedDetail ? ` · ${goal.blockedDetail}` : ""}
              </div>
            )}
            {goal.status === "complete" && goal.summary && (
              <div>
                <div className="gbar-sec-h">{t("goal.summary")}</div>
                <div className="gbar-verify">{goal.summary}</div>
              </div>
            )}
            {criteria.length > 0 && (
              <div>
                <div className="gbar-sec-h">{t("goal.criteriaTitle", { done: doneCount, total: criteria.length })}</div>
                <div className="gbar-crit">
                  {criteria.map((c, i) => {
                    const checked = doneSet.has(c.trim().toLowerCase());
                    return (
                      <div key={i} className={"gbar-ck" + (checked ? " done" : "")}>
                        {checked ? <CheckCircle2 size={13} /> : <Circle size={13} />}
                        <span>{c}</span>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
            {goal.verify && (
              <div>
                <div className="gbar-sec-h">{t("goal.verifyLabel")}</div>
                <div className="gbar-verify">{goal.verify}</div>
              </div>
            )}
            {checkpoints.length > 0 && (
              <div>
                <div className="gbar-sec-h">{t("goal.checkpointsTitle", { n: checkpoints.length })}</div>
                <div className="gbar-cps">
                  {checkpoints.slice().reverse().map((cp, i) => (
                    <div key={`${cp.round}-${cp.at}-${i}`} className="gbar-cp">
                      <span className="gbar-cp-r">#{cp.round}</span>
                      <div className="gbar-cp-b">
                        <span>{cp.summary}</span>
                        <div className="gbar-cp-m">
                          {cp.verified && <span className="pill ok">{t("goal.verified")}</span>}
                          {cp.completedCriteria && cp.completedCriteria.length > 0 && (
                            <span>{t("goal.ev.criteriaDone", { n: cp.completedCriteria.length })}</span>
                          )}
                          {cp.tokens ? <span>{kfmt(cp.tokens)} tok</span> : null}
                          {cp.usd ? <span>{fmtUsd(cp.usd)}</span> : null}
                          {cp.at && <span>{ago(cp.at)}</span>}
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </div>
      {editing && (
        <GoalDialog
          sessionId={sessionId}
          agentId={agentId || goal.agent}
          initial={goal}
          onSaved={(g) => setGoal(g)}
          onClose={() => setEditing(false)}
        />
      )}
    </>
  );
}

/** Modal to configure or edit a session's long-horizon autonomous goal. */
export function GoalDialog({
  sessionId,
  agentId,
  initial,
  onSaved,
  onClose,
}: {
  sessionId: string;
  agentId?: string;
  initial?: Goal | null;
  onSaved?: (g: Goal) => void;
  onClose: () => void;
}) {
  const [existing, setExisting] = useState<Goal | null>(initial ?? null);
  const [loading, setLoading] = useState(initial === undefined);
  const dirtyRef = useRef(false);
  const [objective, setObjective] = useState(initial?.objective ?? "");
  const [maxRounds, setMaxRounds] = useState(String(initial?.maxRounds ?? 10));
  const [maxUsd, setMaxUsd] = useState(initial?.budget?.maxUsd ? String(initial.budget.maxUsd) : "");
  const [maxTokens, setMaxTokens] = useState(initial?.budget?.maxTokens ? String(initial.budget.maxTokens) : "");
  const [maxMinutes, setMaxMinutes] = useState(initial?.budget?.maxMinutes ? String(initial.budget.maxMinutes) : "");
  const [criteriaText, setCriteriaText] = useState((initial?.criteria ?? []).join("\n"));
  const [verify, setVerify] = useState(initial?.verify ?? "");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (initial !== undefined) return;
    let live = true;
    setLoading(true);
    API.goal(sessionId)
      .then((r) => {
        if (!live) return;
        const g = r.goal ?? null;
        setExisting(g);
        if (g && !dirtyRef.current) {
          setObjective(g.objective ?? "");
          setMaxRounds(String(g.maxRounds ?? 10));
          setMaxUsd(g.budget?.maxUsd ? String(g.budget.maxUsd) : "");
          setMaxTokens(g.budget?.maxTokens ? String(g.budget.maxTokens) : "");
          setMaxMinutes(g.budget?.maxMinutes ? String(g.budget.maxMinutes) : "");
          setCriteriaText((g.criteria ?? []).join("\n"));
          setVerify(g.verify ?? "");
        }
      })
      .catch(() => {})
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, [sessionId, initial]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      if (e.key === "Escape") {
        e.preventDefault();
        if (!busy) onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, busy]);

  const submit = async () => {
    if (busy || loading) return;
    const obj = objective.trim();
    if (!obj) {
      setErr(t("goal.errObjective"));
      return;
    }
    const rounds = Math.max(1, Math.min(100, Math.round(Number(maxRounds) || 10)));
    const usd = maxUsd.trim() ? Number(maxUsd) : 0;
    const toks = maxTokens.trim() ? Math.round(Number(maxTokens)) : 0;
    const mins = maxMinutes.trim() ? Math.round(Number(maxMinutes)) : 0;
    if ((maxUsd.trim() && (isNaN(usd) || usd < 0)) || (maxTokens.trim() && (isNaN(toks) || toks < 0)) || (maxMinutes.trim() && (isNaN(mins) || mins < 0))) {
      setErr(t("goal.errBudget"));
      return;
    }
    const criteria = criteriaText
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    const body: SetGoalInput = {
      objective: obj,
      maxRounds: rounds,
      agent: agentId || existing?.agent || undefined,
      budget: usd || toks || mins ? { ...(usd ? { maxUsd: usd } : {}), ...(toks ? { maxTokens: toks } : {}), ...(mins ? { maxMinutes: mins } : {}) } : undefined,
      criteria: criteria.length ? criteria : undefined,
      verify: verify.trim() || undefined,
      authorize: true,
    };
    setBusy(true);
    setErr("");
    try {
      const res = await API.setGoal(sessionId, body);
      toast(t("goal.savedToast"));
      if (res.goal) onSaved?.(res.goal);
      onClose();
    } catch (e) {
      setErr(errMsg(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Dialog onClose={() => !busy && onClose()} className="gdlg-modal" label={existing ? t("goal.editTitle") : t("goal.newTitle")}>
        <div className="mhd">
          <h3>{existing ? t("goal.editTitle") : t("goal.newTitle")}</h3>
          <button className="ix" type="button" aria-label={t("common.close")} onClick={() => !busy && onClose()}>
            <X size={14} />
          </button>
        </div>
        <div className="mbd">
          <p className="small" style={{ margin: "2px 0 10px" }}>
            {t("goal.dialogDesc")}
          </p>
          <label className="fl" htmlFor="goal-obj">
            {t("goal.objectiveLabel")}
          </label>
          <textarea
            id="goal-obj"
            className="fi sm"
            rows={3}
            autoFocus
            disabled={loading || busy}
            value={objective}
            placeholder={t("goal.objectivePh")}
            onChange={(e) => {
              dirtyRef.current = true;
              setObjective(e.target.value);
            }}
            onKeyDown={(e) => {
              if (!isComposing(e) && e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                void submit();
              }
            }}
          />

          <div className="gdlg-grid">
            <div className="gdlg-field">
              <label htmlFor="goal-rounds">{t("goal.maxRoundsLabel")}</label>
              <input id="goal-rounds" className="fi sm" type="number" min={1} max={100} disabled={loading || busy} value={maxRounds} onChange={(e) => { dirtyRef.current = true; setMaxRounds(e.target.value); }} />
            </div>
            <div className="gdlg-field">
              <label htmlFor="goal-usd">{t("goal.maxUsdLabel")}</label>
              <input id="goal-usd" className="fi sm" type="number" min={0} step="0.1" disabled={loading || busy} placeholder={t("goal.unlimitedPh")} value={maxUsd} onChange={(e) => { dirtyRef.current = true; setMaxUsd(e.target.value); }} />
            </div>
            <div className="gdlg-field">
              <label htmlFor="goal-tok">{t("goal.maxTokensLabel")}</label>
              <input id="goal-tok" className="fi sm" type="number" min={0} step="10000" disabled={loading || busy} placeholder={t("goal.unlimitedPh")} value={maxTokens} onChange={(e) => { dirtyRef.current = true; setMaxTokens(e.target.value); }} />
            </div>
            <div className="gdlg-field">
              <label htmlFor="goal-min">{t("goal.maxMinutesLabel")}</label>
              <input id="goal-min" className="fi sm" type="number" min={0} step="5" disabled={loading || busy} placeholder={t("goal.unlimitedPh")} value={maxMinutes} onChange={(e) => { dirtyRef.current = true; setMaxMinutes(e.target.value); }} />
            </div>
          </div>

          <label className="fl" htmlFor="goal-crit" style={{ marginTop: 12, display: "block" }}>
            {t("goal.criteriaInputLabel")}
          </label>
          <textarea
            id="goal-crit"
            className="fi sm"
            rows={3}
            disabled={loading || busy}
            value={criteriaText}
            placeholder={t("goal.criteriaPh")}
            onChange={(e) => {
              dirtyRef.current = true;
              setCriteriaText(e.target.value);
            }}
          />

          <label className="fl" htmlFor="goal-verify" style={{ marginTop: 10, display: "block" }}>
            {t("goal.verifyLabel")}
          </label>
          <input
            id="goal-verify"
            className="fi sm"
            disabled={loading || busy}
            value={verify}
            placeholder={t("goal.verifyPh")}
            onChange={(e) => {
              dirtyRef.current = true;
              setVerify(e.target.value);
            }}
            onKeyDown={(e) => {
              if (!isComposing(e) && e.key === "Enter") {
                e.preventDefault();
                void submit();
              }
            }}
          />

          {err && (
            <div className="small" style={{ color: "var(--danger-text)", marginTop: 8 }}>
              {err}
            </div>
          )}

          <div className="mft">
            <button className="btn ghost" type="button" disabled={busy} onClick={onClose}>
              {t("common.cancel")}
            </button>
            <button className="btn pri" type="button" disabled={loading || busy || !objective.trim()} onClick={() => void submit()}>
              {busy || loading ? <span className="spin sm" /> : <Target size={13} />}
              {existing ? t("goal.updateBtn") : t("goal.startBtn")}
            </button>
          </div>
        </div>
      </Dialog>
    </>
  );
}
