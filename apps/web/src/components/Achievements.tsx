import "../styles/28-achievements.css";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, Layers, Pin, Search, Sparkles, Trophy, X } from "lucide-react";
import {
  AchievementsAPI,
  desktop,
  type AchievementBadge,
  type AchievementCategory,
  type AchievementDetail,
  type AchievementSnapshot,
} from "../api";
import { kfmt, usd } from "../format";
import { t, type Key } from "../i18n";
import { openDesk, setState, toast, useStore } from "../store";
import { Avatar } from "./Avatar";
import { BadgeCrest } from "./BadgeCrest";
import { EmptyState } from "./EmptyState";
import { ListToggle } from "./Header";
import { Popover, useMenu } from "./Popover";
import { Skeleton } from "./Skeleton";

const TIER_XP = [0, 10, 25, 60, 120, 250];
const CATEGORIES: ("all" | AchievementCategory)[] = [
  "all",
  "core",
  "engineering",
  "planning",
  "knowledge",
  "automation",
  "collaboration",
  "craft",
  "legacy",
];

type StatusFilter = "all" | "earned" | "close" | "locked";
type SortBy = "default" | "closest" | "tier" | "recent";

let presetScope = "";
let presetBadgeId = "";

/** Navigate to the Achievements Hall, optionally scoped to one agent or opening one badge modal. */
export function openAchievements(opts?: { agent?: string; badgeId?: string }) {
  presetScope = opts?.agent ? `agent:${opts.agent}` : "";
  presetBadgeId = opts?.badgeId ?? "";
  openDesk("achievements");
}

function fmtMetric(v: number, unit: AchievementBadge["unit"]): string {
  if (unit === "usd") return usd(v);
  if (unit === "tokens") return kfmt(Math.round(v));
  const n = Math.round(v);
  if (n >= 10000) return kfmt(n);
  return String(n);
}

function badgeTitle(b: Pick<AchievementBadge, "id" | "hiddenLocked">): string {
  if (b.hiddenLocked) return t("ach.secretName");
  return t(`ach.b.${b.id}` as Key);
}

function badgeDesc(b: Pick<AchievementBadge, "id" | "hiddenLocked">): string {
  if (b.hiddenLocked) return t(`ach.clue.${b.id}` as Key);
  return t(`ach.d.${b.id}` as Key);
}

function progressRatio(b: AchievementBadge): number {
  if (b.hiddenLocked) return 0;
  if (b.tier >= b.maxTier) return 1;
  const prev = b.tier > 0 ? b.thresholds[b.tier - 1] : 0;
  const next = b.nextGoal || b.thresholds[b.tier] || 1;
  if (next <= prev) return 1;
  return Math.max(0, Math.min(1, (b.progress - prev) / (next - prev)));
}

/** The 成就殿堂 page inside 工作台. */
export function AchievementsPage() {
  const liveAgents = useStore((s) => s.agents);
  const listOpen = useStore((s) => s.listOpen);
  const achTick = useStore((s) => s.achTick);
  const [scope, setScope] = useState(() => presetScope || "global");
  const [data, setData] = useState<AchievementSnapshot | null>(null);
  const [err, setErr] = useState("");
  const [q, setQ] = useState("");
  const [cat, setCat] = useState<"all" | AchievementCategory>("all");
  const [status, setStatus] = useState<StatusFilter>("all");
  const [tierFilter, setTierFilter] = useState<number>(-1);
  const [sortBy, setSortBy] = useState<SortBy>("default");
  const [detailId, setDetailId] = useState<string>(() => presetBadgeId);
  const scopeMenu = useMenu();
  const seq = useRef(0);

  useEffect(() => {
    presetScope = "";
    presetBadgeId = "";
  }, []);

  const load = useCallback(() => {
    const n = ++seq.current;
    AchievementsAPI.list(scope).then(
      (r) => {
        if (n !== seq.current) return;
        setData(r);
        setErr("");
        if (scope === "global" && r.unread > 0) {
          void AchievementsAPI.markSeen();
          setState({ achUnread: 0 });
        }
      },
      (e) => n === seq.current && setErr(e?.message ?? String(e)),
    );
  }, [scope]);

  useEffect(() => {
    load();
  }, [load, achTick]);

  const togglePin = async (badgeId: string) => {
    if (!data) return;
    const cur = data.pinned ?? [];
    const has = cur.includes(badgeId);
    if (!has && cur.length >= 5) {
      toast(t("ach.pinLimit"));
      return;
    }
    const next = has ? cur.filter((x) => x !== badgeId) : [...cur, badgeId];
    setData((d) =>
      d
        ? {
            ...d,
            pinned: next,
            badges: d.badges.map((b) => ({ ...b, pinned: next.includes(b.id) })),
          }
        : d,
    );
    try {
      const res = await AchievementsAPI.setPinned(next);
      setData((d) =>
        d
          ? {
              ...d,
              pinned: res.pinned,
              badges: d.badges.map((b) => ({ ...b, pinned: res.pinned.includes(b.id) })),
            }
          : d,
      );
    } catch (e: any) {
      toast(e?.message ?? String(e));
      load();
    }
  };

  const catCounts = useMemo(() => {
    const m: Record<string, number> = { all: 0 };
    for (const b of data?.badges ?? []) {
      m.all++;
      m[b.category] = (m[b.category] ?? 0) + 1;
    }
    return m;
  }, [data]);

  const filtered = useMemo(() => {
    const list = (data?.badges ?? []).filter((b) => {
      if (cat !== "all" && b.category !== cat) return false;
      if (status === "earned" && b.tier === 0) return false;
      if (status === "locked" && b.tier > 0) return false;
      if (status === "close" && (b.tier >= b.maxTier || b.hiddenLocked || progressRatio(b) < 0.35)) return false;
      if (tierFilter >= 0 && b.tier !== tierFilter) return false;
      const term = q.trim().toLowerCase();
      if (term) {
        const hay = `${badgeTitle(b)} ${badgeDesc(b)} ${b.id}`.toLowerCase();
        if (!hay.includes(term)) return false;
      }
      return true;
    });

    if (sortBy === "closest") {
      return [...list].sort((a, b) => {
        const ra = a.tier >= a.maxTier ? -1 : progressRatio(a);
        const rb = b.tier >= b.maxTier ? -1 : progressRatio(b);
        return rb - ra || b.tier - a.tier;
      });
    }
    if (sortBy === "tier") {
      return [...list].sort((a, b) => b.tier - a.tier || progressRatio(b) - progressRatio(a));
    }
    if (sortBy === "recent") {
      return [...list].sort((a, b) => (b.updatedAt || "").localeCompare(a.updatedAt || "") || b.tier - a.tier);
    }
    return list;
  }, [data, cat, status, tierFilter, q, sortBy]);

  const badgeById = useMemo(() => {
    const m = new Map<string, AchievementBadge>();
    for (const b of data?.badges ?? []) m.set(b.id, b);
    return m;
  }, [data]);

  const pinnedBadges = useMemo(() => {
    return (data?.pinned ?? []).map((id) => badgeById.get(id)).filter((x): x is AchievementBadge => !!x);
  }, [data?.pinned, badgeById]);

  const scopeAgentId = scope.startsWith("agent:") ? scope.slice(6) : "";
  const scopeAgent = scopeAgentId ? liveAgents[scopeAgentId] : undefined;
  const scopeLabel = scopeAgentId
    ? scopeAgent?.name || data?.agents.find((a) => a.id === scopeAgentId)?.name || scopeAgentId
    : t("ach.scopeAll");

  const rank = data?.rank;
  const rankPct = rank
    ? rank.nextRankXp > 0
      ? Math.max(2, Math.min(100, Math.round(((rank.xp - rank.floorXp) / Math.max(1, rank.nextRankXp - rank.floorXp)) * 100)))
      : 100
    : 0;
  const rankTierVisual = !rank ? 1 : rank.level >= 9 ? 5 : rank.level >= 7 ? 4 : rank.level >= 5 ? 3 : rank.level >= 3 ? 2 : 1;

  return (
    <div className="center achshell">
      <div className={"chead achhead" + (desktop() ? "" : " web")}>
        {(!listOpen || !desktop()) && <ListToggle />}
        <span className="who">
          <Trophy size={16} />
          <span className="nm">{t("ach.hallTitle")}</span>
          <span className="role">{t("ach.sub")}</span>
        </span>
      </div>

      <div className="achmain">
        <div className="ach-in">
          {!data && !err && <Skeleton kind="rows" />}
          {err && (
            <EmptyState
              icon={<Trophy size={18} />}
              title={t("ach.loadFailed")}
              desc={err}
              action={
                <button className="btn" type="button" onClick={load}>
                  {t("common.retry")}
                </button>
              }
            />
          )}

          {data && rank && (
            <>
              <section className="ach-hero">
                <div className="ach-herotop">
                  <div className="ach-rankbadge">
                    <BadgeCrest id="phoenix_failover" tier={rankTierVisual} size={52} showPips={false} />
                    <b>R{rank.level}</b>
                  </div>
                  <div className="ach-heromid">
                    <div className="ach-rankrow">
                      <h2>{t("ach.rankTitle", { n: rank.level, name: t(`ach.rank.${rank.level}` as Key) })}</h2>
                      <span className="ach-xptxt">
                        {rank.nextRankXp > 0
                          ? t("ach.xpProgress", { xp: rank.xp, next: rank.nextRankXp, left: Math.max(0, rank.nextRankXp - rank.xp) })
                          : t("ach.xpMax", { xp: rank.xp, max: rank.maxXp })}
                      </span>
                    </div>
                    <div className="ach-xpbar" role="progressbar" aria-valuenow={rankPct} aria-valuemin={0} aria-valuemax={100}>
                      <i style={{ width: `${rankPct}%` }} />
                    </div>
                    <div className="ach-substats">
                      <span>
                        {t("ach.summaryStats", {
                          earned: data.earnedCount,
                          total: data.totalCount,
                          tiers: data.tiersUnlocked,
                          tiersTotal: data.tiersTotal,
                        })}
                      </span>
                      <span className="ach-tierstrip">
                        {[1, 2, 3, 4, 5].map((lv) => (
                          <button
                            key={lv}
                            type="button"
                            className={`tierpill t-${lv}`}
                            onClick={() => setTierFilter(tierFilter === lv ? -1 : lv)}
                            title={t(`ach.tierFull.${lv}` as Key)}
                          >
                            {t(`ach.tier.${lv}` as Key)} {data.tierCounts[lv]}
                          </button>
                        ))}
                      </span>
                    </div>
                  </div>
                </div>

                {scope === "global" && (
                  <div className="ach-showcase">
                    <div className="ach-showh">
                      <span>{t("ach.showcaseTitle")}</span>
                      {pinnedBadges.length === 0 && <span>{t("ach.showcaseHint")}</span>}
                    </div>
                    <div className="ach-showslots">
                      {pinnedBadges.map((b) => (
                        <button key={b.id} type="button" className="ach-pinchip" onClick={() => setDetailId(b.id)}>
                          <BadgeCrest id={b.id} tier={b.tier} size={28} hiddenLocked={b.hiddenLocked} showPips={false} />
                          <span className="g">
                            <b>{badgeTitle(b)}</b>
                            <span>{t(`ach.tierFull.${b.tier}` as Key)}</span>
                          </span>
                        </button>
                      ))}
                      {pinnedBadges.length < 5 && (
                        <span className="ach-pinslot">
                          <Pin size={12} />
                          <span>{pinnedBadges.length} / 5</span>
                        </span>
                      )}
                    </div>
                  </div>
                )}
              </section>

              <div className="ach-controls">
                <div className="ach-toprow">
                  <div className="memp-scopepick">
                    <button
                      ref={scopeMenu.ref}
                      type="button"
                      className={"memp-mpick" + (scope !== "global" ? " on" : "")}
                      aria-expanded={scopeMenu.open}
                      aria-haspopup="menu"
                      title={t("ach.scopeLabel")}
                      onClick={scopeMenu.toggle}
                    >
                      {scopeAgent ? <Avatar agent={scopeAgent} size={18} /> : <Layers size={14} />}
                      <span className="memp-mpick-nm">{scopeLabel}</span>
                      <span className="memp-mpick-cnt">{data.earnedCount}</span>
                      <ChevronDown size={13} className="muted" />
                    </button>
                    {scope !== "global" && (
                      <button
                        type="button"
                        className="memp-mpick-x"
                        aria-label={t("ach.scopeAll")}
                        onClick={() => setScope("global")}
                      >
                        <X size={12} />
                      </button>
                    )}
                    <Popover anchor={scopeMenu.anchor} open={scopeMenu.open} onClose={scopeMenu.close} className="mempop" width={256}>
                      <div className="memnav-top">
                        <button
                          type="button"
                          className="memnav-item"
                          aria-current={scope === "global"}
                          onClick={() => {
                            setScope("global");
                            scopeMenu.close();
                          }}
                        >
                          <span className="memnav-ico all">
                            <Layers size={14} />
                          </span>
                          <span className="memnav-nm">{t("ach.scopeAll")}</span>
                        </button>
                      </div>
                      {data.agents.length > 0 && (
                        <>
                          <div className="memnav-sec">
                            <span>{t("memp.agentsSection")}</span>
                            <span className="memnav-seccnt">{data.agents.length}</span>
                          </div>
                          <div className="memnav-list inpop">
                            {data.agents.map((a) => {
                              const live = liveAgents[a.id];
                              const active = scope === `agent:${a.id}`;
                              return (
                                <button
                                  key={a.id}
                                  type="button"
                                  className={"memnav-item" + (a.earnedCount === 0 ? " zero" : "")}
                                  aria-current={active}
                                  onClick={() => {
                                    setScope(`agent:${a.id}`);
                                    scopeMenu.close();
                                  }}
                                >
                                  {live ? <Avatar agent={live} size={20} /> : <Trophy size={13} />}
                                  <span className="memnav-nm">{a.name}</span>
                                  <span className="memnav-cnt">{a.earnedCount}</span>
                                </button>
                              );
                            })}
                          </div>
                        </>
                      )}
                    </Popover>
                  </div>

                  <label className="ach-search">
                    <Search size={14} aria-hidden />
                    <input
                      type="search"
                      value={q}
                      placeholder={t("ach.searchPh")}
                      aria-label={t("ach.searchPh")}
                      onChange={(e) => setQ(e.target.value)}
                    />
                    {q && (
                      <button type="button" className="ix" aria-label={t("memp.clear")} onClick={() => setQ("")}>
                        <X size={13} />
                      </button>
                    )}
                  </label>
                </div>

                <div className="ach-cats" role="tablist">
                  {CATEGORIES.map((c) => (
                    <button
                      key={c}
                      type="button"
                      role="tab"
                      aria-selected={cat === c}
                      className="ach-cat"
                      onClick={() => setCat(c)}
                    >
                      <span>{t(`ach.cat.${c}` as Key)}</span>
                      <span className="n">{catCounts[c] ?? 0}</span>
                    </button>
                  ))}
                </div>

                <div className="ach-subfilters">
                  <div className="ach-seg" role="radiogroup">
                    {(["all", "earned", "close", "locked"] as StatusFilter[]).map((s) => (
                      <button
                        key={s}
                        type="button"
                        role="radio"
                        aria-checked={status === s}
                        className={status === s ? "on" : ""}
                        onClick={() => setStatus(s)}
                      >
                        {t(`ach.st.${s}` as Key)}
                      </button>
                    ))}
                  </div>

                  <div className="ach-sort">
                    <select
                      aria-label={t("ach.filterTier")}
                      value={tierFilter}
                      onChange={(e) => setTierFilter(Number(e.target.value))}
                    >
                      <option value={-1}>{t("ach.allTiers")}</option>
                      {[5, 4, 3, 2, 1, 0].map((lv) => (
                        <option key={lv} value={lv}>
                          {t(`ach.tierFull.${lv}` as Key)}
                        </option>
                      ))}
                    </select>
                    <select aria-label="sort" value={sortBy} onChange={(e) => setSortBy(e.target.value as SortBy)}>
                      <option value="default">{t("ach.sort.default")}</option>
                      <option value="closest">{t("ach.sort.closest")}</option>
                      <option value="tier">{t("ach.sort.tier")}</option>
                      <option value="recent">{t("ach.sort.recent")}</option>
                    </select>
                  </div>
                </div>
              </div>

              {filtered.length === 0 ? (
                <EmptyState
                  compact
                  icon={<Trophy size={18} />}
                  title={t("ach.emptyFilter")}
                  action={
                    <button
                      type="button"
                      className="btn sm"
                      onClick={() => {
                        setQ("");
                        setCat("all");
                        setStatus("all");
                        setTierFilter(-1);
                      }}
                    >
                      {t("memp.clearFilters")}
                    </button>
                  }
                />
              ) : (
                <div className="ach-grid">
                  {filtered.map((b) => {
                    const pct = Math.round(progressRatio(b) * 100);
                    const maxed = b.tier >= b.maxTier;
                    const nextTier = Math.min(b.maxTier, b.tier + 1);
                    return (
                      <div
                        key={b.id}
                        role="button"
                        tabIndex={0}
                        className={`ach-card t-${b.tier}`}
                        onClick={() => setDetailId(b.id)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            setDetailId(b.id);
                          }
                        }}
                      >
                        <div className="ach-card-top">
                          <span className={`tierpill t-${b.tier}`}>
                            {b.hiddenLocked ? (
                              <>
                                <Sparkles size={10} />
                                {t("ach.secretTag")}
                              </>
                            ) : (
                              t(`ach.tierFull.${b.tier}` as Key)
                            )}
                          </span>
                          {scope === "global" && b.tier > 0 && (
                            <button
                              type="button"
                              className={"ach-pinbtn" + (b.pinned ? " on" : "")}
                              aria-label={b.pinned ? t("ach.unpin") : t("ach.pin")}
                              title={b.pinned ? t("ach.unpin") : t("ach.pin")}
                              onClick={(e) => {
                                e.stopPropagation();
                                void togglePin(b.id);
                              }}
                            >
                              <Pin size={12} />
                            </button>
                          )}
                        </div>

                        <div className="ach-card-mid">
                          <BadgeCrest id={b.id} tier={b.tier} size={56} hiddenLocked={b.hiddenLocked} />
                          <div className="ach-card-txt">
                            <b>{badgeTitle(b)}</b>
                            <p>{badgeDesc(b)}</p>
                          </div>
                        </div>

                        {!b.hiddenLocked && (
                          <div className="ach-card-prog">
                            <div className="ach-pbar">
                              <i style={{ width: `${pct}%` }} />
                            </div>
                            <div className="ach-pfoot">
                              <span>
                                {fmtMetric(b.progress, b.unit)} / {fmtMetric(b.nextGoal, b.unit)}
                              </span>
                              <span>
                                {maxed
                                  ? t("ach.maxed")
                                  : t("ach.nextTier", { tier: t(`ach.tier.${nextTier}` as Key), xp: TIER_XP[nextTier] })}
                              </span>
                            </div>
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </>
          )}
        </div>
      </div>

      {detailId && (
        <BadgeDetailModal
          badgeId={detailId}
          canPin={scope === "global"}
          onTogglePin={(id) => void togglePin(id)}
          onClose={() => setDetailId("")}
        />
      )}
    </div>
  );
}

/** Interactive detail modal with 3D-tilt crest stage, clickable 5-tier preview ladder & agent contributors. */
function BadgeDetailModal({
  badgeId,
  canPin,
  onTogglePin,
  onClose,
}: {
  badgeId: string;
  canPin: boolean;
  onTogglePin: (id: string) => void;
  onClose: () => void;
}) {
  const liveAgents = useStore((s) => s.agents);
  const [det, setDet] = useState<AchievementDetail | null>(null);
  const [previewTier, setPreviewTier] = useState<number | null>(null);

  useEffect(() => {
    let live = true;
    setPreviewTier(null);
    AchievementsAPI.detail(badgeId)
      .then((r) => live && setDet(r))
      .catch(() => live && onClose());
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => {
      live = false;
      window.removeEventListener("keydown", onKey);
    };
  }, [badgeId, onClose]);

  const b = det?.badge;
  const shownTier = b ? (previewTier !== null ? previewTier : b.tier) : 0;

  return (
    <div className="scrim" role="presentation" onClick={onClose}>
      <div className="modal ach-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <div className="ach-mhead">
          <div className="ach-mhead-l">
            {b && <span className={`tierpill t-${b.tier}`}>{t(`ach.tierFull.${b.tier}` as Key)}</span>}
            {b && <span className="small muted">{t(`ach.cat.${b.category}` as Key)}</span>}
          </div>
          <div className="ach-mhead-l">
            {b && canPin && b.tier > 0 && (
              <button
                type="button"
                className={"btn sm" + (b.pinned ? " pri" : " ghost")}
                onClick={() => {
                  onTogglePin(b.id);
                  setDet((d) => (d ? { ...d, badge: { ...d.badge, pinned: !d.badge.pinned } } : d));
                }}
              >
                <Pin size={12} />
                {b.pinned ? t("ach.unpin") : t("ach.pin")}
              </button>
            )}
            <button type="button" className="ix" aria-label={t("common.close")} onClick={onClose}>
              <X size={14} />
            </button>
          </div>
        </div>

        <div className="ach-mbody">
          {!b ? (
            <Skeleton kind="rows" />
          ) : (
            <>
              <div className="ach-stage">
                <BadgeCrest id={b.id} tier={shownTier} size={112} hiddenLocked={b.hiddenLocked && previewTier === null} interactive />
                <h3>{badgeTitle(b)}</h3>
                <p>{badgeDesc(b)}</p>
                {!b.hiddenLocked && (
                  <span className="ach-previewhint">
                    {previewTier !== null && previewTier !== b.tier
                      ? t("ach.previewing", { tier: t(`ach.tierFull.${previewTier}` as Key) })
                      : t("ach.currentTier", { tier: t(`ach.tierFull.${b.tier}` as Key) }) +
                        ` · ${fmtMetric(b.progress, b.unit)} / ${fmtMetric(b.nextGoal, b.unit)}`}
                  </span>
                )}
              </div>

              {!b.hiddenLocked && (
                <div>
                  <div className="ach-contrib-h" style={{ marginBottom: 8 }}>
                    {t("ach.ladderTitle")}
                  </div>
                  <div className="ach-ladder">
                    {[1, 2, 3, 4, 5].map((lv) => {
                      const got = b.tier >= lv;
                      const ul = b.unlockedTiers?.[String(lv)];
                      const viewing = shownTier === lv;
                      return (
                        <button
                          key={lv}
                          type="button"
                          className={"ach-step" + (got ? " got" : "") + (viewing ? " viewing" : "")}
                          onClick={() => setPreviewTier(lv)}
                        >
                          <BadgeCrest id={b.id} tier={lv} size={34} showPips={false} />
                          <span className={`tierpill t-${lv}`}>{t(`ach.tier.${lv}` as Key)}</span>
                          <b>{fmtMetric(b.thresholds[lv - 1], b.unit)}</b>
                          {got ? (
                            <em>{ul?.at ? ul.at.slice(5, 10).replace("-", "/") : `+${TIER_XP[lv]} XP`}</em>
                          ) : (
                            <span>+{TIER_XP[lv]} XP</span>
                          )}
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              {b.scope === "global" ? (
                <div className="small muted">{t("ach.globalOnlyNote")}</div>
              ) : (
                det &&
                det.contributors.length > 0 && (
                  <div className="ach-contrib">
                    <div className="ach-contrib-h">{t("ach.contribTitle")}</div>
                    {det.contributors.map((c) => {
                      const live = liveAgents[c.agentId];
                      return (
                        <div key={c.agentId} className="ach-crow">
                          <span className="ach-cname">
                            {live && <Avatar agent={live} size={18} />}
                            <span>{c.name}</span>
                          </span>
                          <span className="ach-cbar">
                            <i style={{ width: `${Math.max(4, Math.round(c.share * 100))}%` }} />
                          </span>
                          <span className="ach-cval">
                            {fmtMetric(c.progress, b.unit)} · {t(`ach.tier.${c.tier}` as Key)}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                )
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
