import { Activity, ChevronDown, ChevronRight, MessageSquare } from "lucide-react";
import { useMemo } from "react";
import type { AgentView } from "../api";
import { listTime, statusLabel } from "../format";
import { t } from "../i18n";
import { workElsewhere } from "../lib/agentActivity";
import { imRow, imRows } from "../lib/imSessions";
import { openAgentWork, openSession, useStore } from "../store";
import { Popover, useMenu } from "./Popover";
import { Avatar } from "./Avatar";
import { ImMark } from "./ImMark";

export function IMAvatar({ agent, row, size }: { agent?: AgentView; row: ReturnType<typeof imRow>; size: number }) {
  const avatar = <Avatar agent={agent} size={size} status={!!row.status} />;
  if (!row.provider) return avatar;
  return (
    <span className="im-agent-avatar">
      {avatar}
      <ImMark platform={row.provider} label={row.brand} size={size >= 32 ? 14 : 12} />
    </span>
  );
}

export function AgentSessions({ agent }: { agent: AgentView }) {
  const menu = useMenu();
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
          <button key={r.id} type="button" className="mi" title={r.title} onClick={() => { menu.close(); openSession(r.id); }}>
            <IMAvatar agent={agent} row={r} size={24} />
            <span className="g"><b>{r.title}</b><span>{r.label}</span></span>
            <span className="small muted">{r.status ? statusLabel(r.status) : listTime(r.updated)}</span>
          </button>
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
