import { ChannelOpening } from "./ChannelOpening";
import { jumpTo } from "../MsgExtras";
import { Skeleton } from "../Skeleton";
import { markEntering } from "../../lib/motion";
import { Fragment, memo, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type MutableRefObject } from "react";
import { lazyRetry } from "../../lib/chunks";
import { ArrowDown, ChevronRight, ChevronLeft, History } from "lucide-react";
import { type AgentView, type ChannelView } from "../../api";
import { t } from "../../i18n";
import { type FeedItem, type Rewind } from "../../projection";
import { chatTitle, isChat, loadSession, setState, useStore, useSessionStreams, getState, markRead, topicKey } from "../../store";
import { takeoverReason } from "../../lib/takeover";

const TakeoverCard = lazyRetry(() => import("../Browser").then((m) => ({ default: m.TakeoverCard })));
import { detailLabel } from "../../format";
import { Avatar, bubbleColor, bubbleVars } from "../Avatar";
import { StreamMarkdown } from "../StreamMarkdown";
import { LiveThought } from "./timeline";
import { MsgCtx, SessionCtx } from "./context";
import { speaker, shortPath } from "./util";
import { scrollMemo, FEED_WINDOW, blocks, groupFeed } from "./feedUtil";
import { onOwnSend } from "../../lib/ownSend";
import { FeedRow, rowAgents } from "./FeedRow";
import { ChatOpening } from "./other";
import { ErrorBoundary } from "../ErrorBoundary";


/** How long after opening a conversation (or a new row) the end is followed
 *  as rows take their real height. */
const SETTLE_MS = 1500;

/** Messages a regenerate / edit took back from the model: one line,
 *  opened on demand, shown dimmed. */
function Superseded({ rw, rows }: { rw: Rewind; rows: FeedItem[] }) {
  const [open, setOpen] = useState(false);
  const n = rows.filter((x) => x.k === "user" || x.k === "agent" || x.k === "turn").length;
  return (
    <div className={"supd" + (open ? " open" : "")}>
      <button type="button" className="supline" aria-expanded={open} onClick={() => setOpen(!open)}>
        <History size={13} aria-hidden />
        <span>{t(rw.reason === "edit" ? "msg.supEdit" : "msg.supRegen")}</span>
        <span className="muted">· {t("msg.supHint", { n })}</span>
        <ChevronRight size={13} className="ch" aria-hidden />
      </button>
      {open && (
        <div className="supbody">
          <MsgCtx.Provider value={null}>
            {groupFeed(rows).map((g) => g.items.map((x) => <Row key={x.it.id} it={x.it} showModel={x.showModel} />))}
          </MsgCtx.Provider>
        </div>
      )}
    </div>
  );
}

/** One feed row with the agents it shows: each row reads only its own
 *  agents from the store, so a status change of one agent re-renders the
 *  rows about that agent, not the whole feed. A row that fails to render
 *  shows one line instead of taking the feed down. */
const Row = memo(function Row({ it, showModel }: { it: FeedItem; showModel?: boolean }) {
  const a = useStore((s) => rowAgents(it, s.agents)[0]);
  const a2 = useStore((s) => rowAgents(it, s.agents)[1]);
  return (
    <ErrorBoundary variant="inline">
      <FeedRow it={it} agent={a} agent2={a2} showModel={showModel} />
    </ErrorBoundary>
  );
});

/** Rows of one feed run, grouped as the feed renders them. */
const Rows = memo(function Rows({ items, firstNew }: { items: FeedItem[]; firstNew?: string | null }) {
  const grouped = useMemo(() => groupFeed(items), [items]);
  const renderRow = (x: { it: FeedItem; showModel?: boolean }, withModel = true) => <Row key={x.it.id} it={x.it} showModel={withModel ? x.showModel : undefined} />;
  return (
    <>
      {grouped.map((g) =>
        firstNew && !g.sys && g.items.some((x) => x.it.id === firstNew) ? (
          g.items.map((x) => (
            <Fragment key={x.it.id}>
              {x.it.id === firstNew && <NewDivider />}
              <Row it={x.it} showModel={x.showModel} />
            </Fragment>
          ))
        ) : g.sys ? (
          <div className="sysgrp" key={g.items[0].it.id}>
            {g.items.map((x) => renderRow(x, false))}
          </div>
        ) : (
          g.items.map((x) => renderRow(x, true))
        ),
      )}
    </>
  );
});

function LiveTail({
  sessionId,
  agent,
  channel,
  working,
  openTurns,
  agents,
  busyRef,
  shows,
}: {
  sessionId: string;
  agent: AgentView;
  channel?: ChannelView;
  working?: Set<string>;
  openTurns: Set<string>;
  agents: Record<string, AgentView>;
  busyRef: MutableRefObject<boolean>;
  /** the agents whose live output this feed shows (a channel's topics
   *  each show their own) */
  shows?: (agent: string) => boolean;
}) {
  const all = useSessionStreams(sessionId);
  const live = useMemo(() => (shows ? all.filter(([k]) => shows(k.slice(k.indexOf("|") + 1))) : all), [all, shows]);
  const approvals = useStore((s) => s.approvals);
  // who is working with nothing on screen yet: in a chat the agent; in a
  // channel every member whose turn here is open (each says so on its own line)
  const typingIds = (channel ? channel.members.filter((m) => working?.has(m)) : agent.status === "running" && (!agent.statusSession || agent.statusSession === sessionId) ? [agent.id] : [])
    .filter((id) => agents[id]?.status === "running" || id === agent.id)
    .filter((id) => !approvals.some((a) => a.agent === id && a.session === sessionId))
    .filter((id) => !live.some(([k, v]) => k.endsWith("|" + id) && (v.text || v.thinking)))
    .filter((id) => !openTurns.has(id))
    .filter((id) => !shows || shows(id));
  busyRef.current = live.length > 0 || openTurns.size > 0 || typingIds.length > 0;
  // who is replying right now (a growing reply is not a live region: it
  // would be read out word by word); when one stops, it is said once
  const replying = [...new Set([...openTurns, ...live.filter(([, v]) => v.text || v.thinking).map(([k]) => k.split("|")[1])])].sort().join(",");
  const done = useFinishedReplies(sessionId, replying, agents);
  return (
    <>
      <div className="sr-only" role="status" aria-live="polite" aria-atomic="true">
        {done}
      </div>
      {live.map(([k, v]) => {
        const agId = k.split("|")[1];
        const a = agents[agId];
        if (!v.text && !v.thinking) return null;
        if (openTurns.has(agId)) return null; // shown inside its turn
        return (
          <div className="m-agent live" key={k}>
            <Avatar agent={a} size={28} />
            <div style={{ minWidth: 0 }}>
              <div className="mh">
                <b>{a?.name ?? agId}</b>
                <span className="t">{t("status.running")}</span>
              </div>
              {v.thinking && (
                <div className="tl">
                  <LiveThought thinking={v.thinking} writing={!!v.text} agent={agId} />
                </div>
              )}
              {v.text && (
                <div className="mt streaming">
                  <StreamMarkdown text={v.text} />
                </div>
              )}
            </div>
          </div>
        );
      })}
      {typingIds.map((id) => {
        const a = id === agent.id ? agent : agents[id];
        if (!a) return null;
        return (
          <div className="typing" key={"ty" + id} role="status" aria-live="polite">
            <Avatar agent={a} size={24} />
            <span>{detailLabel(a.detail) || t("chat.thinking", { name: speaker(a) })}</span>
            <span className="dots" aria-hidden="true">
              <i />
              <i />
              <i />
            </span>
          </div>
        );
      })}
    </>
  );
}

/** "<name> finished replying", once each time an agent stops replying in
 *  this conversation (replying: the ids replying now, joined). */
function useFinishedReplies(sessionId: string, replying: string, agents: Record<string, AgentView>): string {
  const [msg, setMsg] = useState("");
  const prev = useRef({ sessionId, ids: replying });
  const names = useRef(agents);
  names.current = agents;
  const timer = useRef(0);
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => {
    const was = prev.current;
    prev.current = { sessionId, ids: replying };
    if (was.sessionId !== sessionId) return setMsg("");
    const now = new Set(replying.split(",").filter(Boolean));
    const ended = was.ids.split(",").filter((id) => id && !now.has(id));
    if (ended.length === 0) return;
    setMsg(
      ended
        .map((id) => {
          const a = names.current[id];
          return t("chat.doneReplying", { name: a ? (isChat(a) ? chatTitle(a) : a.name) : id });
        })
        .join(" "),
    );
    // cleared after a moment so the same words are announced again next time
    clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setMsg(""), 4000);
  }, [sessionId, replying]);
  return msg;
}

/** 新消息: the first reply the person has not seen yet. The first time
 *  the conversation opens on it, it is scrolled into view. */
function NewDivider() {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = ref.current;
    const feed = el?.closest(".feed");
    if (!el || !feed) return;
    // only when the new replies start above what is shown
    if (el.getBoundingClientRect().top < feed.getBoundingClientRect().top + 40 || feed.scrollHeight - feed.clientHeight - feed.scrollTop < 4) el.scrollIntoView({ block: "start" });
  }, []);
  return (
    <div className="newdiv" ref={ref} role="separator">
      <span>{t("unread.new")}</span>
    </div>
  );
}

/** Answers to the same message after 重新生成: the one the model sees
 *  (last) and the earlier ones, switched with ‹ n/m ›. */
function Versions({ older, current }: { older: FeedItem[][]; current: FeedItem[] }) {
  const all = [...older, current];
  const [i, setI] = useState(all.length - 1);
  const at = Math.min(i, all.length - 1);
  const live = at === all.length - 1;
  const shown = all[at];
  // the question once (from the shown version), then its answer
  const q = shown.filter((x) => x.k === "user" || x.k === "time");
  const a = shown.filter((x) => x.k !== "user" && x.k !== "time");
  return (
    <div className={"versions" + (live ? "" : " old")}>
      <Rows items={q} />
      {live ? (
        <Rows items={a} />
      ) : (
        <div className="supbody">
          <MsgCtx.Provider value={null}>
            <Rows items={a} />
          </MsgCtx.Provider>
        </div>
      )}
      <div className="vswitch" role="group" aria-label={t("msg.versions")}>
        <button type="button" className="ib" aria-label={t("msg.prevVersion")} disabled={at === 0} onClick={() => setI(at - 1)}>
          <ChevronLeft size={13} />
        </button>
        <span>{t("msg.versionOf", { n: at + 1, m: all.length })}</span>
        <button type="button" className="ib" aria-label={t("msg.nextVersion")} disabled={live} onClick={() => setI(at + 1)}>
          <ChevronRight size={13} />
        </button>
        {!live && <span className="muted">· {t("msg.oldVersion")}</span>}
      </div>
    </div>
  );
}

// ---------------------------------------------------------------- feed

function itemHasSeq(it: FeedItem, seq: number): boolean {
  if (it.k === "user") return it.seq === seq;
  if (it.k === "agent") return Number(it.id) === seq;
  if (it.k === "turn") return Number(it.id) === seq || it.parts.some((p) => p.k === "msg" && Number(p.it.id) === seq);
  return Number(it.id) === seq;
}

export function Feed({
  sessionId,
  agent,
  channel,
  items,
  working,
  loading,
  error,
  topic,
  shows,
  elsewhere,
}: {
  sessionId: string;
  agent: AgentView;
  channel?: ChannelView;
  items: FeedItem[];
  /** agents whose turn here is open (turn/start without turn/end) */
  working?: Set<string>;
  loading: boolean;
  error?: string;
  /** a channel's topic (话题, its root seq): this feed is its thread */
  topic?: number;
  /** the agents whose live output this feed shows */
  shows?: (agent: string) => boolean;
  /** messages shown in another feed (a topic's): a search jump to one is not this feed's */
  elsewhere?: ReadonlyMap<number, number>;
}) {
  const ref = useRef<HTMLDivElement>(null);
  // a topic's thread keeps its own place, apart from the main feed's
  const key = topic ? topicKey(sessionId, topic) : sessionId;
  // coming back to a conversation read further up: where it was left
  const restore = useRef<number | null>(scrollMemo.get(key) ?? null);
  const stick = useRef(restore.current === null);
  const pinnedRef = useRef(restore.current === null);
  const [pinned, setPinned] = useState(restore.current === null);
  const progScroll = useRef(false);
  const lastTop = useRef(0);
  const userScrolledUp = useRef(false);
  const touchY = useRef<number | null>(null);
  const setPinnedSafe = (v: boolean) => {
    if (pinnedRef.current === v) return;
    pinnedRef.current = v;
    setPinned(v);
  };
  const scrollToEnd = (smooth = false) => {
    const el = ref.current;
    if (!el) return;
    progScroll.current = true;
    if (smooth) el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
    else el.scrollTop = el.scrollHeight;
    lastTop.current = el.scrollTop;
    requestAnimationFrame(() => {
      progScroll.current = false;
    });
  };
  // 新消息: where the person stopped reading, as it was when they opened it
  const readAtOpen = useRef<number | null>(null);
  const summary = useStore((s) => s.summaries[sessionId]);
  if (readAtOpen.current === null && summary) readAtOpen.current = summary.unread && !topic ? summary.read ?? 0 : Infinity;
  const agents = useStore((s) => s.agents);
  const bubbles = useStore((s) => s.bubbles);
  // agents whose turn is open in the feed: their live output grows inside it
  const openTurns = useMemo(() => new Set(items.filter((i): i is Extract<FeedItem, { k: "turn" }> => i.k === "turn" && i.open).map((i) => i.agent)), [items]);
  // Agents in this conversation that wait for a person to take over their browser.
  const takeovers = useMemo(() => {
    if (topic) return [];
    const ids = channel ? channel.members : [agent.id];
    const pendingCall = new Set<string>();
    for (const it of items)
      if (it.k === "turn")
        for (const p of it.parts) if (p.k === "steps") for (const st of p.steps) if (st.call.name === "browser_request_takeover" && !st.result) pendingCall.add(it.agent);
    return ids
      .map((id) => agents[id])
      .filter(
        (a): a is AgentView =>
          !!a && !!takeoverReason(a) && (a.statusSession ? a.statusSession === sessionId : pendingCall.has(a.id) || (!channel && a.session === sessionId)),
      );
  }, [items, agents, channel, agent.id, sessionId, topic]);

  // A long conversation renders its latest blocks only; 显示更早的 adds more
  // above, keeping what is on screen where it was.
  const [shownN, setShownN] = useState(FEED_WINDOW);
  useEffect(() => setShownN(FEED_WINDOW), [key]);
  // cut before the last shownN messages / turns, at a message boundary
  const { cut, hidden } = useMemo(() => {
    let n = 0;
    for (let i = items.length - 1; i >= 0; i--) {
      const k = items[i].k;
      if (k === "user" || k === "turn" || k === "agent") n++;
      if (n > shownN && k === "user") return { cut: i + 1, hidden: items.slice(0, i + 1).filter((x) => x.k === "user" || x.k === "turn" || x.k === "agent").length };
    }
    return { cut: 0, hidden: 0 };
  }, [items, shownN]);
  const all = useMemo(() => blocks(cut ? items.slice(cut) : items), [items, cut]);
  // the first reply after the read position gets the divider
  // (readAt is captured once, when the summary first arrives)
  const readAt = readAtOpen.current;
  const firstNew = useMemo(() => {
    if (readAt === null || readAt === Infinity) return null;
    const it = items.find((i) => (i.k === "turn" || i.k === "agent") && Number(i.id) > readAt);
    return it ? it.id : null;
  }, [items, readAt]);
  // a message found by search: expand shownN if needed, then scroll to it
  const jump = useStore((s) => (s.jump?.session === sessionId ? s.jump : null));
  useEffect(() => {
    if (!jump || loading || elsewhere?.has(jump.seq) || (jump.pane && jump.pane !== topic)) return;
    const idx = items.findIndex((it) => itemHasSeq(it, jump.seq));
    // a topic's thread takes only its own messages
    if (topic && (idx < 0 || (jump.seq === topic && !jump.pane))) return;
    if (idx >= 0 && idx < cut) {
      const need = items.slice(idx).filter((x) => x.k === "user" || x.k === "turn" || x.k === "agent").length + 5;
      setShownN((n) => Math.max(n, need));
      return;
    }
    const id = setTimeout(() => {
      stick.current = false;
      setPinnedSafe(false);
      jumpTo(ref.current, jump.seq);
      setState({ jump: null });
    }, 100);
    return () => clearTimeout(id);
  }, [jump, loading, items, cut, elsewhere, topic]);
  // reading: at the end of the conversation, with the window in front
  const lastSeq = useStore((s) => {
    const ev = s.events[sessionId];
    return ev && ev.length ? ev[ev.length - 1].seq : 0;
  });
  useEffect(() => {
    if (!lastSeq || loading || topic) return;
    const tick = () => {
      if (document.visibilityState === "visible" && stick.current && getState().current === sessionId && getState().view === "chat") markRead(sessionId, lastSeq);
    };
    tick();
    document.addEventListener("visibilitychange", tick);
    const el = ref.current;
    el?.addEventListener("scroll", tick, { passive: true });
    return () => {
      document.removeEventListener("visibilitychange", tick);
      el?.removeEventListener("scroll", tick);
    };
  }, [sessionId, lastSeq, loading, topic]);
  const anchor = useRef<number | null>(null);
  const showOlder = () => {
    const el = ref.current;
    anchor.current = el ? el.scrollHeight - el.scrollTop : null;
    setShownN((n) => n + FEED_WINDOW);
  };
  const onScroll = () => {
    const el = ref.current;
    if (!el) return;
    const gap = el.scrollHeight - el.scrollTop - el.clientHeight;
    const nearBottom = gap < 80;
    const movedUp = el.scrollTop < lastTop.current - 2;
    lastTop.current = el.scrollTop;
    if (nearBottom) {
      stick.current = true;
      userScrolledUp.current = false;
      scrollMemo.delete(key);
      setPinnedSafe(true);
    } else if (!progScroll.current && (movedUp || userScrolledUp.current || !stick.current)) {
      stick.current = false;
      scrollMemo.set(key, el.scrollHeight - el.scrollTop);
      setPinnedSafe(false);
    }
  };
  const jumpBottom = () => {
    stick.current = true;
    userScrolledUp.current = false;
    scrollMemo.delete(key);
    setPinnedSafe(true);
    // glide over a short way; from far up, go at once
    const el = ref.current;
    scrollToEnd(!!el && el.scrollHeight - el.scrollTop - el.clientHeight < el.clientHeight * 2);
  };
  // the person sent here: follow to the end, wherever they were reading
  const jumpBottomRef = useRef(jumpBottom);
  jumpBottomRef.current = jumpBottom;
  useEffect(() => onOwnSend((s) => s === key && jumpBottomRef.current()), [key]);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (restore.current !== null && items.length > 0) {
      progScroll.current = true;
      el.scrollTop = el.scrollHeight - restore.current;
      lastTop.current = el.scrollTop;
      restore.current = null;
      const near = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
      stick.current = near;
      setPinnedSafe(near);
      requestAnimationFrame(() => {
        progScroll.current = false;
      });
      return;
    }
    if (anchor.current !== null) {
      progScroll.current = true;
      el.scrollTop = el.scrollHeight - anchor.current;
      lastTop.current = el.scrollTop;
      anchor.current = null;
      requestAnimationFrame(() => {
        progScroll.current = false;
      });
      return;
    }
    if (stick.current) {
      scrollToEnd(false);
      settleUntil.current = performance.now() + SETTLE_MS;
    }
  }, [sessionId, items, shownN, takeovers.length]);

  // What grows between renders keeps the end in view when the person is
  // reading the end: while someone works here (the reply and the thinking
  // window revealing at their pace, a row opening), and for a moment after
  // the conversation opens or gains a row. Rows start as content-visibility
  // placeholders and take their real height once drawn, so the end measured
  // at first is not the end (a long conversation opened at its top).
  const busy = useRef(false);
  busy.current = openTurns.size > 0;
  const settleUntil = useRef(0);
  const channelFeed = !!channel && !topic;
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    let raf = 0;
    // Opening the topic pane reflows the main column. Its preview also
    // grows independently of the main log as replies come in.
    const follow = () => stick.current && (channelFeed || busy.current || performance.now() < settleUntil.current);
    const ro = new ResizeObserver(() => {
      if (!follow() || raf) return;
      raf = requestAnimationFrame(() => {
        raf = 0;
        if (follow()) scrollToEnd(false);
      });
    });
    // every row (the feed renders a window of them): a row above the end
    // drawn late moves the end too
    const watch = () => {
      ro.disconnect();
      if (channelFeed) ro.observe(el);
      for (const kid of el.children) ro.observe(kid);
    };
    watch();
    const mo = new MutationObserver(watch);
    mo.observe(el, { childList: true });
    return () => {
      if (raf) cancelAnimationFrame(raf);
      ro.disconnect();
      mo.disconnect();
    };
  }, [sessionId, channelFeed]);

  // what is added after the conversation has loaded animates in (lib/motion)
  useEffect(() => {
    const el = ref.current;
    if (!el || loading) return;
    let stop = () => {};
    const id = setTimeout(() => (stop = markEntering(el, sessionId)), 300);
    return () => {
      clearTimeout(id);
      stop();
    };
  }, [sessionId, loading]);

  // your bubbles can take the agent's colour (a channel's own colour)
  return (
    <div className="feedwrap">
      <div
        className="feed"
        ref={ref}
        data-sess={sessionId}
        onScroll={onScroll}
        onWheel={(e) => {
          if (e.deltaY < 0) userScrolledUp.current = true;
        }}
        onTouchStart={(e) => {
          touchY.current = e.touches[0]?.clientY ?? null;
        }}
        onTouchMove={(e) => {
          const y = e.touches[0]?.clientY;
          if (touchY.current !== null && y !== undefined && y > touchY.current + 4) {
            userScrolledUp.current = true;
          }
        }}
        onTouchEnd={() => {
          touchY.current = null;
        }}
        data-bubbles={bubbles}
        style={bubbleVars(bubbles, bubbleColor(agent, channel)) as CSSProperties | undefined}
      >
      {error && (
        <div className="sys err">
          <span className="dot err" />
          {t("chat.loadFailed", { error })}
          <button className="linkbtn" type="button" onClick={() => loadSession(sessionId)}>
            {t("common.retry")}
          </button>
        </div>
      )}
      {loading && items.length === 0 && <Skeleton kind="chat" />}
      {!loading && !topic && !channel && agent.kind === "chat" && !agent.localAgent && hidden === 0 && <ChatOpening agent={agent} empty={items.length === 0} />}
      {!loading && !topic && items.length === 0 && !channel && (agent.kind !== "chat" || !!agent.localAgent) && (
        <div className="feedintro">
          <Avatar agent={agent} size={56} />
          <b>{agent.kind === "chat" && agent.localAgent ? speaker(agent) : agent.name}</b>
          {/* the role says what it is for; a folder only when the person chose one */}
          {agent.role && agent.kind !== "chat" && <span className="small">{agent.role}</span>}
          {(agent.projectRoot || agent.sharedWorkspace) ? (
            <span className="small">{t("chat.emptyInDir", { dir: shortPath(agent.projectRoot || agent.sharedWorkspace!) })}</span>
          ) : (
            // a new agent writes its own greeting first: do not ask for a message while it does
            agent.kind !== "chat" && !agent.localAgent && <span className="small">{t(agent.status === "running" ? "chat.emptyGreeting" : "chat.emptyDesc")}</span>
          )}
        </div>
      )}
      {!loading && !topic && channel && !items.some((i) => i.k === "user" || i.k === "agent" || i.k === "turn") && (
        <ChannelOpening channel={channel} />
      )}
      <SessionCtx.Provider value={sessionId}>
      {hidden > 0 && (
        <button className="feedolder" type="button" onClick={showOlder}>
          {t("chat.showOlder", { n: hidden })}
        </button>
      )}
      {all.map((b) =>
        b.kind === "sup" ? (
          <Superseded key={"sup" + b.items[0].id} rw={b.rw} rows={b.items} />
        ) : b.kind === "versions" ? (
          <Versions key={"v" + b.older[0][0].id} older={b.older} current={b.current} />
        ) : (
          <Rows key={"r" + b.items[0].id} items={b.items} firstNew={firstNew} />
        ),
      )}
      </SessionCtx.Provider>
      {takeovers.length > 0 && (
        <Suspense fallback={null}>
          {takeovers.map((a) => (
            <ErrorBoundary key={a.id} variant="inline">
              <TakeoverCard agent={a} reason={takeoverReason(a) ?? ""} />
            </ErrorBoundary>
          ))}
        </Suspense>
      )}
      <LiveTail sessionId={sessionId} agent={agent} channel={channel} working={working} openTurns={openTurns} agents={agents} busyRef={busy} shows={shows} />
      </div>
      {!pinned && (
        <button type="button" className="jumpbot" onClick={jumpBottom} aria-label={t("feed.jumpBottom")} title={t("feed.jumpBottom")}>
          <ArrowDown size={15} />
        </button>
      )}
    </div>
  );
}
