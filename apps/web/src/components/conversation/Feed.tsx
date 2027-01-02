import { ChannelOpening } from "./ChannelOpening";
import { jumpTo } from "../MsgExtras";
import { Skeleton } from "../Skeleton";
import { markEntering, reducedMotion } from "../../lib/motion";
import { atEnd, readUp, returnToEnd, touchDirection } from "../../lib/feedScroll";
import { Fragment, memo, Suspense, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { lazyRetry } from "../../lib/chunks";
import { ArrowDown, ChevronRight, ChevronLeft } from "lucide-react";
import { type AgentView, type ChannelView } from "../../api";
import { t } from "../../i18n";
import type { FeedItem } from "../../projection";
import { chatTitle, isChat, loadSession, setState, useStore, useSessionStreams, getState, markRead, topicKey } from "../../store";
import { takeoverReason } from "../../lib/takeover";

const TakeoverCard = lazyRetry(() => import("../Browser").then((m) => ({ default: m.TakeoverCard })));
import { detailLabel } from "../../format";
import { Avatar, bubbleColor, bubbleVars } from "../Avatar";
import { StreamMarkdown } from "../StreamMarkdown";
import { LiveThought } from "./timeline";
import { MsgCtx, ReplyAgentCtx, SessionCtx, VersionCtx } from "./context";
import { speaker, shortPath } from "./util";
import { scrollMemo, FEED_WINDOW, blocks, groupFeed } from "./feedUtil";
import { onOwnSend } from "../../lib/ownSend";
import { FeedRow, rowAgents } from "./FeedRow";
import { ChatOpening } from "./other";
import { PrimaryMeeting } from "./PrimaryMeeting";
import { ErrorBoundary } from "../ErrorBoundary";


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

function ReplyDots() {
  return <span className="dots" aria-hidden="true"><i /><i /><i /></span>;
}

function LiveTail({
  sessionId,
  agent,
  channel,
  working,
  openTurns,
  agents,
  shows,
}: {
  sessionId: string;
  agent?: AgentView;
  channel?: ChannelView;
  working?: Set<string>;
  openTurns: Set<string>;
  agents: Record<string, AgentView>;
  /** the agents whose live output this feed shows (a channel's topics
   *  each show their own) */
  shows?: (agent: string) => boolean;
}) {
  const all = useSessionStreams(sessionId);
  const live = useMemo(() => (shows ? all.filter(([k]) => shows(k.slice(k.indexOf("|") + 1))) : all), [all, shows]);
  const approvals = useStore((s) => s.approvals);
  // who is working with nothing on screen yet: in a chat the agent; in a
  // channel every member whose turn here is open (each says so on its own line)
  const typingIds = (channel ? channel.members.filter((m) => working?.has(m)) : agent?.status === "running" && (!agent.statusSession || agent.statusSession === sessionId) ? [agent.id] : [])
    .filter((id) => agents[id]?.status === "running" || id === agent?.id)
    .filter((id) => !approvals.some((a) => a.agent === id && a.session === sessionId))
    .filter((id) => !live.some(([k, v]) => k.endsWith("|" + id) && (v.text || v.thinking)))
    .filter((id) => !openTurns.has(id))
    .filter((id) => !shows || shows(id));
  // who is replying right now (a growing reply is not a live region: it
  // would be read out word by word); when one stops, it is said once
  const replying = [...new Set([...openTurns, ...live.filter(([, v]) => v.text || v.thinking).map(([k]) => k.split("|")[1])])].sort().join(",");
  const done = useFinishedReplies(sessionId, replying, agents);
  // The scroll control follows this feed's own activity, including the
  // wait for the first token. No new stream subscription in the row list.
  const busy = typingIds.length > 0 || !!replying;
  return (
    <>
      <div className="sr-only" role="status" aria-live="polite" aria-atomic="true" data-replying={busy || undefined}>
        {done}
      </div>
      {live.map(([k, v]) => {
        const agId = k.split("|")[1];
        const a = agents[agId];
        if (!v.text && !v.thinking) return null;
        if (openTurns.has(agId)) return null; // shown inside its turn
        return (
          <div className="m-agent live" key={k}>
            <Avatar agent={a} size={28} animated />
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
                  <ReplyAgentCtx.Provider value={a}>
                    <StreamMarkdown text={v.text} />
                  </ReplyAgentCtx.Provider>
                </div>
              )}
            </div>
          </div>
        );
      })}
      {typingIds.map((id) => {
        const a = id === agent?.id ? agent : agents[id];
        if (!a) return null;
        return (
          <div className="typing" key={"ty" + id} role="status" aria-live="polite">
            <Avatar agent={a} size={24} animated />
            <span>{detailLabel(a.detail) || t("chat.thinking", { name: speaker(a) })}</span>
            <ReplyDots />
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

/** The current input owns this component's key, so a new generation always
 *  opens on the latest page. Browsing only changes what this viewer sees. */
function Versions({ older, current, jumpSeq, onBrowse, firstNew }: {
  older: FeedItem[][];
  current: FeedItem[];
  jumpSeq?: number;
  onBrowse: () => void;
  firstNew: string | null;
}) {
  const acts = useContext(MsgCtx);
  const [index, setIndex] = useState(older.length);
  const at = Math.min(index, older.length);
  const live = at === older.length;
  const shown = live ? current : older[at];
  const prompt = shown.find((it) => it.k === "user")!;
  const controls = useRef<HTMLDivElement>(null);
  const focus = useRef<number | null>(null);
  useLayoutEffect(() => {
    if (jumpSeq === undefined) return;
    const page = [...older, current].findIndex((rows) => rows.some((it) => itemHasSeq(it, jumpSeq)));
    if (page >= 0) setIndex(page);
  }, [jumpSeq, older, current]);
  useLayoutEffect(() => {
    if (focus.current === null) return;
    // The question and its buttons were replaced. Keep keyboard/touch focus
    // on the same arrow, or the available one at the end of the range.
    const buttons = controls.current?.querySelectorAll("button");
    const preferred = buttons?.[focus.current];
    const target = preferred?.disabled ? buttons?.[1 - focus.current] : preferred;
    target?.focus({ preventScroll: true });
    focus.current = null;
  }, [at]);
  const move = (delta: number, keyboard: boolean) => {
    if (at + delta < 0 || at + delta > older.length) return;
    if (keyboard || window.matchMedia("(hover: none)").matches) focus.current = delta < 0 ? 0 : 1;
    onBrowse();
    setIndex(at + delta);
  };
  const pager = (
    <div ref={controls} className="vswitch" role="group" aria-label={t("msg.versions")}
      onKeyDown={(e) => {
        if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
        e.preventDefault();
        e.stopPropagation();
        move(e.key === "ArrowLeft" ? -1 : 1, true);
      }}>
      <button type="button" className="ix mact" title={t("msg.prevVersion")} aria-label={t("msg.prevVersion")} disabled={at === 0} onClick={(e) => move(-1, e.detail === 0)}>
        <ChevronLeft size={14} />
      </button>
      <span aria-live="polite" title={live ? t("msg.versions") : t("msg.oldVersion")}>{t("msg.versionOf", { n: at + 1, m: older.length + 1 })}</span>
      <button type="button" className="ix mact" title={t("msg.nextVersion")} aria-label={t("msg.nextVersion")} disabled={live} onClick={(e) => move(1, e.detail === 0)}>
        <ChevronRight size={14} />
      </button>
    </div>
  );
  return (
    <div className={"versions" + (live ? "" : " old")} tabIndex={-1}
      onPointerUp={(e) => {
        if (e.pointerType === "touch" && !(e.target as Element).closest("button,a,input,textarea,select")) e.currentTarget.focus({ preventScroll: true });
      }}>
      <VersionCtx.Provider value={{ id: prompt.id, pager }}>
        <MsgCtx.Provider value={live ? acts : null}>
          <Rows items={shown} firstNew={live ? firstNew : null} />
        </MsgCtx.Provider>
      </VersionCtx.Provider>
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
  /** IM history can outlive the original agent. */
  agent?: AgentView;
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
  const previous = useRef({ top: 0, range: 0 });
  const touch = useRef<Pick<Touch, "clientX" | "clientY"> | null>(null);
  const glide = useRef<(() => void) | undefined>(undefined);
  const stopGlide = () => {
    glide.current?.();
    glide.current = undefined;
  };
  useLayoutEffect(() => stopGlide, []);
  const setPinnedSafe = (v: boolean) => {
    if (pinnedRef.current === v) return;
    pinnedRef.current = v;
    setPinned(v);
  };
  const recordPosition = useCallback((el: HTMLElement) => {
    previous.current = { top: el.scrollTop, range: el.scrollHeight - el.clientHeight };
  }, []);
  const setTop = useCallback((el: HTMLElement, top: number) => {
    el.scrollTop = top;
    recordPosition(el);
  }, [recordPosition]);
  // Pause before the browser's scroll event. A streamed row can grow in
  // the same frame as the gesture and pull the reader back down otherwise.
  const pauseFollow = (el: HTMLElement) => {
    stopGlide();
    stick.current = false;
    scrollMemo.set(key, el.scrollHeight - el.scrollTop);
    setPinnedSafe(false);
  };
  const readEarlier = (target: EventTarget) => {
    const el = ref.current;
    if (!el || !stick.current || (el.scrollTop <= 0 && !glide.current)) return;
    // A nested log or code viewer may consume the gesture itself.
    for (let node = target instanceof Element ? target : null; node && node !== el; node = node.parentElement) {
      if (node.scrollTop > 0 && /auto|scroll/.test(getComputedStyle(node).overflowY)) return;
    }
    pauseFollow(el);
  };
  // 新消息: where the person stopped reading, as it was when they opened it
  const readAtOpen = useRef<number | null>(null);
  const im = useStore((s) => s.sessions[sessionId]?.kind === "im");
  const summary = useStore((s) => s.summaries[sessionId]);
  if (readAtOpen.current === null && summary) readAtOpen.current = summary.unread && !topic ? summary.read ?? 0 : Infinity;
  const agents = useStore((s) => s.agents);
  const bubbles = useStore((s) => s.bubbles);
  // agents whose turn is open in the feed: their live output grows inside it
  const openTurns = useMemo(() => new Set(items.filter((i): i is Extract<FeedItem, { k: "turn" }> => i.k === "turn" && i.open).map((i) => i.agent)), [items]);
  // Agents in this conversation that wait for a person to take over their browser.
  const takeovers = useMemo(() => {
    if (topic || !agent) return [];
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
  }, [items, agents, channel, agent, sessionId, topic]);

  // A long conversation renders its latest blocks only; 显示更早的 adds more
  // above, keeping what is on screen where it was.
  const [shownN, setShownN] = useState(FEED_WINDOW);
  useEffect(() => setShownN(FEED_WINDOW), [key]);
  // cut before the last shownN messages / turns, at a message boundary
  const { cut, hidden } = useMemo(() => {
    let n = 0;
    for (let i = items.length - 1; i >= 0; i--) {
      if (items[i].superseded) continue;
      const k = items[i].k;
      if (k === "user" || k === "turn" || k === "agent") n++;
      if (n > shownN && k === "user") return { cut: i + 1, hidden: items.slice(0, i + 1).filter((x) => !x.superseded && (x.k === "user" || x.k === "turn" || x.k === "agent")).length };
    }
    return { cut: 0, hidden: 0 };
  }, [items, shownN]);
  const all = useMemo(() => blocks(cut ? items.slice(cut) : items), [items, cut]);
  // the first reply after the read position gets the divider
  // (readAt is captured once, when the summary first arrives)
  const readAt = readAtOpen.current;
  const firstNew = useMemo(() => {
    if (readAt === null || readAt === Infinity) return null;
    const it = items.find((i) => !i.superseded && (i.k === "turn" || i.k === "agent") && Number(i.id) > readAt);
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
      stopGlide();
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
    const movedUp = readUp(el, previous.current);
    recordPosition(el);
    if (atEnd(el)) {
      stick.current = true;
      scrollMemo.delete(key);
      setPinnedSafe(true);
    } else if (movedUp || !stick.current) {
      pauseFollow(el);
    }
  };
  const browsing = useRef(0);
  useLayoutEffect(() => () => cancelAnimationFrame(browsing.current), []);
  const browse = (bubble?: Element | null) => {
    // Allow one paint for content-visibility:auto to replace its placeholder
    // before deciding whether this version still fits in the viewport.
    stopGlide();
    stick.current = false;
    cancelAnimationFrame(browsing.current);
    browsing.current = requestAnimationFrame(() => {
      // Expanding near the bottom otherwise hides the newly revealed
      // text above the viewport as ResizeObserver follows the answer.
      if (bubble?.isConnected) {
        const bounds = bubble.getBoundingClientRect();
        const feed = ref.current?.getBoundingClientRect();
        if (feed && (bounds.top < feed.top || bounds.bottom > feed.bottom)) bubble.scrollIntoView({ block: "start" });
      }
      browsing.current = requestAnimationFrame(() => {
        browsing.current = 0;
        onScroll();
      });
    });
  };
  const jumpBottom = (animate: boolean) => {
    const el = ref.current;
    if (!el) return;
    restore.current = null;
    stopGlide();
    stick.current = true;
    scrollMemo.delete(key);
    setPinnedSafe(true);
    glide.current = returnToEnd(el, !animate || reducedMotion(), (top, done) => {
      setTop(el, top);
      if (done) glide.current = undefined;
    });
  };
  // the person sent here: follow to the end, wherever they were reading
  const jumpBottomRef = useRef(jumpBottom);
  jumpBottomRef.current = jumpBottom;
  useEffect(() => onOwnSend((s) => s === key && jumpBottomRef.current(false)), [key]);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (restore.current !== null && items.length > 0) {
      setTop(el, el.scrollHeight - restore.current);
      restore.current = null;
      stick.current = atEnd(el);
      if (stick.current) scrollMemo.delete(key);
      setPinnedSafe(stick.current);
      return;
    }
    if (anchor.current !== null) {
      setTop(el, el.scrollHeight - anchor.current);
      anchor.current = null;
      return;
    }
    if (stick.current && !glide.current) setTop(el, el.scrollHeight);
  }, [key, items, shownN, takeovers.length, setTop]);

  // Observe both the rows and the viewport. A late image, the keyboard or
  // the topic pane can change the bottom long after a turn finishes.
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => {
      if (!el.clientHeight || glide.current || browsing.current || restore.current !== null) return;
      if (!stick.current && el.scrollHeight <= el.clientHeight) {
        stick.current = true;
        scrollMemo.delete(key);
        setPinnedSafe(true);
      } else if (!stick.current) {
        scrollMemo.set(key, el.scrollHeight - el.scrollTop);
      } else if (!atEnd(el)) {
        setTop(el, el.scrollHeight);
      }
    });
    // every row (the feed renders a window of them): a row above the end
    // drawn late moves the end too
    const watch = () => {
      ro.disconnect();
      ro.observe(el);
      for (const kid of el.children) ro.observe(kid);
    };
    watch();
    const mo = new MutationObserver(watch);
    mo.observe(el, { childList: true });
    return () => {
      ro.disconnect();
      mo.disconnect();
    };
  }, [key, setTop]);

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

  const meeting = agent?.primary && agent.introducing && agent.session === sessionId && hidden === 0;
  // your bubbles can take the agent's colour (a channel's own colour)
  return (
    <div className="feedwrap">
      <div
        className="feed"
        ref={ref}
        data-sess={sessionId}
        onScroll={onScroll}
        onPointerDown={(e) => {
          const el = ref.current;
          if (!el || e.target !== el || !stick.current || el.scrollHeight <= el.clientHeight) return;
          // Grabbing the vertical scrollbar track/thumb pauses follow immediately so streaming does not pull it back.
          const r = el.getBoundingClientRect();
          if (e.clientX >= r.left + el.clientLeft + el.clientWidth || e.clientX < r.left + el.clientLeft) {
            pauseFollow(el);
          }
        }}
        onKeyDown={(e) => {
          if (e.altKey || e.ctrlKey || e.metaKey) return;
          const target = e.target;
          if (target instanceof HTMLElement && target.matches("input, textarea, select, [contenteditable]")) return;
          if (e.key === "PageUp" || e.key === "ArrowUp" || e.key === "Home" || (e.key === " " && e.shiftKey)) {
            readEarlier(e.target);
          }
        }}
        onClickCapture={(e) => {
          if (!(e.target instanceof Element)) return;
          if (e.target.closest("[data-edit-message]")) browse();
          else if (e.target.closest(".bubmore")) browse(e.target.closest(".bubble"));
        }}
        onWheel={(e) => {
          if (!e.ctrlKey && e.deltaY < 0 && -e.deltaY > Math.abs(e.deltaX)) readEarlier(e.target);
        }}
        onTouchStart={(e) => {
          touch.current = e.touches.length === 1 ? e.touches[0] : null;
        }}
        onTouchMove={(e) => {
          if (!touch.current || e.touches.length !== 1) return;
          const next = e.touches[0];
          const direction = touchDirection(touch.current, next);
          if (direction) touch.current = next;
          if (direction > 0) readEarlier(e.target);
        }}
        onTouchEnd={() => {
          touch.current = null;
        }}
        onTouchCancel={() => {
          touch.current = null;
        }}
        data-bubbles={agent ? bubbles : "neutral"}
        style={agent ? bubbleVars(bubbles, bubbleColor(agent, channel)) as CSSProperties : undefined}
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
      {!loading && !error && im && !items.length && <div className="feedintro">{t("im.historyEmpty")}</div>}
      {!loading && !im && !topic && !channel && agent?.kind === "chat" && !agent.localAgent && hidden === 0 && <ChatOpening agent={agent} empty={items.length === 0} />}
      {!loading && !error && !topic && !channel && meeting && (
        <PrimaryMeeting agent={agent} />
      )}
      {!loading && !im && !topic && items.length === 0 && !channel && !meeting && agent && (agent.kind !== "chat" || !!agent.localAgent) && (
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
        b.kind === "versions" ? (
          <Versions key={"v" + b.current[0].id} older={b.older} current={b.current} firstNew={firstNew} jumpSeq={jump?.seq} onBrowse={browse} />
        ) : (
          <Rows key={"r" + b.items[0].id} items={b.items} firstNew={firstNew} />
        ),
      )}
      {takeovers.length > 0 && (
        <Suspense fallback={null}>
          {takeovers.map((a) => (
            <ErrorBoundary key={a.id} variant="inline">
              <TakeoverCard agent={a} reason={takeoverReason(a) ?? ""} />
            </ErrorBoundary>
          ))}
        </Suspense>
      )}
      <LiveTail sessionId={sessionId} agent={agent} channel={channel} working={working} openTurns={openTurns} agents={agents} shows={shows} />
      </SessionCtx.Provider>
      </div>
      {!pinned && (
        <button type="button" className="jumpbot" onClick={() => jumpBottom(true)} aria-label={t("feed.jumpBottom")} title={t("feed.jumpBottom")}>
          <span className="jumpface" aria-hidden="true">
            <ReplyDots />
            <ArrowDown size={20} strokeWidth={1.7} />
          </span>
        </button>
      )}
    </div>
  );
}
