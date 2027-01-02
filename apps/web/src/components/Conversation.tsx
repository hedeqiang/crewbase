import { AgentWorkLink } from "./AgentSessions";
import { WaitingFor } from "./WaitingFor";
import { TodoBar } from "./TodoBar";
import { FeedCtx, PinnedBar, SelectionActions } from "./MsgExtras";
import { Skeleton } from "./Skeleton";
import type { Draft } from "./agentDraft";
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Info } from "lucide-react";
import { lazyRetry } from "../lib/chunks";
import { ownSend } from "../lib/ownSend";
import { meetingLayout } from "../lib/primaryAgent";
import { mayContainSecret } from "../lib/secretFastCheck";
import type { SecretGuardItem } from "../lib/secretGuard";

const Welcome = lazyRetry(() => import("./Welcome").then((m) => ({ default: m.Welcome })));
const GoalBanner = lazyRetry(() => import("./GoalBanner").then((m) => ({ default: m.GoalBanner })));
const SecretGuardDialog = lazyRetry(() => import("./conversation/SecretGuardDialog"));
import { API, type AgentView, type ChannelView } from "../api";
import { t } from "../i18n";
import { project } from "../projection";
import { loadSession, openSession, setOpenTopic, toast, useStore, agentOfSession } from "../store";
import { splitTopics } from "../lib/topics";
import { TopicCtx } from "./conversation/topicCard";
const TopicPane = lazyRetry(() => import("./conversation/TopicPane").then((m) => ({ default: m.TopicPane })));
import { usePersonalSummary } from "./usePersonalSummary";
import { useSlot } from "./UISlots";
import { type MsgActions, MsgCtx } from "./conversation/context";
import { findMsg } from "./conversation/util";
import { Feed } from "./conversation/Feed";
import { ConversationDropZone } from "./Attachments";
import { Composer } from "./conversation/Composer";
import { AutoDraftResolver } from "./conversation/autoDraft";
import { errMsg } from "../lib/errors";

export function Conversation({ onTemplate }: { onTemplate?: (d: Partial<Draft>) => void } = {}) {
  const current = useStore((s) => s.current);
  const sessions = useStore((s) => s.sessions);
  const agents = useStore((s) => s.agents);
  const loaded = useStore((s) => s.agentsLoaded);
  const sessionsLoaded = useStore((s) => s.sessionsLoaded);
  const routed = useStore((s) => s.routed);
  const channels = useStore((s) => s.channels);
  useEffect(() => {
    if (current) void loadSession(current);
  }, [current]);
  const agent = useMemo(() => agentOfSession(current, { sessions, agents, channels }), [current, sessions, agents, channels]);
  const channel = current ? channels[current] : undefined;

  // until the list has arrived nothing is empty: the shape of a
  // conversation, never the first-run page
  if (!loaded || !sessionsLoaded || (!routed && !agent))
    return (
      <section className="main">
        <div className="feed">
          <Skeleton kind="chat" />
        </div>
      </section>
    );
  if (current && sessions[current]?.kind === "im") return <IMHistory key={current} sessionId={current} agent={agent} />;
  if (!current || !agent)
    return (
      <section className="main">
        <Suspense fallback={<div className="feed"><Skeleton kind="chat" /></div>}>
          <Welcome onTemplate={onTemplate ?? (() => {})} />
        </Suspense>
      </section>
    );
  return <ConversationView key={current} sessionId={current} agent={agent} channel={channel} />;
}

/** IM delivery belongs to the gateway. Reuse the live transcript and its
 * search/read position, without desktop reply actions or file drops. */
function IMHistory({ sessionId, agent }: { sessionId: string; agent?: AgentView }) {
  const events = useStore((s) => s.events[sessionId]);
  const err = useStore((s) => s.loadErr[sessionId]);
  const slots = useSlot("conversation.node");
  const proj = useMemo(() => project(events ?? [], new Set(slots.map((c) => c.key))), [events, slots]);
  return (
    <section className="main">
      <Feed sessionId={sessionId} agent={agent} items={proj.items} working={proj.openTurns} loading={!events} error={err} />
      <WaitingFor runs={proj.subruns} />
      <div className="im-history-note">
        <span><Info size={14} aria-hidden />{t("im.historyNote")}</span>
        {agent && <button className="linkbtn" type="button" onClick={() => openSession(agent.session)}>{t("im.backToAgent", { name: agent.name })}</button>}
      </div>
    </section>
  );
}

function ConversationView({ sessionId, agent, channel }: { sessionId: string; agent: AgentView; channel?: ChannelView }) {
  const events = useStore((s) => s.events[sessionId]);
  const err = useStore((s) => s.loadErr[sessionId]);
  const nodeSlots = useSlot("conversation.node");
  const cardTypes = useMemo(() => new Set(nodeSlots.map((c) => c.key)), [nodeSlots]);
  const proj = useMemo(() => project(events ?? [], cardTypes), [events, cardTypes]);
  // a channel's topics (话题): the main feed leaves out what is in them
  const isChannel = !!channel;
  const split = useMemo(() => (isChannel && events ? splitTopics(events) : null), [isChannel, events]);
  const mainEvents = split?.main;
  const main = useMemo(() => (mainEvents && mainEvents !== events ? project(mainEvents, cardTypes) : proj), [mainEvents, events, cardTypes, proj]);
  const openTopic = useStore((s) => (isChannel ? s.openTopic[sessionId] : undefined));
  const topicScope = useMemo(() => (isChannel ? { session: sessionId } : null), [isChannel, sessionId]);
  const busy = split?.busy;
  // the main feed shows the live output of agents working outside topics
  const mainShows = useCallback((id: string) => !busy?.has(id), [busy]);
  // a search hit inside a topic opens it (its thread scrolls to the message)
  const jump = useStore((s) => (s.jump?.session === sessionId ? s.jump : null));
  const jumpRoot = jump ? jump.pane ?? split?.threadOf.get(jump.seq) : undefined;
  useEffect(() => {
    if (jump && split) setOpenTopic(sessionId, jumpRoot ?? null);
  }, [jump, jumpRoot, split, sessionId]);
  const ctx = proj.context[agent.id];
  const kind = useStore((s) => s.sessions[sessionId]?.kind);
  const override = useStore((s) => s.overrides[agent.id] ?? null);
  const oneToOne = !channel && kind === "agent";
  const idle = agent.status !== "running" && agent.status !== "waiting" && !agent.paused && agent.queue.length === 0;
  const compactedUpto = proj.compactedUpto[agent.id] ?? 0;
  const lastTurn = proj.lastTurn[agent.id];
  const models = useStore((s) => s.models);
  const tier = useStore((s) => s.tier);
  const linkCards = useStore((s) => s.linkCards);
  const agentDocs = useStore((s) => s.agentDocs);
  const approvals = useStore((s) => s.approvals);

  type ResendGuardState = {
    reqId: number;
    seq: number;
    sourceText: string;
    partialText?: string;
    items: SecretGuardItem[];
    existingNames: Set<string>;
    canStore: boolean;
    unavailableReason?: string;
    busy: boolean;
    error?: string;
    onDraftChange?: (next: string) => void;
    resolve: (ok: boolean) => void;
  };
  const [resendGuard, setResendGuard] = useState<ResendGuardState | null>(null);
  const resendGuardRef = useRef<ResendGuardState | null>(null);
  resendGuardRef.current = resendGuard;
  const mountedRef = useRef(true);
  const resendReqRef = useRef(0);
  useEffect(() => {
    mountedRef.current = true;
    resendReqRef.current += 1;
    return () => {
      mountedRef.current = false;
      resendGuardRef.current?.resolve(false);
      resendGuardRef.current = null;
    };
  }, []);

  const doResend = useCallback(
    async (seq: number, text?: string): Promise<boolean> => {
      try {
        ownSend(sessionId);
        await API.resend(agent.id, { session: sessionId, seq, text, model: override ?? undefined });
        return true;
      } catch (e) {
        if (mountedRef.current) toast(t("msg.resendFailed", { error: errMsg(e) }), "error");
        return false;
      }
    },
    [agent.id, sessionId, override],
  );

  const actions = useMemo<MsgActions | null>(
    () =>
      oneToOne
        ? {
            agent,
            idle,
            compactedUpto,
            lastTurn,
            resend: async (seq, text, onDraftChange) => {
              const reqId = ++resendReqRef.current;
              const isStale = () => !mountedRef.current || resendReqRef.current !== reqId;
              if (text && mayContainSecret(text)) {
                try {
                  const { detectSecrets } = await import("../lib/secretDetect");
                  if (isStale()) return false;
                  if (detectSecrets(text).length > 0) {
                    let canStore = tier === "desktop";
                    let existingIds: string[] = [];
                    let unavailableReason: string | undefined;
                    if (canStore) {
                      try {
                        const r = await API.vault();
                        existingIds = (r.items ?? []).map((it) => it.id);
                      } catch (e) {
                        canStore = false;
                        unavailableReason = errMsg(e);
                      }
                      if (isStale()) return false;
                    }
                    const { prepareSecretGuardItems } = await import("../lib/secretGuard");
                    if (isStale()) return false;
                    const { items, existingNames } = prepareSecretGuardItems(text, existingIds, canStore);
                    if (items.length > 0) {
                      return await new Promise<boolean>((resolve) => {
                        if (isStale()) {
                          resolve(false);
                          return;
                        }
                        setResendGuard((prev) => {
                          prev?.resolve(false);
                          return {
                            reqId,
                            seq,
                            sourceText: text,
                            items,
                            existingNames,
                            canStore,
                            unavailableReason,
                            busy: false,
                            onDraftChange,
                            resolve,
                          };
                        });
                      });
                    }
                  }
                } catch (e) {
                  if (!isStale()) toast(t("msg.resendFailed", { error: errMsg(e) }), "error");
                  return false;
                }
              }
              if (isStale()) return false;
              return doResend(seq, text);
            },
          }
        : null,
    [oneToOne, agent, idle, compactedUpto, lastTurn, tier, doResend],
  );

  const storeResendSecrets = async () => {
    const guard = resendGuardRef.current;
    if (!guard || guard.busy || !mountedRef.current || resendReqRef.current !== guard.reqId) return;
    const isStale = () => !mountedRef.current || resendReqRef.current !== guard.reqId;
    setResendGuard((g) => (g && g.reqId === guard.reqId ? { ...g, busy: true, error: undefined } : g));
    try {
      const { storeAndReplaceSecrets } = await import("../lib/secretGuard");
      if (isStale()) return;
      const res = await storeAndReplaceSecrets(
        guard.sourceText,
        guard.items,
        { addSecret: API.addSecret, replaceSecret: API.replaceSecret },
        { overwriteAllowed: guard.existingNames, formatError: errMsg },
      );
      if (isStale()) return;
      if (!res.ok) {
        const message = t("sec.guardStoreFailed", { error: res.error ?? "" });
        toast(message, "error");
        setResendGuard((g) =>
          g && g.reqId === guard.reqId ? { ...g, busy: false, items: res.items, partialText: res.text, error: message } : g,
        );
        return;
      }
      const totalStored = res.items.filter((it) => it.checked && it.saved).length;
      setResendGuard(null);
      toast(t("sec.guardSavedToast", { n: totalStored }));
      const ok = await doResend(guard.seq, res.text);
      if (isStale()) {
        guard.resolve(false);
        return;
      }
      if (!ok) guard.onDraftChange?.(res.text);
      guard.resolve(ok);
    } catch (e) {
      if (isStale()) return;
      const message = t("sec.guardStoreFailed", { error: errMsg(e) });
      toast(message, "error");
      setResendGuard((g) => (g && g.reqId === guard.reqId ? { ...g, busy: false, error: message } : g));
    }
  };
  const pendingApprovalAgents = useMemo(() => {
    const set = new Set<string>();
    for (const a of approvals) if (a.session === sessionId) set.add(a.agent);
    return set;
  }, [approvals, sessionId]);
  const receipts = usePersonalSummary(oneToOne && agent.kind !== "chat" ? agent.id : undefined, sessionId)?.turns;
  const meeting = useMemo(() => oneToOne ? meetingLayout(agent, sessionId, main.items) : undefined, [oneToOne, agent, sessionId, main.items]);
  const meetingReplies = meeting?.replies;
  const feedCtx = useMemo(
    () => ({ session: sessionId, reactions: proj.reactions, pins: proj.pins, models, tier, linkCards, agentDocs, pendingApprovalAgents, receipts, meetingReplies }),
    [sessionId, proj.reactions, proj.pins, models, tier, linkCards, agentDocs, pendingApprovalAgents, receipts, meetingReplies],
  );
  // the pinned messages, as they read
  const pinned = useMemo(() => {
    const out: { seq: number; who: string; text: string }[] = [];
    for (const n of proj.pins) {
      const it = findMsg(proj.items, n);
      if (it) out.push(it);
    }
    return out;
  }, [proj.pins, proj.items]);
  const topicOpen = !!channel && !!split && !!events && openTopic !== undefined;
  const body = (
    <>
      <MsgCtx.Provider value={actions}>
        <FeedCtx.Provider value={feedCtx}>
          <TopicCtx.Provider value={topicScope}>
            {!channel && <AgentWorkLink agent={agent} />}
            <PinnedBar items={pinned} />
            <Suspense fallback={null}>
              <GoalBanner sessionId={sessionId} agentId={agent.id} />
            </Suspense>
            <Feed sessionId={sessionId} agent={agent} channel={channel} items={main.items} working={main.openTurns} loading={!events} error={err} shows={split ? mainShows : undefined} elsewhere={split?.threadOf} />
            <SelectionActions />
            <AutoDraftResolver session={sessionId} items={main.items} />
          </TopicCtx.Provider>
        </FeedCtx.Provider>
      </MsgCtx.Provider>
      <WaitingFor runs={main.subruns} />
      <TodoBar sessionId={sessionId} />
      <Composer sessionId={sessionId} agent={agent} channel={channel} meeting={meeting?.composer} ctx={ctx} lastModel={proj.lastModel[agent.id]} stuck={proj.stuck[agent.id]} />
      {resendGuard && (
        <Suspense fallback={null}>
          <SecretGuardDialog
            items={resendGuard.items}
            existingNames={resendGuard.existingNames}
            canStore={resendGuard.canStore}
            unavailableReason={resendGuard.unavailableReason}
            mode="send"
            busy={resendGuard.busy}
            error={resendGuard.error}
            onChangeItems={(updater) => setResendGuard((g) => (g ? { ...g, items: updater(g.items), error: undefined } : null))}
            onStore={() => void storeResendSecrets()}
            onSendRaw={() => {
              const guard = resendGuardRef.current;
              if (!guard || guard.busy || !mountedRef.current || resendReqRef.current !== guard.reqId) return;
              const toSend = guard.partialText ?? guard.sourceText;
              setResendGuard(null);
              void doResend(guard.seq, toSend).then((ok) => {
                if (!mountedRef.current || resendReqRef.current !== guard.reqId) {
                  guard.resolve(false);
                  return;
                }
                if (!ok && guard.partialText) guard.onDraftChange?.(guard.partialText);
                guard.resolve(ok);
              });
            }}
            onCancel={() => {
              const guard = resendGuardRef.current;
              if (!guard || guard.busy) return;
              resendReqRef.current++;
              if (guard.partialText) guard.onDraftChange?.(guard.partialText);
              setResendGuard(null);
              guard.resolve(false);
            }}
          />
        </Suspense>
      )}
    </>
  );
  // a channel's feed and composer in a column, its open topic beside them
  return (
    <ConversationDropZone session={sessionId} agent={agent.id} channel={!!channel} className={channel ? "chmain" + (topicOpen ? " topic-open" : "") : undefined}>
      {channel ? <div className="convcol">{body}</div> : body}
      {topicOpen && (
        <Suspense fallback={null}>
          <TopicPane
            key={openTopic}
            sessionId={sessionId}
            agent={agent}
            channel={channel}
            root={openTopic}
            split={split}
            events={events}
            cardTypes={cardTypes}
            feedCtx={feedCtx}
            ctx={ctx}
            lastModel={proj.lastModel[agent.id]}
            stuck={proj.stuck[agent.id]}
          />
        </Suspense>
      )}
    </ConversationDropZone>
  );
}

// re-exported for the modules that import them from "./Conversation"
export { shortPath } from "./conversation/util";
export { toolLabel } from "./conversation/steps";
export { SubFeed } from "./conversation/FeedRow";
export { splitStarters, Starters } from "./conversation/other";
