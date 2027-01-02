import "../styles/22c-memory-profile.css";
import "../styles/28-achievements.css";
import { useEffect, useState } from "react";
import { ChevronDown, ContactRound, Trophy } from "lucide-react";
import { PanelLabel } from "./PanelLabel";
import { MemAPI, type AgentProfile, type AgentView } from "../api";
import { kfmt, usd } from "../format";
import { t, type Key } from "../i18n";
import { useStore } from "../store";
import { openAchievements } from "./achievements/nav";
import { BadgeCrest, badgeCenterIcon } from "./BadgeCrest";
import { toolLabel } from "./Conversation";
import { ProviderMark } from "./ProviderMark";

// 档案: an agent's track record — turns, tools, approvals, models and cost,
// active days, what it does most — and the upgradeable badges it earned.

const LEGACY_TO_NEW: Record<string, string> = {
  "first-pr": "git_pr_merger",
  "streak-7": "streak_flame",
  "tools-100": "tool_virtuoso",
  "clean-week": "clean_approval_streak",
  "first-memory": "memory_keeper",
  "turns-50": "dialogue_marathon",
  versatile: "polymath_agent",
};

const normId = (id: string) => LEGACY_TO_NEW[id] ?? id;
const badgeName = (id: string) => {
  const nid = normId(id);
  const k = `ach.b.${nid}` as Key;
  const v = t(k);
  return v !== k ? v : t(`apf.b.${id}` as Key);
};
const badgeDesc = (id: string) => {
  const nid = normId(id);
  const k = `ach.d.${nid}` as Key;
  const v = t(k);
  return v !== k ? v : t(`apf.bd.${id}` as Key);
};

// one answer per agent, shared by the header marks and the section, kept a
// few seconds (the numbers move only when a turn ends)
const cache = new Map<string, { at: number; p: Promise<AgentProfile> }>();
function fetchProfile(id: string, fresh = false): Promise<AgentProfile> {
  const c = cache.get(id);
  if (c && !fresh && Date.now() - c.at < 5000) return c.p;
  const p = MemAPI.profile(id);
  cache.set(id, { at: Date.now(), p });
  p.catch(() => cache.delete(id));
  return p;
}

export function useProfile(agent: AgentView) {
  const [p, setP] = useState<AgentProfile | null>(null);
  useEffect(() => {
    if (agent.kind === "chat") return;
    let live = true;
    fetchProfile(agent.id).then(
      (r) => live && setP(r),
      () => live && setP(null),
    );
    return () => {
      live = false;
    };
  }, [agent.id, agent.kind, agent.status]);
  return p;
}

/** Earned badges as tiny tier-colored marks (the name + tier shows on hover or focus). */
export function BadgeMarks({ agent }: { agent: AgentView }) {
  const p = useProfile(agent);
  const earned = p?.badges.filter((b) => b.earned) ?? [];
  if (!earned.length) return null;
  return (
    <span className="apf-marks" aria-label={t("apf.badgesN", { n: earned.length, total: p!.badges.length })}>
      {earned.slice(0, 5).map((b) => {
        const lv = b.tier ?? 1;
        const tip = `${badgeName(b.id)} · ${t(`ach.tierFull.${lv}` as Key)}`;
        return (
          <span key={b.id} className={`apf-mark t-${lv}`} tabIndex={0} data-tip={tip} aria-label={tip}>
            {badgeCenterIcon(normId(b.id), 10)}
          </span>
        );
      })}
    </span>
  );
}

/** The agent panel's 档案. */
export function ProfileSection({ agent }: { agent: AgentView }) {
  const p = useProfile(agent);
  const models = useStore((s) => s.models);
  const canOpenHall = useStore((s) => s.tier === "desktop");
  const [more, setMore] = useState(false);
  if (agent.kind === "chat" || !p) return null;
  const earned = p.badges.filter((b) => b.earned);
  const peak = Math.max(1, ...p.recent);
  const level = (n: number) => (n === 0 ? 0 : Math.min(4, Math.ceil((n / peak) * 4)));
  const nothing = p.turns === 0 && p.toolCalls === 0;
  const topTool = Math.max(1, ...p.tools.map((x) => x.n));
  const modelName = (ref: string) => {
    const [prov, ...rest] = ref.split("/");
    const id = rest.join("/");
    const m = models?.providers.find((x) => x.id === prov)?.models.find((x) => x.id === id);
    return { prov, id, name: m?.name || id };
  };
  return (
    <>
      <div className="psec apf-sech">
        <PanelLabel icon={ContactRound}>{t("apf.title")}</PanelLabel>
        {!p.ready && <span className="pn-sech">{t("apf.counting")}</span>}
      </div>
      <div className="apf">
        {nothing ? (
          <div className="small muted apf-empty">{t("apf.empty")}</div>
        ) : (
          <>
            <div className="apf-stats">
              <div className="apf-stat">
                <b>{p.turns}</b>
                <span>{t("apf.turns")}</span>
              </div>
              <div className="apf-stat">
                <b>{p.toolCalls}</b>
                <span>{t("apf.tools")}</span>
              </div>
              <div className="apf-stat" title={t("apf.approvalsHint", { asked: p.asked, ok: p.approved, no: p.rejected })}>
                <b>
                  {p.approved}
                  <i>/</i>
                  <em className={p.rejected ? "red" : ""}>{p.rejected}</em>
                </b>
                <span>{t("apf.approvals")}</span>
              </div>
              <div className="apf-stat" title={t("apf.costHint", { tokens: kfmt(p.tokens) })}>
                <b>{p.spentUsd > 0 ? usd(p.spentUsd) : "—"}</b>
                <span>{t("apf.cost")}</span>
              </div>
            </div>
            <div className="apf-days">
              <div className="apf-strip" role="img" aria-label={t("apf.recentAria", { n: p.recent.filter((x) => x > 0).length })}>
                {p.recent.map((n, i) => (
                  <i key={i} data-l={level(n)} style={{ height: n ? 6 + level(n) * 3 : undefined }} />
                ))}
              </div>
              <span className="small muted">
                {t("apf.active", { n: p.activeDays })}
                {p.streak > 1 ? " · " + t("apf.streak", { n: p.streak }) : ""}
              </span>
            </div>
            {p.strengths.length > 0 && (
              <div className="apf-row">
                <span className="apf-k">{t("apf.goodAt")}</span>
                <span className="apf-chips">
                  {p.strengths.map((s) => (
                    <span key={s.kind} className="apf-chip">
                      {t(`apf.w.${s.kind}` as Key)}
                      <em>{Math.round(s.share * 100)}%</em>
                    </span>
                  ))}
                </span>
              </div>
            )}
          </>
        )}
        <div className="apf-row">
          <span className="apf-k">{t("apf.badges")}</span>
          <span className="apf-chips">
            {earned.length ? (
              earned.slice(0, 6).map((b) => {
                const lv = b.tier ?? 1;
                const tip = `${badgeDesc(b.id)} (${t(`ach.tierFull.${lv}` as Key)})`;
                return canOpenHall ? (
                  <button
                    key={b.id}
                    type="button"
                    className={`tierpill t-${lv}`}
                    title={tip}
                    onClick={() => openAchievements({ agent: agent.id, badgeId: normId(b.id) })}
                  >
                    {badgeCenterIcon(normId(b.id), 11)}
                    {badgeName(b.id)}
                  </button>
                ) : (
                  <span key={b.id} className={`tierpill t-${lv}`} title={tip}>
                    {badgeCenterIcon(normId(b.id), 11)}
                    {badgeName(b.id)}
                  </span>
                );
              })
            ) : (
              <span className="small muted">{t("apf.noBadges")}</span>
            )}
          </span>
        </div>
        <button className="apf-more" type="button" aria-expanded={more} onClick={() => setMore(!more)}>
          <ChevronDown size={13} className="apf-chev" />
          {more ? t("apf.less") : t("apf.more")}
        </button>
        {more && (
          <div className="apf-detail">
            {p.tools.length > 0 && (
              <>
                <div className="apf-dh">{t("apf.topTools")}</div>
                <div className="apf-bars">
                  {p.tools.slice(0, 6).map((x) => (
                    <div className="apf-bar" key={x.name}>
                      <span className="apf-bn" title={x.name}>
                        {toolLabel(x.name) || x.name}
                      </span>
                      <span className="apf-bt">
                        <i style={{ width: Math.max(4, (x.n / topTool) * 100) + "%" }} />
                      </span>
                      <span className="apf-bv">{x.n}</span>
                    </div>
                  ))}
                </div>
              </>
            )}
            {p.models.length > 0 && (
              <>
                <div className="apf-dh">{t("apf.models")}</div>
                <div className="apf-models">
                  {p.models.slice(0, 4).map((m) => {
                    const n = modelName(m.model);
                    return (
                      <div className="apf-model" key={m.model}>
                        <ProviderMark provider={n.prov} model={n.id} />
                        <span className="apf-mn" title={m.model}>
                          {n.name}
                        </span>
                        <span className="small muted">{t("apf.modelUse", { n: m.messages, tokens: kfmt(m.tokens) })}</span>
                        <span className="apf-mc">{m.spentUsd > 0 ? usd(m.spentUsd) : m.savedUsd > 0 ? t("apf.saved", { usd: usd(m.savedUsd) }) : "—"}</span>
                      </div>
                    );
                  })}
                </div>
              </>
            )}
            <div className="apf-dh">{t("apf.allBadges", { n: earned.length, total: p.badges.length })}</div>
            <div className="apf-grid">
              {p.badges.slice(0, 8).map((b) => {
                const lv = b.tier ?? (b.earned ? 1 : 0);
                const nextGoal = b.nextGoal || b.goal;
                const pct = nextGoal > 0 ? Math.min(100, (b.progress / nextGoal) * 100) : 0;
                const content = (
                  <>
                    <BadgeCrest id={normId(b.id)} tier={lv} size={28} showPips={false} />
                    <span className="apf-ct">
                      <b>{badgeName(b.id)}</b>
                      <span>{b.earned ? t(`ach.tierFull.${lv}` as Key) : `${b.progress}/${nextGoal}`}</span>
                    </span>
                    {lv < (b.maxTier ?? 5) && nextGoal > 1 && (
                      <span className="apf-prog" aria-label={`${b.progress}/${nextGoal}`}>
                        <i style={{ width: pct + "%" }} />
                      </span>
                    )}
                  </>
                );
                return canOpenHall ? (
                  <button
                    key={b.id}
                    type="button"
                    className={"apf-cell" + (b.earned ? " got" : "")}
                    onClick={() => openAchievements({ agent: agent.id, badgeId: normId(b.id) })}
                  >
                    {content}
                  </button>
                ) : (
                  <div key={b.id} className={"apf-cell" + (b.earned ? " got" : "")}>
                    {content}
                  </div>
                );
              })}
            </div>
            {canOpenHall && (
              <button type="button" className="btn ghost sm apf-allbtn" onClick={() => openAchievements({ agent: agent.id })}>
                <Trophy size={12} />
                {t("ach.openAgentHall")}
              </button>
            )}
          </div>
        )}
      </div>
    </>
  );
}
