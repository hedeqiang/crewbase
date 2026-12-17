import { useMemo, useState } from "react";
import { API, type BoardView, type GitFileDiff } from "../api";
import { t, uiLocale } from "../i18n";
import { affectedTasks, boardProgress, deliveryBrief, deliveryTotals, elapsedRun, linkedTask, reviewState } from "../lib/delivery";
import { project, type SubRun } from "../projection";
import { modeLabel } from "../format";
import { Markdown } from "./Markdown";
import { confirmDialog } from "./Confirm";
import { getState, loadSession, openSubRun, toastError, useStore } from "../store";

export function BoardProgress({ board }: { board: BoardView | null }) {
  const p = board && boardProgress(board.tasks);
  if (!p) return null;
  return (
    <div className="delivery-progress small">
      <b>{t("sub.progress")} · {t(`sub.progress.${p.state}`)}</b>
      <span className="muted">{p.done}/{p.total}</span>
      {!!p.blocked && <span className="errt">{t("sub.blockedCount", { n: p.blocked })}</span>}
    </div>
  );
}

export function DeliverySummary({ run, board }: { run: SubRun; board: BoardView | null }) {
  const task = linkedTask(board, run);
  const affected = affectedTasks(board, run);
  const cost = run.receipt;
  const elapsed = elapsedRun(run);
  return (
    <>
      {run.taskId && <span className="small">#{run.taskId} {task ? task.title + " · " + t(`board.st.${task.status}`) : t("sub.unlinked")}</span>}
      <span className="small muted">
        {[
          elapsed,
          cost && (cost.estimated ? "≈ " : "") + cost.tokens + " tokens",
          cost && (cost.unpriced ? t("sub.partial") : "$" + cost.usd.toFixed(5)),
          run.stop === "completed" && run.callId && t(`sub.review.${reviewState(run)}`),
        ].filter(Boolean).join(" · ")}
      </span>
      {cost?.branch && <code className="small">{cost.branch}</code>}
      {run.diagnostic && run.stop !== "completed" && <span className="small errt srtask">{run.diagnostic}</span>}
      {!!affected.length && <span className="small errt">{t("sub.affected", { tasks: affected.map((x) => "#" + x.id + " " + x.title).join(", ") })}</span>}
    </>
  );
}

export function DeliveryHistory({ chain, run }: { chain: SubRun[]; run: SubRun }) {
  const events = useStore((s) => s.events[run.parentSession ?? ""]);
  const brief = useMemo(() => deliveryBrief(events ?? [], run), [events, run]);
  const totals = deliveryTotals(chain);
  const index = chain.indexOf(run);
  const previous = chain[index - 1];
  const reason = previous?.reviews?.find((v) => v.seq === run.revision?.reviewSeq);
  return (
    <div className="delivery-history small">
      {brief.length > 60 || brief.includes("\n") ? (
        <details className="delivery-brief">
          <summary>{t("sub.original")} · {brief.slice(0, 40)}…</summary>
          <div className="delivery-note">{brief}</div>
        </details>
      ) : <b className="srtask">{brief}</b>}
      {chain.length > 1 && (
        <>
          <div className="delivery-versions" role="group" aria-label={t("sub.versions")}>
            {chain.map((v, i) => (
              <button key={v.session} type="button" aria-pressed={v === run} onClick={() => openSubRun(v.session)}>
                {t("sub.version", { n: i + 1 })}{i + 1 === chain.length && " · " + t("sub.latest")}
              </button>
            ))}
          </div>
          <div className="muted">
            {t("sub.totals", { n: chain.length - 1, time: totals.active, tokens: totals.tokens.toLocaleString(uiLocale()) })}
            <div>
              {totals.elapsed && t("sub.totalElapsed", { time: totals.elapsed }) + " · "}
              {totals.partial ? t("sub.partial") : t("sub.totalCost", { cost: "$" + totals.usd.toFixed(5) })}
            </div>
          </div>
          {reason?.note && <div className="delivery-note">{t("sub.requestedBy", { name: reason.name })} · {reason.note}</div>}
        </>
      )}
    </div>
  );
}

export function DeliveryAnswer({ run }: { run: SubRun }) {
  const events = useStore((s) => s.events[run.session]);
  const error = useStore((s) => s.loadErr[run.session]);
  const answer = useMemo(() => {
    if (!events || run.stop !== "completed" || !run.receipt?.answerSeq) return "";
    const seq = String(run.receipt.answerSeq);
    for (const item of project(events).items) {
      if (item.k !== "turn" || item.agent !== run.child || item.superseded) continue;
      for (const part of item.parts) {
        if (part.k === "msg" && part.it.id === seq) return part.it.text;
      }
    }
  }, [events, run]);
  if (run.stop !== "completed") return null;
  if (error) return <p className="small errt">{error}</p>;
  if (!events) return <span className="small muted">{t("sub.loading")}</span>;
  return answer ? <div className="delivery-answer mt"><Markdown text={answer} /></div>
    : <span className="small errt">{t("sub.noAnswer")}</span>;
}

export function ReviewDelivery({ run, parent, latest }: { run: SubRun; parent: string; latest: SubRun }) {
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState<string | null>(null);
  const viewer = useStore((s) => s.tier === "viewer" || s.me?.role === "viewer");
  const member = useStore((s) => s.me?.id || (s.tier === "desktop" ? "owner" : ""));
  const helper = useStore((s) => s.agents[run.child]?.name ?? run.child);
  if (run.stop !== "completed" || !run.callId || run.parentSession !== parent) return null;
  const mine = run.reviews?.find((v) => v.member === member);
  const returned = mine?.decision === "returned";
  const canRevise = !!run.revision && !!run.receipt?.answerSeq;
  const decide = async (decision: "accepted" | "returned") => {
    if (busy || (decision === "returned" && !note?.trim())) return;
    setBusy(true);
    try {
      await API.reviewDelivery(parent, run.session, decision, note?.trim());
      await loadSession(parent);
      setNote(null);
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  const revise = async () => {
    if (busy || !mine?.seq || !run.revision) return;
    const target = run.ephemeral ? t("sub.temporary") : helper;
    const mode = run.revision.mode === "read-only" ? t("teams.readOnly") : modeLabel(run.revision.mode);
    if (!(await confirmDialog({ text: t("sub.revision.confirm", { target, mode, note: mine.note ?? "" }), ok: t("sub.revise") }))) return;
    setBusy(true);
    try {
      const next = await API.reviseDelivery(parent, run.session, mine.seq);
      await loadSession(parent);
      if (getState().subView === run.session && getState().current === parent) openSubRun(next.childSession);
    } catch (e) {
      toastError(e);
      await loadSession(parent);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="delivery-review small">
      <b>{t(`sub.review.${reviewState(run)}`)}</b>
      {run.reviews?.map((v) => (
        <div key={v.member}>
          <span className="muted">{v.name} · {t(`sub.review.${v.decision}`)} · {new Date(v.time).toLocaleString(uiLocale())}</span>
          {v.note && <div className="delivery-note">{v.note}</div>}
        </div>
      ))}
      {latest !== run ? (
        <button className="linkbtn" type="button" onClick={() => openSubRun(latest.session)}>{t("sub.viewLatest")}</button>
      ) : !viewer && (note !== null ? (
        <>
          <textarea className="fi sm" autoFocus value={note} maxLength={2000} disabled={busy}
            placeholder={t("sub.feedback")} aria-label={t("sub.feedback")} onChange={(e) => setNote(e.target.value)} />
          <div className="muted">{t("sub.review.hint")}</div>
          <div className="delivery-actions">
            <button className="btn sm pri" type="button" disabled={busy || !note.trim()} onClick={() => void decide("returned")}>{t("sub.saveReturn")}</button>
            <button className="btn sm ghost" type="button" disabled={busy} onClick={() => setNote(null)}>{t("common.cancel")}</button>
          </div>
        </>
      ) : (
        <>
          {returned && mine.note && <div className="muted">{t(canRevise ? "sub.revision.hint" : "sub.revision.unavailable")}</div>}
          <div className="delivery-actions">
            {returned && mine.note && canRevise && <button className="btn sm pri" type="button" disabled={busy} onClick={() => void revise()}>{t("sub.revise")}</button>}
            {mine?.decision !== "accepted" && <button className="btn sm" type="button" title={t("sub.acceptHint")} disabled={busy} onClick={() => void decide("accepted")}>{t("sub.accept")}</button>}
            <button className="btn sm ghost" type="button" disabled={busy} onClick={() => setNote(mine?.note ?? "")}>{t(returned ? "sub.editFeedback" : "sub.return")}</button>
          </div>
        </>
      ))}
    </div>
  );
}

// Read-only, on demand. A worktree can be reused after delivery, so show
// committed and pending changes separately and label both as current.
export function DeliveryDiff({ agent, worktree }: { agent: string; worktree: string }) {
  const [files, setFiles] = useState<GitFileDiff[][] | null>(null);
  const [busy, setBusy] = useState(false);
  const toggle = async () => {
    if (files) return setFiles(null);
    setBusy(true);
    try {
      const result = await Promise.all(["range", "head"].map((side) => API.gitDiff(agent, { worktree, side })));
      setFiles(result.map((x) => x.files ?? []));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="delivery-diff small">
      <button className="btn sm ghost" type="button" disabled={busy} aria-expanded={!!files} onClick={() => void toggle()}>{t("sub.currentDiff")}</button>
      {files?.map((list, i) => (
        <div key={i}>
          <b>{t(i ? "sub.pendingDiff" : "sub.branchDiff")} · {list.length}</b>
          {list.map((f) => (
            <details key={f.path}>
              <summary>{f.path} +{f.added} −{f.removed}</summary>
              <pre>{f.binary ? t("sub.binary") : (f.hunks ?? []).map((h) => [h.header, ...h.lines.map((l) => l.k + l.t)].join("\n")).join("\n")}</pre>
            </details>
          ))}
        </div>
      ))}
    </div>
  );
}
