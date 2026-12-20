import { useEffect, useRef, useSyncExternalStore, type CSSProperties, type ReactNode } from "react";
import { Crown, Sparkles, Star, Target, X } from "lucide-react";
import { t, type Key } from "../i18n";
import { dismissAchToast, useStore } from "../store";
import { SET_ART } from "./achievements/art";
import "../styles/28-achievements.css";
import { openAchievements, rankTier } from "./achievements/nav";
import { BadgeCrest } from "./BadgeCrest";

const narrow = matchMedia("(max-width: 760px)");
function onWidthChange(fn: () => void) {
  narrow.addEventListener("change", fn);
  return () => narrow.removeEventListener("change", fn);
}

/** Non-intrusive top-right celebration toast for badge tiers, constellations, bounties and rank-ups. */
export function AchievementToastHost() {
  const queue = useStore((s) => s.achToasts);
  const paused = useRef(false);
  // a channel topic open beside the feed: its header sits where the toast
  // would, so the toast waits until the topic is closed
  const held = useStore((s) => s.view === "chat" && !!s.current && s.openTopic[s.current] !== undefined);
  const channel = useStore((s) => s.view === "chat" && !!s.current && !!s.channels[s.current]);
  const compact = useSyncExternalStore(onWidthChange, () => narrow.matches) && channel;
  const active = held || compact ? undefined : queue[0];

  useEffect(() => {
    if (!compact || held || !queue.length) return;
    const timer = window.setTimeout(() => dismissAchToast(...queue.map((x) => x.key)), 2500);
    return () => window.clearTimeout(timer);
  }, [compact, held, queue]);

  useEffect(() => {
    paused.current = false;
    if (!active) return;
    const big = active.event.newTier >= 4 || active.event.kind === "set" || !!active.event.rankUp;
    const timer = window.setInterval(() => {
      if (!paused.current) dismissAchToast(active.key);
    }, big ? 7000 : 5500);
    return () => window.clearInterval(timer);
  }, [active]);

  if (compact && !held && queue.length) {
    return (
      <div className="ach-toasts" role="status">
        <button type="button" className="ach-toast ach-brief" onClick={() => dismissAchToast(...queue.map((x) => x.key))}>
          <Sparkles size={14} aria-hidden />{t("ach.toastSummary", { n: queue.length })}<X size={14} aria-hidden />
        </button>
      </div>
    );
  }
  if (!active) return null;
  const ev = active.event;
  const kind = ev.kind ?? "badge";

  let label: string;
  let name: string;
  let art: ReactNode;
  let tier = ev.newTier;
  switch (kind) {
    case "set": {
      const sa = SET_ART[ev.setId ?? ""];
      const Icon = sa?.icon ?? Star;
      label = ev.prevTier > 0 ? t("ach.toastSetUp", { tier: t(`ach.tier.${ev.newTier}` as Key) }) : t("ach.toastSetLit");
      name = t(`ach.set.${ev.setId}` as Key);
      art = (
        <span className="ach-toast-sig" style={{ "--h": sa?.hue ?? 45 } as CSSProperties}>
          <Icon size={22} />
        </span>
      );
      break;
    }
    case "quest":
      label = t("ach.toastQuest");
      name = t(`ach.q.${ev.questId}` as Key, { n: ev.goal ?? "" });
      tier = 3;
      art = (
        <span className="ach-toast-sig quest">
          <Target size={22} />
        </span>
      );
      break;
    case "rank":
      label = t("ach.toastRankUpOnly");
      name = t("ach.rankTitle", { n: ev.newTier, name: t(`ach.rank.${ev.newTier}` as Key) });
      tier = rankTier(ev.newTier);
      art = (
        <span className="ach-toast-sig rank">
          <Crown size={22} />
        </span>
      );
      break;
    default:
      label =
        ev.prevTier > 0
          ? t("ach.toastUpgrade", { prev: t(`ach.tier.${ev.prevTier}` as Key), next: t(`ach.tier.${ev.newTier}` as Key) })
          : t("ach.toastUnlock");
      name = t(`ach.b.${ev.badgeId}` as Key);
      art = <BadgeCrest id={ev.badgeId ?? ""} tier={ev.newTier} size={54} showPips={false} />;
  }

  const open = () => {
    dismissAchToast(active.key);
    openAchievements(kind === "badge" && ev.badgeId ? { badgeId: ev.badgeId } : undefined);
  };

  return (
    <div
      className="ach-toasts"
      role="status"
      aria-live="polite"
      onMouseEnter={() => {
        paused.current = true;
      }}
      onMouseLeave={() => {
        paused.current = false;
      }}
    >
      <div
        role="button"
        tabIndex={0}
        className={`ach-toast t-${Math.max(1, Math.min(5, tier))} k-${kind}`}
        onClick={open}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            open();
          }
        }}
      >
        <span className="ach-toast-art">
          {art}
          <span className="ach-toast-rays" aria-hidden />
        </span>
        <span className="ach-toast-g">
          <span className="ach-toast-k">
            <Sparkles size={11} />
            <span>{label}</span>
          </span>
          <b>{name}</b>
          <span className="ach-toast-sub">
            {kind === "badge" && <span className={`tierpill t-${ev.newTier}`}>{t(`ach.tierFull.${ev.newTier}` as Key)}</span>}
            {ev.xpDelta > 0 && <span className="ach-toast-xp">+{ev.xpDelta} XP</span>}
            {kind === "quest" && <span>{t("ach.toastQuestClaim")}</span>}
            {ev.rankUp && kind !== "rank" && <span className="ach-toast-rk">{t("ach.toastRankUp", { n: ev.rankUp.next, name: t(`ach.rank.${ev.rankUp.next}` as Key) })}</span>}
          </span>
        </span>
        <button
          type="button"
          className="ix ach-toast-x"
          aria-label={t("common.close")}
          onClick={(e) => {
            e.stopPropagation();
            dismissAchToast(active.key);
          }}
        >
          <X size={12} />
        </button>
        {queue.length > 1 && <span className="ach-toast-more">+{queue.length - 1}</span>}
      </div>
    </div>
  );
}
