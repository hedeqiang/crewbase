import { useContext, useId } from "react";
import { ChevronRight, MessageSquareMore } from "lucide-react";
import { t } from "../../i18n";
import type { TopicInfo, TopicPerson } from "../../lib/topics";
import { getState, myName, setOpenTopic, useStore } from "../../store";
import { Avatar, MeAvatar, personTint } from "../Avatar";
import { excerpt } from "../MsgExtras";
import { repliesLabel, TopicCtx, useTopicDraft } from "./topicCard";
import "../../styles/topic-preview.css";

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

/** Recent replies and a single entry point for the whole topic. */
export function TopicPreview({ info }: { info: TopicInfo }) {
  const ctx = useContext(TopicCtx);
  const previewId = useId();
  const agents = useStore((s) => s.agents);
  const open = useStore((s) => (ctx ? s.openTopic[ctx.session] === info.root : false));
  const draft = useTopicDraft(ctx?.session, info.root) && !open;
  if (!ctx) return null;
  const working = info.working.map((id) => agents[id]?.name ?? id);
  const pending = [...info.queued.values()];
  const queued = pending.find((id) => agents[id]?.paused) ?? pending[0];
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
    ) : queued ? (
      <span className={"tcst" + (agents[queued]?.paused ? " warn" : "")}>
        {t(agents[queued]?.paused ? "ch.waitPaused" : "ch.waitQueued", { name: agents[queued]?.name ?? queued, n: pending.filter((id) => id === queued).length })}
      </span>
    ) : info.failed.length > 0 ? (
      <span className="tcst bad">{t("topic.failed", { names: info.failed.map((id) => agents[id]?.name ?? id).join(t("topic.sep")) })}</span>
    ) : info.replies === 0 ? (
      <span className="tcst">{t("topic.noReply")}</span>
    ) : null;
  const action = t(open ? "topic.close" : draft ? "topic.resume" : "topic.reply");
  const footerId = previewId + "-footer";
  return (
    <button
      type="button"
      className={"topic-preview" + (open ? " on" : "")}
      aria-labelledby={footerId}
      aria-describedby={info.recent.length ? previewId : undefined}
      aria-expanded={open}
      onClick={() => setOpenTopic(ctx.session, open ? null : info.root)}
    >
      {info.recent.length > 0 && (
        <span className="tcrs" id={previewId}>
          {info.recent.map((reply) => {
            const person = reply.agent ? { agent: reply.agent } : { human: reply.from ?? "" };
            return (
              <span className="tcr" key={reply.seq}>
                <PersonAvatar p={person} />
                <b>{personName(person, agents)}</b>
                <span className="tc-excerpt">{excerpt(reply.text, 120)}</span>
              </span>
            );
          })}
        </span>
      )}
      <span className="tcfoot" id={footerId}>
        <span className={draft ? "tcaction tcdraft" : "tcaction"}>
          <MessageSquareMore size={15} aria-hidden />
          {action}
        </span>
        {info.replies > 0 && status}
        <span className="tcn">
          {info.replies > 0 ? repliesLabel(info.replies) : status}
          <ChevronRight size={15} aria-hidden />
        </span>
      </span>
    </button>
  );
}
