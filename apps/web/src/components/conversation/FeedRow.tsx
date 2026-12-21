import { memo, Suspense, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { reviewState } from "../../lib/delivery";
import { lazyRetry } from "../../lib/chunks";
import { ChevronRight, Terminal, AlarmClock, Users, Minimize2, Monitor, Shield, ArrowRightLeft, Link2, UserRound, Pause, Archive, Play, HeartPulse, Target, CheckCircle2, AlertTriangle, Flag } from "lucide-react";
import { parseRef, type AgentView } from "../../api";
import { t, type Key } from "../../i18n";
import { project, type FeedItem, type Step } from "../../projection";
import { getState, loadSession, openConnect, openSubRun, useStore } from "../../store";
import { dayLabel, hhmm, kfmt, modeLabel, modelLabel, shortModelEffort, until, NO_MODEL, MODEL_UNAVAILABLE } from "../../format";
import { Avatar } from "../Avatar";
import { Markdown } from "../Markdown";
import { FeedCtx } from "../MsgExtras";
import { PluginCard, useSlot } from "../UISlots";
import { speaker } from "./util";
import { groupFeed } from "./feedUtil";
import { UserMsg, AgentMsg, TurnMsg } from "./messages";
import { Steps } from "./timeline";
import { ApprovalCard } from "./approval";
import { RetryButton } from "./other";
import { VerificationRow } from "./VerificationRow";
import { turnErrorKey } from "../../lib/turnError";

const ArenaCard = lazyRetry(() => import("./Arena").then((m) => ({ default: m.ArenaCard })));
const MediaCard = lazyRetry(() => import("../Media").then((m) => ({ default: m.MediaCard })));

function PluginFeedCard({ type, data }: { type: string; data: unknown }) {
  const c = useSlot("conversation.node").find((x) => x.key === type);
  return c ? <PluginCard c={c} data={data} /> : null;
}

/** Extracts only the agent(s) a FeedRow actually references so unrelated agent
 *  updates never bust memo(FeedRow). */
export function rowAgents(it: FeedItem, agents: Record<string, AgentView>): [AgentView | undefined, AgentView | undefined] {
  switch (it.k) {
    case "agent":
    case "turn":
    case "steps":
    case "switch":
    case "mode":
      return [agents[it.agent], undefined];
    case "approval":
      return [agents[it.req.agent], undefined];
    case "handover":
      return [agents[it.from], agents[it.to]];
    case "owner":
      return [agents[it.owner], it.by ? agents[it.by] : undefined];
    case "sys":
      return [it.key === "chat.modelChosen" && it.vars ? agents[it.vars.agent] : undefined, undefined];
    case "bg":
      return [it.who ? Object.values(agents).find((a) => a.id === it.who || a.name === it.who) : undefined, undefined];
    case "goal":
      return [it.agent ? agents[it.agent] : undefined, undefined];
    default:
      return [undefined, undefined];
  }
}

// memo: a streamed reply re-renders the feed on every chunk; the rows it
// does not touch (the open turn reads its stream itself) stay as they are
export const FeedRow = memo(function FeedRow({ it, agent, agent2, showModel }: { it: FeedItem; agent?: AgentView; agent2?: AgentView; showModel?: boolean }) {
  const feedCtx = useContext(FeedCtx);
  const models = feedCtx ? feedCtx.models : getState().models;
  switch (it.k) {
    case "time":
      return <div className="tmark">{dayLabel(it.time)}</div>;
    case "user":
      return <UserMsg it={it} />;
    case "agent":
      return <AgentMsg it={it} agent={agent} showModel={!!showModel} />;
    case "turn":
      return <TurnMsg it={it} agent={agent} showModel={!!showModel} />;
    case "steps":
      return <WorkingTurn agent={agent} id={it.agent} steps={it.steps} />;
    case "bg":
      return <BgCard it={it} agent={agent} />;
    case "approval":
      return <div data-seq={it.id}><ApprovalCard it={it} agent={agent} /></div>;
    case "switch": {
      const reason = t((`chat.reason.${it.reason}` as Key) in REASONS ? (`chat.reason.${it.reason}` as Key) : "chat.reason.other");
      return (
        <div className="sys" title={it.detail}>
          <span className="dot err" />
          <span>
            {t("chat.modelSwitched", {
              agent: agent?.name ?? it.agent,
              from: it.from ? modelLabel(models, it.from) : "?",
              to: it.to ? modelLabel(models, it.to) : "?",
              reason,
            })}
          </span>
        </div>
      );
    }
    case "mode":
      return (
        <div className="sys">
          {it.to === "host" ? <Monitor size={14} /> : <Shield size={14} />}
          <span>
            {t("chat.modeChanged", { agent: agent?.name ?? it.agent, mode: modeLabel(it.to) })}
            {it.until ? t("chat.modeUntil", { time: until(it.until) }) : ""}
          </span>
        </div>
      );
    case "compact":
      return <Compact it={it} />;
    case "goal":
      return <GoalRow it={it} />;
    case "handover":
      return <Handover it={it} from={agent} to={agent2} />;
    case "owner": {
      const o = agent?.name ?? it.owner;
      const by = !it.by || it.by === "desktop" || it.by === "mobile" ? t("common.you") : agent2?.name ?? it.by;
      return (
        <div className="sys">
          <UserRound size={14} />
          <span>{it.reason === "reassigned" ? t("ch.reassigned", { by, name: o }) : t("ch.assigned", { by, name: o })}</span>
        </div>
      );
    }
    case "chstate":
      return (
        <div className="sys muted">
          {it.state === "archived" ? <Archive size={14} /> : it.state === "paused" ? <Pause size={14} /> : <Play size={14} />}
          <span>{t(it.state === "archived" ? "ch.stArchived" : it.state === "paused" ? "ch.stPaused" : "ch.stActive")}</span>
        </div>
      );
    case "plugin":
      return <PluginFeedCard type={it.type} data={it.data} />;
    case "media":
      return (
        <Suspense fallback={null}>
          <MediaCard it={it} />
        </Suspense>
      );
    case "arena":
      return (
        <Suspense fallback={null}>
          <ArenaCard it={it} />
        </Suspense>
      );
    case "sys":
      if (it.verification) return <VerificationRow item={it} verification={it.verification} />;
      return (
        <div className={"sys " + (it.tone === "error" ? "err" : it.tone)}>
          {it.tone === "error" && <span className="dot err" />}
          {it.tone === "error" && MODEL_UNAVAILABLE.test(it.text) ? (
            <span title={it.text}>{t("chat.modelUnavailableErr")}</span>
          ) : it.tone === "error" && NO_MODEL.test(it.text) ? (
            <>
              <span>{t("chat.noModelErr")}</span>
              <button className="linkbtn" type="button" onClick={openConnect}>
                {t("conn.connect")}
              </button>
            </>
          ) : it.key === "chat.modelChosen" && it.vars ? (
            <span>{t("chat.modelChosen", { agent: agent?.name ?? it.vars.agent, to: (() => { const r = parseRef(it.vars.to ?? ""); return r ? shortModelEffort(models, r).name : it.vars.to ?? ""; })() })}</span>
          ) : it.key === "chat.turnFailed" && turnErrorKey(it.text) ? (
            <>
              <span>{t("chat.turnFailed", { error: t(turnErrorKey(it.text)!) })}</span>
              <details className="errdetail">
                <summary>{t("turnErr.detail")}</summary>
                <code>{it.text}</code>
              </details>
            </>
          ) : (
            <span>{it.key ? t(it.key as Key, it.vars) : it.text}</span>
          )}
          {it.tone === "error" && <RetryButton id={it.id} />}
        </div>
      );
  }
});

const REASONS: Record<string, true> = {
  "chat.reason.quota_exhausted": true,
  "chat.reason.rate_limited": true,
  "chat.reason.unavailable": true,
  "chat.reason.model_unavailable": true,
  "chat.reason.model_not_found": true,
};
/** A sub-agent's session, read-only (the right panel shows it). The
 *  sub-agent itself is usually gone once its task is done: it is named
 *  after its parent. */
export function SubFeed({ sessionId, child, parent }: { sessionId: string; child: string; parent?: AgentView }) {
  const events = useStore((s) => s.events[sessionId]);
  const err = useStore((s) => s.loadErr[sessionId]);
  const live = useStore((s) => s.agents);
  useEffect(() => {
    void loadSession(sessionId);
  }, [sessionId]);
  const agents = useMemo(() => {
    if (live[child]) return live;
    const stand = { ...(parent ?? {}), id: child, name: t("sub.name", { parent: parent?.name ?? "" }) } as AgentView;
    return { ...live, [child]: stand };
  }, [live, child, parent]);
  // the task arrives as a message from the parent: name it, not its id
  const items = useMemo(
    () => project(events ?? []).items.map((it) => (it.k === "user" && parent && it.from === parent.id ? { ...it, from: parent.name } : it)),
    [events, parent],
  );
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el && el.scrollHeight - el.scrollTop - el.clientHeight < 120) el.scrollTop = el.scrollHeight;
  });
  if (err) return <p className="small errt">{err}</p>;
  if (!events) return <p className="small muted">{t("sub.loading")}</p>;
  return (
    <div className="subfeed" ref={ref}>
      {groupFeed(items).map((g) =>
        g.items.map((x) => {
          const [a, a2] = rowAgents(x.it, agents);
          return <FeedRow key={x.it.id} it={x.it} agent={a} agent2={a2} />;
        }),
      )}
    </div>
  );
}

/** Steps an agent is taking with no message yet: under its own header. */
function WorkingTurn({ agent, id, steps }: { agent?: AgentView; id: string; steps: Step[] }) {
  return (
    <div className="m-agent">
      <Avatar agent={agent} size={28} />
      <div style={{ minWidth: 0 }}>
        <div className="mh">
          <b>{agent ? speaker(agent) : id}</b>
          {steps[0]?.time && <span className="t">{hhmm(steps[0].time)}</span>}
        </div>
        <Steps steps={steps} agent={agent?.id ?? id} />
      </div>
    </div>
  );
}

/** A result that came back on its own: one line, opened on demand. */
function BgCard({ it, agent }: { it: Extract<FeedItem, { k: "bg" }>; agent?: AgentView }) {
  const [open, setOpen] = useState(false);
  const who = it.who ? (agent?.name ?? it.who) : "";
  const label = it.revision
    ? it.ok ? t("sub.revision.ready", { state: t(`sub.review.${reviewState(it.revision)}`) }) : t("sub.revision.failed")
    : it.kind === "delegation"
      ? t(it.ok ? "bg.delegationDone" : "bg.delegationFailed", { who: who || t("bg.subAgent") })
      : it.kind === "followup"
        ? t("bg.followup")
        : it.kind === "heartbeat"
          ? t("bg.heartbeat")
          : t(it.ok ? "bg.jobDone" : "bg.jobFailed");
  const what = it.kind === "delegation" ? it.task || "" : it.title;
  const Icon = it.kind === "delegation" ? Users : it.kind === "followup" ? AlarmClock : it.kind === "heartbeat" ? HeartPulse : Terminal;
  const canOpen = !!it.body;
  const direct = it.revision && it.sub;
  return (
    <div className={"bgcard" + (it.ok ? "" : " bad") + (open ? " open" : "")}>
      <button className="bghead" type="button" aria-expanded={canOpen ? open : undefined} disabled={!canOpen && !direct} onClick={() => direct ? openSubRun(direct) : setOpen(!open)}>
        <span className="bgic">
          <Icon size={13} />
        </span>
        <span className="bglabel">{label}</span>
        {what && <span className="bgwhat">{what}</span>}
        <span className="t">{hhmm(it.time)}</span>
        {(canOpen || direct) && <ChevronRight size={14} className="ch" />}
      </button>
      {it.sub && !direct && (
        <button className="bgsub linkbtn" type="button" onClick={() => openSubRun(it.sub!)}>
          {t("sub.viewRun")}
        </button>
      )}
      {open && canOpen && (
        <div className="bgbody mt">
          <Markdown text={it.body} />
        </div>
      )}
    </div>
  );
}

function Handover({ it, from, to }: { it: Extract<FeedItem, { k: "handover" }>; from?: AgentView; to?: AgentView }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="handover">
      <div className="sys">
        <ArrowRightLeft size={14} />
        <Avatar agent={from} size={18} />
        <span>
          {t("ch.handover", { from: from?.name ?? it.from, to: to?.name ?? it.to })}
        </span>
        <Avatar agent={to} size={18} />
        {(it.note || it.files.length > 0) && (
          <button className="linkbtn" type="button" onClick={() => setOpen(!open)}>
            {open ? t("ch.hideNote") : t("ch.showNote")}
          </button>
        )}
      </div>
      {open && (
        <div className="brief mt">
          {it.note && <Markdown text={it.note} />}
          {it.files.length > 0 && (
            <div className="hfiles">
              {it.files.map((f) => (
                <span key={f} className="fchip mono">
                  <Link2 size={12} />
                  {f}
                </span>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

function Compact({ it }: { it: Extract<FeedItem, { k: "compact" }> }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <div className="sys">
        <Minimize2 size={14} />
        <span>{t("chat.compacted", { before: kfmt(it.before), after: kfmt(it.after) })}</span>
        {it.summary && (
          <button className="linkbtn" type="button" onClick={() => setOpen(!open)}>
            {t("chat.compactSummary")}
          </button>
        )}
      </div>
      {open && (
        <div className="brief mt">
          <Markdown text={it.summary} />
        </div>
      )}
    </>
  );
}

function GoalRow({ it }: { it: Extract<FeedItem, { k: "goal" }> }) {
  if (it.event === "set") {
    return (
      <div className="sys">
        <Target size={14} />
        <span>
          {t("goal.ev.set", { objective: it.objective || "" })}
          {it.maxRounds ? ` · ${t("goal.ev.maxRounds", { n: it.maxRounds })}` : ""}
          {it.criteriaCount ? ` · ${t("goal.ev.criteriaN", { n: it.criteriaCount })}` : ""}
        </span>
      </div>
    );
  }
  if (it.event === "checkpoint") {
    const meta: string[] = [];
    if (it.completedCount) meta.push(t("goal.ev.criteriaDone", { n: it.completedCount }));
    if (it.tokens) meta.push(kfmt(it.tokens) + " tok");
    if (it.usd) meta.push(it.usd < 0.1 ? `$${it.usd.toFixed(4)}` : `$${it.usd.toFixed(2)}`);
    return (
      <div className="sys">
        <Flag size={14} />
        <span>
          {t("goal.ev.checkpoint", { round: it.round ?? 0, summary: it.summary || "" })}
          {meta.length ? ` (${meta.join(" · ")})` : ""}
        </span>
        {it.verified && <span className="pill ok">{t("goal.verified")}</span>}
      </div>
    );
  }
  if (it.event === "cleared") {
    return (
      <div className="sys muted">
        <Target size={14} />
        <span>{t("goal.ev.cleared")}</span>
      </div>
    );
  }
  // status
  if (it.status === "complete") {
    return (
      <div className="sys">
        <CheckCircle2 size={14} />
        <span>
          {t("goal.ev.complete")}
          {it.summary ? `: ${it.summary}` : ""}
        </span>
        {it.verified && <span className="pill ok">{t("goal.verified")}</span>}
      </div>
    );
  }
  if (it.status === "blocked") {
    const detail = [it.code, it.reason].filter(Boolean).join(" — ");
    return (
      <div className="sys err">
        <AlertTriangle size={14} />
        <span>
          {t("goal.ev.blocked")}
          {detail ? `: ${detail}` : ""}
        </span>
      </div>
    );
  }
  if (it.status === "paused") {
    return (
      <div className="sys muted">
        <Pause size={14} />
        <span>{t("goal.ev.paused")}</span>
      </div>
    );
  }
  if (it.authorized) {
    return (
      <div className="sys">
        <Play size={14} />
        <span>{t("goal.ev.authorized")}</span>
      </div>
    );
  }
  return (
    <div className="sys muted">
      <Target size={14} />
      <span>{t("goal.ev.status", { status: it.status || "" })}</span>
    </div>
  );
}
