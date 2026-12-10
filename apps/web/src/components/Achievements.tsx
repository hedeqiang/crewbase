import "../styles/28-achievements.css";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import {
  BookOpenCheck, Check, ChevronDown, Clock, Crown, Dices, Gem, Layers, Lock, Pin, Search, Sparkles, Star, Target, Trophy, X,
} from "lucide-react";
import {
  AchievementsAPI,
  desktop,
  type AchievementBadge,
  type AchievementCategory,
  type AchievementDetail,
  type AchievementQuest,
  type AchievementQuestBoard,
  type AchievementSet,
  type AchievementSnapshot,
} from "../api";
import { kfmt, usd } from "../format";
import { getLang, t, type Key } from "../i18n";
import { openDesk, setState, toast, useStore } from "../store";
import { CATEGORY_ART, FRAMES, SET_ART } from "./achievements/art";
import { Avatar } from "./Avatar";
import { BadgeCrest } from "./BadgeCrest";
import { EmptyState } from "./EmptyState";
import { ListToggle } from "./Header";
import { Popover, useMenu } from "./Popover";
import { Skeleton } from "./Skeleton";

const TIER_XP = [0, 10, 25, 60, 120, 250];
const SET_XP = [0, 50, 120, 250, 500, 1000];
const CATS: AchievementCategory[] = ["core", "engineering", "git", "planning", "knowledge", "automation", "collaboration", "craft", "legacy", "secret"];
const RARITY_ORDER = { common: 0, rare: 1, epic: 2, legendary: 3 } as const;

type StatusFilter = "all" | "earned" | "close" | "locked";
type SortBy = "default" | "closest" | "tier" | "recent" | "rarity";
type Tab = "collection" | "sets" | "journal";

let presetScope = "";
let presetBadgeId = "";

/** Navigate to the Achievements Hall, optionally scoped to one agent or opening one badge modal. */
export function openAchievements(opts?: { agent?: string; badgeId?: string }) {
  presetScope = opts?.agent ? `agent:${opts.agent}` : "";
  presetBadgeId = opts?.badgeId ?? "";
  openDesk("achievements");
}

export function fmtMetric(v: number, unit: AchievementBadge["unit"]): string {
  if (unit === "usd") return usd(v);
  if (unit === "tokens") return kfmt(Math.round(v));
  const n = Math.floor(v);
  if (n >= 10000) return kfmt(n);
  return String(n);
}

export function badgeTitle(b: Pick<AchievementBadge, "id" | "hiddenLocked">): string {
  if (b.hiddenLocked) return t("ach.secretName");
  return t(`ach.b.${b.id}` as Key);
}

function badgeDesc(b: Pick<AchievementBadge, "id" | "hiddenLocked">): string {
  if (b.hiddenLocked) return t(`ach.clue.${b.id}` as Key);
  return t(`ach.d.${b.id}` as Key);
}

/** Display name for an equipped title id (rank:N | set:ID). */
export function titleName(id: string): string {
  if (id.startsWith("rank:")) return t(`ach.rank.${id.slice(5)}` as Key);
  if (id.startsWith("set:")) return t(`ach.setTitle.${id.slice(4)}` as Key);
  return "";
}

export function rankTier(level: number): number {
  return Math.min(5, 1 + Math.floor((level - 1) / 4));
}

function progressRatio(b: AchievementBadge): number {
  if (b.hiddenLocked) return 0;
  if (b.tier >= b.maxTier) return 1;
  const prev = b.tier > 0 ? b.thresholds[b.tier - 1] : 0;
  const next = b.nextGoal || b.thresholds[b.tier] || 1;
  if (next <= prev) return 1;
  return Math.max(0, Math.min(1, (b.progress - prev) / (next - prev)));
}

function untilLabel(iso: string): string {
  const ms = new Date(iso).getTime() - Date.now();
  if (!(ms > 0)) return t("ach.q.resetSoon");
  const h = Math.floor(ms / 3_600_000);
  const d = Math.floor(h / 24);
  return d > 0 ? t("ach.q.resetsDH", { d, h: h % 24 }) : t("ach.q.resetsH", { h: Math.max(1, h) });
}

/** The 成就殿堂 page inside 工作台. */
export function AchievementsPage() {
  const liveAgents = useStore((s) => s.agents);
  const listOpen = useStore((s) => s.listOpen);
  const achTick = useStore((s) => s.achTick);
  const [scope, setScope] = useState(() => presetScope || "global");
  const [data, setData] = useState<AchievementSnapshot | null>(null);
  const [err, setErr] = useState("");
  const [tab, setTab] = useState<Tab>("collection");
  const [q, setQ] = useState("");
  const [cat, setCat] = useState<"all" | AchievementCategory>("all");
  const [status, setStatus] = useState<StatusFilter>("all");
  const [tierFilter, setTierFilter] = useState<number>(-1);
  const [sortBy, setSortBy] = useState<SortBy>("default");
  const [detailId, setDetailId] = useState<string>(() => presetBadgeId);
  const scopeMenu = useMenu();
  const titleMenu = useMenu();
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

  const isGlobal = scope === "global";

  const togglePin = async (badgeId: string) => {
    if (!data) return;
    const cur = data.pinned ?? [];
    const has = cur.includes(badgeId);
    if (!has && cur.length >= 5) {
      toast(t("ach.pinLimit"));
      return;
    }
    const next = has ? cur.filter((x) => x !== badgeId) : [...cur, badgeId];
    const apply = (pinned: string[]) =>
      setData((d) => (d ? { ...d, pinned, badges: d.badges.map((b) => ({ ...b, pinned: pinned.includes(b.id) })) } : d));
    apply(next);
    try {
      apply((await AchievementsAPI.setPinned(next)).pinned);
    } catch (e: any) {
      toast(e?.message ?? String(e));
      load();
    }
  };

  const setQuests = (quests: AchievementQuestBoard) => setData((d) => (d ? { ...d, quests } : d));

  const equipTitle = async (id: string) => {
    titleMenu.close();
    try {
      const r = await AchievementsAPI.setTitle(id);
      setData((d) => (d ? { ...d, title: r.title } : d));
    } catch (e: any) {
      toast(e?.message ?? String(e));
    }
  };

  const badgeById = useMemo(() => {
    const m = new Map<string, AchievementBadge>();
    for (const b of data?.badges ?? []) m.set(b.id, b);
    return m;
  }, [data]);

  const catStats = useMemo(() => {
    const m: Record<string, { n: number; earned: number; tiers: number }> = { all: { n: 0, earned: 0, tiers: 0 } };
    for (const b of data?.badges ?? []) {
      for (const k of ["all", b.category]) {
        m[k] ??= { n: 0, earned: 0, tiers: 0 };
        m[k].n++;
        m[k].tiers += b.tier;
        if (b.tier > 0) m[k].earned++;
      }
    }
    return m;
  }, [data]);

  const filtered = useMemo(() => {
    const term = q.trim().toLowerCase();
    const list = (data?.badges ?? []).filter((b) => {
      if (cat !== "all" && b.category !== cat) return false;
      if (status === "earned" && b.tier === 0) return false;
      if (status === "locked" && b.tier > 0) return false;
      if (status === "close" && (b.tier >= b.maxTier || b.hiddenLocked || progressRatio(b) < 0.35)) return false;
      if (tierFilter >= 0 && b.tier !== tierFilter) return false;
      if (term) {
        const hay = `${badgeTitle(b)} ${badgeDesc(b)} ${b.hiddenLocked ? "" : t(`ach.how.${b.id}` as Key)} ${b.id}`.toLowerCase();
        if (!hay.includes(term)) return false;
      }
      return true;
    });
    const byRatio = (x: AchievementBadge) => (x.tier >= x.maxTier ? -1 : progressRatio(x));
    switch (sortBy) {
      case "closest":
        return [...list].sort((a, b) => byRatio(b) - byRatio(a) || b.tier - a.tier);
      case "tier":
        return [...list].sort((a, b) => b.tier - a.tier || progressRatio(b) - progressRatio(a));
      case "recent":
        return [...list].sort((a, b) => (b.updatedAt || "").localeCompare(a.updatedAt || "") || b.tier - a.tier);
      case "rarity":
        return [...list].sort((a, b) => RARITY_ORDER[b.rarity] - RARITY_ORDER[a.rarity] || b.tier - a.tier);
    }
    return list;
  }, [data, cat, status, tierFilter, q, sortBy]);

  const grouped = cat === "all" && sortBy === "default" && !q.trim() && status === "all" && tierFilter < 0;

  const almost = useMemo(
    () =>
      (data?.badges ?? [])
        .filter((b) => !b.hiddenLocked && b.tier < b.maxTier && b.progress > 0)
        .map((b) => ({ b, r: progressRatio(b) }))
        .filter((x) => x.r >= 0.25 && x.r < 1)
        .sort((x, y) => y.r - x.r)
        .slice(0, 4)
        .map((x) => x.b),
    [data],
  );

  const pinnedBadges = useMemo(
    () => (data?.pinned ?? []).map((id) => badgeById.get(id)).filter((x): x is AchievementBadge => !!x),
    [data?.pinned, badgeById],
  );

  const scopeAgentId = scope.startsWith("agent:") ? scope.slice(6) : "";
  const scopeAgent = scopeAgentId ? liveAgents[scopeAgentId] : undefined;
  const scopeLabel = scopeAgentId
    ? scopeAgent?.name || data?.agents.find((a) => a.id === scopeAgentId)?.name || scopeAgentId
    : t("ach.scopeAll");

  const rank = data?.rank;
  const rankPct = rank
    ? rank.nextRankXp > 0
      ? Math.max(0, Math.min(100, ((rank.xp - rank.floorXp) / Math.max(1, rank.nextRankXp - rank.floorXp)) * 100))
      : 100
    : 0;
  const setsLit = (data?.sets ?? []).filter((s) => s.level > 0).length;
  const prismCount = data?.tierCounts?.[5] ?? 0;

  const openTab = (next: Tab) => setTab(next);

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
              {/* ---------- Hero: rank, title, XP, stats, showcase ---------- */}
              <section className={`ach-hero rk-${rankTier(rank.level)}`}>
                <div className="ach-herotop">
                  <RankEmblem level={rank.level} pct={rankPct} />
                  <div className="ach-heromid">
                    <div className="ach-titlerow">
                      {isGlobal ? (
                        <>
                          <button
                            ref={titleMenu.ref}
                            type="button"
                            className={"ach-titlechip" + (data.title ? " on" : "")}
                            aria-haspopup="menu"
                            aria-expanded={titleMenu.open}
                            onClick={titleMenu.toggle}
                          >
                            <Crown size={12} />
                            <span>{data.title ? titleName(data.title) : t("ach.title.pick")}</span>
                            <ChevronDown size={12} />
                          </button>
                          <Popover anchor={titleMenu.anchor} open={titleMenu.open} onClose={titleMenu.close} className="mempop ach-titlepop" width={300}>
                            <TitlePicker titles={data.titles ?? []} current={data.title} onPick={(id) => void equipTitle(id)} />
                          </Popover>
                        </>
                      ) : (
                        <span className="ach-titlechip agent">
                          {scopeAgent ? <Avatar agent={scopeAgent} size={14} /> : <Layers size={12} />}
                          <span>{scopeLabel}</span>
                        </span>
                      )}
                    </div>
                    <div className="ach-rankrow">
                      <h2>{t("ach.rankTitle", { n: rank.level, name: t(`ach.rank.${rank.level}` as Key) })}</h2>
                      <span className="ach-xptxt">
                        {rank.nextRankXp > 0
                          ? t("ach.xpProgress", { xp: rank.xp, next: rank.nextRankXp, left: Math.max(0, rank.nextRankXp - rank.xp) })
                          : t("ach.xpMax", { xp: rank.xp, max: rank.maxXp })}
                      </span>
                    </div>
                    <div className="ach-xpbar" role="progressbar" aria-valuenow={Math.round(rankPct)} aria-valuemin={0} aria-valuemax={100}>
                      <i style={{ width: `${Math.max(2, rankPct)}%` }} />
                    </div>
                    <div className="ach-xpsrc">
                      <span>
                        <Gem size={11} />
                        {t("ach.xpFromBadges", { n: data.xpBreakdown?.badges ?? 0 })}
                      </span>
                      <span>
                        <Star size={11} />
                        {t("ach.xpFromSets", { n: data.xpBreakdown?.sets ?? 0 })}
                      </span>
                      {isGlobal && (
                        <span>
                          <Target size={11} />
                          {t("ach.xpFromQuests", { n: data.xpBreakdown?.quests ?? 0 })}
                        </span>
                      )}
                    </div>
                  </div>
                </div>

                <div className="ach-statgrid">
                  <Stat k={t("ach.stat.badges")} v={`${data.earnedCount}`} sub={`/ ${data.totalCount}`} />
                  <Stat k={t("ach.stat.tiers")} v={`${data.tiersUnlocked}`} sub={`/ ${data.tiersTotal}`} />
                  <Stat k={t("ach.stat.sets")} v={`${setsLit}`} sub={`/ ${data.sets?.length ?? 0}`} />
                  <Stat k={t("ach.stat.prism")} v={`${prismCount}`} sub={t("ach.tier.5")} />
                  <div className="ach-tierstrip" aria-label={t("ach.filterTier")}>
                    {[1, 2, 3, 4, 5].map((lv) => (
                      <button
                        key={lv}
                        type="button"
                        className={`tierpill t-${lv}` + (tierFilter === lv ? " sel" : "")}
                        onClick={() => {
                          setTab("collection");
                          setTierFilter(tierFilter === lv ? -1 : lv);
                        }}
                        title={t(`ach.tierFull.${lv}` as Key)}
                      >
                        {t(`ach.tier.${lv}` as Key)} <b>{data.tierCounts[lv]}</b>
                      </button>
                    ))}
                  </div>
                </div>

                {isGlobal && (
                  <div className="ach-showcase">
                    <div className="ach-showh">
                      <span>{t("ach.showcaseTitle")}</span>
                      {pinnedBadges.length === 0 && <span className="hint">{t("ach.showcaseHint")}</span>}
                    </div>
                    <div className="ach-shelf">
                      {Array.from({ length: 5 }, (_, i) => {
                        const b = pinnedBadges[i];
                        return b ? (
                          <button key={b.id} type="button" className={`ach-shelfslot on t-${b.tier}`} onClick={() => setDetailId(b.id)} title={badgeTitle(b)}>
                            <BadgeCrest id={b.id} tier={b.tier} size={58} hiddenLocked={b.hiddenLocked} />
                            <span>{badgeTitle(b)}</span>
                          </button>
                        ) : (
                          <span key={i} className="ach-shelfslot">
                            <Pin size={14} />
                          </span>
                        );
                      })}
                    </div>
                  </div>
                )}
              </section>

              {/* ---------- Bounty board + Almost there ---------- */}
              {(isGlobal && data.quests) || almost.length > 0 ? (
                <div className="ach-play">
                  {isGlobal && data.quests && <BountyBoard board={data.quests} onChange={setQuests} />}
                  {almost.length > 0 && (
                    <section className="ach-panel ach-almost">
                      <div className="ach-panelh">
                        <span className="ttl">
                          <Sparkles size={14} />
                          {t("ach.almostTitle")}
                        </span>
                        <span className="muted small">{t("ach.almostSub")}</span>
                      </div>
                      <div className="ach-almostlist">
                        {almost.map((b) => {
                          const pct = Math.round(progressRatio(b) * 100);
                          return (
                            <button key={b.id} type="button" className="ach-almostrow" onClick={() => setDetailId(b.id)}>
                              <BadgeCrest id={b.id} tier={Math.min(5, b.tier + 1)} size={36} showPips={false} className="ghost" />
                              <span className="g">
                                <b>{badgeTitle(b)}</b>
                                <span>
                                  {fmtMetric(b.progress, b.unit)} / {fmtMetric(b.nextGoal, b.unit)} · {t(`ach.tier.${Math.min(5, b.tier + 1)}` as Key)}
                                </span>
                                <span className={`ach-pbar t-${Math.min(5, b.tier + 1)}`}>
                                  <i style={{ width: `${pct}%` }} />
                                </span>
                              </span>
                              <em>{pct}%</em>
                            </button>
                          );
                        })}
                      </div>
                    </section>
                  )}
                </div>
              ) : null}

              {/* ---------- Tabs ---------- */}
              <div className="ach-tabs" role="tablist">
                <button type="button" role="tab" aria-selected={tab === "collection"} onClick={() => openTab("collection")}>
                  <Gem size={14} />
                  {t("ach.tab.collection")}
                  <span className="n">{data.earnedCount}</span>
                </button>
                <button type="button" role="tab" aria-selected={tab === "sets"} onClick={() => openTab("sets")}>
                  <Star size={14} />
                  {t("ach.tab.sets")}
                  <span className="n">{setsLit}</span>
                </button>
                <button type="button" role="tab" aria-selected={tab === "journal"} onClick={() => openTab("journal")}>
                  <BookOpenCheck size={14} />
                  {t("ach.tab.journal")}
                  <span className="n">{data.journal?.length ?? 0}</span>
                </button>
                <div className="ach-tabs-r">
                  <ScopePicker
                    scope={scope}
                    setScope={setScope}
                    menu={scopeMenu}
                    label={scopeLabel}
                    agents={data.agents}
                    count={data.earnedCount}
                  />
                </div>
              </div>

              {tab === "collection" && (
                <>
                  <div className="ach-controls">
                    <div className="ach-toprow">
                      <label className="ach-search">
                        <Search size={14} aria-hidden />
                        <input type="search" value={q} placeholder={t("ach.searchPh")} aria-label={t("ach.searchPh")} onChange={(e) => setQ(e.target.value)} />
                        {q && (
                          <button type="button" className="ix" aria-label={t("memp.clear")} onClick={() => setQ("")}>
                            <X size={13} />
                          </button>
                        )}
                      </label>
                      <div className="ach-seg" role="radiogroup">
                        {(["all", "earned", "close", "locked"] as StatusFilter[]).map((s) => (
                          <button key={s} type="button" role="radio" aria-checked={status === s} className={status === s ? "on" : ""} onClick={() => setStatus(s)}>
                            {t(`ach.st.${s}` as Key)}
                          </button>
                        ))}
                      </div>
                      <div className="ach-sort">
                        <select aria-label={t("ach.filterTier")} value={tierFilter} onChange={(e) => setTierFilter(Number(e.target.value))}>
                          <option value={-1}>{t("ach.allTiers")}</option>
                          {[5, 4, 3, 2, 1, 0].map((lv) => (
                            <option key={lv} value={lv}>
                              {t(`ach.tierFull.${lv}` as Key)}
                            </option>
                          ))}
                        </select>
                        <select aria-label={t("ach.sortLabel")} value={sortBy} onChange={(e) => setSortBy(e.target.value as SortBy)}>
                          {(["default", "closest", "tier", "rarity", "recent"] as SortBy[]).map((s) => (
                            <option key={s} value={s}>
                              {t(`ach.sort.${s}` as Key)}
                            </option>
                          ))}
                        </select>
                      </div>
                    </div>
                    <div className="ach-cats" role="tablist">
                      {(["all", ...CATS] as const).map((c) =>
                        c === "all" || catStats[c] ? (
                          <button key={c} type="button" role="tab" aria-selected={cat === c} className="ach-cat" onClick={() => setCat(c)} style={c === "all" ? undefined : ({ "--h": CATEGORY_ART[c].hue } as CSSProperties)}>
                            {c !== "all" && <CategoryMark cat={c} size={16} />}
                            <span>{t(`ach.cat.${c}` as Key)}</span>
                            <span className="n">
                              {catStats[c]?.earned ?? 0}/{catStats[c]?.n ?? 0}
                            </span>
                          </button>
                        ) : null,
                      )}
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
                  ) : grouped ? (
                    CATS.filter((c) => catStats[c]).map((c) => {
                      const list = filtered.filter((b) => b.category === c);
                      const st = catStats[c];
                      return (
                        <section key={c} className="ach-catsec" style={{ "--h": CATEGORY_ART[c].hue } as CSSProperties}>
                          <header className="ach-cathead">
                            <CategoryMark cat={c} size={30} />
                            <span className="g">
                              <b>{t(`ach.cat.${c}` as Key)}</b>
                              <span>{t(`ach.catd.${c}` as Key)}</span>
                            </span>
                            <span className="ach-catprog">
                              <span className="muted small">{t("ach.catProgress", { earned: st.earned, n: st.n, tiers: st.tiers, max: st.n * 5 })}</span>
                              <span className="ach-catbar">
                                <i style={{ width: `${(st.tiers / (st.n * 5)) * 100}%` }} />
                              </span>
                            </span>
                          </header>
                          <div className="ach-grid">
                            {list.map((b) => (
                              <BadgeCard key={b.id} b={b} canPin={isGlobal} onOpen={setDetailId} onPin={togglePin} />
                            ))}
                          </div>
                        </section>
                      );
                    })
                  ) : (
                    <div className="ach-grid">
                      {filtered.map((b) => (
                        <BadgeCard key={b.id} b={b} canPin={isGlobal} onOpen={setDetailId} onPin={togglePin} />
                      ))}
                    </div>
                  )}
                </>
              )}

              {tab === "sets" && <Constellations sets={data.sets ?? []} badgeById={badgeById} onOpen={setDetailId} />}

              {tab === "journal" && <Journal entries={data.journal ?? []} badgeById={badgeById} onOpen={setDetailId} />}
            </>
          )}
        </div>
      </div>

      {detailId && (
        <BadgeDetailModal
          badgeId={detailId}
          canPin={isGlobal}
          onTogglePin={(id) => void togglePin(id)}
          onOpenSet={() => {
            setDetailId("");
            setTab("sets");
          }}
          onClose={() => setDetailId("")}
        />
      )}
    </div>
  );
}

function Stat({ k, v, sub }: { k: string; v: string; sub?: string }) {
  return (
    <div className="ach-stat">
      <span className="k">{k}</span>
      <span className="v">
        <b>{v}</b>
        {sub && <em>{sub}</em>}
      </span>
    </div>
  );
}

/** Circular rank seal with an XP progress ring. */
function RankEmblem({ level, pct }: { level: number; pct: number }) {
  const r = 34;
  const c = 2 * Math.PI * r;
  const tier = rankTier(level);
  return (
    <div className={`ach-rankseal rk-${tier}`} aria-label={`R${level}`}>
      <svg viewBox="0 0 80 80" width="80" height="80" aria-hidden>
        <circle cx="40" cy="40" r={r} className="trk" />
        <circle cx="40" cy="40" r={r} className="arc" strokeDasharray={`${(c * pct) / 100} ${c}`} transform="rotate(-90 40 40)" />
      </svg>
      <BadgeCrest id="bounty_hunter" category="secret" tier={tier} size={54} showPips={false} className="ach-rankcrest" />
      <b>R{level}</b>
    </div>
  );
}

/** A small category silhouette, coloured by the category's hue. */
export function CategoryMark({ cat, size = 22 }: { cat: AchievementCategory; size?: number }) {
  const Icon = CATEGORY_ART[cat].icon;
  return (
    <span className="ach-catmark" style={{ "--h": CATEGORY_ART[cat].hue, width: size, height: size } as CSSProperties}>
      <svg viewBox="0 0 100 100" width={size} height={size} aria-hidden>
        <path d={FRAMES[cat].outer} />
      </svg>
      <Icon size={Math.round(size * 0.46)} />
    </span>
  );
}

function ScopePicker({
  scope,
  setScope,
  menu,
  label,
  agents,
  count,
}: {
  scope: string;
  setScope: (s: string) => void;
  menu: ReturnType<typeof useMenu>;
  label: string;
  agents: AchievementSnapshot["agents"];
  count: number;
}) {
  const liveAgents = useStore((s) => s.agents);
  const scopeAgent = scope.startsWith("agent:") ? liveAgents[scope.slice(6)] : undefined;
  return (
    <div className="memp-scopepick">
      <button
        ref={menu.ref}
        type="button"
        className={"memp-mpick" + (scope !== "global" ? " on" : "")}
        aria-expanded={menu.open}
        aria-haspopup="menu"
        title={t("ach.scopeLabel")}
        onClick={menu.toggle}
      >
        {scopeAgent ? <Avatar agent={scopeAgent} size={18} /> : <Layers size={14} />}
        <span className="memp-mpick-nm">{label}</span>
        <span className="memp-mpick-cnt">{count}</span>
        <ChevronDown size={13} className="muted" />
      </button>
      {scope !== "global" && (
        <button type="button" className="memp-mpick-x" aria-label={t("ach.scopeAll")} onClick={() => setScope("global")}>
          <X size={12} />
        </button>
      )}
      <Popover anchor={menu.anchor} open={menu.open} onClose={menu.close} className="mempop" width={256}>
        <div className="memnav-top">
          <button
            type="button"
            className="memnav-item"
            aria-current={scope === "global"}
            onClick={() => {
              setScope("global");
              menu.close();
            }}
          >
            <span className="memnav-ico all">
              <Layers size={14} />
            </span>
            <span className="memnav-nm">{t("ach.scopeAll")}</span>
          </button>
        </div>
        {agents.length > 0 && (
          <>
            <div className="memnav-sec">
              <span>{t("memp.agentsSection")}</span>
              <span className="memnav-seccnt">{agents.length}</span>
            </div>
            <div className="memnav-list inpop">
              {agents.map((a) => {
                const live = liveAgents[a.id];
                return (
                  <button
                    key={a.id}
                    type="button"
                    className={"memnav-item" + (a.earnedCount === 0 ? " zero" : "")}
                    aria-current={scope === `agent:${a.id}`}
                    onClick={() => {
                      setScope(`agent:${a.id}`);
                      menu.close();
                    }}
                  >
                    {live ? (
                      <Avatar agent={live} size={20} />
                    ) : (
                      <span className="memnav-ico">
                        <Trophy size={13} />
                      </span>
                    )}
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
  );
}

function TitlePicker({ titles, current, onPick }: { titles: NonNullable<AchievementSnapshot["titles"]>; current: string; onPick: (id: string) => void }) {
  const owned = titles.filter((x) => x.owned);
  const locked = titles.filter((x) => !x.owned && x.id.startsWith("set:"));
  return (
    <div className="ach-titlelist">
      <div className="memnav-sec">
        <span>{t("ach.title.owned")}</span>
        <span className="memnav-seccnt">{owned.length}</span>
      </div>
      <button type="button" className="memnav-item" aria-current={!current} onClick={() => onPick("")}>
        <span className="memnav-nm muted">{t("ach.title.none")}</span>
        {!current && <Check size={13} />}
      </button>
      {owned
        .slice()
        .reverse()
        .map((x) => (
          <button key={x.id} type="button" className="memnav-item" aria-current={current === x.id} onClick={() => onPick(x.id)}>
            <span className={`tierpill t-${x.tier}`}>{x.id.startsWith("set:") ? <Star size={10} /> : <Crown size={10} />}</span>
            <span className="memnav-nm">{titleName(x.id)}</span>
            {current === x.id && <Check size={13} />}
          </button>
        ))}
      {locked.length > 0 && (
        <>
          <div className="memnav-sec">
            <span>{t("ach.title.locked")}</span>
            <span className="memnav-seccnt">{locked.length}</span>
          </div>
          {locked.map((x) => {
            const tName = titleName(x.id);
            const setName = t(`ach.set.${x.id.slice(4)}` as Key);
            return (
              <div key={x.id} className="memnav-item zero ach-titlelocked">
                <Lock size={12} />
                <span className="memnav-nm">{tName}</span>
                {setName !== tName && <span className="small muted">{setName}</span>}
              </div>
            );
          })}
        </>
      )}
    </div>
  );
}

function BountyBoard({ board, onChange }: { board: AchievementQuestBoard; onChange: (b: AchievementQuestBoard) => void }) {
  const [busy, setBusy] = useState(-1);
  const [burst, setBurst] = useState(-1);
  const claim = async (q: AchievementQuest) => {
    setBusy(q.slot);
    try {
      const r = await AchievementsAPI.claimQuest(q.slot);
      setBurst(q.slot);
      window.setTimeout(() => setBurst(-1), 1200);
      onChange(r.quests);
      setState((s) => ({ achTick: s.achTick + 1 }));
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setBusy(-1);
    }
  };
  const reroll = async (q: AchievementQuest) => {
    setBusy(q.slot);
    try {
      onChange((await AchievementsAPI.rerollQuest(q.slot)).quests);
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setBusy(-1);
    }
  };
  const doneAll = board.quests.length > 0 && board.quests.every((q) => q.claimed);
  return (
    <section className="ach-panel ach-bounty">
      <div className="ach-panelh">
        <span className="ttl">
          <Target size={14} />
          {t("ach.q.title")}
        </span>
        <span className="muted small ach-reset">
          <Clock size={11} />
          {untilLabel(board.endsAt)}
        </span>
      </div>
      {doneAll && <div className="ach-bountydone">{t("ach.q.allDone")}</div>}
      <div className="ach-quests">
        {board.quests.map((q) => {
          const pct = Math.round((q.progress / Math.max(1, q.target)) * 100);
          return (
            <div key={q.slot} className={`ach-quest d-${q.difficulty}` + (q.done ? " done" : "") + (q.claimed ? " claimed" : "") + (burst === q.slot ? " burst" : "")}>
              <span className="ach-qdiff" title={t(`ach.q.diff.${q.difficulty}` as Key)}>
                {Array.from({ length: q.difficulty + 1 }, (_, i) => (
                  <Star key={i} size={9} />
                ))}
              </span>
              <span className="g">
                <b>{t(`ach.q.${q.id}` as Key, { n: q.target })}</b>
                <span className="ach-qbar">
                  <i style={{ width: `${pct}%` }} />
                </span>
                <span className="ach-qmeta">
                  <span>
                    {Math.floor(q.progress)} / {q.target}
                  </span>
                  <span className="xp">+{q.reward} XP</span>
                </span>
              </span>
              <span className="ach-qact">
                {q.claimed ? (
                  <span className="ach-qclaimed">
                    <Check size={13} />
                    {t("ach.q.claimed")}
                  </span>
                ) : q.done ? (
                  <button type="button" className="btn sm pri ach-claim" disabled={busy === q.slot} onClick={() => void claim(q)}>
                    {t("ach.q.claim")}
                  </button>
                ) : board.rerollsLeft > 0 ? (
                  <button type="button" className="ix ach-reroll" disabled={busy === q.slot} title={t("ach.q.reroll")} aria-label={t("ach.q.reroll")} onClick={() => void reroll(q)}>
                    <Dices size={14} />
                  </button>
                ) : null}
              </span>
              {burst === q.slot && (
                <span className="ach-burst" aria-hidden>
                  {Array.from({ length: 10 }, (_, i) => (
                    <i key={i} style={{ "--n": i } as CSSProperties} />
                  ))}
                </span>
              )}
            </div>
          );
        })}
      </div>
      <div className="ach-qfoot muted small">
        {board.rerollsLeft > 0 ? t("ach.q.rerollsLeft", { n: board.rerollsLeft }) : t("ach.q.noRerolls")}
        <span>· {t("ach.q.earned", { n: board.claimedXp })}</span>
      </div>
    </section>
  );
}

function BadgeCard({ b, canPin, onOpen, onPin }: { b: AchievementBadge; canPin: boolean; onOpen: (id: string) => void; onPin: (id: string) => void }) {
  const pct = Math.round(progressRatio(b) * 100);
  const maxed = b.tier >= b.maxTier;
  const nextTier = Math.min(b.maxTier, b.tier + 1);
  return (
    <div
      role="button"
      tabIndex={0}
      className={`ach-card t-${b.tier} r-${b.rarity}` + (b.hiddenLocked ? " secret" : "")}
      onClick={() => onOpen(b.id)}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onOpen(b.id);
        }
      }}
    >
      <div className="ach-card-top">
        <span className={`ach-rarity r-${b.rarity}`} title={t(`ach.rarity.${b.rarity}` as Key)}>
          <i />
          {t(`ach.rarity.${b.rarity}` as Key)}
        </span>
        {canPin && b.tier > 0 && (
          <button
            type="button"
            className={"ach-pinbtn" + (b.pinned ? " on" : "")}
            aria-label={b.pinned ? t("ach.unpin") : t("ach.pin")}
            title={b.pinned ? t("ach.unpin") : t("ach.pin")}
            onClick={(e) => {
              e.stopPropagation();
              onPin(b.id);
            }}
          >
            <Pin size={12} />
          </button>
        )}
      </div>
      <div className="ach-card-art">
        <BadgeCrest id={b.id} tier={b.tier} size={76} hiddenLocked={b.hiddenLocked} />
      </div>
      <div className="ach-card-txt">
        <b>{badgeTitle(b)}</b>
        <p>{b.hiddenLocked ? t(`ach.clue.${b.id}` as Key) : t(`ach.how.${b.id}` as Key)}</p>
      </div>
      {!b.hiddenLocked ? (
        <div className="ach-card-prog">
          <div className={`ach-pbar t-${maxed ? 5 : nextTier}`}>
            <i style={{ width: `${pct}%` }} />
          </div>
          <div className="ach-pfoot">
            <span>{maxed ? fmtMetric(b.progress, b.unit) : `${fmtMetric(b.progress, b.unit)} / ${fmtMetric(b.nextGoal, b.unit)}`}</span>
            <span className={maxed ? "maxed" : ""}>{maxed ? t("ach.maxed") : t("ach.nextTier", { tier: t(`ach.tier.${nextTier}` as Key), xp: TIER_XP[nextTier] })}</span>
          </div>
        </div>
      ) : (
        <div className="ach-card-prog secret">
          <Sparkles size={11} />
          {t("ach.secretTag")}
        </div>
      )}
    </div>
  );
}

// Five star positions (pentagon) for a constellation chart.
const STAR_POS = [
  [50, 17],
  [84, 41],
  [71, 82],
  [29, 82],
  [16, 41],
];

function Constellations({ sets, badgeById, onOpen }: { sets: AchievementSet[]; badgeById: Map<string, AchievementBadge>; onOpen: (id: string) => void }) {
  if (sets.length === 0) return <EmptyState compact icon={<Star size={18} />} title={t("ach.sets.empty")} />;
  return (
    <>
      <p className="ach-setsintro muted">{t("ach.sets.intro")}</p>
      <div className="ach-sets">
        {sets.map((s) => {
          const art = SET_ART[s.id];
          const Icon = art?.icon ?? Star;
          const n = s.members.length;
          const pos = n === 5 ? STAR_POS : s.members.map((_, i) => [50 + 36 * Math.cos((i / n) * 2 * Math.PI - Math.PI / 2), 50 + 36 * Math.sin((i / n) * 2 * Math.PI - Math.PI / 2)]);
          const lagging = (s.lagging ?? []).map((id) => badgeById.get(id)).filter((x): x is AchievementBadge => !!x);
          return (
            <section key={s.id} className={`ach-set lv-${s.level}`} style={{ "--h": art?.hue ?? 45 } as CSSProperties}>
              <header>
                <span className="ach-setsig">
                  <Icon size={16} />
                </span>
                <span className="g">
                  <b>{t(`ach.set.${s.id}` as Key)}</b>
                  <span>{t(`ach.setd.${s.id}` as Key)}</span>
                </span>
                <span className={`tierpill t-${s.level}`}>{s.level > 0 ? t(`ach.tier.${s.level}` as Key) : t("ach.sets.dark")}</span>
              </header>
              <div className="ach-chart">
                <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden>
                  {pos.map((p, i) => {
                    const q = pos[(i + 1) % n];
                    const a = badgeById.get(s.members[i]);
                    const bb = badgeById.get(s.members[(i + 1) % n]);
                    const lit = (a?.tier ?? 0) > 0 && (bb?.tier ?? 0) > 0;
                    return <line key={i} x1={p[0]} y1={p[1]} x2={q[0]} y2={q[1]} className={lit ? "lit" : ""} />;
                  })}
                </svg>
                {s.members.map((id, i) => {
                  const b = badgeById.get(id);
                  return (
                    <button
                      key={id}
                      type="button"
                      className={"ach-star" + ((b?.tier ?? 0) > 0 ? " lit" : "")}
                      style={{ left: `${pos[i][0]}%`, top: `${pos[i][1]}%` }}
                      onClick={() => onOpen(id)}
                      title={b ? badgeTitle(b) : id}
                    >
                      <BadgeCrest id={id} tier={b?.tier ?? 0} size={40} hiddenLocked={b?.hiddenLocked} showPips={false} />
                    </button>
                  );
                })}
                <span className="ach-chartcore">
                  <b>{s.level}</b>
                  <span>/ 5</span>
                </span>
              </div>
              <footer>
                <span className="xp">
                  +{s.xp} XP
                  {s.level < 5 && <em> → {SET_XP[s.level + 1]}</em>}
                </span>
                <span className="ach-settitle">
                  <Crown size={11} />
                  {t(`ach.setTitle.${s.id}` as Key)}
                </span>
              </footer>
              {s.level < 5 && lagging.length > 0 && (
                <div className="ach-setnext">
                  {t("ach.sets.next", { tier: t(`ach.tier.${s.level + 1}` as Key) })}{" "}
                  {lagging.slice(0, 3).map((b, i) => (
                    <button key={b.id} type="button" className="lnk" onClick={() => onOpen(b.id)}>
                      {badgeTitle(b)}
                      {i < Math.min(3, lagging.length) - 1 ? "、" : ""}
                    </button>
                  ))}
                  {lagging.length > 3 && <span> +{lagging.length - 3}</span>}
                </div>
              )}
            </section>
          );
        })}
      </div>
    </>
  );
}

function Journal({ entries, badgeById, onOpen }: { entries: AchievementSnapshot["journal"]; badgeById: Map<string, AchievementBadge>; onOpen: (id: string) => void }) {
  const liveAgents = useStore((s) => s.agents);
  if (entries.length === 0) return <EmptyState compact icon={<BookOpenCheck size={18} />} title={t("ach.journal.empty")} />;
  const locale = getLang() === "zh" ? "zh-CN" : "en-US";
  const days: { day: string; items: typeof entries }[] = [];
  for (const e of entries) {
    const day = new Date(e.at).toLocaleDateString(locale, { year: "numeric", month: "short", day: "numeric", weekday: "short" });
    if (!days.length || days[days.length - 1].day !== day) days.push({ day, items: [] });
    days[days.length - 1].items.push(e);
  }
  return (
    <div className="ach-journal">
      {days.map((d) => (
        <section key={d.day}>
          <h4>{d.day}</h4>
          <ol>
            {d.items.map((e) => {
              const b = badgeById.get(e.badgeId);
              const ag = e.agent ? liveAgents[e.agent] : undefined;
              return (
                <li key={`${e.badgeId}-${e.tier}`}>
                  <button type="button" onClick={() => onOpen(e.badgeId)} className={`t-${e.tier}`}>
                    <span className="time">{new Date(e.at).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", hour12: false })}</span>
                    <span className="dot" />
                    <BadgeCrest id={e.badgeId} tier={e.tier} size={34} showPips={false} />
                    <span className="g">
                      <b>{b ? badgeTitle({ id: e.badgeId, hiddenLocked: false }) : e.badgeId}</b>
                      <span>{e.tier === 1 ? t("ach.journal.unlocked") : t("ach.journal.upgraded", { tier: t(`ach.tierFull.${e.tier}` as Key) })}</span>
                    </span>
                    {ag && <Avatar agent={ag} size={18} />}
                    <span className="xp">+{TIER_XP[e.tier]} XP</span>
                  </button>
                </li>
              );
            })}
          </ol>
        </section>
      ))}
    </div>
  );
}

/** Detail modal: interactive crest stage, lore, 5-tier ladder, constellations and contributors. */
function BadgeDetailModal({
  badgeId,
  canPin,
  onTogglePin,
  onOpenSet,
  onClose,
}: {
  badgeId: string;
  canPin: boolean;
  onTogglePin: (id: string) => void;
  onOpenSet: () => void;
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

  const locale = getLang() === "zh" ? "zh-CN" : "en-US";
  const b = det?.badge;
  const shownTier = b ? (previewTier !== null ? previewTier : b.tier) : 0;
  const pct = b ? Math.round(progressRatio(b) * 100) : 0;

  return (
    <div className="scrim" role="presentation" onClick={onClose}>
      <div className={`modal ach-modal t-${b?.tier ?? 0}`} role="dialog" aria-modal="true" aria-label={b ? badgeTitle(b) : undefined} onClick={(e) => e.stopPropagation()}>
        <div className="ach-mhead">
          <div className="ach-mhead-l">
            {b && <span className={`tierpill t-${b.tier}`}>{t(`ach.tierFull.${b.tier}` as Key)}</span>}
            {b && (
              <span className={`ach-rarity r-${b.rarity}`}>
                <i />
                {t(`ach.rarity.${b.rarity}` as Key)}
              </span>
            )}
            {b && (
              <span className="small muted ach-mcat">
                <CategoryMark cat={b.category} size={16} />
                {t(`ach.cat.${b.category}` as Key)}
              </span>
            )}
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
              <div className={`ach-stage t-${shownTier}`} style={{ "--h": CATEGORY_ART[b.category].hue } as CSSProperties}>
                <BadgeCrest id={b.id} tier={shownTier} size={128} hiddenLocked={b.hiddenLocked && previewTier === null} interactive />
                <h3>{badgeTitle(b)}</h3>
                {!b.hiddenLocked && <blockquote>{t(`ach.lore.${b.id}` as Key)}</blockquote>}
                <p>{badgeDesc(b)}</p>
                {!b.hiddenLocked && (
                  <div className="ach-trackbox">
                    <div className="ach-trackrow">
                      <span>{t(`ach.how.${b.id}` as Key)}</span>
                      <b>
                        {fmtMetric(b.progress, b.unit)}
                        {b.tier < b.maxTier && <em> / {fmtMetric(b.nextGoal, b.unit)}</em>}
                      </b>
                    </div>
                    <div className={`ach-pbar t-${Math.min(5, b.tier + 1)}`}>
                      <i style={{ width: `${pct}%` }} />
                    </div>
                    <span className="ach-previewhint">
                      {previewTier !== null && previewTier !== b.tier
                        ? t("ach.previewing", { tier: t(`ach.tierFull.${previewTier}` as Key) })
                        : b.tier >= b.maxTier
                          ? t("ach.maxedNote")
                          : t("ach.toNext", { left: fmtMetric(Math.max(0, b.nextGoal - b.progress), b.unit), tier: t(`ach.tierFull.${b.tier + 1}` as Key) })}
                    </span>
                  </div>
                )}
              </div>

              {!b.hiddenLocked && (
                <div>
                  <div className="ach-sech">{t("ach.ladderTitle")}</div>
                  <div className="ach-ladder">
                    {[1, 2, 3, 4, 5].map((lv) => {
                      const got = b.tier >= lv;
                      const ul = b.unlockedTiers?.[String(lv)];
                      return (
                        <button
                          key={lv}
                          type="button"
                          className={"ach-step" + (got ? " got" : "") + (shownTier === lv ? " viewing" : "")}
                          onClick={() => setPreviewTier(lv)}
                        >
                          <BadgeCrest id={b.id} tier={lv} size={46} showPips={false} />
                          <span className={`tierpill t-${lv}`}>{t(`ach.tier.${lv}` as Key)}</span>
                          <b>{fmtMetric(b.thresholds[lv - 1], b.unit)}</b>
                          {got ? <em>{ul?.at ? new Date(ul.at).toLocaleDateString(locale, { month: "numeric", day: "numeric" }) : <Check size={11} />}</em> : <span>+{TIER_XP[lv]} XP</span>}
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              {(b.sets?.length ?? 0) > 0 && (
                <div>
                  <div className="ach-sech">{t("ach.partOf")}</div>
                  <div className="ach-setchips">
                    {b.sets!.map((sid) => {
                      const art = SET_ART[sid];
                      const Icon = art?.icon ?? Star;
                      return (
                        <button key={sid} type="button" className="ach-setchip" style={{ "--h": art?.hue ?? 45 } as CSSProperties} onClick={onOpenSet}>
                          <Icon size={12} />
                          {t(`ach.set.${sid}` as Key)}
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
                    <div className="ach-sech">{t("ach.contribTitle")}</div>
                    {det.contributors.map((c) => {
                      const live = liveAgents[c.agentId];
                      return (
                        <div key={c.agentId} className="ach-crow">
                          <span className="ach-cname">
                            {live ? (
                              <Avatar agent={live} size={18} />
                            ) : (
                              <span className="ach-cavatar" aria-hidden>
                                {(c.name || "?").slice(0, 1).toUpperCase()}
                              </span>
                            )}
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
