import { approvalKey } from "../lib/approvalIdentity";
import { Suspense, useState } from "react";
import { confirmDialog } from "./Confirm";
import { lazyRetry } from "../lib/chunks";
import { API, mobile, type ApprovalRequest } from "../api";
import { t } from "../i18n";
import { isComposing } from "../ime";
import { refreshApprovals, toast, useStore, canApprove } from "../store";
import { errMsg } from "../lib/errors";

const ElicitAnswer = lazyRetry(() => import("./Elicit").then((m) => ({ default: m.ElicitAnswer })));

/** 批准 / 拒绝(填原因) / 以后都允许 — shared by the card and the 需要你 menu. */
export function ApprovalActions({ req, small = false, extra }: { req: ApprovalRequest; small?: boolean; extra?: React.ReactNode }) {
  const agent = useStore((s) => s.agents[req.agent]);
  const name = agent?.name ?? req.agent;
  const [mode, setMode] = useState<"idle" | "reject" | "confirm">("idle");
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const me = useStore((s) => s.me);
  const tier = useStore((s) => s.tier);
  const brief = req.tool === "feishu_brief";
  const mayApprove = canApprove(me, req.category);

  const decide = async (outcome: "allowed-once" | "rejected", opts: { message?: string; remember?: boolean; confirmed?: boolean } = {}) => {
    if (busy) return;
    setBusy(true);
    try {
      if (brief && outcome === "allowed-once") {
        if (!req.preview) return;
        const reviewed = await confirmDialog({
          text: [req.summary, req.preview.replace(/^\*\*(.+)\*\*/, "$1"), req.reason].join("\n\n"),
          ok: t("appr.briefSend"),
        });
        if (!reviewed) return;
      }
      await API.decide(req.callId, { asked: req.asked, outcome, ...opts });
      mobile()?.haptic(outcome === "rejected" ? "warning" : "success");
      toast(outcome === "rejected" ? t("appr.toastNo", { agent: name }) : brief ? t("appr.briefApproved") : t("appr.toastOk", { agent: name }));
      setMode("idle");
    } catch (e) {
      mobile()?.haptic("error");
      toast(t("appr.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
      void refreshApprovals();
    }
  };

  // an MCP server's question: its form or link, not yes and no
  if (req.elicit)
    return (
      <Suspense fallback={null}>
        <ElicitAnswer key={approvalKey(req)} req={req} />
      </Suspense>
    );

  if (mode === "reject")
    return (
      <div className="rejbox" ref={(el) => el?.scrollIntoView({ block: "nearest", behavior: "smooth" })}>
        <textarea
          className="fi"
          rows={2}
          autoFocus
          placeholder={t("appr.rejectReason")}
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          onKeyDown={(e) => {
            if (isComposing(e)) return;
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              void decide("rejected", { message: reason.trim() || undefined });
            }
            if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              setMode("idle");
            }
          }}
        />
        <div className="acts">
          <button className="btn dng" type="button" disabled={busy} onClick={() => decide("rejected", { message: reason.trim() || undefined })}>
            {t("appr.rejectConfirm")}
          </button>
          <button className="btn ghost" type="button" onClick={() => setMode("idle")}>
            {t("common.cancel")}
          </button>
        </div>
      </div>
    );

  if (mode === "confirm")
    return (
      <div className="rejbox" ref={(el) => el?.scrollIntoView({ block: "nearest", behavior: "smooth" })}>
        <p className="small warnline">{t("appr.confirmRemember", { agent: name, category: req.category || req.tool })}</p>
        <div className="acts">
          <button className="btn warn" type="button" disabled={busy} onClick={() => decide("allowed-once", { remember: true, confirmed: true })}>
            {t("appr.confirmRememberOk")}
          </button>
          <button className="btn ghost" type="button" onClick={() => setMode("idle")}>
            {t("common.cancel")}
          </button>
        </div>
      </div>
    );

  if (tier === "viewer") return <p className="small apprro">{t("team.viewerApproval")}</p>;
  return (
    <div className={"acts" + (small ? " sm" : "")}>
      {mayApprove ? (
        <button className="btn pri" type="button" title={brief ? undefined : t("appr.allowOnceTitle")} disabled={busy || (brief && !req.preview)} onClick={() => decide("allowed-once")}>
          {brief ? t("appr.briefReview") : t("appr.allowOnce")}
        </button>
      ) : (
        <span className="small apprro" title={t("team.cannotApproveTitle", { category: req.category })}>
          {t("team.cannotApprove", { category: req.category })}
        </span>
      )}
      <button className="btn" type="button" disabled={busy} onClick={() => setMode("reject")}>
        {t("appr.reject")}
      </button>
      {req.rememberable && tier === "desktop" && (
        <button
          className="btn ghost"
          type="button"
          disabled={busy}
          title={t("appr.alwaysTitle", { agent: name, category: req.category || req.tool })}
          onClick={() => (req.confirmRemember ? setMode("confirm") : decide("allowed-once", { remember: true }))}
        >
          {t("appr.always")}
        </button>
      )}
      {extra}
    </div>
  );
}
