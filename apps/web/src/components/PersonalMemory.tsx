import "../styles/personal-memory.css";
import { useEffect, useRef, useState } from "react";
import { Bell, Check, Clock3, LockKeyhole, MessageSquare, Pause, Pencil, Play, Search, Trash2 } from "lucide-react";
import { MemAPI, type PersonalAction, type PersonalItem, type PersonalShelf } from "../api";
import { t, type Key, uiLocale } from "../i18n";
import { personalView } from "../lib/personalMemory";
import { openSession, toast, toastError, useStore } from "../store";
import { confirmDialog } from "./Confirm";
import { Skeleton } from "./Skeleton";
import { Avatar } from "./Avatar";

const labels: Record<PersonalItem["kind"], Key> = {
  project: "pm.project", episode: "pm.episode", experience: "pm.experience",
  preference: "pm.preference", profile: "pm.profile", decision: "pm.decision", fact: "pm.fact", pending: "pm.pending",
};

const success: Record<PersonalAction, Key> = {
  "enable-assist": "pm.assistOn", "disable-assist": "pm.assistOff",
  pause: "pm.pauseOK", resume: "pm.resumeOK", edit: "pm.editOK", snooze: "pm.snoozeOK",
  done: "pm.doneOK", clear: "pm.forgot", forget: "pm.forgot",
};

const dateLabel = (value: string) => new Date(value).toLocaleString(uiLocale(), {
  year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit",
});

function localMinute(value: string) {
  const date = new Date(value);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

type Change = (s: PersonalShelf, action: PersonalAction, item?: PersonalItem, text?: string, due?: string) => Promise<boolean>;

export function PersonalMemory() {
  const tick = useStore((s) => s.memoryTick);
  const team = useStore((s) => s.team);
  const agents = useStore((s) => s.agents);
  const [shelves, setShelves] = useState<PersonalShelf[] | null>(null);
  const target = useStore((s) => s.memoryTarget);
  const [selected, setSelected] = useState(target?.agent ?? "");
  const [turn, setTurn] = useState(target?.input);
  const [filter, setFilter] = useState("");
  const [pending, setPending] = useState(!!target?.pending);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 30000);
    return () => window.clearInterval(id);
  }, []);
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [retry, setRetry] = useState(0);
  const seq = useRef(0);
  useEffect(() => {
    const n = ++seq.current;
    MemAPI.personal().then(
      (data) => { if (n === seq.current) { setShelves(data); setFailed(false); } },
      () => { if (n === seq.current) setFailed(true); },
    );
  }, [tick, retry, team]);
  const change: Change = async (s, action, item, text, due) => {
    if (busy) return false;
    if (action === "done" && !(await confirmDialog({ text: t("pm.donePrompt"), ok: t("pm.done") }))) return false;
    if ((action === "forget" || action === "clear") && !(await confirmDialog({
      text: t(action === "clear" ? "pm.clearPrompt" : "pm.forgetPrompt", { name: s.name, n: s.items.length }),
      ok: t(action === "clear" ? "pm.clear" : "pm.forget"), danger: true,
    }))) return false;
    setBusy(true);
    const n = ++seq.current;
    try {
      const result = await MemAPI.changePersonal(s, action, item?.id, text, due);
      if (seq.current === n) setShelves(result);
      toast(t(success[action]), "success");
      return true;
    } catch (err) {
      toastError(err);
      setRetry((v) => v + 1);
      return false;
    } finally { setBusy(false); }
  };
  if (failed) return <div className="pm-empty" role="alert">{t("memp.loadFailed")} <button className="btn sm" onClick={() => setRetry((v) => v + 1)}>{t("common.retry")}</button></div>;
  if (!shelves) return <Skeleton kind="rows" />;
  // the seeded primary assistant's shelf reads as the agent does elsewhere
  const named = shelves.map((s) => (agents[s.agent]?.serverName === s.name ? { ...s, name: agents[s.agent].name } : s));
  const { available, focus, matches, total, waiting, searching } = personalView(
    named, team, selected, filter, pending, (kind) => t(labels[kind]), turn,
  );
  return (
    <div className="pm">
      <div className="pm-privacy"><LockKeyhole size={15} /><span>{t("pm.scope")}</span></div>
      {available.length === 0 ? <p className="pm-empty">{t("pm.noAgents")}</p> : (
        <>
          <div className="pm-filter">
            {available.length > 1 && <select aria-label={t("pm.agent")} value={focus?.agent ?? ""} onChange={(e) => { setTurn(undefined); setSelected(e.target.value); }}>
              <option value="">{t("pm.allAgents")}</option>
              {available.map((s) => <option key={s.agent} value={s.agent}>{s.name} · {s.items.length}{s.shared ? " · " + t("pm.shared") : s.paused ? " · " + t("pm.paused") : ""}</option>)}
            </select>}
            <label><Search size={15} /><input type="search" value={filter} placeholder={t("pm.search")} aria-label={t("pm.search")} onChange={(e) => setFilter(e.target.value)} /></label>
          </div>
          {!focus && available.filter((s) => s.status === "writeFailed" || s.status === "full").map((s) => (
            <button className="pm-health" key={s.agent} type="button" onClick={() => setSelected(s.agent)}>
              {s.name} · {t(s.status === "full" ? "pm.full" : "pm.writeFailed")}
            </button>
          ))}
          {focus && (
            <div className="pm-settings">
              {agents[focus.agent] && <Avatar agent={agents[focus.agent]} size={24} />}
              <b>{focus.name}</b>
              <span className="muted">{t(focus.shared ? "pm.shared" : focus.paused ? "pm.paused" : focus.assist ? "pm.enabled" : "pm.local")}</span>
              <button type="button" className="btn sm" disabled={busy || focus.shared} onClick={() => void change(focus, focus.paused ? "resume" : "pause")}>
                {focus.paused ? <Play size={13} /> : <Pause size={13} />}{t(focus.paused ? "pm.resume" : "pm.pause")}
              </button>
              <button type="button" className="btn sm" disabled={busy || !focus.items.length} onClick={() => void change(focus, "clear")}>{t("pm.clear")}</button>
              <label className="pm-assist">
                <input type="checkbox" disabled={busy || focus.shared || focus.paused} checked={focus.assist ?? false} onChange={() => void change(focus, focus.assist ? "disable-assist" : "enable-assist")} />
                <span>{t("pm.assist")}</span>
                <span className="muted">{t("pm.assistHint")}</span>
              </label>
              {focus.status && !focus.shared && !focus.paused && (
                <div className="pm-health" role={focus.status === "writeFailed" || focus.status === "full" ? "alert" : "status"}>
                  {t(`pm.${focus.status}`)}
                </div>
              )}
            </div>
          )}
          <div className="pm-kinds" role="group" aria-label={t("pm.filter")}>
            <button type="button" aria-pressed={!pending} onClick={() => setPending(false)}>{t("pm.all")} <span>{total}</span></button>
            <button type="button" aria-pressed={pending} onClick={() => setPending(true)}><Bell size={13} />{t("pm.pending")} <span>{waiting}</span></button>
            {searching && <span role="status">{t("pm.matched", { n: matches.length })}</span>}
          </div>
          {turn && <div className="pm-scope">
            <span>{t("pm.viewTurn")}</span>
            <button type="button" className="linkbtn" onClick={() => setTurn(undefined)}>{t("pm.otherTurns")}</button>
          </div>}
          {!matches.length ? (
            <div className="pm-empty">
              <b>{t(searching ? "memp.noMatch" : pending ? "pm.nonePending" : turn ? "pm.noTurn" : "pm.empty")}</b>
              {!searching && !turn && <p>{t(focus?.shared ? "pm.shared" : focus?.paused ? "pm.pauseOK" : pending ? "pm.pendingHint" : "pm.example")}</p>}
            </div>
          ) : (
            <div className="pm-list">
              {matches.map(({ item, shelf }) => <PersonalRow key={item.id} now={now} item={item} shelf={shelf} change={change} busy={busy} focus={() => setSelected(shelf.agent)} />)}
            </div>
          )}
          <p className="pm-foot">{t(focus ? "pm.notice" : "pm.manage")}</p>
        </>
      )}
    </div>
  );
}

function PersonalRow({ now, item, shelf, change, busy, focus }: { now: number; item: PersonalItem; shelf: PersonalShelf; change: Change; busy: boolean; focus: () => void }) {
  const [editing, setEditing] = useState<{ text: string; due: string; original: PersonalShelf } | null>(null);
  const due = item.due && !shelf.paused && !shelf.shared && Date.parse(item.due) <= now;
  return (
    <article className="pm-row">
      <div className="pm-by">
        <span className={"pm-tag" + (due ? " due" : "")}>{t(due ? "pm.due" : labels[item.kind])}</span>
        <button type="button" onClick={focus}>{shelf.name}</button>
        {(shelf.paused || shelf.shared) && <span>{t(shelf.shared ? "pm.shared" : "pm.paused")}</span>}
        <span>{t(item.source === "edited" ? "pm.edited" : item.source === "assisted" ? "pm.assisted" : "pm.auto")}</span>
        <time dateTime={item.saved}>{dateLabel(item.saved)}</time>
      </div>
      {editing ? (
        <form onSubmit={async (e) => {
          e.preventDefault();
          const nextDue = item.due && editing.due !== localMinute(item.due) ? new Date(editing.due).toISOString() : undefined;
          if (await change(editing.original, "edit", item, editing.text.trim(), nextDue)) setEditing(null);
        }}>
          <textarea autoFocus aria-label={t("pm.edit")} value={editing.text} maxLength={240} rows={3} onChange={(e) => setEditing({ ...editing, text: e.target.value })} onKeyDown={(e) => { if (e.key === "Escape") setEditing(null); }} />
          {item.due && (
            <label className="pm-scope">
              {t("pm.chooseDate")}
              <input type="datetime-local" value={editing.due} required
                min={editing.due !== localMinute(item.due) ? localMinute(new Date(now + 60000).toISOString()) : undefined}
                onChange={(e) => setEditing({ ...editing, due: e.target.value })} />
              <span>{t("pm.reviewNote")}</span>
            </label>
          )}
          {editing.original.revision !== shelf.revision && <div role="alert">{t("pm.changed")}</div>}
          <div className="pm-actions">
            <button className="btn sm" type="button" onClick={() => setEditing(null)}>{t("common.cancel")}</button>
            <button className="btn sm primary" disabled={busy || !editing.text.trim() || editing.original.revision !== shelf.revision}>{t("common.save")}</button>
          </div>
        </form>
      ) : (
        <>
          <p>{item.text}</p>
          {item.progress && <p className="pm-progress">{t("pm.progress")} · {item.progress}</p>}
          {item.due && <div className="pm-time"><Clock3 size={13} />{t("pm.review", { at: dateLabel(item.due) })}</div>}
          <div className={item.due ? "pm-actions pm-review" : "pm-actions"}>
            <button type="button" onClick={() => openSession(item.session)}><MessageSquare size={13} />{t("pm.origin")}</button>
            {item.due && <>
              <button type="button" disabled={busy} onClick={() => void change(shelf, "done", item)}><Check size={13} />{t("pm.done")}</button>
              <button type="button" disabled={busy} onClick={() => void change(shelf, "snooze", item)}><Clock3 size={13} />{t("pm.snooze")}</button>
            </>}
            <button type="button" disabled={busy} onClick={() => setEditing({ text: item.text, due: item.due ? localMinute(item.due) : "", original: shelf })}><Pencil size={13} />{t("pm.edit")}</button>
            <button type="button" disabled={busy} onClick={() => void change(shelf, "forget", item)}><Trash2 size={13} />{t("pm.forget")}</button>
          </div>
        </>
      )}
    </article>
  );
}
