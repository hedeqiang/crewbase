import { useEffect, useMemo, useState } from "react";
import { AlarmClock, ArrowUpRight, Bell, CalendarClock, CheckCircle2, Circle, CircleAlert, CircleDashed, CircleDot, ChevronRight, Clock3, FileText, LayoutDashboard, ListChecks, MessageSquarePlus, RefreshCw, Search, ShieldCheck, X } from "lucide-react";
import { API, desktop, teamOf, type AgentView, type WorkItem } from "../api";
import { getLang, t, type Key } from "../i18n";
import { dayLabel, hhmm, plainPreview } from "../format";
import { groups, overview, workTone, type Group } from "../lib/workbench";
import { usePolling } from "../lib/usePolling";
import { errMsg } from "../lib/errors";
import { getState, setDraftState, setState, newChat, refreshNudges, openAssistant, openSession, openSubRun, toastError, useStore } from "../store";
import { ListToggle } from "./Header";
import { Avatar } from "./Avatar";
import "../styles/my-work.css";

function label(key: string) {
  const id = `jobs.${key}` as Key;
  return t(id) === id ? key : t(id);
}

function StatusIcon({ status }: { status: string }) {
  const tone = workTone(status);
  const Icon = status === "approval" || status === "authorize" ? ShieldCheck :
    status === "scheduled" ? CalendarClock :
    { done: CheckCircle2, danger: CircleAlert, waiting: CircleDot, running: CircleDashed, quiet: Circle }[tone];
  return <Icon size={16} data-tone={tone} aria-hidden />;
}

function dueText(date: string) {
  const due = new Date(date);
  const tomorrow = new Date();
  tomorrow.setDate(tomorrow.getDate() + 1);
  if (tomorrow.toDateString() === due.toDateString()) return t("jobs.tomorrow") + " " + hhmm(date);
  if (due.getFullYear() !== tomorrow.getFullYear()) return due.toLocaleString(getLang(), { dateStyle: "medium", timeStyle: "short" });
  return dayLabel(date);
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
  return <details className="work-evidence" onToggle={(e) => { if (e.currentTarget.open) void read(); }}>
    <summary><ChevronRight size={13}/><FileText size={13}/>{t("jobs.proof")} · {entries.length}</summary>
    {pending && <p>{t("jobs.load")}</p>}
    {entries.map((x) => <div key={x.seq}>#{x.seq} · {x.name} {x.failed && label("failed")}
      {details && <p>{details[x.seq] || t("jobs.proofMissing")}</p>}
    </div>)}
  </details>;
}

export function MyWork() {
  const agent = useStore((s) => Object.values(s.agents).find((a) => a.kind === "assistant" && !a.ephemeral && teamOf(a) === s.team));
  const canAct = useStore((s) => s.tier !== "viewer" && !!s.teams.find((x) => x.id === s.team)?.canAct);
  return <>
    <header className={"chead work-head" + (desktop() ? "" : " web")}>
      <ListToggle className="lt" />
      <div className="who"><LayoutDashboard size={16} /><b className="nm">{t("jobs.title")}</b></div>
      {agent && canAct && <button className="btn sm" onClick={() => void newChat()}><MessageSquarePlus size={14}/>{t("list.newChat")}</button>}
    </header>
    {agent ? <WorkList key={agent.id} agent={agent} canAct={canAct} /> :
      <div className="feedintro">{canAct ? <button className="btn" onClick={() => void openAssistant()}>{t("jobs.start")}</button> : t("jobs.noAccess")}</div>}
  </>;
}

function Agenda({ active, schedule }: ReturnType<typeof overview>) {
  const summaries = useStore((s) => s.summaries);
  const [allPlans, setAllPlans] = useState(false);
  const [allDue, setAllDue] = useState(false);
  if (!active.length && !schedule.length) return null;
  return <aside className="work-agenda">
    {!!active.length && <section>
      <h2 title={t("jobs.taskNote")}><ListChecks size={17} />{t("jobs.progressTitle")}</h2>
      {active.slice(0, allPlans ? undefined : 3).map(({ session, rows, progress }) => {
        const { done, total } = progress;
        const current = rows.find((i) => i.status === "doing") ?? rows.find((i) => i.status !== "done");
        return <div key={session} className="work-plan">
          <button className="plan-link" title={t("jobs.viewPlan")} onClick={() => {
            openSession(session);
            setState({ panelOpen: true, panelTab: "task", subView: null });
          }}>
            <b>{summaries[session]?.topic || current?.title || t("jobs.sessionPlan")}</b>
            <ArrowUpRight size={15}/>
          </button>
          <div className="plan-count">
            <progress value={done} max={total} aria-label={t("jobs.progressTitle")} />
            <span>{t("jobs.progressCount", { done, total })}</span>
          </div>
          <ol>
            {rows.map((row) => <li key={row.id} title={label(row.status)}>
              <StatusIcon status={row.status} /><span data-tone={workTone(row.status)}>{row.title}</span>
            </li>)}
          </ol>
        </div>;
      })}
      {active.length > 3 && <button className="linkbtn" onClick={() => setAllPlans(!allPlans)}>{t(allPlans ? "jobs.less" : "jobs.plans")}</button>}
    </section>}
    {!!schedule.length && <section>
      <h2><CalendarClock size={16} />{t("jobs.schedule")}</h2>
      {schedule.slice(0, allDue ? undefined : 3).map((i) =>
        <button key={i.session + i.id} className="upcoming" onClick={() => openSession(i.session)}>
          <time dateTime={i.due}><Clock3 size={13} />{dueText(i.due!)}{Date.parse(i.due!) < Date.now() && <span>{t("jobs.overdue")}</span>}</time>
          <span>{i.title}</span>
        </button>)}
      {schedule.length > 3 && <button className="linkbtn" onClick={() => setAllDue(!allDue)}>{t(allDue ? "jobs.less" : "jobs.allDue")}</button>}
    </section>}
  </aside>;
}

function WorkList({ agent, canAct }: { agent: AgentView; canAct: boolean }) {
  const { id } = agent;
  const agents = useStore((s) => s.agents);
  const approvals = useStore((s) => s.approvals);
  const boardTick = useStore((s) => s.boardTick);
  const [query, setQuery] = useState("");
  const [limit, setLimit] = useState(25);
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
  useEffect(() => {
    const timer = setTimeout(refresh, 300);
    return () => clearTimeout(timer);
  }, [approvals, boardTick, refresh]);

  const data = useMemo(() => overview(items ?? []), [items]);
  const filter = query.trim().toLocaleLowerCase();
  const subset = filter ? overview(items?.filter((i) => [i.title, i.detail, i.owner, i.receipt?.model, label(i.status)].some((x) => x?.toLocaleLowerCase().includes(filter))) ?? []) : data;
  const selected: Group = tab ?? groups.find((g) => subset.buckets[g].length) ?? "focus";
  const rows = subset.buckets[selected];
  const date = new Date().toLocaleDateString(getLang(), { month: "long", day: "numeric", weekday: "long" });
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
  return <div className="my-work">
    <div className="work-page">
      <div className="work-heading">
        <button onClick={() => openSession(agent.session)} title={t("jobs.source")}>
          <Avatar agent={agent} size={30}/><strong>{agent.name}</strong>
        </button>
        <span>{date}</span>
        <button type="button" className="ib" title={t("jobs.refresh")} aria-label={t("jobs.refresh")} onClick={refresh}><RefreshCw size={15}/></button>
      </div>
      {!!inbox.length && <section className="work-notices" aria-label={t("hb.inboxTitle")}>
        {inbox.map((n) => <div key={n.id} className="work-notice">
          <Bell size={16}/><div><b>{n.title}</b><p>{n.body}</p></div>
          <div className="notice-actions">
            {!n.source?.startsWith("daily:") && <button className="btn sm" onClick={() => { void ack(n.id, "seen"); openSession(n.session); }}>{t("hb.open")}</button>}
            <button className="btn ghost sm" onClick={() => void ack(n.id, "snooze")}><AlarmClock size={14}/>{t("hb.snooze1h")}</button>
            <button className="ib" title={t("hb.dismiss")} aria-label={t("hb.dismiss")} onClick={() => void ack(n.id, "dismiss")}><X size={15}/></button>
          </div>
        </div>)}
      </section>}
      {error && <p role="alert">{error} <button className="btn sm" onClick={refresh}>{t("common.retry")}</button></p>}
      <div className="work-layout">
        <div className="work-main">
          <div className="work-tools">
            <div className="seg">
              {groups.map((g) => <button key={g} type="button" aria-pressed={g === selected} onClick={() => { setTab(g); setLimit(25); }}>
                {label(g)} <span>{subset.buckets[g].length}</span>
              </button>)}
            </div>
            <label className="search">
              <Search size={14}/>
              <input type="search" placeholder={t("jobs.search")} aria-label={t("jobs.search")} value={query} onChange={(e) => { setQuery(e.target.value); setTab(undefined); setLimit(25); }}/>
            </label>
          </div>
          {!error && !rows.length && <div className="work-empty">
            <ListChecks size={24}/>
            <strong>{!items ? t("jobs.load") : filter ? t("jobs.none") : t(selected === "focus" ? "jobs.emptyFocus" : selected === "history" ? "jobs.emptyHistory" : "jobs.emptyOpen")}</strong>
            {items && !items.length && !filter && canAct && <>
              <p>{t("jobs.emptyHint", { name: agent.name })}</p>
              <button className="btn" onClick={() => openSession(agent.session)}>{t("jobs.start")}</button>
            </>}
          </div>}
          {rows.slice(0, limit).map((i) => {
            const pending = i.kind === "approval" ? approvals.find((p) => p.agent === id && p.session === i.session && "approval:" + p.callId === i.id) : undefined;
            const canReview = canAct && ["review", "replied"].includes(i.status);
            return <article className="work-row" key={i.session + "/" + i.id}>
              <div className="work-meta">
                <StatusIcon status={i.status} />
                <strong data-tone={workTone(i.status)}>{label(i.status)}</strong>
                {i.kind !== i.status && <span>{label(i.kind)}</span>}
                {i.owner && <span>{agents[i.owner]?.name ?? i.owner}</span>}
                {i.updated && !i.updated.startsWith("0001") && <time dateTime={i.updated}>{dayLabel(i.updated)}</time>}
              </div>
              <h3>{pending?.summary || i.title}</h3>
              {i.detail && <p>{plainPreview(i.detail) || i.detail}</p>}
              {i.criteria?.map((x, index) => <div key={index}>• {x}</div>)}
              {i.due && <p className="work-due"><CalendarClock size={14}/>{t("jobs.due")} · {dueText(i.due)}</p>}
              {i.receipt && <p className="work-cost">{i.receipt.model && i.receipt.model + " · "}{!!i.receipt.elapsedMs && (i.receipt.elapsedMs / 1000).toFixed(1) + " s · "}{t("jobs.calls")} · {i.receipt.calls} · {i.receipt.tokens} tokens {i.receipt.unpriced ? "" : " · $" + i.receipt.usd.toFixed(4)}</p>}
              <Evidence key={i.seq} item={i} />
              <footer>
                <button className={pending ? "btn sm pri" : "btn sm"} onClick={() => openSession(i.session)}>
                  {pending ? t("jobs.reviewAtSource") : t("jobs.source")}<ArrowUpRight size={13}/>
                </button>
                {i.child && <button className="btn sm" onClick={() => { openSession(i.session); openSubRun(i.child!); }}>{t("jobs.child")}</button>}
                {canAct && !!i.seq && ["failed", "blocked", "returned"].includes(i.status) && ["followup", "request", "delegation"].includes(i.kind) && <>
                  <button className="btn sm" disabled={busy} onClick={() => retry(i)}>{t("jobs.retry")}</button>
                  <button className="btn sm" disabled={busy} onClick={() => void review(i, "resolved")}>{t("jobs.resolve")}</button>
                </>}
                {canReview && <>
                  <button className="btn sm" disabled={busy} onClick={() => void review(i, "returned")}>{t("jobs.return")}</button>
                  <button className="btn sm pri" disabled={busy} onClick={() => void review(i, "accepted")}>{t("jobs.accept")}</button>
                </>}
              </footer>
            </article>;
          })}
          {rows.length > limit && <button className="btn sm" onClick={() => setLimit(limit + 25)}>{t("jobs.more")}</button>}
          {!!rows.length && <p className="work-footnote">{t("jobs.note")}</p>}
        </div>
        <Agenda {...data}/>
      </div>
    </div>
  </div>;
}
