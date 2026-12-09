import "../../styles/27-terminal-trace.css";
import { useEffect, useMemo, useRef, useState } from "react";
import { Activity, Check, ChevronDown, ChevronRight, CircleX, Cpu, Wrench } from "lucide-react";
import { t } from "../../i18n";
import { argsPreview, type TurnPart, type TurnStats } from "../../projection";
import { toolLabel } from "./steps";

interface TraceSpan {
  id: string;
  kind: "think" | "tool";
  label: string;
  detail: string;
  startMs: number;
  durMs: number;
  ok: boolean;
}

function fmtDur(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return "0ms";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)}s`;
  const m = Math.floor(ms / 60_000);
  const s = Math.round((ms % 60_000) / 1000);
  return `${m}m${s}s`;
}

export function TurnTrace({
  parts,
  stats,
  turnStart,
}: {
  parts: TurnPart[];
  stats?: TurnStats;
  turnStart: string;
}) {
  const [open, setOpen] = useState(false);
  const panelRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (open) {
      panelRef.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
    }
  }, [open]);

  const trace = useMemo(() => {
    const t0 = Date.parse(turnStart) || 0;
    const spans: TraceSpan[] = [];
    let thinkMs = 0;
    let toolMs = 0;
    let toolCount = 0;
    let errCount = 0;
    let maxEnd = t0;

    for (let pi = 0; pi < parts.length; pi++) {
      const p = parts[pi];
      if (p.k === "msg" && p.it.thinking) {
        const ms = p.it.tookMs ?? 0;
        const endTs = Date.parse(p.it.time) || maxEnd;
        const stTs = Math.max(t0, endTs - ms);
        if (ms > 0) {
          thinkMs += ms;
          spans.push({
            id: `think-${pi}-${p.it.id}`,
            kind: "think",
            label: t("trace.thinking"),
            detail: p.it.thinking.slice(0, 60).replace(/\s+/g, " "),
            startMs: Math.max(0, stTs - t0),
            durMs: ms,
            ok: true,
          });
          if (endTs > maxEnd) maxEnd = endTs;
        }
      } else if (p.k === "steps") {
        for (const s of p.steps) {
          const st = Date.parse(s.time) || maxEnd;
          const en = s.doneAt ? Date.parse(s.doneAt) : st;
          const dur = Math.max(1, en - st);
          toolCount++;
          toolMs += dur;
          const isErr = !!s.result?.isError;
          if (isErr) errCount++;
          if (en > maxEnd) maxEnd = en;
          spans.push({
            id: `step-${s.call.id}`,
            kind: "tool",
            label: toolLabel(s.call.name) || s.call.name,
            detail: argsPreview(s.call.args).slice(0, 60),
            startMs: Math.max(0, st - t0),
            durMs: dur,
            ok: !isErr,
          });
        }
      }
    }

    if (spans.length === 0) return null;
    const llmMs = (stats?.steps ?? []).reduce((acc, st) => acc + (st.ms ?? 0), 0);
    const spanTotal = Math.max(1, maxEnd - t0, thinkMs + toolMs);
    const totalMs = Math.max(spanTotal, llmMs + toolMs);
    return { spans, thinkMs, toolMs, toolCount, errCount, totalMs };
  }, [parts, stats, turnStart]);

  if (!trace) return null;

  const modelMs = Math.max(0, trace.totalMs - trace.toolMs);
  const thinkPct = Math.round((modelMs / Math.max(1, trace.totalMs)) * 100);
  const toolPct = Math.max(0, 100 - thinkPct);

  return (
    <div className="trace-box">
      <button
        type="button"
        className={"trace-pill" + (open ? " on" : "") + (trace.errCount > 0 ? " has-err" : "")}
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        title={t("trace.toggleTitle")}
      >
        <Activity size={12} />
        <span>{fmtDur(trace.totalMs)}</span>
        <span className="trace-sep">·</span>
        <span>{t("trace.toolsN", { n: trace.toolCount })}</span>
        {trace.errCount > 0 && (
          <span className="trace-err-dot">{t("trace.errsN", { n: trace.errCount })}</span>
        )}
        {open ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
      </button>

      {open && (
        <div ref={panelRef} className="trace-panel">
          <div className="trace-kpis">
            <div className="trace-kpi">
              <span className="trace-kpi-l">{t("trace.total")}</span>
              <b className="mono">{fmtDur(trace.totalMs)}</b>
            </div>
            <div className="trace-kpi">
              <span className="trace-kpi-l">{t("trace.modelThink")}</span>
              <b className="mono">{fmtDur(modelMs)}</b>
            </div>
            <div className="trace-kpi">
              <span className="trace-kpi-l">{t("trace.toolTime")}</span>
              <b className="mono">{fmtDur(trace.toolMs)}</b>
            </div>
            <div className="trace-kpi">
              <span className="trace-kpi-l">{t("trace.steps")}</span>
              <b className="mono">{trace.spans.length}</b>
            </div>
          </div>

          <div className="trace-stack-wrap">
            <div className="trace-stack" aria-hidden>
              <div className="trace-seg model" style={{ width: `${thinkPct}%` }} />
              <div className="trace-seg tool" style={{ width: `${toolPct}%` }} />
            </div>
            <div className="trace-legend">
              <span>
                <i className="dot model" />
                {t("trace.modelThink")} {thinkPct}%
              </span>
              <span>
                <i className="dot tool" />
                {t("trace.toolTime")} {toolPct}%
              </span>
            </div>
          </div>

          <div className="trace-wf">
            {trace.spans.map((sp) => {
              const leftPct = Math.min(96, Math.max(0, (sp.startMs / trace.totalMs) * 100));
              const widthPct = Math.max(2, Math.min(100 - leftPct, (sp.durMs / trace.totalMs) * 100));
              return (
                <div key={sp.id} className={"trace-row" + (sp.ok ? "" : " bad")}>
                  <div className="trace-lbl">
                    {sp.kind === "think" ? (
                      <Cpu size={12} className="trace-ico model" />
                    ) : sp.ok ? (
                      <Wrench size={12} className="trace-ico tool" />
                    ) : (
                      <CircleX size={12} className="trace-ico bad" />
                    )}
                    <span className="trace-name">{sp.label}</span>
                    {sp.detail && <span className="trace-det mono">{sp.detail}</span>}
                  </div>
                  <div className="trace-track">
                    <div
                      className={"trace-bar " + (sp.ok ? sp.kind : "bad")}
                      style={{ left: `${leftPct}%`, width: `${widthPct}%` }}
                    />
                  </div>
                  <div className="trace-dur mono">
                    {sp.ok ? <Check size={11} className="okc" /> : <CircleX size={11} className="errc" />}
                    <span>{fmtDur(sp.durMs)}</span>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
