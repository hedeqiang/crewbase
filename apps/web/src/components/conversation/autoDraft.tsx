// 从对话生成例行流程: a finished turn (or the conversation's menu) turns
// what the person walked the agent through into a routine (例行巡检) or a
// workflow. A cheap model drafts it on the server (…/automation-draft);
// the draft opens right under the turn as an editable card, and 创建 /
// 先试跑一次 go through the routines and workflows APIs, as in 自动化.

import { Suspense, useEffect, useSyncExternalStore } from "react";
import { lazyRetry } from "../../lib/chunks";
import { Repeat } from "lucide-react";
import { t } from "../../i18n";
import { type FeedItem } from "../../projection";
import { lastMsg } from "./feedUtil";
import type { AutoDraftAnchor } from "./autoDraftCard";

const AutoDraftCard = lazyRetry(() => import("./autoDraftCard").then((m) => ({ default: m.AutoDraftCard })));

// ---------------------------------------------------------------- where a draft is open

let anchors: Record<string, AutoDraftAnchor | undefined> = {};
let pending = new Set<string>(); // sessions asked from the menu: anchor on the last finished turn
const subs = new Set<() => void>();
const emit = () => subs.forEach((f) => f());
const subscribe = (f: () => void) => {
  subs.add(f);
  return () => void subs.delete(f);
};

function setAnchor(session: string, a: AutoDraftAnchor | undefined) {
  anchors = { ...anchors, [session]: a };
  emit();
}

/** The conversation's menu: open the draft on its last finished turn. */
export function requestAutoDraft(session: string) {
  pending = new Set(pending).add(session);
  emit();
}

function useAnchor(session: string) {
  return useSyncExternalStore(subscribe, () => anchors[session]);
}

/** Mounted in a conversation: turns a menu request into an anchor on the
 *  last finished answer and brings it into view. */
export function AutoDraftResolver({ session, items }: { session: string; items: FeedItem[] }) {
  const want = useSyncExternalStore(subscribe, () => pending.has(session));
  useEffect(() => {
    if (!want) return;
    for (let i = items.length - 1; i >= 0; i--) {
      const it = items[i];
      const m = it.k === "turn" ? (it.open ? undefined : lastMsg(it)) : it.k === "agent" ? it : undefined;
      if (m && m.stats && !m.superseded) {
        pending = new Set([...pending].filter((s) => s !== session));
        setAnchor(session, { item: m.id, agent: m.agent, upto: Number(m.id) });
        window.setTimeout(() => document.querySelector(`.c2r[data-anchor="${CSS.escape(m.id)}"]`)?.scrollIntoView({ block: "nearest", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" }), 60);
        return;
      }
    }
  }, [want, items, session]);
  return null;
}

/** 「做成例行」 among a finished turn's actions. */
export function AutoDraftBtn({ session, item, agent }: { session: string; item: string; agent: string }) {
  const cur = useAnchor(session);
  const on = cur?.item === item;
  return (
    <button
      type="button"
      className={"ix mact c2r-btn" + (on ? " on" : "")}
      aria-expanded={on}
      aria-label={t("c2r.btn")}
      title={t("c2r.btnTitle")}
      onClick={() => setAnchor(session, on ? undefined : { item, agent, upto: Number(item) })}
    >
      <Repeat size={14} />
    </button>
  );
}

/** The card, if this answer holds the session's draft. */
export function AutoDraftSlot({ session, item }: { session: string; item: string }) {
  const a = useAnchor(session);
  if (!a || a.item !== item) return null;
  return (
    <Suspense fallback={null}>
      <AutoDraftCard key={item} session={session} anchor={a} onClose={() => setAnchor(session, undefined)} />
    </Suspense>
  );
}
