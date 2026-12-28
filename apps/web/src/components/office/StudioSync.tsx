import { useEffect } from "react";
import { desktop, teamOf } from "../../api";
import { getLang } from "../../i18n";
import { onTurnCompleted } from "../../lib/turnCompletions";
import { getState, isChat, openNewAgent, openSession, setDraftState, subscribe, subscribeActivity } from "../../store";
import { colorFor } from "../Avatar";
import { studioMember, type StudioScene, type StudioRequest } from "./studio";

// Keep session contents, prompts and tool arguments out of the second webview.
function snapshot(): StudioScene {
  const s = getState();
  const members = Object.values(s.agents)
    .filter(a => !isChat(a) && !a.ephemeral && teamOf(a) === s.team)
    .map(a => {
      const approval = s.approvals.find(r => r.agent === a.id);
      const tools = s.doing[a.id];
      const executing = !!tools?.calls.length && (!a.statusSession || a.statusSession === tools.session);
      const writing = !!s.streams[(a.statusSession || a.session) + "|" + a.id]?.text;
      return studioMember(a, a.color || colorFor(a.id), approval, executing, writing);
    });
  return { team: s.team, lang: getLang(), connected: s.connected, members };
}

function handle({ action, session, text }: StudioRequest) {
  if (action === "create") return openNewAgent();
  if (!session) return;
  // Validate again after the user switches teams or a pending approval closes.
  const members = snapshot().members;
  if (action === "draft" && text?.trim() && members.some(m => m.agent?.session === session)) {
    const prev = getState().drafts[session];
    setDraftState(session, prev ? prev + "\n\n" + text : text);
    openSession(session);
  } else if (action === "open" && members.some(m => m.session === session)) {
    openSession(session);
  }
}

export default function StudioSync() {
  useEffect(() => {
    const bridge = desktop();
    if (!bridge?.studioScene || !bridge.onStudioRequest) return;
    const publish = bridge.studioScene;
    let released = false;
    let initialized = false;
    let stop: (() => void) | undefined;
    function start() {
      stop?.();
      let prior = "";
      let timer = 0;
      const sync = (completed?: string) => {
        const scene = snapshot();
        const key = JSON.stringify(scene);
        if (completed && !scene.members.some(m => m.id === completed)) return;
        if (completed || key !== prior) void publish({ ...scene, completed: completed ? { id: completed } : undefined });
        prior = key;
      };
      // Token and tool updates have separate subscriptions. Coalesce their
      // bursts, and leave no sampling interval running in an idle workbench.
      const schedule = () => {
        if (!timer) timer = window.setTimeout(() => { timer = 0; sync(); }, 100);
      };
      const off = subscribe(schedule);
      const activity = subscribeActivity(schedule);
      const turns = onTurnCompleted(sync);
      stop = () => { off(); activity(); turns(); clearTimeout(timer); };
      sync();
    }
    const off = bridge.onStudioRequest(r => {
      initialized = true;
      if (r.action === "ready") start();
      else if (r.action === "closed") { stop?.(); stop = undefined; }
      else handle(r);
    });
    void bridge.studioActive?.().then(active => { if (!released && !initialized && active) start(); });
    return () => { released = true; off(); stop?.(); };
  }, []);
  return null;
}
