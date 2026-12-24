import { approvalKey } from "../../lib/approvalIdentity";
import "../../styles/19-elicit.css";
import { Suspense } from "react";
import { lazyRetry } from "../../lib/chunks";
import { catLabel } from "../settings/labels";
import { Check, CircleX, AlarmClock } from "lucide-react";
import { type AgentView, type ApprovalRequest } from "../../api";
import { scheduleLabel } from "../scheduleUtil";
import { t, type Key } from "../../i18n";
import { argsPreview, type FeedItem } from "../../projection";
import { useStore } from "../../store";
import { ago, modeLabel } from "../../format";
import { ApprovalActions } from "../Approval";
import { Markdown } from "../Markdown";
import { toolLabel } from "./steps";

const ElicitHead = lazyRetry(() => import("../Elicit").then((m) => ({ default: m.ElicitHead })));

/** Why a request asks, in the UI's language: the category ("删除文件"),
 *  and whether a rule or the default asked; the engine's own wording
 *  ("rules: delete requires approval (default)") is only a tooltip. */
function approvalWhy(req: { category?: string; reason?: string; asked?: string }, time: string): string {
  if (req.category === "handover" && req.reason === "repeated handover between the same members") return t("ch.repeatedHandover");
  const cat = req.category ? catLabel(req.category) : "";
  const byRule = !!req.reason && !/\(default\)\s*$/.test(req.reason) && /^rules:/.test(req.reason);
  const when = ago(req.asked || time);
  const waited = when === t("time.justNow") ? t("appr.justAsked") : t("appr.waited", { wait: when });
  return t(byRule ? "appr.byRule" : "appr.byDefault", { cat: cat || req.reason || "", waited });
}

export function ApprovalCard({ it, agent }: { it: Extract<FeedItem, { k: "approval" }>; agent?: AgentView }) {
  const key = approvalKey(it.req);
  const live = useStore((s) => s.approvals.find((a) => a.callId === it.req.callId && approvalKey(a) === key));
  const pending = !!live && !it.decided;
  const req = live ?? it.req;
  const name = agent?.name ?? it.req.agent;
  const summary = it.req.summary || it.req.tool;
  // a long summary (a handover brief with a list of requirements) is known
  // by its first line; the pending card shows the rest as formatted text
  const cut = summary.indexOf("\n");
  const head = cut < 0 ? summary : summary.slice(0, cut).trim();
  const rest = cut < 0 ? "" : summary.slice(cut + 1).trim();
  if (it.req.elicit) return <ElicitCard it={it} pending={pending} req={req} name={name} />;
  if (it.decided) {
    const d = it.decided;
    const by = d.by && d.by !== "desktop" ? d.by + " " : t("common.you");
    const key: Key =
      d.outcome === "allowed-once"
        ? d.remember
          ? "appr.approvedRemember"
          : "appr.approved"
        : d.outcome === "rejected"
          ? d.message
            ? "appr.rejectedWith"
            : "appr.rejected"
          : d.outcome === "cancelled"
            ? "appr.cancelled"
            : "appr.unavailable";
    return (
      <div className={"sys" + (d.outcome === "allowed-once" ? "" : " muted")}>
        {d.outcome === "allowed-once" ? <Check size={14} /> : <CircleX size={14} />}
        <span title={rest ? summary : undefined}>{t(key, { by, summary: head, message: d.message ?? "" })}</span>
      </div>
    );
  }
  if (it.req.tool === "routine_create" || it.req.tool === "routine_update") {
    return <RoutineAsk it={it} name={name} pending={pending} req={req} />;
  }
  const cmd = it.call ? argsPreview(it.call.args) : "";
  const titled = cmd && toolLabel(it.req.tool);
  return (
    <div className={"qcard" + (pending ? " wait" : "")}>
      {/* the title says what kind of action; the command itself shows once, below */}
      <h4>{t("appr.wants", { agent: name, summary: titled ? toolLabel(it.req.tool) : head })}</h4>
      <div className="qs">{req.ssh ? t("run.approve", { target: req.ssh }) : approvalWhy(it.req, it.time)}</div>
      {cmd && <code className="cmd">{cmd}</code>}
      {rest && !titled && (
        <details className="apreview" open={pending}>
          <summary>{t("appr.details")}</summary>
          <div className="mt">
            <Markdown text={rest} />
          </div>
        </details>
      )}
      {req.preview && (
        <details className="apreview">
          <summary>{t("appr.preview")}</summary>
          <div className="mt">
            <Markdown text={req.preview} />
          </div>
        </details>
      )}
      {/* the friendly tool name (when the title did not already use it); ids only in the tooltip */}
      {toolLabel(it.req.tool) && !cmd && (
        <div className="small" title={[it.req.tool, it.req.category].filter(Boolean).join(" · ")}>
          {toolLabel(it.req.tool)}
        </div>
      )}
      {pending ? (
        <>
          <p className="small appr-hint">{t("appr.actionHint")}</p>
          <ApprovalActions req={req} />
        </>
      ) : <p className="small" style={{ margin: "10px 0 0" }}>{t("appr.expired")}</p>}
    </div>
  );
}

/** An agent asks to set up (or change) a routine: what, when and how, in
 *  plain words. */
function RoutineAsk({ it, name, pending, req }: { it: Extract<FeedItem, { k: "approval" }>; name: string; pending: boolean; req: ApprovalRequest }) {
  let a: { name?: string; prompt?: string; schedule?: string; mode?: string; model?: string } = {};
  try {
    const raw = it.call?.args;
    a = (typeof raw === "string" ? JSON.parse(raw) : raw) ?? {};
  } catch {
    /* the summary still says it */
  }
  const create = it.req.tool === "routine_create";
  const model = typeof a.model === "string" ? a.model.trim() : undefined;
  if (!create && !a.schedule && !a.prompt && model === undefined) {
    // a change of name or mode only: the server's summary says it
    a = {};
  }
  return (
    <div className={"qcard routineask" + (pending ? " wait" : "")}>
      <h4>
        <AlarmClock size={15} />
        {create ? t("sched.askCreate", { agent: name, name: a.name ?? "" }) : t("sched.askUpdate", { agent: name })}
      </h4>
      {a.schedule || a.mode ? (
        <div className="rawhen">
          {a.schedule && <span className="pill blue">{scheduleLabel(a.schedule)}</span>}
          {(create || a.mode) && <span className="pill">{modeLabel(a.mode || "sandbox")}</span>}
          <span className="small" style={{ overflowWrap: "anywhere" }}>
            {t("auto.model")} · {model || t(!create && model === undefined ? "auto.modelUnchanged" : "auto.modelAuto")}
          </span>
        </div>
      ) : (
        <div className="qs">{it.req.summary}</div>
      )}
      {a.prompt && <blockquote className="raprompt">{a.prompt}</blockquote>}
      <p className="small">{t("sched.askNote")}</p>
      {pending ? <ApprovalActions req={req} /> : <p className="small" style={{ margin: "10px 0 0" }}>{t("appr.expired")}</p>}
    </div>
  );
}

/** An MCP server's question during a call: its form or link while it
 *  waits; afterwards one line saying how it was answered (never what). */
function ElicitCard({ it, pending, req, name }: { it: Extract<FeedItem, { k: "approval" }>; pending: boolean; req: ApprovalRequest; name: string }) {
  const el = it.req.elicit!;
  if (it.decided) {
    const d = it.decided;
    const by = d.by && d.by !== "desktop" ? d.by + " " : t("common.you");
    if (el.mode === "question") {
      if (d.outcome === "allowed-once") {
        const answers = (d.values?.answers ?? {}) as Record<string, { selected?: string[]; custom?: string }>;
        const qs = el.questions ?? [];
        const rows = qs
          .map((q) => {
            const a = answers[q.id];
            const sel = Array.isArray(a?.selected) ? a.selected.filter(Boolean) : [];
            const custom = typeof a?.custom === "string" ? a.custom.trim() : "";
            if (!sel.length && !custom) return null;
            return { id: q.id, label: q.header || q.question, sel, custom };
          })
          .filter((x): x is { id: string; label: string; sel: string[]; custom: string } => x !== null);
        if (rows.length > 0) {
          return (
            <div className="elq-done">
              <div className="elq-done-hd">
                <Check size={13} />
                <span>{t("el.qDoneAnswered", { by })}</span>
              </div>
              <div className="elq-done-rows">
                {rows.map((r) => (
                  <div className="elq-done-row" key={r.id}>
                    <span className="elq-done-k">{r.label}:</span>
                    {r.sel.length > 0 && <span className="elq-done-v">{r.sel.join("、")}</span>}
                    {r.custom && (
                      <span className="elq-done-c">
                        {r.sel.length > 0 ? `（${t("el.qCustomTag")}：${r.custom}）` : r.custom}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            </div>
          );
        }
        return (
          <div className="sys">
            <Check size={14} />
            <span>{t("el.qDoneAnswered", { by })}</span>
          </div>
        );
      }
      const key: Key = d.outcome === "unavailable" ? "el.qDoneExpired" : "el.qDoneSkipped";
      return (
        <div className="sys muted">
          <CircleX size={14} />
          <span>{t(key)}</span>
        </div>
      );
    }
    if (el.mode === "secret") {
      const secName = el.secretName || "secret";
      const ref = `vault:crewbase/${secName}`;
      const key: Key =
        d.outcome === "allowed-once" ? "el.secDoneSaved" : d.outcome === "rejected" ? "el.secDoneDeclined" : d.outcome === "cancelled" ? "el.secDoneDismissed" : "el.secDoneExpired";
      return (
        <div className={"sys" + (d.outcome === "allowed-once" ? "" : " muted")}>
          {d.outcome === "allowed-once" ? <Check size={14} /> : <CircleX size={14} />}
          <span>{t(key, { by, name: secName, ref })}</span>
        </div>
      );
    }
    const key: Key =
      d.outcome === "allowed-once" ? (el.mode === "url" ? "el.doneOpened" : "el.doneAnswered") : d.outcome === "rejected" ? "el.doneDeclined" : d.outcome === "cancelled" ? "el.doneDismissed" : "el.doneExpired";
    return (
      <div className={"sys" + (d.outcome === "allowed-once" ? "" : " muted")}>
        {d.outcome === "allowed-once" ? <Check size={14} /> : <CircleX size={14} />}
        <span>{t(key, { by, server: el.server })}</span>
      </div>
    );
  }
  return (
    <div className={"qcard elcard" + (el.mode === "secret" ? " elsec" : "") + (pending ? " wait" : "")}>
      <Suspense fallback={null}>
        <ElicitHead req={it.req} agentName={name} />
      </Suspense>
      {pending ? <ApprovalActions req={req} /> : <p className="small" style={{ margin: "10px 0 0" }}>{t("appr.expired")}</p>}
    </div>
  );
}
