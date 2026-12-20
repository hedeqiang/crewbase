import { useCallback, useMemo } from "react";
import { ChevronLeft, MessagesSquare, X } from "lucide-react";
import type { AgentView, ChannelView, ModelRef, SessionEvent } from "../../api";
import { t } from "../../i18n";
import { project, type FeedItem } from "../../projection";
import { setOpenTopic, topicKey } from "../../store";
import { topicTitle, topicRecipients, type TopicSplit } from "../../lib/topics";
import { useSwipeDismiss } from "../../lib/useSwipeDismiss";
import "../../styles/topic-pane.css";
import { excerpt, FeedCtx, type FeedCtxValue } from "../MsgExtras";
import { Feed } from "./Feed";
import { Composer } from "./Composer";
import { WaitingFor } from "../WaitingFor";
import { TopicCtx, useTopicDraft } from "./topicCard";
import { TopicPeople } from "./TopicPreview";

const NO_EVENTS: SessionEvent[] = [];

/** The topic's items as its thread shows them: the root first, then a line
 *  with the count, then what followed. The root's own turn (an agent's
 *  reply answered in topic) is over here unless the agent works in it. */
export function topicItems(items: FeedItem[], root: number, replies: number, working: boolean, opened: boolean): FeedItem[] {
  const at = items.findIndex((it) => (it.k === "user" ? it.seq === root : it.k === "turn" ? it.parts.some((p) => p.k === "msg" && Number(p.it.id) === root) : Number(it.id) === root));
  if (at < 0) return items;
  const out = items.slice();
  const it = out[at];
  if (it.k === "turn" && it.open && !working) out[at] = { ...it, open: false };
  // a message answered in topic later was delivered in the main feed: its receipts are there
  if (it.k === "user" && it.receipts && !opened) out[at] = { ...it, receipts: undefined };
  out.splice(at + 1, 0, { k: "sys", id: "topic:" + root, tone: "topic", text: "", key: replies ? (replies === 1 ? "topic.oneReply" : "topic.replies") : opened ? "topic.thread" : "topic.empty", vars: { n: String(replies) } });
  return out;
}

/** A channel's topic (话题) beside its feed: the root, the topic's
 *  messages and work rendered as the feed renders them, and a composer
 *  that posts in it. */
export function TopicPane({
  sessionId,
  agent,
  channel,
  root,
  split,
  events,
  cardTypes,
  feedCtx,
  ctx,
  lastModel,
  stuck,
}: {
  sessionId: string;
  agent: AgentView;
  channel: ChannelView;
  root: number;
  split: TopicSplit;
  /** the channel's whole log (the root of a topic not opened yet) */
  events: SessionEvent[];
  cardTypes: ReadonlySet<string>;
  feedCtx: FeedCtxValue;
  ctx?: { tokens: number; window: number; model?: ModelRef };
  lastModel?: ModelRef;
  stuck?: ModelRef;
}) {
  const info = split.topics.get(root);
  const own = split.events.get(root);
  // a message answered in topic for the first time: the topic is just its root
  const rootEv = useMemo(() => (own ?? events).find((e) => e.seq === root && (e.type === "message/user" || e.type === "message/assistant")), [own, events, root]);
  const stream = useMemo(() => own ?? (rootEv ? [rootEv] : NO_EVENTS), [own, rootEv]);
  const proj = useMemo(() => project(stream, cardTypes), [stream, cardTypes]);
  const rootAgent = info?.rootAgent ?? (rootEv?.type === "message/assistant" ? rootEv.agent : undefined);
  const busyHere = !!rootAgent && split.busy.get(rootAgent) === root;
  const opened = !!info?.opened;
  const items = useMemo(() => topicItems(proj.items, root, info?.replies ?? 0, busyHere, opened), [proj.items, root, info?.replies, busyHere, opened]);
  const busy = split.busy;
  const shows = useCallback((id: string) => busy.get(id) === root, [busy, root]);
  const scope = useMemo(() => ({ session: sessionId, pane: root }), [sessionId, root]);
  const paneCtx = useMemo<FeedCtxValue>(() => ({ ...feedCtx, topic: root, replyKey: topicKey(sessionId, root) }), [feedCtx, sessionId, root]);
  const agents = useMemo(() => {
    const targets = info ? topicRecipients(info, channel.owner)
      : rootEv?.type === "message/assistant" ? [rootEv.agent]
      : [rootEv?.data?.to, ...(rootEv?.data?.also ?? [])];
    const to = targets.filter((id): id is string => typeof id === "string" && channel.members.includes(id));
    return to.length ? to : [channel.owner];
  }, [info, rootEv, channel.owner, channel.members]);
  const { panel, handle, close } = useSwipeDismiss(1, () => setOpenTopic(sessionId, null));
  const title = info ? t("topic.title") : t("topic.create");
  const draft = useTopicDraft(sessionId, root);
  const summary = excerpt(topicTitle(rootEv));
  const heading = summary || "#" + channel.title;
  const thread = useMemo(() => ({ root, agents, heading }), [root, agents, heading]);
  return (
    <aside ref={panel} className="topicpane" aria-label={title + " · " + heading}>
      <div className="tphead" {...handle}>
        <button type="button" className="tpback" onClick={close}>
          <ChevronLeft size={17} aria-hidden />{t("topic.back")}
        </button>
        <MessagesSquare size={16} aria-hidden />
        <div className="tpheading">
          <span>{title} · #{channel.title}{draft && " · " + t("topic.draft")}</span>
          <b title={heading}>{heading}</b>
        </div>
        {info && <TopicPeople people={info.people} />}
        <button type="button" className="ix" aria-label={t("topic.close")} title={t("topic.close")} onClick={close}>
          <X size={15} />
        </button>
      </div>
      {!rootEv ? (
        <div className="tpmissing muted">{t("topic.missing")}</div>
      ) : (
        <TopicCtx.Provider value={scope}>
          <FeedCtx.Provider value={paneCtx}>
            <Feed key={root} sessionId={sessionId} agent={agent} channel={channel} items={items} working={proj.openTurns} loading={false} topic={root} shows={shows} />
          </FeedCtx.Provider>
        </TopicCtx.Provider>
      )}
      {rootEv && (
        <>
          <WaitingFor runs={proj.subruns} />
          <Composer key={root} sessionId={sessionId} agent={agent} channel={channel} ctx={ctx} lastModel={lastModel} stuck={stuck} thread={thread} />
        </>
      )}
    </aside>
  );
}
