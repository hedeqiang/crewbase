// 做成技能: a finished turn's work becomes a skill (SKILL.md).

import { Suspense, useSyncExternalStore } from "react";
import { lazyRetry } from "../../lib/chunks";
import { Sparkles } from "lucide-react";
import { t } from "../../i18n";
import type { SkillAnchor } from "./skillDraftCard";

const SkillDraftCard = lazyRetry(() => import("./skillDraftCard").then((m) => ({ default: m.SkillDraftCard })));

let anchors: Record<string, SkillAnchor | undefined> = {};
const subs = new Set<() => void>();
const subscribe = (f: () => void) => {
  subs.add(f);
  return () => void subs.delete(f);
};
function setAnchor(session: string, a: SkillAnchor | undefined) {
  anchors = { ...anchors, [session]: a };
  subs.forEach((f) => f());
}
const useAnchor = (session: string) => useSyncExternalStore(subscribe, () => anchors[session]);

/** 「做成技能」 among a finished turn's actions. */
export function SkillDraftBtn({ session, item, agent }: { session: string; item: string; agent: string }) {
  const cur = useAnchor(session);
  const on = cur?.item === item;
  return (
    <button
      type="button"
      className={"ix mact c2r-btn" + (on ? " on" : "")}
      aria-expanded={on}
      aria-label={t("sk2.btn")}
      title={t("sk2.btnTitle")}
      onClick={() => setAnchor(session, on ? undefined : { item, agent, upto: Number(item) })}
    >
      <Sparkles size={14} />
    </button>
  );
}

/** The card, if this answer holds the session's skill draft. */
export function SkillDraftSlot({ session, item }: { session: string; item: string }) {
  const a = useAnchor(session);
  if (!a || a.item !== item) return null;
  return (
    <Suspense fallback={null}>
      <SkillDraftCard key={item} session={session} anchor={a} onClose={() => setAnchor(session, undefined)} />
    </Suspense>
  );
}
