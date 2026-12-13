import { AssistantHome, AssistantPrompts } from "./AssistantHome";
import { WaitingFor } from "./WaitingFor";
import { TodoBar } from "./TodoBar";
import { FeedCtx, PinnedBar, SelectionActions } from "./MsgExtras";
import { Skeleton } from "./Skeleton";
import type { Draft } from "./agentDraft";
import { Suspense, useEffect, useMemo } from "react";
import { lazyRetry } from "../lib/chunks";

const Welcome = lazyRetry(() => import("./Welcome").then((m) => ({ default: m.Welcome })));
const GoalBanner = lazyRetry(() => import("./GoalBanner").then((m) => ({ default: m.GoalBanner })));
import { API, type AgentView, type ChannelView } from "../api";
import { t } from "../i18n";
import { project } from "../projection";
import { loadSession, toast, useStore, agentOfSession } from "../store";
import { useSlot } from "./UISlots";
import { type MsgActions, MsgCtx } from "./conversation/context";
import { findMsg } from "./conversation/util";
import { Feed } from "./conversation/Feed";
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

function ConversationView({ sessionId, agent, channel }: { sessionId: string; agent: AgentView; channel?: ChannelView }) {
  const events = useStore((s) => s.events[sessionId]);
  const err = useStore((s) => s.loadErr[sessionId]);
  const nodeSlots = useSlot("conversation.node");
  const cardTypes = useMemo(() => new Set(nodeSlots.map((c) => c.key)), [nodeSlots]);
  const proj = useMemo(() => project(events ?? [], cardTypes), [events, cardTypes]);
  const ctx = proj.context[agent.id];
  const kind = useStore((s) => s.sessions[sessionId]?.kind);
  const override = useStore((s) => s.overrides[agent.id] ?? null);
  const oneToOne = !channel && kind === "agent";
  const idle = agent.status !== "running" && agent.status !== "waiting" && !agent.paused && agent.queue.length === 0;
  const compactedUpto = proj.compactedUpto[agent.id] ?? 0;
  const lastTurn = proj.lastTurn[agent.id];
  const actions = useMemo<MsgActions | null>(
    () =>
      oneToOne
        ? {
            agent,
            idle,
            compactedUpto,
            lastTurn,
            resend: async (seq, text) => {
              try {
                await API.resend(agent.id, { session: sessionId, seq, text, model: override ?? undefined });
                return true;
              } catch (e) {
                toast(t("msg.resendFailed", { error: errMsg(e) }), "error");
                return false;
              }
            },
          }
        : null,
    [oneToOne, agent, idle, compactedUpto, lastTurn, sessionId, override],
  );
  const models = useStore((s) => s.models);
  const tier = useStore((s) => s.tier);
  const linkCards = useStore((s) => s.linkCards);
  const agentDocs = useStore((s) => s.agentDocs);
  const approvals = useStore((s) => s.approvals);
  const pendingApprovalAgents = useMemo(() => {
    const set = new Set<string>();
    for (const a of approvals) if (a.session === sessionId) set.add(a.agent);
    return set;
  }, [approvals, sessionId]);
  const feedCtx = useMemo(
    () => ({ session: sessionId, reactions: proj.reactions, pins: proj.pins, models, tier, linkCards, agentDocs, pendingApprovalAgents }),
    [sessionId, proj.reactions, proj.pins, models, tier, linkCards, agentDocs, pendingApprovalAgents],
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
  // Activity in a different conversation should not hide this thread's shortcuts.
  const opening = oneToOne && agent.kind === "assistant" && !!events && !err && !proj.items.length &&
    !proj.openTurns.size && !pendingApprovalAgents.has(agent.id) && !agent.queue.some((x) => x.session === sessionId);
  return (
    <section className={opening ? "main assistant-start" : "main"}>
      <MsgCtx.Provider value={actions}>
        <FeedCtx.Provider value={feedCtx}>
          <PinnedBar items={pinned} />
          <Suspense fallback={null}>
            <GoalBanner sessionId={sessionId} agentId={agent.id} />
          </Suspense>
          {opening ? <AssistantHome agent={agent} /> : <Feed sessionId={sessionId} agent={agent} channel={channel} items={proj.items} working={proj.openTurns} loading={!events} error={err} />}
          <SelectionActions />
          <AutoDraftResolver session={sessionId} items={proj.items} />
        </FeedCtx.Provider>
      </MsgCtx.Provider>
      <WaitingFor runs={proj.subruns} />
      <TodoBar sessionId={sessionId} />
      <Composer sessionId={sessionId} agent={agent} channel={channel} ctx={ctx} lastModel={proj.lastModel[agent.id]} stuck={proj.stuck[agent.id]} />
      {opening && <AssistantPrompts session={sessionId} />}
    </section>
  );
}

// re-exported for the modules that import them from "./Conversation"
export { shortPath } from "./conversation/util";
export { toolLabel } from "./conversation/steps";
export { SubFeed } from "./conversation/FeedRow";
export { splitStarters, Starters } from "./conversation/other";
