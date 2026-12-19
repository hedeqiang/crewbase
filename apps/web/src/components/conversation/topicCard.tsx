import { createContext, useContext } from "react";
import { ChevronRight, MessageSquareReply } from "lucide-react";
import { splitTopics, type TopicInfo, type TopicPerson, type TopicSplit } from "../../lib/topics";
import { t } from "../../i18n";
import { ago } from "../../format";
import { getState, myName, setOpenTopic, useStore } from "../../store";
import { Avatar, MeAvatar } from "../Avatar";
import { excerpt } from "../MsgExtras";

/* 话题 (topics) in a channel's feed: the card under a message that has
 * one, and 回复话题 on a message. Each card reads its own topic from the
 * split of the log (lib/topics, cached per log), so a change in one topic
 * re-renders its card, not the whole feed. */

export interface TopicScope {
  /** the channel's session */
  session: string;
  /** inside a topic's pane: its root (no cards there) */
  pane?: number;
}

/** Set in a channel's feeds only. */
export const TopicCtx = createContext<TopicScope | null>(null);

/** The split of a channel's log into its main feed and topics. */
export function topicsOf(session: string): TopicSplit | null {
  const events = getState().events[session];
  return events ? splitTopics(events) : null;
}

/** The topic whose root is seq, in a channel's main feed (else undefined). */
export function useTopicInfo(seq: number): TopicInfo | undefined {
  const ctx = useContext(TopicCtx);
  const on = !!ctx && ctx.pane === undefined;
  return useStore((s) => {
    if (!on) return undefined;
    const events = s.events[ctx.session];
    return events ? splitTopics(events).topics.get(seq) : undefined;
  });
}

/** "3 条回复" */
export const repliesLabel = (n: number) => (n === 1 ? t("topic.oneReply") : t("topic.replies", { n }));

function personName(p: TopicPerson, agents: ReturnType<typeof getState>["agents"]): string {
  if ("agent" in p) return agents[p.agent]?.name ?? p.agent;
  return p.human || myName(getState().profile);
}

function PersonAvatar({ p }: { p: TopicPerson }) {
  const a = useStore((s) => ("agent" in p ? s.agents[p.agent] : undefined));
  if ("agent" in p) return <Avatar agent={a} size={18} />;
  return <MeAvatar size={18} label={Array.from(p.human || myName(getState().profile))[0]} />;
}

/** Under a message with a topic, the way Lark shows a thread under a
 *  message: its latest two replies, one line each, then who is in it, how
 *  many replies and when the last came (or who is replying now). Click to
 *  open it beside the feed. */
export function TopicCard({ info, mine }: { info: TopicInfo; mine?: boolean }) {
  const ctx = useContext(TopicCtx);
  const agents = useStore((s) => s.agents);
  const open = useStore((s) => (ctx ? s.openTopic[ctx.session] === info.root : false));
  if (!ctx) return null;
  const working = info.working.map((id) => agents[id]?.name ?? id);
  const status =
    info.waiting > 0 ? (
      <span className="tcst warn">{t("topic.waitingApproval")}</span>
    ) : working.length > 0 ? (
      <span className="tcst on">
        {t("topic.working", { names: working.join(t("topic.sep")) })}
        <span className="dots" aria-hidden="true">
          <i />
          <i />
          <i />
        </span>
      </span>
    ) : info.replies === 0 ? (
      <span className="tcst">{t("topic.noReply")}</span>
    ) : info.last ? (
      <span className="tcst">{t("topic.lastAt", { when: ago(info.last.time) })}</span>
    ) : null;
  const shown = info.people.slice(0, 5);
  const label = t("topic.open") + " · " + repliesLabel(info.replies);
  return (
    <button
      type="button"
      className={"tcard" + (mine ? " mine" : "") + (open ? " on" : "")}
      aria-label={label}
      aria-pressed={open}
      title={label}
      onClick={() => setOpenTopic(ctx.session, open ? null : info.root)}
    >
      {info.recent.length > 0 && (
        <span className="tcrs">
          {info.recent.map((r) => (
            <span className="tcr" key={r.seq}>
              <b>{personName(r.agent ? { agent: r.agent } : { human: r.from ?? "" }, agents)}</b>
              <i>{t("topic.colon")}</i>
              <span>{excerpt(r.text, 120)}</span>
            </span>
          ))}
        </span>
      )}
      <span className="tcfoot">
        {shown.length > 0 && (
          <span className="tcppl" aria-hidden>
            {shown.map((p) => (
              <PersonAvatar key={"agent" in p ? "a:" + p.agent : "h:" + p.human} p={p} />
            ))}
          </span>
        )}
        {info.replies > 0 && <b className="tcn">{repliesLabel(info.replies)}</b>}
        {status}
        <ChevronRight size={14} className="tcgo" aria-hidden />
      </span>
    </button>
  );
}

/** 回复话题: opens the topic of this message (its own, or the one it is in). */
export function TopicBtn({ seq }: { seq: number }) {
  const ctx = useContext(TopicCtx);
  if (!ctx || ctx.pane !== undefined || !seq) return null;
  return (
    <button
      type="button"
      className="ix mact"
      aria-label={t("topic.reply")}
      title={t("topic.reply")}
      onClick={() => setOpenTopic(ctx.session, topicsOf(ctx.session)?.threadOf.get(seq) ?? seq)}
    >
      <MessageSquareReply size={14} />
    </button>
  );
}
