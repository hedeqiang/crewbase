import { approvalKey } from "../lib/approvalIdentity";
import { useMissedCount } from "./useMissedCount";
import { useSwipeDismiss } from "../lib/useSwipeDismiss";
import { toolLabel } from "./Conversation";
import { Skeleton } from "./Skeleton";
import { memo, Suspense, useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { lazyRetry } from "../lib/chunks";
import { Bot, Check, ChevronDown, ChevronRight, FolderInput, Lock, Users, Workflow, FolderPlus, Hash, LifeBuoy, LogOut, Moon, Plus, Power, Search, Server, Settings, Keyboard, MessageSquare, X } from "lucide-react";
import type { AgentView, ChannelView, SessionMeta, SessionSummary, UsageStats } from "../api";
import { API, desktop, mobile, openExternal, setToken, teamOf, type TeamView } from "../api";
import { getLang, t, type Key } from "../i18n";
import { isComposing } from "../ime";
import { activityLabel, hhmm, kfmt, listTime, nextMorning, plainPreview, sinceLabel, statusLabel } from "../format";
import { takeoverReason } from "../lib/takeover";
import { workElsewhere } from "../lib/agentActivity";
import { imRow, imRows } from "../lib/imSessions";
import { IMAvatar } from "./AgentSessions";
import { lastSnippet } from "../projection";
import { leaveTo } from "../router";
import {
  disconnectEvents,
  canApprove,
  refreshApprovals,
  dndActive,
  myName,
  openNewAgent,
  isChat,
  chatTitle,
  newChat,
  openDesk,
  openNewChannel,
  openSession,
  openAgentWork,
  openSettings,
  patchProfile,
  refreshProfile,
  setState,
  switchTeam,
  refreshTeams,
  toast,
  useAgentActivity,
  useAgentDoing,
  useStore,
  type Profile,
  toastError,
} from "../store";
import { ChannelIcon } from "./ChannelIcon";
import { channelTemplate } from "../lib/channelTemplates";
import { Avatar, channelColor, MeAvatar } from "./Avatar";
import { ListToggle } from "./Header";
import { RowMenuButton, RowMenuHost, openAddToFolder, openNewFolder, openRowMenu } from "./RowMenu";
import { Popover, useMenu } from "./Popover";
import { keyLabel } from "../shortcuts";
import { useDesktopUpdate } from "../updates";
import { SIDEBAR_DESK } from "./settings/nav";
import { errMsg } from "../lib/errors";
import { openApproval } from "./conversation/topicCard";

const UpdatePillLazy = lazyRetry(() => import("./Update").then((m) => ({ default: m.UpdatePill })));

function UpdatePillSlot() {
  const st = useDesktopUpdate();
  if (!st || (st.state === "idle" && !(st.user && st.upToDate))) return null;
  return (
    <Suspense fallback={null}>
      <UpdatePillLazy />
    </Suspense>
  );
}

const ISSUES_URL = "https://github.com/hedeqiang/crewbase/issues";

/** "delete old-notes.txt" → 删除 old-notes.txt: an approval in words */
function approvalLine(summary: string | undefined, tool: string): string {
  const m = /^(delete|write|push|publish|run|send)\s+(.+)$/i.exec(summary ?? "");
  if (m) return t(`apl.${m[1].toLowerCase()}` as Key, { what: m[2] });
  return summary || toolLabel(tool) || tool;
}

/** the count on a row with replies not seen yet */
function UnreadCount({ n }: { n: number }) {
  if (!n) return null;
  return (
    <span className="ucnt" aria-label={t("unread.n", { n })}>
      {n > 99 ? "99+" : n}
    </span>
  );
}

type Snip = { text: string; time: string; agent?: string } | null;

/** The last line of a conversation for its row, as plain text (computed once
 *  per change of its summary, not on every render of the list). */
function useSnippet(sid: string, sm: SessionSummary | undefined): Snip {
  // without a summary yet: what has been loaded of the conversation
  const events = useStore((s) => (sm ? undefined : s.events[sid]));
  return useMemo(() => {
    const local = sm ? null : lastSnippet(events);
    const x = sm?.last ?? local ?? (sm ? { text: "", time: sm.updated } : null);
    return x && { ...x, text: plainPreview(x.text) };
  }, [sm, events]);
}

/** An agent's row. Its own component (memoised) so what one agent is doing
 *  right now re-renders that row only, not the whole list. */
const AgentRow = memo(function AgentRow({ a, summary, unread, selected, waiting }: { a: AgentView; summary?: SessionSummary; unread: number; selected: boolean; waiting: boolean }) {
  const snip = useSnippet(a.session, summary);
  const work = useStore((s) => workElsewhere(a, s.sessions));
  const im = work?.kind === "im" ? work : undefined;
  const imSummary = useStore((s) => im && s.summaries[im.id]);
  const viewingIM = useStore((s) => im && s.view === "chat" && s.current === im.id);
  const phase = useAgentActivity(a);
  const doing = useAgentDoing(phase === "executing" ? a.id : undefined);
  const topic = summary?.topic;
  // while it works: what it is doing now (写入 summary.md…), not its old topic
  let working = phase === "thinking" || phase === "writing" ? activityLabel(phase) : "";
  if (doing) {
    const verb = toolLabel(doing.tool) || t("list.working");
    working = doing.arg ? `${verb} ${doing.arg.split("\n")[0].slice(0, 60)}…` : `${verb}…`;
  }
  if (im) working = imRow(im, imSummary, a).label + " · " + (working || statusLabel(a.status));
  return (
    <div className="cirow">
      <button
        className={"ci" + (unread ? " unread" : "")}
        data-session={a.session}
        type="button"
        aria-current={selected}
        onClick={() => openSession(im && !viewingIM ? im.id : a.session)}
        onContextMenu={(e) => openRowMenu(e, { kind: "agent", agent: a })}
      >
        <Avatar agent={a} size={32} status={!isChat(a) || !!a.localAgent} />
        <span className="ct">
          <span className="l1">
            <b>{isChat(a) ? chatTitle(a, topic) : a.name}</b>
            {waiting && <span className="waitchip">{t("list.wait")}</span>}
            <span className="tm">{snip?.time ? listTime(snip.time) : ""}</span>
          </span>
          <span className="l2">
            {working ? <span className="l2t doing">{working}</span> : <span className="l2t">{(isChat(a) ? snip?.text : topic || snip?.text || a.role) || " "}</span>}
            <UnreadCount n={unread} />
          </span>
        </span>
      </button>
      <RowMenuButton target={{ kind: "agent", agent: a }} />
    </div>
  );
});

/** A channel's row (memoised, like AgentRow). */
const ChannelRow = memo(function ChannelRow({ m, ch, summary, unread, selected }: { m: SessionMeta; ch?: ChannelView; summary?: SessionSummary; unread: number; selected: boolean }) {
  const snip = useSnippet(m.id, summary);
  const owner = useStore((s) => (ch ? s.agents[ch.owner] : undefined));
  const who = useStore((s) => (snip?.agent ? s.agents[snip.agent]?.name : undefined));
  // A channel already has a name. Its initial generated summary can be
  // days older than the most recent message shown by the timestamp.
  const topic = !snip?.text && summary?.topic;
  return (
    <div className="cirow">
      <button className={"ci" + (ch?.state === "archived" ? " arch" : "") + (unread ? " unread" : "")} data-session={m.id} type="button" aria-current={selected} onClick={() => openSession(m.id)} onContextMenu={(e) => openRowMenu(e, { kind: "channel", meta: m })}>
        <span className="chav tint" style={{ ["--c" as string]: channelColor(m.id) } as CSSProperties}>
          <ChannelIcon template={channelTemplate(ch?.settings?.template)} />
          {owner && (
            <span className="chown">
              <Avatar agent={owner} size={14} />
            </span>
          )}
        </span>
        <span className="ct">
          <span className="l1">
            <b>{m.title || m.id}</b>
            {ch?.state === "paused" && <span className="pill sm">{t("ch.paused")}</span>}
            {ch?.state === "archived" && <span className="pill sm">{t("ch.archived")}</span>}
            <span className="tm">{snip?.time ? listTime(snip.time) : ""}</span>
          </span>
          <span className="l2">
            <span className="l2t">
              {topic ? (
                topic
              ) : (
                <>
                  {who && snip?.text ? <span className="who">{who}{getLang() === "zh" ? "：" : ": "}</span> : null}
                  {snip?.text || (owner ? t("ch.ownerIs", { name: owner.name }) : " ")}
                </>
              )}
            </span>
            <UnreadCount n={unread} />
          </span>
        </span>
      </button>
      <RowMenuButton target={{ kind: "channel", meta: m }} />
    </div>
  );
});

function IMSection({ rows, current, searching, unread }: {
  rows: ReturnType<typeof imRows>;
  current: string | null;
  searching: boolean;
  unread: (id: string) => number;
}) {
  const agents = useStore((s) => s.agents);
  const manage = useStore((s) => s.tier === "desktop");
  // A gateway can create a thread per mention. Keep long histories from
  // pushing the rest of the sidebar off screen on first load.
  const [expanded, setExpanded] = useState<boolean>();
  const open = expanded ?? (searching || rows.length <= 5 || rows.some((r) => r.status || r.id === current));
  return (
    <div className="lgrp">
      <button className="lsec grp" type="button" aria-expanded={open} onClick={() => setExpanded(!open)}>
        <ChevronRight size={12} className="fold" />
        <span>{t("im.history")}</span>
        <span className="cnt">{rows.length}</span>
        {!open && <UnreadCount n={rows.reduce((n, r) => n + unread(r.id), 0)} />}
      </button>
      {open && rows.map((r) => {
        const n = unread(r.id);
        return (
          <div className="cirow" key={r.id}>
            <button
              className={"ci" + (n ? " unread" : "")}
              type="button"
              data-session={r.id}
              aria-current={current === r.id}
              title={[r.source, r.title, r.preview !== r.title && r.preview].filter(Boolean).join("\n")}
              onClick={() => openSession(r.id)}
              onContextMenu={manage ? (e) => openRowMenu(e, { kind: "im", row: r }) : undefined}
            >
              <IMAvatar agent={r.agentId ? agents[r.agentId] : undefined} row={r} size={32} />
              <span className="ct">
                <span className="l1">
                  <b>{r.title}</b>
                  <span className="tm">{listTime(r.updated)}</span>
                </span>
                <span className="l2">
                  {r.status ? <span className="l2t doing">{r.label} · {statusLabel(r.status)}</span> : <span className="l2t">{r.source}</span>}
                  <UnreadCount n={n} />
                </span>
              </span>
            </button>
            {manage && <RowMenuButton target={{ kind: "im", row: r }} />}
          </div>
        );
      })}
    </div>
  );
}

export function SessionList() {
  const drawer = useSwipeDismiss(-1, () => setState({ listOpen: false }));
  const agents = useStore((s) => s.agents);
  const loaded = useStore((s) => s.agentsLoaded);
  const myself = useStore((s) => s.me);
  const sessions = useStore((s) => s.sessions);
  const approvals = useStore((s) => s.approvals);
  const current = useStore((s) => s.current);
  const view = useStore((s) => s.view);
  const addonUpdates = useStore((s) => s.addonUpdates);
  const deskPage = useStore((s) => s.desk);
  const manage = useStore((s) => s.tier === "desktop");
  const connected = useStore((s) => s.connected);
  const profile = useStore((s) => s.profile);
  const [q, setQ] = useState("");
  const [folderState, setFolderState] = useState<Record<string, boolean>>({});
  const [searchFolders, setSearchFolders] = useState<Record<string, boolean>>({});
  // Search inside folded folders without changing the normal sidebar layout.
  const folded = q.trim() ? searchFolders : folderState;
  const setFolded = q.trim() ? setSearchFolders : setFolderState;
  const [deciding, setDeciding] = useState<Set<string>>(() => new Set());
  const plus = useMenu();
  const me = useMenu();

  const summaries = useStore((s) => s.summaries);
  const channels = useStore((s) => s.channels);
  const savedFolders = useStore((s) => s.savedFolders);
  const team = useStore((s) => s.team);
  const teams = useStore((s) => s.teams);
  const external = useMemo(() => imRows(sessions, summaries, agents, team, q), [sessions, summaries, agents, team, q]);
  const groups = useMemo(() => {
    const ql = q.trim().toLowerCase();
    const match = (...xs: (string | undefined)[]) => !ql || xs.some((x) => x?.toLowerCase().includes(ql));
    const g = new Map<string, { agents: AgentView[]; channels: SessionMeta[] }>();
    const get = (f: string) => {
      if (!g.has(f)) g.set(f, { agents: [], channels: [] });
      return g.get(f)!;
    };
    // Most recently active first; fall back to creation order.
    const upd = (sid: string, created: string) => summaries[sid]?.updated ?? created;
    const list = Object.values(agents).sort((a, b) => upd(b.session, b.created).localeCompare(upd(a.session, a.created)));
    // sub-agents live in their parent's task panel, not in the list
    for (const a of list) if (!a.primary && !a.ephemeral && teamOf(a) === team && match(a.name, a.role, a.folder, summaries[a.session]?.topic)) get(a.folder ?? "").agents.push(a);
    const chs = Object.values(sessions)
      .filter((m) => m.kind === "channel" && teamOf(m) === team)
      .sort((a, b) => {
        const ar = channels[a.id]?.state === "archived" ? 1 : 0;
        const br = channels[b.id]?.state === "archived" ? 1 : 0;
        return ar - br || upd(b.id, b.created).localeCompare(upd(a.id, a.created));
      });
    for (const m of chs) if (match(m.title, m.folder, summaries[m.id]?.topic, summaries[m.id]?.last?.text)) get(m.folder ?? "").channels.push(m);
    // empty folders the person created stay visible (not while searching)
    if (!ql) for (const f of savedFolders) get(f);
    // ungrouped first, then folders alphabetically
    return [...g.entries()].sort(([a], [b]) => (a === "" ? -1 : b === "" ? 1 : a.localeCompare(b)));
  }, [agents, sessions, summaries, channels, savedFolders, q, team]);

  const takeovers = useMemo(() => Object.values(agents).filter((a) => !!takeoverReason(a)), [agents]);
  const pendingBy = useMemo(() => {
    const m: Record<string, number> = {};
    for (const r of approvals) m[r.agent] = (m[r.agent] ?? 0) + 1;
    return m;
  }, [approvals]);

  // 未读: conversations with replies not seen yet, gathered at the top. A
  // row stays there while it is open (it does not jump away under the
  // click), and goes back to its place once another one is opened.
  const unreadN = useCallback((sid: string) => (view === "chat" && current === sid ? 0 : summaries[sid]?.unread ?? 0), [view, current, summaries]);
  const kept = useRef<Set<string>>(new Set());
  const unreadSet = useMemo(() => {
    const out = new Set<string>();
    if (q.trim()) return out;
    for (const [, g] of groups) {
      for (const a of g.agents) if (unreadN(a.session) > 0 || (current === a.session && kept.current.has(a.session))) out.add(a.session);
      for (const m of g.channels) if (unreadN(m.id) > 0 || (current === m.id && kept.current.has(m.id))) out.add(m.id);
    }
    return out;
  }, [groups, unreadN, current, q]);
  kept.current = unreadSet;
  const unreadRows = useMemo(() => {
    const rows: ({ a: AgentView } | { m: SessionMeta })[] = [];
    for (const [, g] of groups) {
      for (const a of g.agents) if (unreadSet.has(a.session)) rows.push({ a });
      for (const m of g.channels) if (unreadSet.has(m.id)) rows.push({ m });
    }
    const upd = (r: { a: AgentView } | { m: SessionMeta }) => ("a" in r ? summaries[r.a.session]?.updated : summaries[r.m.id]?.updated) ?? "";
    return rows.sort((x, y) => upd(y).localeCompare(upd(x)));
  }, [groups, unreadSet, summaries]);
  const totalUnread = unreadRows.reduce((n, r) => n + unreadN("a" in r ? r.a.session : r.m.id), 0);

  const empty = Object.keys(agents).length === 0 && !external.length;
  // a long list lets the rows out of view skip layout and paint (07a-list.css)
  const rowCount = groups.reduce((n, [, g]) => n + g.agents.length + g.channels.length, external.length);
  const primary = Object.values(agents).find((a) => a.primary && [a.name, a.role, t("pilot.title")].some((v) => v?.toLowerCase().includes(q.trim().toLowerCase())));
  const noMatch = !primary && !empty && groups.length === 0 && !external.length;
  const missed = useMissedCount(manage && connected);
  const needs = approvals.length + takeovers.length + missed;
  const sel = (sid: string) => view === "chat" && current === sid;
  const dnd = dndActive(profile);
  const host = profile.system?.hostname;

  const quickDecide = async (r: (typeof approvals)[number], outcome: "allowed-once" | "rejected") => {
    if (deciding.has(approvalKey(r))) return;
    setDeciding((prev) => new Set(prev).add(approvalKey(r)));
    const name = agents[r.agent]?.name ?? r.agent;
    try {
      await API.decide(r.callId, { asked: r.asked, outcome });
      toast(outcome === "rejected" ? t("appr.toastNo", { agent: name }) : t("appr.toastOk", { agent: name }));
    } catch (e) {
      toast(t("appr.failed", { error: errMsg(e) }), "error");
    } finally {
      setDeciding((prev) => {
        const next = new Set(prev);
        next.delete(approvalKey(r));
        return next;
      });
      void refreshApprovals();
    }
  };
  const agentRow = (a: AgentView) => (
    <AgentRow
      key={a.id}
      a={a}
      summary={summaries[a.session]}
      unread={unreadN(a.session)}
      selected={sel(a.session) || (view === "chat" && !!current && sessions[current]?.kind === "agent" && sessions[current]?.agents?.[0] === a.id)}
      // the 需要你 section already lists what it waits for: no second chip here
      waiting={needs === 0 && ((pendingBy[a.id] ?? 0) > 0 || !!takeoverReason(a))}
    />
  );
  const channelRow = (m: SessionMeta) => <ChannelRow key={m.id} m={m} ch={channels[m.id]} summary={summaries[m.id]} unread={unreadN(m.id)} selected={sel(m.id)} />;

  return (
    <aside ref={drawer.panel} {...drawer.handle} className={"list" + (desktop() ? "" : " web")}>
      <RowMenuHost />
      {/* desktop: a bar under the window controls; web: the toggle is in the
          conversation header, mirroring the right-panel toggle */}
      {desktop() && (
        <div className="lbar">
          <ListToggle />
        </div>
      )}
      {teams.length > 1 && <TeamSwitcher teams={teams} current={team} />}
      <div className="lhead">
        <label className="search">
          <Search size={16} />
          <input
            value={q}
            onChange={(e) => { setQ(e.target.value); setSearchFolders({}); }}
            onKeyDown={(e) => {
              if (isComposing(e) || !q) return;
              if (e.key === "Enter" && q.trim()) {
                const matches = groups.flatMap(([, g]) => [...g.channels.map((m) => m.id), ...g.agents.map((a) => a.session)]);
                for (const r of external) matches.push(r.id);
                if (primary) matches.unshift(primary.session);
                if (matches.length === 1) {
                  e.preventDefault();
                  openSession(matches[0]);
                }
              }
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                setQ("");
              }
            }}
            placeholder={t("list.search")}
            aria-label={t("list.search")}
          />
          {q && (
            <button className="ix" type="button" aria-label={t("mc.clear")} onClick={() => setQ("")}>
              <X size={14} />
            </button>
          )}
        </label>
        {mobile() && (
          <button
            className="ib bordered mhostbtn"
            type="button"
            aria-label={t("mobile.hostSwitch")}
            title={t("mobile.hostSwitch")}
            onClick={() => {
              mobile()?.haptic("selection");
              void mobile()?.openHosts();
            }}
          >
            <Server size={15} />
          </button>
        )}
        {manage && (
          <button className="ib bordered" type="button" ref={plus.ref} onClick={plus.toggle} aria-label={t("list.new")} title={t("list.new")} aria-haspopup="menu">
            <Plus size={20} />
          </button>
        )}
      </div>
      <div
        className={"lscroll" + (rowCount > 60 ? " long" : "")}
        onKeyDown={(e) => {
          // ↑ ↓ move between rows, as in a native list (Enter opens)
          if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
          const rows = Array.from(e.currentTarget.querySelectorAll<HTMLElement>("button.ci"));
          const i = rows.indexOf(document.activeElement as HTMLElement);
          if (i < 0) return;
          e.preventDefault();
          rows[Math.max(0, Math.min(rows.length - 1, i + (e.key === "ArrowDown" ? 1 : -1)))]?.focus();
        }}
      >
        {primary && agentRow(primary)}
        {needs > 0 && !q && (
          <>
            <div className="lsec">
              <span>{t("list.needsYou")}</span>
              <span className="cnt amber">{needs}</span>
            </div>
            {missed > 0 && (
              <button className="ci" type="button" onClick={() => openDesk("auto")}>
                <span className="chav"><Workflow size={16} /></span>
                <span className="ct"><span className="l1"><b>{t("catch.title", { n: missed })}</b></span><span className="l2">{t("catch.open")}</span></span>
              </button>
            )}
            {takeovers.map((a) => (
              <button key={"tk" + a.id} className="ci" type="button" aria-current={false} onClick={() => openAgentWork(a)}>
                <Avatar agent={a} size={32} status />
                <span className="ct">
                  <span className="l1">
                    <b>{a.name}</b>
                    <span className="waitchip">{t("list.waitTakeover")}</span>
                    <span className="tm" />
                  </span>
                  <span className="l2">{takeoverReason(a)}</span>
                </span>
              </button>
            ))}
            {approvals.map((r) => {
              const a = agents[r.agent];
              return (
                <div key={approvalKey(r)} className="ciapr">
                  <button className="ci" type="button" aria-current={false} onClick={() => openApproval(r)}>
                    {a ? (
                      <Avatar agent={a} size={32} status />
                    ) : (
                      <span className="chav">
                        <Workflow size={16} />
                      </span>
                    )}
                    <span className="ct">
                      <span className="l1">
                        <b>{a?.name ?? (r.agent || t("appr.workflow"))}</b>
                        <span className="waitchip">{t(r.elicit ? "list.waitAnswer" : "list.waitApprove")}</span>
                        <span className="tm">{listTime(r.asked)}</span>
                      </span>
                      <span className="l2">{approvalLine(r.summary, r.tool)}</span>
                    </span>
                  </button>
                  {/* right here, without opening the conversation (a reason
                      to say no is written there) */}
                  {/* a server's question is answered in the conversation (a
                      form or a link), never with a bare yes here */}
                  {r.elicit ? (
                    <span className="aprq">
                      <button type="button" className="btn sm pri" onClick={() => openApproval(r)}>
                        {t("el.answer")}
                      </button>
                    </span>
                  ) : canApprove(myself, r.category) && (
                    <span className="aprq">
                      <button type="button" className="btn sm pri" title={t("appr.allowOnceTitle")} disabled={deciding.has(approvalKey(r))} onClick={() => void quickDecide(r, "allowed-once")}>
                        {t("appr.allowOnce")}
                      </button>
                      <button type="button" className="btn sm ghost" disabled={deciding.has(approvalKey(r))} onClick={() => void quickDecide(r, "rejected")}>
                        {t("appr.reject")}
                      </button>
                    </span>
                  )}
                </div>
              );
            })}
          </>
        )}
        {external.length > 0 && (
          <IMSection key={team + ":" + !!q.trim()} rows={external} current={view === "chat" ? current : null} searching={!!q.trim()} unread={unreadN} />
        )}
        {unreadRows.length > 0 && (
          <div className="lgrp lunread">
            <div className="lsec">
              <span>{t("unread.section")}</span>
              {totalUnread > 0 && <span className="cnt red">{totalUnread}</span>}
            </div>
            {unreadRows.map((r) => ("a" in r ? agentRow(r.a) : channelRow(r.m)))}
          </div>
        )}
        {groups.map(([folder, g0]) => {
          // rows in 未读 are shown there, not twice
          const g = unreadSet.size ? { agents: g0.agents.filter((a) => !unreadSet.has(a.session)), channels: g0.channels.filter((m) => !unreadSet.has(m.id)) } : g0;
          if (unreadSet.size && !folder && g.agents.length + g.channels.length === 0) return null;
          // blank chats are conversations, not team members: their own section
          const crew = g.agents.filter((a) => !isChat(a));
          const chats = g.agents.filter((a) => isChat(a));
          const showHeadings = !folder && (external.length > 0 || [g.channels.length, crew.length, chats.length].filter((n) => n > 0).length > 1);
          return (
            <div key={folder || "_"} className="lgrp">
              {folder && (
                <div className="lsecrow">
                  <button
                    className="lsec grp"
                    type="button"
                    aria-expanded={!folded[folder]}
                    onClick={() => setFolded((f) => ({ ...f, [folder]: !f[folder] }))}
                    onContextMenu={(e) => openRowMenu(e, { kind: "folder", name: folder })}
                  >
                    <ChevronRight size={12} className="fold" />
                    <span>{folder}</span>
                    <span className="cnt">{g.agents.length + g.channels.length}</span>
                  </button>
                  <RowMenuButton target={{ kind: "folder", name: folder }} />
                </div>
              )}
              {showHeadings && g.channels.length > 0 && (
                <div className="lsec">
                  <span>{t("list.channels")}</span>
                  <span className="cnt">{g.channels.length}</span>
                </div>
              )}
              {!folded[folder] && g.channels.map(channelRow)}
              {showHeadings && crew.length > 0 && (
                <div className="lsec">
                  <span>{t("list.agents")}</span>
                  <span className="cnt">{crew.length}</span>
                </div>
              )}
              {!folded[folder] && (folder ? g.agents : crew).map(agentRow)}
              {showHeadings && chats.length > 0 && (
                <div className="lsec">
                  <span>{t("list.chats")}</span>
                  <span className="cnt">{chats.length}</span>
                </div>
              )}
              {!folder && !folded[folder] && chats.map(agentRow)}
              {folder && !folded[folder] && g.agents.length + g.channels.length === 0 && (
                <div className="lfempty">
                  <span>{t("list.emptyFolder")}</span>
                  {manage && (
                    <span className="lfacts">
                      <button type="button" className="chipbtn" onClick={() => void newChat(folder)}>
                        <MessageSquare size={12} />
                        {t("list.newChat")}
                      </button>
                      <button type="button" className="chipbtn" onClick={() => openNewAgent(folder)}>
                        <Bot size={12} />
                        {t("list.newAgent")}
                      </button>
                      <button type="button" className="chipbtn" onClick={() => openAddToFolder(folder)}>
                        <FolderInput size={12} />
                        {t("rm.folderAddExisting")}
                      </button>
                    </span>
                  )}
                </div>
              )}
            </div>
          );
        })}
        {empty && !loaded && <Skeleton kind="rows" n={6} />}
        {empty && loaded && (
          <div className="lempty-slots">
            <div className="lsec">
              <span>{t("list.agents")}</span>
            </div>
            {manage ? (
              <button type="button" className="lslot act" onClick={() => openNewAgent()}>
                <span className="lslot-av" aria-hidden>
                  <Plus size={15} />
                </span>
                <span className="lslot-t">
                  <b>{t("list.emptyCta")}</b>
                  <span>{t("list.emptyCtaSub")}</span>
                </span>
              </button>
            ) : (
              <div className="lslot ro">
                <span className="lslot-av" aria-hidden>
                  <Bot size={15} />
                </span>
                <span className="lslot-t">
                  <b>{t("list.emptyTitle")}</b>
                  <span>{t("list.empty")}</span>
                </span>
              </div>
            )}
            <div className="lslot ghost g1" aria-hidden>
              <span className="lslot-av">
                <svg viewBox="0 0 24 24" width="14" height="14" fill="none">
                  <circle cx="9" cy="11" r="1.4" fill="currentColor" />
                  <circle cx="15" cy="11" r="1.4" fill="currentColor" />
                  <path d="M9.5 15c1.5 1.1 3.5 1.1 5 0" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                </svg>
              </span>
              <span className="lslot-bars">
                <i style={{ width: "54%" }} />
                <i className="s" style={{ width: "78%" }} />
              </span>
            </div>
            <div className="lslot ghost g2" aria-hidden>
              <span className="lslot-av">
                <svg viewBox="0 0 24 24" width="14" height="14" fill="none">
                  <rect x="7" y="10" width="10" height="3.2" rx="1.6" fill="currentColor" />
                </svg>
              </span>
              <span className="lslot-bars">
                <i style={{ width: "44%" }} />
                <i className="s" style={{ width: "64%" }} />
              </span>
            </div>
          </div>
        )}
        {noMatch && <p className="small lempty">{t("list.noMatch")}</p>}
      </div>
      <UpdatePillSlot />
      {manage && (
      <nav className="ldesk" aria-label={t("desk.title")}>
        {SIDEBAR_DESK.map((d) => (
          <button key={d.id} type="button" className="dk" aria-current={view === "desk" && deskPage === d.id} onClick={() => openDesk(d.id)}>
            {d.icon}
            <span className="nm">{t(d.title)}</span>
          </button>
        ))}
      </nav>
      )}
      <div className="lfoot">
        <button className="mebtn" type="button" ref={me.ref} onClick={me.toggle} aria-haspopup="menu" aria-expanded={me.open}>
          <span className="mewrap">
            <MeAvatar size={28} />
            {dnd && (
              <span className="moon" title={t("me.dndUntil", { time: hhmm(profile.dndUntil) })}>
                <Moon size={9} />
              </span>
            )}
          </span>
          <span className="g">
            <b>{myName(profile)}</b>
            <span>
              {!connected && <i className="hdot" />}
              {dnd ? t("me.dndUntil", { time: hhmm(profile.dndUntil) }) : myself && myself.role !== "owner" ? t(`team.role.${myself.role}` as Key) : host ? t("me.subHost", { host }) : t("me.subLocal")}
            </span>
          </span>
        </button>
        <button
          className="ib"
          type="button"
          aria-label={addonUpdates > 0 ? t("list.settings") + " · " + t("aup.dot", { n: addonUpdates }) : t("list.settings")}
          title={(addonUpdates > 0 ? t("aup.dot", { n: addonUpdates }) + " · " : "") + t("list.settings") + " (" + keyLabel("settings") + ")"}
          aria-pressed={view === "settings"}
          onClick={() => (view === "settings" ? leaveTo("chat") : openSettings(addonUpdates > 0 ? "market" : undefined))}
        >
          <Settings size={18} />
          {addonUpdates > 0 && <span className="updot" title={t("aup.dot", { n: addonUpdates })} />}
        </button>
      </div>

      <Popover anchor={plus.anchor} open={plus.open} onClose={plus.close} align="end" width={304}>
        <button
          className="mi"
          type="button"
          onClick={() => {
            plus.close();
            void newChat();
          }}
        >
          <MessageSquare size={16} />
          <span className="g">
            {t("list.newChat")}
            <span>{t("list.newChatDesc")}</span>
          </span>
          <kbd>{keyLabel("newChat")}</kbd>
        </button>
        <button
          className="mi"
          type="button"
          onClick={() => {
            plus.close();
            openNewAgent();
          }}
        >
          <Bot size={16} />
          <span className="g">
            {t("list.newAgent")}
            <span>{t("list.newAgentDesc")}</span>
          </span>
          <kbd>{keyLabel("newAgent")}</kbd>
        </button>
        <button
          className="mi"
          type="button"
          onClick={() => {
            plus.close();
            openNewChannel();
          }}
        >
          <Hash size={16} />
          <span className="g">
            {t("list.newChannel")}
            <span>{t("list.newChannelDesc")}</span>
          </span>
          <kbd>{keyLabel("newChannel")}</kbd>
        </button>
        <button
          className="mi"
          type="button"
          onClick={() => {
            plus.close();
            openNewFolder();
          }}
        >
          <FolderPlus size={16} />
          <span className="g">
            {t("list.newFolder")}
            <span>{t("list.newFolderDesc")}</span>
          </span>
        </button>
      </Popover>

      <Popover anchor={me.anchor} open={me.open} onClose={me.close} placement="top" width={280} className="memenu">
        <MeMenu close={me.close} profile={profile} />
      </Popover>
    </aside>
  );
}

/** Today as the daemon counts it: the local calendar day (not UTC). */
function todayKey() {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

function usd(n: number) {
  if (n > 0 && n < 0.01) return "<$0.01";
  return "$" + n.toFixed(n < 10 ? 2 : 0);
}

/** The last seven days' tokens, oldest first, ending today. */
function lastWeek(days: Record<string, number> | undefined) {
  const out: number[] = [];
  for (let i = 6; i >= 0; i--) {
    const d = new Date();
    d.setDate(d.getDate() - i);
    const k = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
    out.push(days?.[k] ?? 0);
  }
  return out;
}

function MeMenu({ close, profile }: { close: () => void; profile: Profile }) {
  const [usage, setUsage] = useState<UsageStats | null>(null);
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(profile.displayName);
  const [dndOpen, setDndOpen] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const shell = desktop();
  const sys = profile.system;
  const dnd = dndActive(profile);
  const me = useStore((s) => s.me);

  useEffect(() => {
    void refreshProfile();
    API.usage().then(setUsage, () => {});
  }, []);
  useEffect(() => {
    if (editing) input.current?.select();
  }, [editing]);

  const saveName = () => {
    setEditing(false);
    const v = name.trim();
    if (v !== profile.displayName) void patchProfile({ displayName: v });
  };
  const setDnd = (until: Date | null) => {
    setDndOpen(false);
    void patchProfile({ dndUntil: until ? until.toISOString() : "" });
  };

  // a team member's device: the member, not the host's machine or profile
  const member = me && me.role !== "owner" ? me : null;
  const version = sys?.version || shell?.version;
  const sub = member ? t(`team.role.${member.role}` as Key) : [version ? t("me.version", { version }) : "", sys?.startedAt ? t("me.uptime", { time: sinceLabel(sys.startedAt) }) : ""].filter(Boolean).join(" · ");
  const today = usage?.days?.[todayKey()] ?? 0;
  const todaySpent = usage?.daysUsd?.[todayKey()] ?? 0;

  return (
    <>
      <div className="mehead">
        <MeAvatar size={36} />
        <div className="g">
          {editing ? (
            <input
              ref={input}
              className="mename"
              value={name}
              maxLength={40}
              placeholder={t("me.namePh")}
              aria-label={t("me.namePh")}
              onChange={(e) => setName(e.target.value)}
              onBlur={saveName}
              onKeyDown={(e) => {
                if (isComposing(e)) return;
                if (e.key === "Enter") saveName();
                if (e.key === "Escape") {
                  e.stopPropagation();
                  e.preventDefault();
                  setName(profile.displayName);
                  setEditing(false);
                }
              }}
            />
          ) : member ? (
            <span className="mename">{myName(profile)}</span>
          ) : (
            <button
              className="mename"
              type="button"
              title={t("me.rename")}
              onClick={() => {
                setName(profile.displayName);
                setEditing(true);
              }}
            >
              {myName(profile)}
            </button>
          )}
          <span className="small">{sub || (sys?.hostname ? t("me.subHost", { host: sys.hostname }) : t("me.subLocal"))}</span>
        </div>
      </div>

      {/* today's use in one line; the full statistics are in 个人资料 */}
      <button
        className="mi meuse"
        type="button"
        title={t("me.usageTitle")}
        onClick={() => {
          close();
          openSettings("profile");
        }}
      >
        <span className="spark" aria-hidden>
          {(() => {
            const w = lastWeek(usage?.days);
            const max = Math.max(...w, 1);
            return w.map((n, i) => <i key={i} className={i === 6 ? "now" : ""} style={{ height: Math.max(2, Math.round((n / max) * 14)) + "px" }} />);
          })()}
        </span>
        <span className="g">
          {usage ? t("me.usageLine", { tokens: kfmt(today), spent: usd(todaySpent) }) : t("me.usageLoading")}
        </span>
        <ChevronRight size={14} className="muted" />
      </button>

      <hr />
      <button className="mi" type="button" aria-expanded={dndOpen} aria-pressed={dnd} onClick={() => setDndOpen(!dndOpen)}>
        <Moon size={16} />
        <span className="g">
          {dnd ? t("me.dndUntil", { time: hhmm(profile.dndUntil) }) : t("me.dnd")}
          <span>{t("me.dndNote")}</span>
        </span>
        <span className={"tg" + (dnd ? " on" : "")} aria-hidden />
      </button>
      {dndOpen && (
        <div className="subm">
          <button className="mi" type="button" onClick={() => setDnd(new Date(Date.now() + 3600_000))}>
            <span className="g">{t("me.dnd1h")}</span>
          </button>
          <button className="mi" type="button" onClick={() => setDnd(nextMorning())}>
            <span className="g">{t("me.dndMorning")}</span>
          </button>
          <button className="mi" type="button" disabled={!dnd} onClick={() => setDnd(null)}>
            <span className="g">{t("me.dndOff")}</span>
            {!dnd && (
              <span className="ck">
                <Check size={14} />
              </span>
            )}
          </button>
        </div>
      )}
      <hr />
      <button
        className="mi"
        type="button"
        onClick={() => {
          close();
          openSettings("keys");
        }}
      >
        <Keyboard size={16} />
        <span className="g">{t("me.shortcuts")}</span>
      </button>
      <button
        className="mi"
        type="button"
        onClick={() => {
          close();
          openExternal(ISSUES_URL);
        }}
      >
        <LifeBuoy size={16} />
        <span className="g">{t("me.help")}</span>
      </button>
      <button
        className="mi"
        type="button"
        onClick={() => {
          close();
          openSettings();
        }}
      >
        <Settings size={16} />
        <span className="g">{t("me.allSettings")}</span>
        <kbd>{keyLabel("settings")}</kbd>
      </button>
      <hr />
      {shell?.quit ? (
        <button
          className="mi"
          type="button"
          onClick={() => {
            close();
            shell.quit?.();
          }}
        >
          <Power size={16} />
          <span className="g">
            {t("me.quit")}
            <span>{t("me.quitDesc")}</span>
          </span>
        </button>
      ) : (
        <button
          className="mi"
          type="button"
          onClick={() => {
            close();
            disconnectEvents();
            setToken(null);
            setState({ authed: false, connected: false });
          }}
        >
          <LogOut size={16} />
          <span className="g">
            {t("me.logout")}
            <span>{t("me.logoutDesc")}</span>
          </span>
        </button>
      )}
    </>
  );
}

/** Which team the sidebar shows (only when there is more than one). */
function TeamSwitcher({ teams, current }: { teams: TeamView[]; current: string }) {
  const m = useMenu();
  const manage = useStore((s) => s.tier === "desktop");
  const cur = teams.find((x) => x.id === current) ?? teams[0];
  return (
    <>
      <button className="teamsw" type="button" ref={m.ref} onClick={m.toggle} aria-haspopup="menu" title={t("teams.switch")}>
        <span className="tdot" style={{ background: cur.color || "var(--accent)" }}>
          {cur.name.slice(0, 1)}
        </span>
        <b>{cur.name}</b>
        {cur.visibility === "private" && <Lock size={12} />}
        <ChevronDown size={14} />
      </button>
      <Popover anchor={m.anchor} open={m.open} onClose={m.close} width={260}>
        <div className="mlbl">{t("teams.title")}</div>
        {teams.map((x) => (
          <button
            key={x.id}
            className="mi"
            type="button"
            onClick={() => {
              switchTeam(x.id);
              m.close();
            }}
          >
            <span className="tdot" style={{ background: x.color || "var(--accent)" }}>
              {x.name.slice(0, 1)}
            </span>
            <span className="g">
              {x.name}
              <span>{t("teams.counts", { agents: x.agents, channels: x.channels })}</span>
            </span>
            {!x.canAct &&
              (x.visibility === "public" ? (
                <span
                  className="btn sm"
                  role="button"
                  tabIndex={0}
                  onKeyDown={(e) => {
                    if (e.key !== "Enter" && e.key !== " ") return;
                    e.preventDefault();
                    e.stopPropagation();
                    e.currentTarget.click();
                  }}
                  onClick={(e) => {
                    e.stopPropagation();
                    API.joinTeam(x.id).then(
                      () => {
                        toast(t("teams.joined", { name: x.name }));
                        void refreshTeams();
                      },
                      (err) => toastError(err),
                    );
                  }}
                >
                  {t("teams.join")}
                </span>
              ) : (
                <span className="ro">{t("teams.readOnly")}</span>
              ))}
            <span className="ck">{x.id === current && <Check size={14} />}</span>
          </button>
        ))}
        {manage && (
          <>
            <hr />
            <button
              className="mi"
              type="button"
              onClick={() => {
                m.close();
                openSettings("teams");
              }}
            >
              <Users size={16} />
              <span className="g">{t("teams.manage")}</span>
            </button>
          </>
        )}
      </Popover>
    </>
  );
}
