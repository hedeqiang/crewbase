import { useState } from "react";
import { API, type BoardView, type GitFileDiff } from "../api";
import { t } from "../i18n";
import { affectedTasks, boardProgress, elapsedRun, linkedTask, reviewState } from "../lib/delivery";
import type { SubRun } from "../projection";
import { loadSession, toastError, useStore } from "../store";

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

export function ReviewDelivery({ run, parent }: { run: SubRun; parent: string }) {
  const [busy, setBusy] = useState(false);
  const viewer = useStore((s) => s.tier === "viewer");
  if (run.stop !== "completed" || !run.callId || run.parentSession !== parent) return null;
  const decide = async (decision: "accepted" | "returned") => {
    setBusy(true);
    try {
      await API.reviewDelivery(parent, run.session, decision);
      await loadSession(parent);
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="delivery-review small">
      <b>{t(`sub.review.${reviewState(run)}`)}</b>
      {run.reviews?.map((v) => <div key={v.member}>{v.name} · {t(`sub.review.${v.decision}`)} · {new Date(v.time).toLocaleString()}</div>)}
      {!viewer && (
        <>
          <div className="muted">{t("sub.review.hint")}</div>
          <button className="btn sm" type="button" disabled={busy} onClick={() => void decide("accepted")}>{t("sub.accept")}</button>
          <button className="btn sm ghost" type="button" disabled={busy} onClick={() => void decide("returned")}>{t("sub.return")}</button>
        </>
      )}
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
