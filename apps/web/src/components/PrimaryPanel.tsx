import { approvalKey } from "../lib/approvalIdentity";
import "../styles/primary.css";
import { takeoverReason } from "../lib/takeover";
import { TodayWork } from "./TodayWork";
import { useMissedCount } from "./useMissedCount";
import { openApproval } from "./conversation/topicCard";
import { Suspense, useCallback, useEffect, useState } from "react";
import {
  ArrowUpRight,
  Bell,
  BookHeart,
  CheckCheck,
  ChevronRight,
  CircleAlert,
  CircleDashed,
  CircleMinus,
  CircleCheck,
  Clock3,
  GitBranch,
  NotebookText,
  RefreshCw,
  Settings2,
  Sparkles,
  Target,
  ThumbsDown,
  ThumbsUp,
  X,
} from "lucide-react";
import { teamOf, type AgentView } from "../api";
import { api } from "../api/client";
import { workElsewhere } from "../lib/agentActivity";
import { imRow } from "../lib/imSessions";
import { kfmt, statusLabel as agentStatusLabel } from "../format";
import { PairingSettings } from "./settings/ImPairing";
import { t, type Key } from "../i18n";
import { stepDelivery, type StepDelivery } from "../lib/delivery";
import { executing as active, groupMatters, stages, type ReportState } from "../lib/matters";
import { lazyRetry } from "../lib/chunks";
import { errMsg } from "../lib/errors";
import { getState, openAgentWork, openDesk, openSession, openSettings, openSubRun, setDraftState, setState, toast, toastError, useStore } from "../store";
import { Dialog, DialogTitle } from "./Dialog";
import { GoalDialog, fmtUsd } from "./GoalBanner";
import { Avatar } from "./Avatar";

const RoutineDraft = lazyRetry(() => import("./conversation/autoDraftCard").then((m) => ({ default: m.AutoDraftCard })));
const SkillDraft = lazyRetry(() => import("./conversation/skillDraftCard").then((m) => ({ default: m.SkillDraftCard })));
type Proposal = { id: string; title: string; count: number; upto: number; session: string };
type Prefs = { remote?: boolean; restrictPrivateDm?: boolean; allTeams?: boolean; parallel: number; tokenLimit: number; autoBrief: boolean; hour: number; review: boolean; economy: boolean };
type Work = StepDelivery & ReportState & {
  matter?: string;
  goal?: string;
  version?: number;
  hold?: boolean;
  background?: boolean;
  remote?: boolean;
  accepted?: boolean;
  artifacts?: { file: string; bytes: number; width?: number; height?: number }[];
  step: string;
  after?: string[];
  id: string;
  agent?: string;
  session: string;
  title: string;
  rating: number;
  childSession?: string;
};
type Overview = {
  suggestion?: Proposal;
  canRemote?: boolean;
  reminders: number;
  settings: Prefs;
  usage: { calls: number; tokens: number; usd: number; unpriced: number };
  jobs: Work[];
  signals: { agent: string; kind: string; title: string; status: string; session: string }[];
  workers: {
    id: string;
    name: string;
    team: string;
    role: string;
    skills?: string[];
    allowed: boolean;
    paused: boolean;
    busy: boolean;
    score: number;
  }[];
  links: { id: string; gateway: string; at: string; scope?: string }[];
};
const path = "/api/primary";
const statusLabel = (value: string) => t(("pilot." + value) as Key);
const waiting = (status: string) => ["blocked", "failed", "interrupted"].includes(status);


export default function PrimaryPanel({ agent, initial, onClose }: { agent: AgentView; initial: "settings" | "overview"; onClose: () => void }) {
  const session = agent.session;
  const desktop = useStore((s) => s.tier === "desktop");
  const agents = useStore((s) => s.agents);
  const team = useStore((s) => s.team);
  const sessions = useStore((s) => s.sessions);
  const summaries = useStore((s) => s.summaries);
  const liveIM = Object.values(agents).flatMap((a) => {
    const m = workElsewhere(a, sessions);
    if (m?.kind !== "im" || teamOf(m) !== team) return [];
    const row = imRow(m, summaries[m.id], a);
    return [{ ...row, status: a.status }];
  });
  const approvals = useStore((s) => s.approvals);
  const connected = useStore((s) => s.connected);
  const missed = useMissedCount(desktop && connected);
  const takeovers = Object.values(agents).filter((a) => takeoverReason(a));
  const needs = approvals.length + takeovers.length + missed;
  const [data, setData] = useState<Overview>();
  const [error, setError] = useState("");
  const [dialog, setDialog] = useState<"settings" | "goal" | null>(initial === "settings" ? "settings" : null);
  const [selected, setTab] = useState<"tasks" | "jobs" | "workers" | "today">();
  const matters = groupMatters(data?.jobs ?? []);
  const tab = selected ?? (needs || liveIM.length || matters.length || !data?.signals.length ? "jobs" : "tasks");
  const [proposal, setProposal] = useState<{ kind: "routine" | "skill"; source: Proposal }>();
  const [expanded, setExpanded] = useState("");
  const [all, setAll] = useState(false);
  const [busy, setBusy] = useState(false);
  const [tick, setTick] = useState(0);
  const refresh = useCallback(() => setTick((n) => n + 1), []);
  const running = agent.status === "running" || data?.jobs.some(active) || matters.some((m) => m.pending);
  useEffect(() => {
    const cancel = new AbortController();
    const load = () => {
      api<Overview>("GET", path, undefined, cancel.signal).then(
        (v) => {
          if (!cancel.signal.aborted) {
            setData(v);
            setError("");
          }
        },
        (e) => {
          if (!cancel.signal.aborted) setError(errMsg(e));
        },
      );
    };
    load();
    let debounce = 0;
    const schedule = () => {
      clearTimeout(debounce);
      debounce = window.setTimeout(refresh, 150);
    };
    window.addEventListener("primary.changed", schedule);
    const timer = window.setInterval(
      () => {
        if (!document.hidden) load();
      },
      running || dialog === "settings" ? 3000 : 60000,
    );
    return () => {
      window.removeEventListener("primary.changed", schedule);
      clearTimeout(debounce);
      cancel.abort();
      window.clearInterval(timer);
    };
  }, [tick, running, agent.status, dialog, refresh]);
  const act = async (body: object) => {
    setBusy(true);
    try {
      const result = await api<{ code?: string }>("POST", path, body);
      refresh();
      return result;
    } catch (e) {
      toastError(e);
      return null;
    } finally {
      setBusy(false);
    }
  };
  const draft = (text: string) => {
    const prev = getState().drafts[session];
    setDraftState(session, prev ? prev + "\n" + text : text);
    openSession(session);
    onClose();
    requestAnimationFrame(() => document.querySelector<HTMLTextAreaElement>(".main textarea")?.focus());
  };
  const settings = desktop && (
    <button
      className="ib"
      type="button"
      disabled={!data}
      title={t("pilot.manage")}
      aria-label={t("pilot.manage")}
      onClick={() => setDialog("settings")}
    >
      <Settings2 size={16} />
    </button>
  );
  const workers = data?.workers.filter((w) => w.allowed) ?? [];
  const prefs = data?.settings;
  const usage = data?.usage;
  const limit = prefs?.tokenLimit ?? 0;
  const profile = () => {
    openSession(session);
    onClose();
    setState({ panelOpen: true, panelTab: "agent" });
  };
  const max = all ? Infinity : 5;
  const hint = desktop && data?.suggestion?.session === session ? data.suggestion : undefined;
  if (desktop && proposal && session === proposal.source.session) {
    const anchor = { item: String(proposal.source.upto), agent: agent.id, upto: proposal.source.upto };
    const back = () => setProposal(undefined);
    return (
      <Dialog className="pilot-overview" portal onClose={back}>
        <DialogTitle>{proposal.source.title}</DialogTitle>
        <Suspense fallback={<p>{t("common.loading")}</p>}>
          {proposal.kind === "routine"
            ? <RoutineDraft session={session} anchor={anchor} initialScope="turn" onClose={back} />
            : <SkillDraft session={session} anchor={anchor} onClose={back} />}
        </Suspense>
      </Dialog>
    );
  }
  const propose = (source: Proposal, kind: "routine" | "skill") => {
    setProposal({ kind, source });
    void act({ action: "snooze", id: source.id });
  };
  if (dialog === "goal") return <GoalDialog agentId={agent.id} sessionId={session} onClose={onClose} />;
  if (dialog === "settings" && data && desktop)
    return <Preferences data={data} team={teamOf(agent)} act={act} busy={busy} close={onClose} session={session} />;
  return (
    <Dialog className="pilot-overview" portal onClose={onClose}>
      <div className="pilot-tools">
        <DialogTitle>{t("pilot.home")}</DialogTitle>
        <button type="button" className="ib" aria-label={t("common.retry")} onClick={refresh}>
          <RefreshCw size={16} />
        </button>
        {settings}
        <button type="button" className="ib" aria-label={t("common.close")} onClick={onClose}>
          <X size={16} />
        </button>
      </div>
      {!data && !error && <p className="small">{t("common.loading")}</p>}
      {desktop && !agent.models?.length && (
        <button type="button" className="pilot-warning" onClick={profile}>
          {t("pilot.noModel")} {t("pilot.setup")} <ArrowUpRight size={16} />
        </button>
      )}
      <div className="pilot-actions">
        <button type="button" onClick={() => draft(t("pilot.draft"))}>
          <GitBranch />
          {t("pilot.plan")}
        </button>
        {desktop && (
          <>
            <button
              type="button"
              disabled={busy || agent.paused || !agent.models?.length}
              onClick={async () => {
                if (await act({ action: "brief" })) {
                  openSession(session);
                  onClose();
                  toast(t("pilot.briefQueued"));
                }
              }}
            >
              <NotebookText />
              {t("pilot.brief")}
            </button>
            <button type="button" onClick={() => setDialog("goal")}>
              <Target />
              {t("pilot.goal")}
            </button>
            <button
              type="button"
              onClick={() => {
                onClose();
                openDesk("memory", { agent: agent.id });
              }}
            >
              <BookHeart />
              {t("pilot.memory")}
              {!!data?.reminders && <span className="pilot-count">{data.reminders}</span>}
            </button>
          </>
        )}
      </div>
      {error && (
        <p role="alert" className="pilot-warning">
          {error}
        </p>
      )}
      {data && (
        <div className="pilot-board">
          <div className="pilot-tabs">
            {(["jobs", "today", "tasks", "workers"] as const).map((k) => (
              <button
                type="button"
                key={k}
                aria-pressed={tab === k}
                onClick={() => {
                  setTab(k);
                  setAll(false);
                }}
              >
                {t(("pilot." + k) as Key)}
                {k !== "today" && <span>{k === "tasks" ? data.signals.length : k === "jobs" ? matters.length + needs + liveIM.length : workers.length}</span>}
              </button>
            ))}
          </div>
          {tab === "today" && <TodayWork key={JSON.stringify([session, team])} tick={tick} team={team} onClose={onClose} />}
          {tab === "tasks" &&
            (data.signals.length ? (
              data.signals.slice(0, max).map((v, i) => (
                <button
                  type="button"
                  key={i}
                  className="pilot-line"
                  onClick={() => {
                    onClose();
                    openSession(v.session);
                    setState({ panelTab: "task", panelOpen: true });
                  }}
                >
                  {v.kind === "goal" ? <Target size={18} /> : <CheckCheck size={18} />}
                  <span>
                    <b>{v.title}</b>
                    <small>{agents[v.agent]?.name ?? v.agent}</small>
                  </span>
                  <small className={waiting(v.status) ? "warn" : ""}>{statusLabel(v.status)}</small>
                  <ChevronRight size={14} />
                </button>
              ))
            ) : (
              <div className="pilot-empty">
                <CheckCheck size={21} />
                <div>
                  <b>{t("pilot.empty")}</b>
                  <p>{t("pilot.emptyDesc")}</p>
                </div>
              </div>
            ))}
          {tab === "workers" && (
            <>
              {workers.slice(0, max).map((w) => (
                <button
                  type="button"
                  key={w.id}
                  className="pilot-line"
                  disabled={!agents[w.id]}
                  onClick={() => {
                    onClose();
                    openAgentWork(agents[w.id]);
                  }}
                >
                  {agents[w.id] && <Avatar agent={agents[w.id]} size={30} />}
                  <span>
                    <b>{w.name}</b>
                    <small>{[w.role, w.skills?.join(", "), w.team, t("pilot.score", { n: w.score })].filter(Boolean).join(" · ")}</small>
                  </span>
                  <small>{t(w.paused ? "pilot.paused" : w.busy ? "pilot.busy" : "pilot.ready")}</small>
                  <ChevronRight size={14} />
                </button>
              ))}
              <div className="pilot-line">
                <Sparkles size={18} />
                <span>
                  <b>{t("pilot.temp")}</b>
                  <small>{t("pilot.auto")}</small>
                </span>
              </div>
            </>
          )}
          {tab === "jobs" && needs > 0 && (
            <section className="pilot-stage" data-stage="decision">
              <h4>{t("list.needsYou")}</h4>
              {approvals.map((r) => (
                <button type="button" key={approvalKey(r)} className="pilot-trigger" onClick={() => {
                  onClose();
                  void openApproval(r);
                }}>
                  <Bell size={16} />
                  <span>{r.elicit?.questions?.[0]?.question || r.summary || r.tool}<small>{agents[r.agent]?.name || t("appr.workflow")}</small></span>
                  <small>{t(r.elicit ? "list.waitAnswer" : "list.waitApprove")}</small>
                  <ChevronRight size={15} />
                </button>
              ))}
              {takeovers.map((a) => (
                <button type="button" key={a.id} className="pilot-trigger" onClick={() => {
                  onClose();
                  openAgentWork(a);
                }}>
                  <Bell size={16} />
                  <span>{takeoverReason(a)}<small>{a.name}</small></span>
                  <small>{t("tb.goTakeover")}</small>
                  <ChevronRight size={15} />
                </button>
              ))}
              {missed > 0 && (
                <button type="button" className="pilot-trigger" onClick={() => { onClose(); openDesk("auto"); }}>
                  <Clock3 size={16} />
                  <span>{t("catch.title", { n: missed })}</span>
                  <small>{t("catch.open")}</small>
                  <ChevronRight size={15} />
                </button>
              )}
            </section>
          )}
          {tab === "jobs" && liveIM.length > 0 && (
            <section className="pilot-stage" data-stage="progress">
              <h4>{t("im.activeWork")}</h4>
              {liveIM.map((r) => (
                <button type="button" key={r.id} className="pilot-trigger" onClick={() => { onClose(); openSession(r.id); }}>
                  <CircleDashed size={16} />
                  <span>{r.title}<small>{r.source}</small></span>
                  <small>{agentStatusLabel(r.status)}</small>
                  <ChevronRight size={15} />
                </button>
              ))}
            </section>
          )}
          {tab === "jobs" && !needs && !liveIM.length && !matters.length && (
            <div className="pilot-empty"><GitBranch size={18} />{t("pilot.noJobs")}</div>
          )}
          {tab === "jobs" && stages.map((stage) => {
            const items = matters.filter((m, i) => m.stage === stage && (i < max || m.key === expanded));
            if (!items.length) return null;
            const Icon = { attention: CircleAlert, progress: CircleDashed, delivered: CircleCheck, cancelled: CircleMinus }[stage];
            return (
              <section className="pilot-stage" key={stage} data-stage={stage}>
                <h4>{t(("pilot." + stage) as Key)}</h4>
                {items.map((m) => (
                  <div key={m.key} className="pilot-matter">
                    <button type="button" className="pilot-trigger" aria-expanded={expanded === m.key}
                      onClick={() => setExpanded(expanded === m.key ? "" : m.key)}>
                      <Icon size={16} />
                      <span>{m.title}{stage === "attention" && expanded !== m.key && (
                        <small>{followUp(m.current)}</small>
                      )}</span>
                      {m.current.some((j) => j.remote && active(j)) && (
                        <small>{t(m.current.every((j) => j.accepted) ? "pilot.received" : "pilot.connecting")}</small>
                      )}
                      {m.pending && !m.current.some(active) && <small>{t("pilot.pendingReport")}</small>}
                      {m.current.length > 1 && <small>{m.completed}/{m.current.length}</small>}
                      <ChevronRight size={15} aria-hidden="true" />
                    </button>
                    {expanded === m.key && (
                      <div className="pilot-detail">
                        {(m.hold || (desktop && m.stoppable)) && (
                          <div className="pilot-restrictions">
                            {m.hold && <span>{t("pilot.hold")}</span>}
                            {desktop && m.stoppable && (
                              <button type="button" disabled={busy} onClick={() => void act({ action: "stop", id: m.current[0].matter })}>
                                {t("pilot.stop")}
                              </button>
                            )}
                          </div>
                        )}
                        {m.current.map((j) => (
                          <div className="pilot-line pilot-job" key={j.id}>
                            <JobSummary job={j} worker={j.agent ? (agents[j.agent]?.name ?? j.agent) : t("pilot.temp")} onClose={onClose} />
                            {j.background && !active(j) && j.status !== "cancelled" && (
                              <Report job={j} desktop={desktop} busy={busy} onClose={onClose}
                                retry={() => void act({ action: "report", id: j.id, version: j.version })} />
                            )}
                            <div className="pilot-job-actions">
                              {waiting(j.status) && (
                                <button type="button" className="warn" onClick={() => draft(t("pilot.retryDraft") + "\n" + j.title)}>
                                  <RefreshCw size={15} />{t("pilot.recover")}
                                </button>
                              )}
                              {desktop && !active(j) && j.status !== "cancelled" && [1, -1].map((rating) => (
                                <button type="button" className="ib" key={rating} disabled={busy}
                                  aria-label={t(rating === 1 ? "pilot.good" : "pilot.bad")} aria-pressed={j.rating === rating}
                                  onClick={() => void act({ action: "rate", id: j.id, rating: j.rating === rating ? 0 : rating })}>
                                  {rating === 1 ? <ThumbsUp size={15} /> : <ThumbsDown size={15} />}
                                </button>
                              ))}
                            </div>
                          </div>
                        ))}
                        {!!m.past.length && (
                          <details>
                            <summary>{t("pilot.earlier")}</summary>
                            {m.past.map((j) => <div key={j.id}>{j.title} · {statusLabel(j.status)}</div>)}
                          </details>
                        )}
                      </div>
                    )}
                  </div>
                ))}
              </section>
            );
          })}
          {tab !== "today" && (tab === "tasks" ? data.signals : tab === "workers" ? workers : matters).length > 5 && (
            <button type="button" className="linkbtn" onClick={() => setAll(!all)}>
              {t(all ? "pilot.less" : "pilot.viewAll")}
            </button>
          )}
        </div>
      )}
      {tab !== "today" && hint && (
        <section className="pilot-hint">
          <div><Sparkles size={15} /><b>{t("pilot.repeated", { n: hint.count })}</b></div>
          <p>{hint.title}</p>
          <div>
            <button type="button" disabled={busy} onClick={() => propose(hint, "routine")}>{t("pilot.makeRoutine")}</button>
            <button type="button" disabled={busy} onClick={() => propose(hint, "skill")}>{t("pilot.makeSkill")}</button>
            <button type="button" disabled={busy} onClick={() => void act({ action: "snooze", id: hint.id })}>{t("pilot.later")}</button>
            <button type="button" disabled={busy} onClick={() => void act({ action: "dismiss", id: hint.id })}>{t("pilot.never")}</button>
          </div>
        </section>
      )}
      {usage && (
        <div className="pilot-usage">
          <span>{t("pilot.usage")}</span>
          <b>
            {kfmt(usage.tokens)}
            {limit > 0 && " / " + kfmt(limit)} tokens
          </b>
          <span>{t("pilot.calls", { n: usage.calls })}</span>
          {usage.calls > usage.unpriced && (
            <span>
              {t("pilot.cost")} {fmtUsd(usage.usd)}
            </span>
          )}
          {!!usage.unpriced && <span>{t("pilot.unpriced", { n: usage.unpriced })}</span>}
          {limit > 0 && usage.tokens >= limit && <span className="warn">{t("pilot.limit")}</span>}
        </div>
      )}
    </Dialog>
  );
}

function followUp(steps: Work[]) {
  const job = steps.find((j) => waiting(j.status));
  if (!job) return t("pilot.reportFailed");
  if (!job.issue && job.reviewOutcome === "blocked") return t("pilot.reviewBlocked");
  return t(("pilot.reason." + (job.issue || job.status)) as Key);
}

function Report({ job, desktop, busy, onClose, retry }: {
  job: Work; desktop: boolean; busy: boolean; onClose: () => void; retry: () => void;
}) {
  const [result, show] = useState<{ text: string; complete: boolean }>();
  const [loading, load] = useState(false);
  const open = async () => {
    if (result) return show(undefined);
    load(true);
    try {
      show(await api<{ text: string; complete: boolean }>("POST", path, { action: "result", id: job.id, version: job.version }));
    } catch (e) {
      toastError(e);
    } finally {
      load(false);
    }
  };
  const seq = job.replySeq;
  return (
    <div className="pilot-report">
      {job.report === "failed" ? (
        <>
          <span className="warn">{t("pilot.reportFailed")}</span>
          {desktop && <button type="button" disabled={busy} onClick={retry}>{t("pilot.resend")}</button>}
        </>
      ) : seq && job.report === "delivered" ? (
        <button type="button" onClick={() => {
          onClose();
          openSession(job.session);
          setState({ jump: { session: job.session, seq } });
        }}>{t("pilot.seeReply")}</button>
      ) : <span>{t("pilot.pendingReport")}</span>}
      {desktop && job.status === "completed" && job.reviewed && (
        <button type="button" aria-expanded={!!result} disabled={loading} onClick={() => void open()}>
          {t(result ? "pilot.hideResult" : "pilot.rawResult")}
        </button>
      )}
      {result && <pre>{!result.complete && t("pilot.partial") + "\n"}{result.text}</pre>}
    </div>
  );
}

const reviewLabels = {
  passed: "pilot.reviewPassed",
  revised: "pilot.reviewRevised",
  blocked: "pilot.reviewBlocked",
  reviewed: "pilot.verified",
} as const;

function JobSummary({ job, worker, onClose }: { job: Work; worker: string; onClose: () => void }) {
  const { review, evidence, elapsed } = stepDelivery(job);
  const Status = waiting(job.status) ? CircleAlert : job.status === "completed" ? CircleCheck : Clock3;
  const child = job.childSession;
  const im = useStore((s) => s.sessions[job.session]?.kind === "im");
  return (
    <>
      <span className="pilot-job-status" data-state={waiting(job.status) ? "warning" : job.status}>
        <Status size={14} />
        {statusLabel(job.status)}
      </span>
      <div className="pilot-job-body">
        {child ? (
          <button type="button" title={t("pilot.openRun")} onClick={() => {
            onClose();
            openSession(job.session);
            openSubRun(child);
          }}>
            <b>{job.title}</b> <ArrowUpRight size={16} />
          </button>
        ) : <b>{job.title}</b>}
        {im && <button type="button" onClick={() => { onClose(); openSession(job.session); }}>{t("im.openSource")} <ArrowUpRight size={14} /></button>}
        <small>
          {[
            job.remote ? t("pilot.workerNode") : worker,
            job.step && t("pilot.step", { id: job.step }),
            job.after?.length && t("pilot.depends", { steps: job.after.join(", ") }),
          ].filter(Boolean).join(" · ")}
        </small>
        {waiting(job.status) && (job.issue || job.reviewOutcome !== "blocked") && <small className="warn">{followUp([job])}</small>}
        {job.artifacts?.map((a, i) => (
          <small key={i}>{a.file} · {a.bytes.toLocaleString()} B{a.width && a.height ? ` · ${a.width} × ${a.height}` : ""}</small>
        ))}
        {(review || job.attempts > 1 || elapsed) && (
          <div className="pilot-job-facts">
            {review && <span data-review={review}>{t(reviewLabels[review])}</span>}
            {job.attempts > 1 && <span>{t("pilot.attempts", { n: job.attempts })}</span>}
            {elapsed && <span>{t("pilot.elapsed", { time: elapsed })}</span>}
          </div>
        )}
        {evidence.length > 0 && (
          <small className="pilot-job-evidence">
            <span>{t("pilot.evidence")}</span>
            {evidence.map((item) => (
              <span key={item}>
                {item === "answer:matched" ? t("pilot.answerMatch") : item === "json:matched" ? t("pilot.jsonMatch") : t("pilot.toolEvent", { n: item })}
              </span>
            ))}
          </small>
        )}
      </div>
    </>
  );
}

function Preferences({
  data,
  team,
  act,
  busy,
  close,
  session,
}: {
  session: string;
  data: Overview;
  team: string;
  busy: boolean;
  act: (body: object) => Promise<{ code?: string } | null>;
  close: () => void;
}) {
  const [prefs, set] = useState(data.settings);
  const external = data.workers.filter((w) => w.team !== team);
  return (
    <Dialog className="pilot-dialog" portal onClose={close}>
      <div className="pilot-tools">
        <DialogTitle>{t("pilot.manage")}</DialogTitle>
        <button type="button" className="ib" aria-label={t("common.close")} onClick={close}>
          <X size={16} />
        </button>
      </div>
      <form
        onSubmit={async (e) => {
          e.preventDefault();
          if (await act({ action: "settings", settings: prefs })) close();
        }}
      >
        <div className="pilot-options">
          <div className="pilot-actions">
            <button
              type="button"
              onClick={() => {
                close();
                openSession(session);
                setState({ panelOpen: true, panelTab: "agent" });
              }}
            >
              <Settings2 />
              {t("pilot.profile")}
            </button>
            <button
              type="button"
              onClick={() => {
                close();
                openSession(session);
                setState({ panelOpen: true, panelTab: "schedule" });
              }}
            >
              <Bell />
              {t("pilot.schedule")}
            </button>
          </div>
          <h4>{t("pilot.resources")}</h4>
          <label>
            {t("pilot.parallel")}
            <select value={prefs.parallel} onChange={(e) => set({ ...prefs, parallel: +e.target.value })}>
              {[1, 2, 3, 4, 6, 8].map((n) => (
                <option key={n}>{n}</option>
              ))}
            </select>
          </label>
          <label>
            {t("pilot.tokens")}
            <input
              required
              type="number"
              min={0}
              max={1000000000}
              value={prefs.tokenLimit}
              onChange={(e) => set({ ...prefs, tokenLimit: +e.target.value })}
            />
          </label>
          <p>{t("pilot.limitHint")}</p>
          {(["economy", "review", "autoBrief"] as const).map((k) => (
            <label key={k}>
              {t(k === "economy" ? "pilot.economy" : k === "review" ? "pilot.review" : "pilot.daily")}
              <input type="checkbox" checked={prefs[k]} onChange={(e) => set({ ...prefs, [k]: e.target.checked })} />
            </label>
          ))}
          <label>
            {t("pilot.allTeams")}
            <input type="checkbox" checked={!!prefs.allTeams} onChange={(e) => set({ ...prefs, allTeams: e.target.checked })} />
          </label>
          {data.canRemote && (
            <>
              <label>
                {t("pilot.offline")}
                <input type="checkbox" checked={!!prefs.remote} onChange={(e) => set({ ...prefs, remote: e.target.checked })} />
              </label>
              <p>{t("pilot.offlineHint")}</p>
            </>
          )}
          {prefs.autoBrief && (
            <label>
              {t("pilot.hour")}
              <select value={prefs.hour} onChange={(e) => set({ ...prefs, hour: +e.target.value })}>
                {Array.from({ length: 24 }, (_, n) => (
                  <option value={n} key={n}>
                    {String(n).padStart(2, "0")}:00
                  </option>
                ))}
              </select>
            </label>
          )}
          {external.length > 0 && !prefs.allTeams && (
            <>
              <h4>{t("pilot.access")}</h4>
              <p>{t("pilot.grantHint")}</p>
              {external.map((w) => (
                <label key={w.id}>
                  {w.name} · {w.team}
                  <input
                    type="checkbox"
                    checked={w.allowed}
                    disabled={busy}
                    onChange={() => void act({ action: "grant", id: w.id, enabled: !w.allowed })}
                  />
                </label>
              ))}
            </>
          )}
          <h4>{t("pilot.pair")}</h4>
          <p>
            {t("pilot.pairHint")} {t("pilot.immediate")}
          </p>
          <label>
            {t("pilot.restrictDm")}
            <input
              type="checkbox"
              checked={!!prefs.restrictPrivateDm}
              onChange={(e) => set({ ...prefs, restrictPrivateDm: e.target.checked })}
            />
          </label>
          <PairingSettings links={data.links} manage={(id) => {
            close();
            openSettings("im", id ? "bot/" + id : "new/feishu");
          }} />
        </div>
        <footer>
          <button type="button" className="btn" onClick={close}>
            {t("common.cancel")}
          </button>
          <button type="submit" className="btn pri" disabled={busy}>
            {t("common.save")}
          </button>
        </footer>
      </form>
    </Dialog>
  );
}
