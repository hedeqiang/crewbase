import { Ellipsis, MessageSquarePlus } from "lucide-react";
import { useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { t } from "../../i18n";
import type { TopicInfo } from "../../lib/topics";
import { setOpenTopic, useStore } from "../../store";
import { Reactions } from "../MsgExtras";
import { TopicCtx, useTopicDraft } from "./topicCard";
import { TopicPreview } from "./TopicPreview";
import "../../styles/channel-post.css";

function TopicAction({ seq }: { seq: number }) {
  const ctx = useContext(TopicCtx);
  const session = ctx?.session ?? "";
  const open = useStore((s) => s.openTopic[session] === seq);
  const resume = useTopicDraft(session, seq) && !open;
  const archived = useStore((s) => s.channels[session]?.state === "archived");
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
  const tip = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const el = tip.current;
    if (!anchor || !el) return;
    const place = () => {
      const r = anchor.getBoundingClientRect();
      if (r.bottom < 0 || r.top > innerHeight || anchor.querySelector("span")?.clientWidth) {
        setAnchor(null);
        return;
      }
      const inset = el.offsetWidth / 2 + 6;
      const below = r.top < el.offsetHeight + 10;
      el.classList.toggle("below", below);
      el.style.left = Math.max(inset, Math.min(innerWidth - inset, r.left + r.width / 2)) + "px";
      el.style.top = (below ? r.bottom + 8 : r.top - 8) + "px";
    };
    place();
    window.addEventListener("scroll", place, true);
    window.addEventListener("resize", place);
    return () => {
      window.removeEventListener("scroll", place, true);
      window.removeEventListener("resize", place);
    };
  }, [anchor]);
  if (!ctx || ctx.pane !== undefined || !Number.isSafeInteger(seq) || seq < 1 || archived) return null;
  const label = t(open ? "topic.close" : resume ? "topic.resume" : "topic.create");
  return (
    <button type="button" className={"ix mact topicact" + (open ? " on" : resume ? " on resume" : "")}
      aria-label={label} aria-pressed={open}
      onMouseEnter={(e) => setAnchor(e.currentTarget)} onMouseLeave={() => setAnchor(null)}
      onFocus={(e) => { if (e.currentTarget.matches(":focus-visible")) setAnchor(e.currentTarget); }}
      onBlur={() => setAnchor(null)}
      onKeyDown={(e) => { if (anchor && e.key === "Escape") { e.stopPropagation(); setAnchor(null); } }}
      onClick={() => { setAnchor(null); setOpenTopic(session, open ? null : seq); }}>
      <MessageSquarePlus size={15} aria-hidden /><span>{label}</span>
      {anchor && createPortal(
        <span role="tooltip" className="post-tip" ref={tip}>{label}</span>,
        document.body,
      )}
    </button>
  );
}

/** Keep the selectable message and its toolbar together. Only the separate
 * preview opens the discussion. */
export default function ChannelPost({ target, mine, topic, children, quick, more }: {
  target: string;
  mine?: boolean;
  topic?: TopicInfo;
  children: ReactNode;
  quick: ReactNode;
  more?: ReactNode;
}) {
  const [expanded, setExpanded] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return (
    <div className={"channel-post" + (mine ? " own" : "") + (topic ? " threaded" : "")}
      onKeyDown={(e) => {
        if (e.key !== "Escape" || !expanded || e.defaultPrevented) return;
        e.stopPropagation();
        setExpanded(false);
        trigger.current?.focus();
      }}>
      <div className="post-anchor">
        <div className="post-content">
          {children}
          <Reactions target={target} showNames />
        </div>
        {(quick || more) && (
          <div className="post-tools" role="group" aria-label={t("rx.tools")}>
            {quick}
            {!topic && <TopicAction seq={Number(target)} />}
            {more && (
              <button type="button" className="ix mact" ref={trigger} aria-expanded={expanded}
                title={t("rx.more")} aria-label={t("rx.more")} onClick={() => setExpanded(!expanded)}>
                <Ellipsis size={16} />
              </button>
            )}
          </div>
        )}
      </div>
      {topic && <TopicPreview info={topic} />}
      {expanded && <div className="post-extra">{more}</div>}
    </div>
  );
}
