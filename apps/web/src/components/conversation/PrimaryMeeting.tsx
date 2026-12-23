import { useEffect, useState } from "react";
import { KeyRound, RefreshCw } from "lucide-react";
import type { AgentView } from "../../api";
import { api } from "../../api/client";
import { allModels } from "../../format";
import { getLang, t } from "../../i18n";
import { errMsg } from "../../lib/errors";
import { meetingView } from "../../lib/primaryAgent";
import { openConnect, openSettings, useStore } from "../../store";
import { Avatar } from "../Avatar";

function greet(session: string, retry: boolean) {
  return api<{ retry?: boolean }>("POST", "/api/primary", { action: "introduce", session, language: getLang(), retry });
}

/** The opening comes back through the same stream and history as any reply.
 * This surface contains no transcript, conversation steps or canned answers. */
export function PrimaryMeeting({ agent }: { agent: AgentView }) {
  const session = agent.session;
  const view = useStore((s) => meetingView(agent, session, s.events[session] ?? []));
  const desktop = useStore((s) => s.tier === "desktop" && (!s.me || s.me.role === "owner"));
  const active = useStore((s) => s.connected && s.routed && s.view === "chat" && s.current === session);
  const models = useStore((s) => s.models);
  const ready = view && view !== "greeted" && allModels(models).some(({ ref }) => ref.provider !== "mock" &&
    agent.models?.some((m) => m.provider === ref.provider && (m.model === ref.model || m.model === "default")));
  const busy = agent.paused || agent.status === "running" || agent.status === "waiting" || agent.queue.length > 0;
  const [failure, setFailure] = useState<string | null>(null);
  const [retrying, setRetrying] = useState(false);
  const start = active && desktop && ready && !busy && view === "new" && failure === null;

  useEffect(() => {
    if (!start) return;
    let cancelled = false;
    greet(session, false).then(
      (r) => { if (!cancelled && r.retry) setFailure(""); },
      (e) => { if (!cancelled) setFailure(errMsg(e)); },
    );
    return () => { cancelled = true; };
  }, [start, session]);

  if (!view) return null;
  const retry = async () => {
    setRetrying(true);
    try {
      await greet(session, true);
      setFailure(null);
    } catch (e) {
      setFailure(errMsg(e));
    } finally {
      setRetrying(false);
    }
  };
  return (
    <div className="meeting">
      <Avatar agent={agent} size={76} />
      <b>{t("primary.meeting")}</b>
      {view !== "greeted" && desktop && (
        !ready && models ? (
          <>
            <span className="small">{t("primary.connect")}</span>
            <button type="button" className="btn pri" onClick={openConnect}><KeyRound size={14} />{t("wel.connectKey")}</button>
            <button type="button" className="linkbtn" onClick={() => openSettings("models")}>{t("wel.seeModels")}</button>
          </>
        ) : !busy && (failure !== null || view === "retry") ? (
          <>
            {failure && <span className="small" role="alert">{failure}</span>}
            <button type="button" className="btn" disabled={!active || retrying || !ready} onClick={retry}><RefreshCw size={14} />{t("primary.retry")}</button>
          </>
        ) : !agent.paused && <span className="small" role="status">{t("primary.introducing")}</span>
      )}
    </div>
  );
}
