import { useContext, useState } from "react";
import { AlertTriangle, CheckCircle2 } from "lucide-react";
import { API } from "../../api";
import { t } from "../../i18n";
import type { FeedItem, Verification } from "../../projection";
import { toastError, useStore } from "../../store";
import { UndoTurnBtn } from "../TurnFiles";
import { MsgCtx, SessionCtx } from "./context";

export function VerificationRow({ item, verification }: { item: Extract<FeedItem, { k: "sys" }>; verification: Verification }) {
  const acts = useContext(MsgCtx);
  const session = useContext(SessionCtx);
  const manage = useStore((s) => s.tier === "desktop");
  const [pending, setPending] = useState(false);
  const { passed, evidence = [], unconfirmed = [], missing = [], stale = [] } = verification;
  const current = !!acts && item.from !== undefined && acts.lastTurn?.from === item.from && !item.superseded;
  const retry = async () => {
    if (!session || !acts?.idle || pending) return;
    setPending(true);
    try {
      await API.resend(acts.agent.id, { session, seq: Number(item.id), recheck: true });
    } catch (e) {
      toastError(e);
    } finally {
      setPending(false);
    }
  };
  return (
    <div className={"turn-checks" + (passed ? " passed" : "")}>
      <div className="turn-checks-head">
        {passed ? <CheckCircle2 aria-hidden size={14} /> : <AlertTriangle aria-hidden size={14} />}
        <strong>{t("verify.result", { done: evidence.length, total: evidence.length + missing.length })}</strong>
        <span>{t(passed ? "verify.ok" : stale.length ? "verify.stale" : "verify.missing")}</span>
        {manage && acts && item.turnInput && item.ended && !item.superseded && (
          <UndoTurnBtn inline agent={acts.agent.id} turn={item.turnInput} ended={item.ended} session={session} />
        )}
        {current && session && verification.canRecheck && (
          <button type="button" className="linkbtn" onClick={retry} disabled={!acts.idle || pending} title={t("verify.retryHint")}>{t("verify.retry")}</button>
        )}
      </div>
      {!!unconfirmed.length && <div>{t("verify.unconfirmed", { refs: unconfirmed.join(", ") })}</div>}
      {!!missing.length && <ul>{missing.map((check, i) => <li key={i}><code>{check}</code></li>)}</ul>}
      {!!evidence.length && <details>
        <summary>{t("verify.evidence")}</summary>
        {evidence.map((ref, i) => <code key={i}>{ref}</code>)}
      </details>}
    </div>
  );
}
