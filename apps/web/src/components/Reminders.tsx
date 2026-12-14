import "../styles/reminders.css";
import { useState } from "react";
import { AlarmClock, Bell, ChevronDown, X } from "lucide-react";
import { API, teamOf, type Nudge } from "../api";
import { t } from "../i18n";
import { ago, dayLabel } from "../format";
import { openDesk, openSession, refreshNudges, toast, toastError, useStore } from "../store";
import { workAgent } from "../lib/lead";
import { Avatar } from "./Avatar";
import { Popover, useMenu } from "./Popover";

function Reminder({ item, close }: { item: Nudge; close?: () => void }) {
  const agent = useStore((s) => s.agents[item.agent]);
  const canAct = useStore((s) => s.tier !== "viewer" && !!s.teams.find((x) => x.id === teamOf(agent))?.canAct);
  const [busy, setBusy] = useState(false);
  const lead = useStore(workAgent);
  const daily = lead?.id === item.agent && item.source?.startsWith("daily:");
  const handle = async (action: "seen" | "acted" | "dismiss" | "snooze") => {
    if (busy) return;
    setBusy(true);
    try {
      await API.ackNudge(item.id, action, action === "snooze" ? 60 : undefined);
      if (action === "snooze") toast(t("hb.snoozedToast"));
      await refreshNudges();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  const open = () => {
    close?.();
    // A brief belongs to the Workbench. Keep it unread until explicitly
    // acknowledged there. Opening a follow-up returns to the original thread.
    if (daily) openDesk("work");
    else {
      openSession(item.session);
      if (canAct) void handle("acted");
    }
  };
  return <div className="work-notice">
    {close ? <Avatar agent={agent} size={27}/> : <Bell size={16}/>}
    <div>
      <div className="notice-title">
        <b>{item.title || agent?.name}</b>
        <time dateTime={item.time} title={dayLabel(item.time)}>{ago(item.time)}</time>
      </div>
      <p>{item.body}</p>
    </div>
    <div className="notice-actions">
      {(daily ? !!close : !!item.session) && <button type="button" className="btn sm" onClick={open}>{t(daily ? "jobs.title" : "hb.open")}</button>}
      {canAct && <>
        {daily && !close && <button type="button" className="btn sm" disabled={busy} onClick={() => void handle("seen")}>{t("jobs.seen")}</button>}
        <button type="button" className="btn ghost sm" disabled={busy} onClick={() => void handle("snooze")}><AlarmClock size={14}/>{t("hb.snooze1h")}</button>
        <button type="button" className="ib" disabled={busy} title={t("hb.dismiss")} aria-label={t("hb.dismiss")} onClick={() => void handle("dismiss")}><X size={15}/></button>
      </>}
    </div>
  </div>;
}

export function WorkNotices({ agent }: { agent: string }) {
  const nudges = useStore((s) => s.nudges);
  const list = nudges.filter((n) => n.agent === agent && n.status === "unread");
  const [expanded, setExpanded] = useState(false);
  if (!list.length) return null;
  return <section className="work-notices" aria-label={t("hb.inboxTitle")}>
    {(expanded ? list : list.slice(0, 1)).map((n) => <Reminder key={n.id} item={n}/>)}
    {list.length > 1 && <button type="button" className="more-notices" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      <ChevronDown size={14}/>{expanded ? t("jobs.less") : t("jobs.otherNudges", { n: list.length - 1 })}
    </button>}
  </section>;
}

// Ordinary reminders do not carry the amber approval count. Unread items
// follow the active team, including those of other team agents.
export function ReminderMenu() {
  const team = useStore((s) => s.team);
  const agents = useStore((s) => s.agents);
  const nudges = useStore((s) => s.nudges);
  const list = nudges.filter((n) => n.status === "unread" && agents[n.agent] && teamOf(agents[n.agent]) === team);
  return list.length ? <ReminderBell key={team} list={list}/> : null;
}

function ReminderBell({ list }: { list: Nudge[] }) {
  const menu = useMenu();
  return <>
    <button type="button" className="reminder-bell nodrag" ref={menu.ref} onClick={menu.toggle} aria-haspopup="menu" aria-expanded={menu.open}
      aria-label={t("hb.inboxTitle") + " · " + list.length} title={t("hb.inboxTitle")}>
      <Bell size={16}/><span>{list.length}</span>
    </button>
    <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} align="end" width={380} className="reminder-menu">
      <div className="mlbl">{t("hb.inboxTitle")} · {list.length}</div>
      {list.map((n) => <Reminder key={n.id} item={n} close={menu.close}/>)}
    </Popover>
  </>;
}
