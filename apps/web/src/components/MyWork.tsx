import { useState } from "react";
import { API, teamOf, type WorkItem } from "../api";
import { t, type Key } from "../i18n";
import { usePolling } from "../lib/usePolling";
import { errMsg } from "../lib/errors";
import { getState, setDraftState, refreshNudges, openAssistant, openSession, openSubRun, toastError, useStore } from "../store";
import { Head } from "./settings/Head";
import "../styles/my-work.css";

const label = (key: string) => t(`jobs.${key}` as Key);
const groups = ["focus", "open", "history"] as const;
function group(item: WorkItem) {
  if (["failed", "blocked", "approval", "review", "attention", "authorize", "returned", "reported"].includes(item.status)) return "focus";
  if (["resolved", "replied", "accepted", "cancelled", "done", "complete"].includes(item.status)) return "history";
  return "open";
}

function Evidence({ item }: { item: WorkItem }) {
  const [details, setDetails] = useState<Record<number, string>>();
  const [pending, setPending] = useState(false);
  const entries = item.evidence ?? [];
  if (!entries.length) return null;
  const read = async () => {
    if (pending || details) return;
    setPending(true);
    try {
      const { events } = await API.events(item.session, entries[0].seq - 1);
      const bySeq = new Map(events.map((e) => [e.seq, e]));
      const results: Record<number, string> = {};
      for (const x of entries) {
        const ev = bySeq.get(x.seq);
        if (ev?.type !== "tool/result" || ev.data?.name !== x.name || typeof ev.data.content !== "string") continue;
        const value: string = ev.data.content;
        results[x.seq] = value.length > 2000 ? value.slice(0, 2000) + "…" : value;
      }
      setDetails(results);
    } catch (e) {
      toastError(e);
    } finally {
      setPending(false);
    }
  };
  return <details onToggle={(e) => { if (e.currentTarget.open) void read(); }}>
    <summary>{t("jobs.proof")} · {entries.length}</summary>
    {pending && <p>{t("jobs.load")}</p>}
    {entries.map((x) => <div key={x.seq}>#{x.seq} · {x.name} {x.failed && label("failed")}
      {details?.[x.seq] && <p>{details[x.seq]}</p>}
    </div>)}
  </details>;
}

export function MyWork() {
  const id = useStore((s) => Object.values(s.agents).find((a) => a.kind === "assistant" && !a.ephemeral && teamOf(a) === s.team)?.id);
  return id ? <WorkList key={id} id={id} /> : <div className="empty"><button className="btn" onClick={() => void openAssistant()}>{t("jobs.start")}</button></div>;
}

function WorkList({ id }: { id: string }) {
  const nudges = useStore((s) => s.nudges);
  const inbox = nudges.filter((n) => n.agent === id && n.status === "unread");
  const ack = async (key: string, action: "seen" | "snooze" | "dismiss") => {
    try {
      await API.ackNudge(key, action);
      await refreshNudges();
    } catch (e) {
      toastError(e);
    }
  };
  const [items, setItems] = useState<WorkItem[]>();
  const [error, setError] = useState("");
  const [tab, setTab] = useState<typeof groups[number]>();
  const [busy, setBusy] = useState(false);
  const refresh = usePolling(async () => {
    try {
      setItems((await API.work(id)).items);
      setError("");
    } catch (e) {
      setError(errMsg(e));
      throw e;
    }
  }, 10000);
  const selected = tab ?? groups.find((g) => items?.some((i) => group(i) === g)) ?? "focus";
  const rows = items?.filter((i) => group(i) === selected);
  const retry = (i: WorkItem) => {
    // Opening a draft never schedules work or overwrites an unsent edit.
    if (!getState().drafts[i.session]) setDraftState(i.session, t("jobs.retryDraft", { seq: String(i.seq) }));
    openSession(i.session);
  };
  const review = async (i: WorkItem, decision: "accepted" | "returned" | "resolved") => {
    setBusy(true);
    try {
      if (i.child && decision !== "resolved") await API.reviewDelivery(i.session, i.child, decision);
      else await API.reviewWork(id, i, decision);
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
      refresh();
    }
  };
  return <>
    <Head title={t("jobs.title")} sub={t("jobs.note")} />
    <div className="my-work">
      {inbox.map((n) => <article key={n.id}>
        <strong>{n.title}</strong>
        <p>{n.body}</p>
        <footer>
          {!n.source?.startsWith("daily:") && <button className="btn sm" onClick={() => { void ack(n.id, "seen"); openSession(n.session); }}>{t("hb.open")}</button>}
          <button className="btn sm" onClick={() => void ack(n.id, "snooze")}>{t("hb.snooze1h")}</button>
          <button className="btn sm" onClick={() => void ack(n.id, "dismiss")}>{t("hb.dismiss")}</button>
        </footer>
      </article>)}
      <div className="seg">
        {groups.map((g) => <button key={g} type="button" aria-pressed={g === selected} onClick={() => setTab(g)}>{label(g)} · {items?.filter((i) => group(i) === g).length ?? 0}</button>)}
      </div>
      {error && <p role="alert">{error} <button className="btn sm" onClick={refresh}>{t("common.retry")}</button></p>}
      {!error && !rows?.length && <p className="empty">{items ? t("jobs.empty") : t("jobs.load")}</p>}
      {rows?.map((i) => <article key={i.session + "/" + i.id}>
        <div className="small muted">
          <strong>{label(i.status)}</strong> · {label(i.kind)} {i.owner && " · " + i.owner}
          {i.updated && !i.updated.startsWith("0001") && " · " + new Date(i.updated).toLocaleString()}
        </div>
        <h3>{i.title}</h3>
        {i.detail && <p>{i.detail}</p>}
        {i.criteria?.map((x) => <div key={x}>• {x}</div>)}
        {i.due && <p>{t("jobs.due")} · {new Date(i.due).toLocaleString()}</p>}
        {i.receipt && <p>{i.receipt.model && i.receipt.model + " · "}{!!i.receipt.elapsedMs && (i.receipt.elapsedMs / 1000).toFixed(1) + " s · "}{t("jobs.calls")} · {i.receipt.calls} · {i.receipt.tokens} tokens {i.receipt.unpriced ? "" : " · $" + i.receipt.usd.toFixed(4)}</p>}
        <Evidence key={i.seq} item={i} />
        <footer>
          <button className="btn sm" onClick={() => openSession(i.session)}>{t("jobs.source")}</button>
          {i.child && <button className="btn sm" onClick={() => { openSession(i.session); openSubRun(i.child!); }}>{t("jobs.child")}</button>}
          {!!i.seq && ["failed", "blocked", "returned"].includes(i.status) && ["followup", "request", "delegation"].includes(i.kind) && <>
            <button className="btn sm" disabled={busy} onClick={() => retry(i)}>{t("jobs.retry")}</button>
            <button className="btn sm" disabled={busy} onClick={() => void review(i, "resolved")}>{t("jobs.resolve")}</button>
          </>}
          {["review", "replied"].includes(i.status) && <>
            <button className="btn sm" disabled={busy} onClick={() => void review(i, "returned")}>{t("jobs.return")}</button>
            <button className="btn sm pri" disabled={busy} onClick={() => void review(i, "accepted")}>{t("jobs.accept")}</button>
          </>}
        </footer>
      </article>)}
    </div>
  </>;
}
