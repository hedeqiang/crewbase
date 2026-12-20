import { createContext, useContext } from "react";
import { ChevronRight, MessageSquarePlus, MessagesSquare } from "lucide-react";
import { splitTopics, type TopicInfo, type TopicPerson, type TopicSplit } from "../../lib/topics";
import { t } from "../../i18n";
import { ago } from "../../format";
import { getState, myName, openSession, setOpenTopic, useStore } from "../../store";
import { Avatar, MeAvatar, personTint } from "../Avatar";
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

/** Opens a channel's conversation where an approval waits: in its topic
 *  when it was asked in one. */
export function openApproval(session: string, callId: string) {
  openSession(session);
  const root = topicsOf(session)?.approvals?.get(callId);
  if (root !== undefined) setOpenTopic(session, root);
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

/** Who wrote in a topic, as a stack of small avatars (at most five). */
export function TopicPeople({ people }: { people: TopicPerson[] }) {
  const shown = people.slice(0, 5);
  if (!shown.length) return null;
  return (
    <span className="tcppl" aria-hidden>
      {shown.map((p) => (
        <PersonAvatar key={"agent" in p ? "a:" + p.agent : "h:" + p.human} p={p} />
      ))}
    </span>
  );
}

function PersonAvatar({ p }: { p: TopicPerson }) {
  const a = useStore((s) => ("agent" in p ? s.agents[p.agent] : undefined));
  if ("agent" in p) return <Avatar agent={a} size={20} />;
  const name = p.human || myName(getState().profile);
  return <MeAvatar size={20} label={Array.from(name)[0]} tint={personTint(name)} />;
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
    ) : info.failed.length > 0 ? (
      <span className="tcst bad">{t("topic.failed", { names: info.failed.map((id) => agents[id]?.name ?? id).join(t("topic.sep")) })}</span>
    ) : info.replies === 0 ? (
      <span className="tcst">{t("topic.noReply")}</span>
    ) : info.last ? (
      <span className="tcst">{t("topic.lastAt", { when: ago(info.last.time) })}</span>
    ) : null;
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
        <TopicPeople people={info.people} />
        {info.replies > 0 && <b className="tcn">{repliesLabel(info.replies)}</b>}
        {status}
        <ChevronRight size={14} className="tcgo" aria-hidden />
      </span>
    </button>
  );
}

/** 创建 / 打开话题: opens the topic of this message (its own, or the one it is in).
 * The first message sent in the empty pane persists the topic on the server. */
export function TopicBtn({ seq }: { seq: number }) {
  const ctx = useContext(TopicCtx);
  const session = ctx?.session ?? "";
  const split = session ? topicsOf(session) : null;
  const root = split?.threadOf.get(seq) ?? seq;
  const info = split?.topics.get(root);
  const open = useStore((s) => !!session && s.openTopic[session] === root);
  if (!ctx || ctx.pane !== undefined || !seq) return null;
  const label = info ? t("topic.open") : t("topic.create");
  return (
    <button
      type="button"
      className={"ix mact topicact" + (open ? " on" : "")}
      aria-label={label}
      title={label}
      aria-pressed={open}
      onClick={() => setOpenTopic(ctx.session, root)}
    >
      {info ? <MessagesSquare size={14} /> : <MessageSquarePlus size={14} />}
    </button>
  );
}
