import { Activity, ChevronDown, ChevronRight, MessageSquare, MoreHorizontal, Trash2 } from "lucide-react";
import { Suspense, useMemo } from "react";
import { API, type AgentView } from "../api";
import { listTime, statusLabel } from "../format";
import { t } from "../i18n";
import { workElsewhere } from "../lib/agentActivity";
import { lazyRetry } from "../lib/chunks";
import { imRow, imRows } from "../lib/imSessions";
import { forgetIMSession, openAgentWork, openSession, refreshSessions, toast, toastError, useStore } from "../store";
import { confirmDialog } from "./Confirm";
import { Popover, useMenu } from "./Popover";
import { Avatar } from "./Avatar";

const ImMark = lazyRetry(() => import("./ImMark").then((m) => ({ default: m.ImMark })));

type IMRow = ReturnType<typeof imRow>;

async function deleteIMSession(row: IMRow) {
  const title = row.title.length > 80 ? row.title.slice(0, 80) + "…" : row.title;
  if (!await confirmDialog({
    text: t("im.deleteAsk", { source: row.source, title }),
    ok: t("rm.deleteBtn"),
    danger: true,
  })) return;
  try {
    await API.deleteSession(row.id);
    forgetIMSession(row.id);
    toast(t("im.deleted"));
    void refreshSessions().catch(toastError);
  } catch (e) {
    toastError(e);
  }
}

function IMSessionActions({ row, close }: { row: IMRow; close: () => void }) {
  const agent = useStore((s) => row.agentId ? s.agents[row.agentId] : undefined);
  return (
    <>
      {agent && (
        <button type="button" className="mi" onClick={() => { close(); openSession(agent.session); }}>
          <MessageSquare size={15} /><span className="g">{t("im.backToAgent", { name: agent.name })}</span>
        </button>
      )}
      <button type="button" className="mi dng" onClick={() => { close(); void deleteIMSession(row); }}>
        <Trash2 size={15} /><span className="g">{t("im.delete")}</span>
      </button>
    </>
  );
}

export function IMSessionMenu({ row }: { row: IMRow }) {
  const menu = useMenu();
  return (
    <>
      <button type="button" className="ib nodrag" ref={menu.ref} aria-label={t("rm.more")} title={t("rm.more")}
        aria-haspopup="menu" aria-expanded={menu.open} onClick={menu.toggle}>
        <MoreHorizontal size={18} />
      </button>
      <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} align="end">
        <IMSessionActions row={row} close={menu.close} />
      </Popover>
    </>
  );
}

function IMAvatar({ agent, row }: { agent: AgentView; row: IMRow }) {
  const avatar = <Avatar agent={agent} size={24} status={!!row.status} />;
  if (!row.provider) return avatar;
  return (
    <span className="im-agent-avatar">
      {avatar}
      <Suspense fallback={null}>
        <ImMark platform={row.provider} label={row.brand} size={12} />
      </Suspense>
    </span>
  );
}

export function AgentSessions({ agent }: { agent: AgentView }) {
  const menu = useMenu();
  const manage = useStore((s) => s.tier === "desktop");
  const team = useStore((s) => s.team);
  const sessions = useStore((s) => s.sessions);
  const summaries = useStore((s) => s.summaries);
  const rows = useMemo(() => imRows(sessions, summaries, { [agent.id]: agent }, team, "", agent.id), [sessions, summaries, agent, team]);
  if (!rows.length) return null;
  return (
    <>
      <button
        type="button"
        className="im-switch nodrag"
        ref={menu.ref}
        aria-label={t("im.history") + " " + rows.length}
        title={t("im.history")}
        aria-haspopup="menu"
        aria-expanded={menu.open}
        onClick={menu.toggle}
      >
        <MessageSquare className="im-switch-icon" size={16} aria-hidden />
        <span className="im-switch-label">{t("im.history")}</span>
        <span className="im-switch-count">{rows.length}</span>
        <ChevronDown className="im-switch-arrow" size={14} aria-hidden />
      </button>
      <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} placement="bottom" align="end" className="im-menu">
        {rows.map((r) => (
          <div key={r.id} className="im-menu-row">
            <button type="button" className="mi" title={r.title} onClick={() => { menu.close(); openSession(r.id); }}>
              <IMAvatar agent={agent} row={r} />
              <span className="g"><b>{r.title}</b><span>{r.label}</span></span>
              <span className="small muted">{r.status ? statusLabel(r.status) : listTime(r.updated)}</span>
            </button>
            {manage && (
              <button type="button" className="ix fork-del" aria-label={t("im.delete") + " · " + r.title} title={t("im.delete")}
                onClick={() => { menu.close(); void deleteIMSession(r); }}>
                <Trash2 size={14} />
              </button>
            )}
          </div>
        ))}
      </Popover>
    </>
  );
}

/** The agent's status spans conversations. Link to the work without
 * replacing the conversation someone is reading or composing in. */
export function AgentWorkLink({ agent }: { agent: AgentView }) {
  const work = useStore((s) => workElsewhere(agent, s.sessions));
  const summary = useStore((s) => work && s.summaries[work.id]);
  const here = useStore((s) => work && (s.current === work.id || s.subView === work.id));
  if (!work || here) return null;
  const im = work.kind === "im" ? imRow(work, summary, agent) : null;
  const title = im ? [im.label, im.title].join(" · ") : summary?.topic || work.topic || work.title || agent.name;
  return (
    <button type="button" className="agent-work-link" onClick={() => openAgentWork(agent)}>
      <Activity size={15} />
      <b>{statusLabel(agent.status)}</b>
      <span>{title}</span>
      {t("im.viewWork")}<ChevronRight size={14} />
    </button>
  );
}
