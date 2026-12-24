import { approvalKey } from "../../lib/approvalIdentity";
import { createContext, useContext } from "react";
import { splitTopics, type TopicInfo } from "../../lib/topics";
import { t } from "../../i18n";
import { getState, loadSession, openSession, setState, topicKey, useHasDraft, useStore } from "../../store";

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

/** Opens a channel's conversation where an approval waits: in its topic
 *  when it was asked in one. */
export async function openApproval(req: import("../../api").ApprovalRequest) {
  const { session, callId } = req;
  const key = approvalKey(req);
  openSession(session);
  const findRequest = () => getState().events[session]?.find((e) => e.type === "approval/asked" && e.data?.callId === callId && approvalKey({ ...e.data, session, callId }) === key);
  if (!findRequest()) await loadSession(session);
  const s = getState();
  if (s.view !== "chat" || s.current !== session) return;
  const event = findRequest();
  if (event) setState({ jump: { session, seq: event.seq } });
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

export function useTopicDraft(session: string | undefined, root: number) {
  return useHasDraft(session ? topicKey(session, root) : "");
}
