import "../styles/19-elicit.css";
// An MCP server asking the person mid-call (MCP elicitation, features/mcp/
// elicit.go): a form to fill in, or a link to open in the browser. Shown in
// the conversation and in 需要你, always with the server's name.
//
//   form   fields from the server's flat schema, prefilled with its
//          defaults and checked before sending
//   link   the whole address, its domain picked out; opened in the system
//          browser only on 在浏览器中打开 (never fetched before)
// 拒绝 says no; 不回答 dismisses it. Neither shows what was entered.

import { approvalKey } from "../lib/approvalIdentity";
import { useMemo, useRef, useState } from "react";
import { AlertTriangle, Check, ChevronLeft, ChevronRight, ClipboardList, ExternalLink, Eye, EyeOff, FileCode2, KeyRound, ListChecks, Lock, MessageSquareDiff, PencilLine, Server, ShieldCheck } from "lucide-react";
import { API, openExternal, type ApprovalRequest, type ElicitField, type ElicitQuestion, type ElicitSchema } from "../api";
import { t } from "../i18n";
import { isComposing } from "../ime";
import { normalizeSecretName } from "../lib/secretDetect";
import { canApprove, refreshApprovals, toast, useStore } from "../store";
import { errMsg } from "../lib/errors";

type Values = Record<string, unknown>;

/** the options of an enum field, with their labels */
function optionsOf(f: ElicitField): { value: string; label: string }[] | null {
  if (f.enum) return f.enum.map((v) => ({ value: v, label: v }));
  if (f.oneOf) return f.oneOf.map((o) => ({ value: o.const, label: o.title || o.const }));
  return null;
}
function itemOptionsOf(f: ElicitField): { value: string; label: string }[] | null {
  const it = f.items;
  if (!it) return null;
  if (it.enum) return it.enum.map((v) => ({ value: v, label: v }));
  if (it.anyOf) return it.anyOf.map((o) => ({ value: o.const, label: o.title || o.const }));
  return null;
}

function initial(schema?: ElicitSchema): Values {
  const out: Values = {};
  for (const [k, f] of Object.entries(schema?.properties ?? {})) {
    if (f.default !== undefined) out[k] = f.default;
    else if (f.type === "boolean") out[k] = false;
    else if (f.type === "array") out[k] = [];
  }
  return out;
}

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

/** what is wrong with v for f ("" = fine); required says it must be there */
function problem(f: ElicitField, v: unknown, required: boolean): string {
  const empty = v === undefined || v === null || v === "" || (Array.isArray(v) && v.length === 0);
  if (empty) return required && f.type !== "boolean" ? t("el.required") : "";
  switch (f.type) {
    case "number":
    case "integer": {
      const n = typeof v === "number" ? v : Number(v);
      if (!Number.isFinite(n)) return t("el.notNumber");
      if (f.type === "integer" && !Number.isInteger(n)) return t("el.notInteger");
      if (f.minimum !== undefined && n < f.minimum) return t("el.min", { n: f.minimum });
      if (f.maximum !== undefined && n > f.maximum) return t("el.max", { n: f.maximum });
      return "";
    }
    case "array": {
      const a = v as unknown[];
      if (f.minItems !== undefined && a.length < f.minItems) return t("el.minItems", { n: f.minItems });
      if (f.maxItems !== undefined && a.length > f.maxItems) return t("el.maxItems", { n: f.maxItems });
      return "";
    }
    case "string": {
      const s = String(v);
      if (f.minLength !== undefined && [...s].length < f.minLength) return t("el.minLength", { n: f.minLength });
      if (f.maxLength !== undefined && [...s].length > f.maxLength) return t("el.maxLength", { n: f.maxLength });
      if (f.format === "email" && !EMAIL.test(s)) return t("el.email");
      if (f.format === "uri") {
        try {
          new URL(s);
        } catch {
          return t("el.uri");
        }
      }
      return "";
    }
  }
  return "";
}

/** the values to send: numbers as numbers, dates as the schema wants them */
function encode(schema: ElicitSchema | undefined, v: Values): Values {
  const out: Values = {};
  for (const [k, f] of Object.entries(schema?.properties ?? {})) {
    const x = v[k];
    if (x === undefined || x === "" || x === null) continue;
    if (f.type === "number" || f.type === "integer") out[k] = Number(x);
    else if (f.format === "date-time" && typeof x === "string" && /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(x)) out[k] = new Date(x).toISOString();
    else out[k] = x;
  }
  return out;
}

/** Secure masked secret input card: stores directly into the encrypted vault,
 *  never writing plaintext to chat history or model context. */
function SecretAnswer({ req }: { req: ApprovalRequest }) {
  const el = req.elicit!;
  const me = useStore((s) => s.me);
  const tier = useStore((s) => s.tier);
  const may = canApprove(me, req.category);
  const initialName = el.secretName || "secret";
  const [name, setName] = useState(initialName);
  const [value, setValue] = useState("");
  const [showVal, setShowVal] = useState(false);
  const [replacing, setReplacing] = useState(!el.exists);
  const [busy, setBusy] = useState(false);

  const submit = async (outcome: "allowed-once" | "rejected" | "cancelled", vals?: Values, reused = false) => {
    setBusy(true);
    try {
      const cleanName = normalizeSecretName(name || initialName);
      const ref = `vault:crewbase/${cleanName}`;
      await API.decide(req.callId, { asked: req.asked, outcome, values: vals });
      toast(
        outcome === "allowed-once"
          ? t(reused ? "el.secToastReused" : "el.secToastSaved", { ref })
          : outcome === "rejected"
            ? t("el.toastDeclined")
            : t("el.toastDismissed"),
      );
      setValue("");
    } catch (e) {
      toast(t("appr.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
      void refreshApprovals();
    }
  };

  if (tier === "viewer") return <p className="small apprro">{t("team.viewerApproval")}</p>;

  const no = (
    <>
      <button className="btn" type="button" disabled={busy} onClick={() => void submit("rejected")}>
        {t("el.decline")}
      </button>
      <button className="btn ghost" type="button" disabled={busy} onClick={() => void submit("cancelled")}>
        {t("el.dismiss")}
      </button>
    </>
  );

  if (el.exists && !replacing) {
    const ref = `vault:crewbase/${initialName}`;
    return (
      <div className="elans">
        <div className="elsec-exist">
          <KeyRound size={14} />
          <span className="elsec-exist-txt">{t("el.secExists", { ref, masked: el.masked || "••••" })}</span>
          {el.envHint && <span className="elsec-env">${el.envHint}</span>}
        </div>
        <div className="acts">
          {may ? (
            <>
              <button
                className="btn pri"
                type="button"
                disabled={busy}
                onClick={() => void submit("allowed-once", { name: initialName, reuse: true }, true)}
              >
                <ShieldCheck size={14} />
                {t("el.secReuse")}
              </button>
              <button className="btn" type="button" disabled={busy} onClick={() => setReplacing(true)}>
                {t("el.secReplaceToggle")}
              </button>
            </>
          ) : (
            <span className="small apprro">{t("team.cannotApprove", { category: req.category })}</span>
          )}
          {no}
        </div>
      </div>
    );
  }

  return (
    <form
      className="elans"
      onKeyDown={(e) => {
        if (isComposing(e) && e.key === "Enter") e.preventDefault();
      }}
      onSubmit={(e) => {
        e.preventDefault();
        if (!value.trim() || busy || !may) return;
        const cleanName = normalizeSecretName(name || initialName);
        void submit("allowed-once", { name: cleanName, value: value.trim() });
      }}
    >
      <div className="elfield">
        <div className="elsec-lblrow">
          <label htmlFor={`el-sec-name-${req.callId}`}>{t("el.secNameLabel")}</label>
          {el.envHint && <span className="elsec-env" title={t("el.secEnvHint", { env: el.envHint })}>${el.envHint}</span>}
        </div>
        <div className="elsec-namebox">
          <span className="elsec-pre">vault:crewbase/</span>
          <input
            id={`el-sec-name-${req.callId}`}
            className="fi mono elsec-namein"
            type="text"
            autoComplete="off"
            spellCheck={false}
            maxLength={64}
            value={name}
            onChange={(e) => setName(e.target.value)}
            disabled={busy || !may}
          />
        </div>
      </div>
      <div className="elfield">
        <label htmlFor={`el-sec-val-${req.callId}`}>
          {t("el.secValueLabel")}
          <span className="req">*</span>
        </label>
        <div className="elsec-valbox">
          <input
            id={`el-sec-val-${req.callId}`}
            className="fi mono"
            type={showVal ? "text" : "password"}
            autoComplete="new-password"
            spellCheck={false}
            autoFocus
            placeholder={t("el.secValuePh")}
            value={value}
            onChange={(e) => setValue(e.target.value)}
            disabled={busy || !may}
          />
          <button
            type="button"
            className="elsec-eye"
            aria-label={t(showVal ? "el.secHide" : "el.secShow")}
            title={t(showVal ? "el.secHide" : "el.secShow")}
            onClick={() => setShowVal((v) => !v)}
          >
            {showVal ? <EyeOff size={14} /> : <Eye size={14} />}
          </button>
        </div>
      </div>
      <div className="acts">
        {may ? (
          <button className="btn pri" type="submit" disabled={busy || !value.trim()}>
            <Lock size={13} />
            {t("el.secSave")}
          </button>
        ) : (
          <span className="small apprro">{t("team.cannotApprove", { category: req.category })}</span>
        )}
        {el.exists && (
          <button className="btn ghost" type="button" disabled={busy} onClick={() => setReplacing(false)}>
            {t("el.secBackReuse")}
          </button>
        )}
        {no}
      </div>
    </form>
  );
}

type QuestionDraft = {
  active: number;
  picked: Record<string, string[]>;
  custom: Record<string, string>;
  customOpen: Record<string, boolean>;
};
const questionDrafts = new Map<string, QuestionDraft>();

/** Interactive Claude Code-style multiple-choice + custom supplement card (mode="question"). */
function QuestionAnswer({ req }: { req: ApprovalRequest }) {
  const el = req.elicit!;
  const qs: ElicitQuestion[] = el.questions ?? [];
  const agents = useStore((s) => s.agents);
  const tier = useStore((s) => s.tier);
  const agentName = agents[req.agent]?.name ?? req.agent;
  const draftKey = approvalKey(req);
  const saved = questionDrafts.get(draftKey);
  const [active, setActive0] = useState(saved?.active ?? 0);
  const [picked, setPicked0] = useState<Record<string, string[]>>(saved?.picked ?? {});
  const [custom, setCustom0] = useState<Record<string, string>>(saved?.custom ?? {});
  const [customOpen, setCustomOpen0] = useState<Record<string, boolean>>(saved?.customOpen ?? {});
  const [busy, setBusy] = useState(false);
  const customInputRef = useRef<HTMLInputElement | null>(null);

  const saveDraft = (next: Partial<QuestionDraft>) => {
    const cur = questionDrafts.get(draftKey) ?? { active, picked, custom, customOpen };
    questionDrafts.set(draftKey, { ...cur, ...next });
  };
  const setActive = (n: number) => {
    setActive0(n);
    saveDraft({ active: n });
  };
  const setPicked = (fn: (prev: Record<string, string[]>) => Record<string, string[]>) => {
    setPicked0((prev) => {
      const next = fn(prev);
      saveDraft({ picked: next });
      return next;
    });
  };
  const setCustom = (fn: (prev: Record<string, string>) => Record<string, string>) => {
    setCustom0((prev) => {
      const next = fn(prev);
      saveDraft({ custom: next });
      return next;
    });
  };
  const setCustomOpen = (fn: (prev: Record<string, boolean>) => Record<string, boolean>) => {
    setCustomOpen0((prev) => {
      const next = fn(prev);
      saveDraft({ customOpen: next });
      return next;
    });
  };

  if (tier === "viewer") return <p className="small apprro">{t("team.viewerApproval")}</p>;
  if (qs.length === 0) return null;

  const idx = Math.min(active, qs.length - 1);
  const q = qs[idx];
  const curPicked = picked[q.id] ?? [];
  const curCustom = custom[q.id] ?? "";
  const isOtherOpen = !!customOpen[q.id] || curCustom.length > 0;

  const isAnswered = (item: ElicitQuestion) => (picked[item.id]?.length ?? 0) > 0 || !!(custom[item.id] ?? "").trim();
  const doneCount = qs.filter(isAnswered).length;

  const toggleOption = (label: string) => {
    if (busy) return;
    setPicked((prev) => {
      const cur = prev[q.id] ?? [];
      if (q.multiSelect) {
        const next = cur.includes(label) ? cur.filter((x) => x !== label) : [...cur, label];
        return { ...prev, [q.id]: next };
      }
      return { ...prev, [q.id]: cur.length === 1 && cur[0] === label ? [] : [label] };
    });
  };

  const openCustom = () => {
    setCustomOpen((prev) => ({ ...prev, [q.id]: true }));
    setTimeout(() => customInputRef.current?.focus(), 0);
  };

  const submit = async () => {
    if (busy || doneCount === 0) return;
    setBusy(true);
    try {
      const answers: Record<string, { selected: string[]; custom?: string }> = {};
      for (const item of qs) {
        const sel = picked[item.id] ?? [];
        const note = (custom[item.id] ?? "").trim();
        if (sel.length > 0 || note) {
          answers[item.id] = note ? { selected: sel, custom: note } : { selected: sel };
        }
      }
      await API.decide(req.callId, { asked: req.asked, workRevision: el.workRevision, outcome: "allowed-once", values: { answers } });
      questionDrafts.delete(draftKey);
      toast(t("el.qToastSent", { agent: agentName }));
    } catch (e) {
      toast(t("appr.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
      void refreshApprovals();
    }
  };

  const skip = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await API.decide(req.callId, { asked: req.asked, workRevision: el.workRevision, outcome: "cancelled" });
      questionDrafts.delete(draftKey);
      toast(t("el.qToastSkipped"));
    } catch (e) {
      toast(t("appr.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
      void refreshApprovals();
    }
  };

  return (
    <div className="elq">
      {qs.length > 1 && (
        <div className="elq-tabs" role="tablist">
          {qs.map((item, i) => {
            const done = isAnswered(item);
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={i === idx}
                className={"elq-tab" + (i === idx ? " on" : "") + (done ? " done" : "")}
                onClick={() => setActive(i)}
              >
                <span className="elq-tab-lbl">
                  {i + 1}. {item.header || item.question}
                </span>
                {done && <Check size={12} className="elq-tab-ok" />}
              </button>
            );
          })}
        </div>
      )}

      <div className="elq-q">
        <span>{q.question}</span>
        {q.multiSelect && !/多选|multi[- ]?select/i.test(q.question) && <span className="pill sm">{t("el.qMulti")}</span>}
      </div>

      <div className="elq-opts" role={q.multiSelect ? "group" : "radiogroup"} aria-label={q.question}>
        {q.options.map((opt) => {
          const on = curPicked.includes(opt.label);
          return (
            <button
              key={opt.label}
              type="button"
              role={q.multiSelect ? "checkbox" : "radio"}
              aria-checked={on}
              disabled={busy}
              className={"elq-opt" + (on ? " on" : "")}
              onClick={() => toggleOption(opt.label)}
            >
              <span className={"elq-mark" + (q.multiSelect ? " multi" : "")}>{on && <Check size={11} strokeWidth={2.75} />}</span>
              <span className="elq-optb">
                <span className="elq-opth">
                  <b>{opt.label}</b>
                  {opt.recommended && <span className="pill sm blue">{t("el.qRec")}</span>}
                </span>
                {opt.description && <span className="elq-optd">{opt.description}</span>}
              </span>
            </button>
          );
        })}

        {!isOtherOpen ? (
          <button type="button" className="elq-other-btn" disabled={busy} onClick={openCustom}>
            <PencilLine size={14} />
            <span>{t("el.qOther")}</span>
          </button>
        ) : (
          <div className={"elq-other" + (curCustom.trim() ? " on" : "")}>
            <div className="elq-other-hd">
              <PencilLine size={13} />
              <span>{t("el.qOther")}</span>
            </div>
            <input
              ref={customInputRef}
              className="fi sm"
              type="text"
              value={curCustom}
              disabled={busy}
              placeholder={t("el.qOtherPh")}
              onChange={(e) => setCustom((prev) => ({ ...prev, [q.id]: e.target.value }))}
              onKeyDown={(e) => {
                if (isComposing(e)) return;
                if (e.key === "Enter") {
                  e.preventDefault();
                  if (idx < qs.length - 1) setActive(idx + 1);
                  else void submit();
                }
              }}
            />
            <span className="small muted">{curPicked.length > 0 ? t("el.qOtherWithPick") : t("el.qOtherSolo")}</span>
          </div>
        )}
      </div>

      <div className="elq-foot">
        {qs.length > 1 && (
          <>
            <button className="btn sm" type="button" disabled={busy || idx === 0} onClick={() => setActive(idx - 1)}>
              <ChevronLeft size={13} />
              {t("el.qPrev")}
            </button>
            {idx < qs.length - 1 && (
              <button className="btn sm" type="button" disabled={busy} onClick={() => setActive(idx + 1)}>
                {t("el.qNext")}
                <ChevronRight size={13} />
              </button>
            )}
          </>
        )}
        <span className="sp" />
        <button className="btn ghost sm" type="button" disabled={busy} onClick={() => void skip()}>
          {t("el.qSkip")}
        </button>
        <button className="btn pri sm" type="button" disabled={busy || doneCount === 0} onClick={() => void submit()}>
          {qs.length > 1 && doneCount < qs.length ? t("el.qSubmitCount", { done: String(doneCount), total: String(qs.length) }) : t("el.qSubmit")}
        </button>
      </div>
    </div>
  );
}

/** Interactive implementation plan review card (plan_propose, mode="plan"). */
function PlanAnswer({ req }: { req: ApprovalRequest }) {
  const plan = req.elicit!.plan;
  const tier = useStore((s) => s.tier);
  const [revising, setRevising] = useState(false);
  const [feedback, setFeedback] = useState("");
  const [busy, setBusy] = useState(false);

  if (tier === "viewer") return <p className="small apprro">{t("team.viewerApproval")}</p>;
  if (!plan) return null;

  const decide = async (outcome: "allowed-once" | "rejected" | "cancelled", message?: string) => {
    setBusy(true);
    try {
      await API.decide(req.callId, { asked: req.asked, outcome, message: message?.trim() || undefined });
      toast(
        outcome === "allowed-once"
          ? t("el.planToastApproved")
          : outcome === "rejected"
            ? t("el.planToastRevised")
            : t("el.planToastCancelled"),
      );
    } catch (e) {
      toast(t("appr.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
      void refreshApprovals();
    }
  };

  return (
    <div className="elp">
      <div className="elp-title">{plan.title}</div>
      {plan.summary && <p className="elp-sum">{plan.summary}</p>}

      {plan.files && plan.files.length > 0 && (
        <div className="elp-sec">
          <span className="elp-sec-lbl">{t("el.planFiles")}</span>
          <div className="elp-files">
            {plan.files.map((f) => (
              <span key={f} className="elp-file mono">
                <FileCode2 size={12} />
                {f}
              </span>
            ))}
          </div>
        </div>
      )}

      <div className="elp-sec">
        <span className="elp-sec-lbl">{t("el.planSteps", { n: plan.steps.length })}</span>
        <ol className="elp-steps">
          {plan.steps.map((st, i) => (
            <li key={i} className="elp-step">
              <span className="elp-num">{i + 1}</span>
              <span className="elp-step-txt">{st}</span>
            </li>
          ))}
        </ol>
      </div>

      {plan.risks && plan.risks.length > 0 && (
        <div className="elp-risks">
          <div className="elp-risks-hd">
            <AlertTriangle size={13} />
            <span>{t("el.planRisks")}</span>
          </div>
          <ul>
            {plan.risks.map((rk, i) => (
              <li key={i}>{rk}</li>
            ))}
          </ul>
        </div>
      )}

      {revising && (
        <form
          className="elp-rev"
          onKeyDown={(e) => {
            if (isComposing(e) && e.key === "Enter") e.preventDefault();
          }}
          onSubmit={(e) => {
            e.preventDefault();
            if (!feedback.trim() || busy) return;
            void decide("rejected", feedback);
          }}
        >
          <textarea
            className="fi elp-rev-in"
            rows={2}
            autoFocus
            value={feedback}
            onChange={(e) => setFeedback(e.target.value)}
            placeholder={t("el.planRevisePh")}
            disabled={busy}
          />
          <div className="elp-rev-acts">
            <button className="btn sm" type="button" disabled={busy} onClick={() => setRevising(false)}>
              {t("el.planReviseBack")}
            </button>
            <button className="btn pri sm" type="submit" disabled={busy || !feedback.trim()}>
              {t("el.planReviseSend")}
            </button>
          </div>
        </form>
      )}

      {!revising && (
        <div className="elp-foot">
          <button className="btn pri" type="button" disabled={busy} onClick={() => void decide("allowed-once")}>
            <Check size={14} />
            {t("el.planApprove")}
          </button>
          <button className="btn" type="button" disabled={busy} onClick={() => setRevising(true)}>
            <MessageSquareDiff size={14} />
            {t("el.planRevise")}
          </button>
          <button className="btn ghost" type="button" disabled={busy} onClick={() => void decide("cancelled")}>
            {t("el.planCancel")}
          </button>
        </div>
      )}
    </div>
  );
}

/** The answer to a server's question: its form, link, secret vault input, agent option card, or plan review card. */
export function ElicitAnswer({ req }: { req: ApprovalRequest }) {
  const el = req.elicit!;
  if (el.mode === "secret") return <SecretAnswer req={req} />;
  if (el.mode === "question") return <QuestionAnswer req={req} />;
  if (el.mode === "plan") return <PlanAnswer req={req} />;
  // keyed so a request whose mode changes never reuses another mode's hook state
  return <FormAnswer key={el.mode} req={req} />;
}

/** A form (or a link to open) the server asks for. */
function FormAnswer({ req }: { req: ApprovalRequest }) {
  const el = req.elicit!;
  const me = useStore((s) => s.me);
  const tier = useStore((s) => s.tier);
  const may = canApprove(me, req.category);
  const [values, setValues] = useState<Values>(() => initial(el.schema));
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const required = useMemo(() => new Set(el.schema?.required ?? []), [el.schema]);
  // required fields first, in the order the server lists them (the daemon
  // decodes the schema into a map, which loses the properties' order)
  const fields = useMemo(() => {
    const all = Object.entries(el.schema?.properties ?? {});
    const req = (el.schema?.required ?? []).flatMap((k) => all.filter(([n]) => n === k));
    return [...req, ...all.filter(([n]) => !required.has(n))];
  }, [el.schema, required]);
  const errors = useMemo(() => Object.fromEntries(fields.map(([k, f]) => [k, problem(f, values[k], required.has(k))])), [values, fields, required]);
  const bad = Object.values(errors).some(Boolean);

  const answer = async (outcome: "allowed-once" | "rejected" | "cancelled", vals?: Values) => {
    setBusy(true);
    try {
      await API.decide(req.callId, { asked: req.asked, outcome, values: vals });
      toast(outcome === "allowed-once" ? t(el.mode === "url" ? "el.toastOpened" : "el.toastSent", { server: el.server }) : outcome === "rejected" ? t("el.toastDeclined") : t("el.toastDismissed"));
    } catch (e) {
      toast(t("appr.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
      void refreshApprovals();
    }
  };

  const no = (
    <>
      <button className="btn" type="button" disabled={busy} onClick={() => void answer("rejected")}>
        {t("el.decline")}
      </button>
      <button className="btn ghost" type="button" disabled={busy} onClick={() => void answer("cancelled")}>
        {t("el.dismiss")}
      </button>
    </>
  );

  if (tier === "viewer") return <p className="small apprro">{t("team.viewerApproval")}</p>;

  if (el.mode === "url") {
    const url = el.url ?? "";
    let host = "";
    try {
      host = new URL(url).host;
    } catch {
      /* the daemon only passes http(s) links */
    }
    const at = host ? url.indexOf(host) : -1;
    const suspicious = /(^|\.)xn--/i.test(host) || /[^\p{ASCII}]/u.test(host);
    return (
      <div className="elans">
        <div className="elurl" title={el.url}>
          {at >= 0 ? (
            <>
              <span className="muted">{url.slice(0, at)}</span>
              <b>{host}</b>
              <span className="muted">{url.slice(at + host.length)}</span>
            </>
          ) : (
            url
          )}
        </div>
        {suspicious && (
          <p className="small elwarn">
            <AlertTriangle size={13} />
            {t("el.punycode")}
          </p>
        )}
        <div className="acts">
          {may ? (
            <button
              className="btn pri"
              type="button"
              disabled={busy}
              onClick={() => {
                openExternal(url);
                void answer("allowed-once");
              }}
            >
              <ExternalLink size={14} />
              {t("el.open", { host: host || url })}
            </button>
          ) : (
            <span className="small apprro">{t("team.cannotApprove", { category: req.category })}</span>
          )}
          {no}
        </div>
      </div>
    );
  }

  const set = (k: string, v: unknown) => setValues((x) => ({ ...x, [k]: v }));
  return (
    <form
      className="elans"
      onKeyDown={(e) => {
        if (isComposing(e) && e.key === "Enter") e.preventDefault();
      }}
      onSubmit={(e) => {
        e.preventDefault();
        setTried(true);
        if (!bad) void answer("allowed-once", encode(el.schema, values));
      }}
    >
      {fields.map(([k, f]) => {
        const label = f.title || k;
        const err = tried ? errors[k] : "";
        const opts = optionsOf(f);
        const itemOpts = itemOptionsOf(f);
        const id = `el-${req.callId}-${k}`;
        let input: React.ReactNode;
        if (f.type === "boolean") {
          input = (
            <span className="elbool">
              <button className="tg" type="button" role="switch" aria-checked={!!values[k]} aria-labelledby={id} onClick={() => set(k, !values[k])} />
            </span>
          );
        } else if (f.type === "array" && itemOpts) {
          const cur = (values[k] as string[]) ?? [];
          input = (
            <span className="elchips" role="group" aria-labelledby={id}>
              {itemOpts.map((o) => (
                <button key={o.value} type="button" className={"elchip" + (cur.includes(o.value) ? " on" : "")} aria-pressed={cur.includes(o.value)}
                  onClick={() => set(k, cur.includes(o.value) ? cur.filter((x) => x !== o.value) : [...cur, o.value])}>
                  {o.label}
                </button>
              ))}
            </span>
          );
        } else if (opts && opts.length <= 4) {
          input = (
            <span className="seg elseg" role="radiogroup" aria-labelledby={id}>
              {opts.map((o) => (
                <button key={o.value} type="button" role="radio" aria-checked={values[k] === o.value} aria-pressed={values[k] === o.value} onClick={() => set(k, o.value)}>
                  {o.label}
                </button>
              ))}
            </span>
          );
        } else if (opts) {
          input = (
            <span className="ssel">
              <select id={id + "-i"} value={(values[k] as string) ?? ""} onChange={(e) => set(k, e.target.value || undefined)}>
                <option value="">{t("el.pick")}</option>
                {opts.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
            </span>
          );
        } else {
          const num = f.type === "number" || f.type === "integer";
          const type = num ? "number" : f.format === "email" ? "email" : f.format === "uri" ? "url" : f.format === "date" ? "date" : f.format === "date-time" ? "datetime-local" : "text";
          input = (
            <input
              id={id + "-i"}
              className="fi"
              type={type}
              inputMode={num ? "decimal" : undefined}
              step={f.type === "integer" ? 1 : undefined}
              min={f.minimum}
              max={f.maximum}
              maxLength={f.maxLength}
              autoComplete="off"
              spellCheck={false}
              value={(values[k] as string | number | undefined) ?? ""}
              onChange={(e) => set(k, e.target.value)}
            />
          );
        }
        return (
          <div key={k} className={"elfield" + (f.type === "boolean" ? " row" : "") + (err ? " bad" : "")}>
            <label id={id} htmlFor={id + "-i"}>
              {label}
              {required.has(k) && f.type !== "boolean" && <span className="req">*</span>}
            </label>
            {input}
            {f.description && <span className="small muted">{f.description}</span>}
            {err && <span className="small elerr">{err}</span>}
          </div>
        );
      })}
      <div className="acts">
        {may ? (
          <button className="btn pri" type="submit" disabled={busy || (tried && bad)}>
            {fields.length ? t("el.submit") : t("el.confirm")}
          </button>
        ) : (
          <span className="small apprro">{t("team.cannotApprove", { category: req.category })}</span>
        )}
        {no}
      </div>
    </form>
  );
}

/** Header for an elicitation card (MCP form/link, vault secret, or agent question). */
export function ElicitHead({ req, agentName }: { req: ApprovalRequest; agentName: string }) {
  const el = req.elicit!;
  if (el.mode === "plan") {
    return (
      <>
        <h4 className="elh">
          <ClipboardList size={15} />
          {t("el.planTitle", { agent: agentName })}
        </h4>
        <div className="qs">{t("el.planSub")}</div>
      </>
    );
  }
  if (el.mode === "question") {
    return (
      <>
        <h4 className="elh">
          <ListChecks size={15} />
          {t("el.qTitle", { agent: agentName })}
        </h4>
        <div className="qs">{t("el.qSub")}</div>
      </>
    );
  }
  if (el.mode === "secret") {
    return (
      <>
        <h4 className="elh">
          <KeyRound size={15} />
          {t("el.secTitle", { agent: agentName })}
        </h4>
        <div className="qs">{t("el.secSub")}</div>
        {el.message && <p className="elmsg">{el.message}</p>}
      </>
    );
  }
  return (
    <>
      <h4 className="elh">
        <Server size={15} />
        {t(el.mode === "url" ? "el.wantsLink" : "el.wantsForm", { server: el.server })}
      </h4>
      <div className="qs">{t("el.during", { agent: agentName })}</div>
      {el.message && <p className="elmsg">{el.message}</p>}
    </>
  );
}
