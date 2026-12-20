import { MessagesSquare, Search } from "lucide-react";
import { useMemo, useState } from "react";
import { t } from "../../i18n";
import { splitTopics, topicTitle } from "../../lib/topics";
import { setOpenTopic, useStore, useTopicDrafts } from "../../store";
import { excerpt } from "../MsgExtras";
import { Popover, useMenu } from "../Popover";
import { repliesLabel } from "./topicCard";
import "../../styles/topic-menu.css";

/** Include local drafts even before the first reply creates the topic. */
export default function TopicMenu({ session }: { session: string }) {
  const menu = useMenu();
  const [query, setQuery] = useState("");
  const events = useStore((s) => s.events[session]);
  const current = useStore((s) => s.openTopic[session]);
  const drafts = useTopicDrafts(session);
  const split = useMemo(() => events && splitTopics(events), [events]);
  const roots = useMemo(() => {
    const ids = new Set(split?.topics.keys());
    if (drafts.size) {
      for (const ev of split?.main ?? []) if (drafts.has(ev.seq)) ids.add(ev.seq);
    }
    return ids;
  }, [split, drafts]);
  const rows = useMemo(() => {
    if (!menu.open || !split) return [];
    const search = query.trim().toLowerCase();
    return split.main.flatMap((ev) => {
      if (!roots.has(ev.seq)) return [];
      const info = split.topics.get(ev.seq);
      const title = topicTitle(ev) || "#" + ev.seq;
      const latest = info?.last;
      if (search && ![title, latest?.text].some((value) => value?.toLowerCase().includes(search))) return [];
      return [{ id: ev.seq, title, latest, count: info?.replies ?? 0, draft: drafts.has(ev.seq) }];
    }).sort((a, b) => (b.latest?.seq ?? b.id) - (a.latest?.seq ?? a.id));
  }, [menu.open, split, roots, drafts, query]);
  if (!roots.size) return null;
  const select = (id: number) => {
    menu.close();
    setOpenTopic(session, id);
  };
  return (
    <>
      <button type="button" className="channel-team nodrag topic-index" ref={menu.ref}
        aria-expanded={menu.open} onClick={() => { setQuery(""); menu.toggle(); }}>
        <MessagesSquare size={15} aria-hidden />{split?.topics.size ? t("topic.list") : t("topic.drafts")} {split?.topics.size || roots.size}
      </button>
      <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} width={320} align="end" className="topic-menu">
        <label>
          <Search size={14} aria-hidden />
          <input data-autofocus type="search" value={query} aria-label={t("topic.search")} placeholder={t("topic.search")}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing && rows.length === 1) {
                // The newly focused composer would receive the same Enter.
                e.preventDefault();
                e.stopPropagation();
                select(rows[0].id);
              }
            }} />
        </label>
        {rows.map((row) => (
          <button key={row.id} type="button" className="mi" aria-current={row.id === current} onClick={() => select(row.id)}>
            <span className="g">
              <b>{excerpt(row.title, 100)}</b>
              <span>{row.draft && !row.count ? <strong>{t("topic.resume")}</strong> : (
                <>{row.draft && <strong>{t("topic.draft")} · </strong>}{repliesLabel(row.count)}{row.latest && " · " + excerpt(row.latest.text, 80)}</>
              )}</span>
            </span>
          </button>
        ))}
        {!rows.length && <div className="mi muted">{t("topic.noMatch")}</div>}
      </Popover>
    </>
  );
}
