import { useEffect, useRef } from "react";
import { Sparkles, X } from "lucide-react";
import { t, type Key } from "../i18n";
import { dismissAchToast, useStore } from "../store";
import { openAchievements } from "./Achievements";
import { BadgeCrest } from "./BadgeCrest";

/** Non-intrusive top-right Celebration Toast for live achievement unlocks & tier upgrades. */
export function AchievementToastHost() {
  const queue = useStore((s) => s.achToasts);
  const paused = useRef(false);
  const active = queue[0];

  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => {
      if (!paused.current) {
        dismissAchToast(active.key);
      }
    }, 5500);
    return () => window.clearInterval(timer);
  }, [active]);

  if (!active) return null;
  const ev = active.event;
  const isUpgrade = ev.prevTier > 0;
  const label = isUpgrade
    ? t("ach.toastUpgrade", { prev: t(`ach.tier.${ev.prevTier}` as Key), next: t(`ach.tier.${ev.newTier}` as Key) })
    : t("ach.toastUnlock");
  const name = t(`ach.b.${ev.badgeId}` as Key);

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
        className={`ach-toast t-${ev.newTier}`}
        onClick={() => {
          dismissAchToast(active.key);
          openAchievements({ badgeId: ev.badgeId });
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            dismissAchToast(active.key);
            openAchievements({ badgeId: ev.badgeId });
          }
        }}
      >
        <BadgeCrest id={ev.badgeId} tier={ev.newTier} size={44} showPips={false} />
        <span className="ach-toast-g">
          <span className="ach-toast-k">
            <Sparkles size={11} />
            <span>{label}</span>
          </span>
          <b>{name}</b>
          <span className="ach-toast-sub">
            <span className={`tierpill t-${ev.newTier}`}>{t(`ach.tierFull.${ev.newTier}` as Key)}</span>
            <span className="ach-toast-xp">+{ev.xpDelta} XP</span>
            {ev.rankUp && <span>· {t("ach.toastRankUp", { n: ev.rankUp.next, name: t(`ach.rank.${ev.rankUp.next}` as Key) })}</span>}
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
      </div>
    </div>
  );
}
