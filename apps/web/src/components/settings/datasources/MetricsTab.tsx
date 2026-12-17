import { useState } from "react";
import { ArrowRight, ChartLine } from "lucide-react";
import { DataSourcesAPI, type AgentView, type BusinessMetric, type DataSourceView, type MetricReport, type MetricAlert, type MetricAlertStates } from "../../../api";
import { t, type Key, uiLocale } from "../../../i18n";
import { usePolling } from "../../../lib/usePolling";
import { useStore, toastError } from "../../../store";

export function MetricFields({ metric: m, change }: { metric?: BusinessMetric; change: (value?: BusinessMetric) => void }) {
  return (
    <>
      <label className="small">
        <input type="checkbox" checked={!!m} onChange={(e) => change(e.target.checked ? { name: "", owner: "", definition: "", kind: "rate", dimension: "", unit: "%" } : undefined)} />
        {" "}{t("ds.metric.enable")}
      </label>
      {m && <>
        <div className="ds-inlineform-row">
          {(["name", "owner", "dimension", "alias"] as const).map((key) => (
            <label className="small" key={key}>
              {t(`ds.metric.${key}`)}
              <input className="fi" value={key === "alias" ? m.aliases?.join(",") ?? "" : m[key]}
                onChange={(e) => change(key === "alias" ? { ...m, aliases: e.target.value.split(/[,，]/) } : { ...m, [key]: e.target.value })} />
            </label>
          ))}
          <label className="small">{t("ds.metric.kind")}
            <select className="fi" value={m.kind} onChange={(e) => change({ ...m, kind: e.target.value as BusinessMetric["kind"], unit: e.target.value === "rate" ? "%" : "" })}>
              <option value="rate">{t("ds.metric.rate")}</option>
              <option value="sum">{t("ds.metric.sum")}</option>
            </select>
          </label>
          {m.kind === "sum" && <label className="small">{t("ds.metric.unit")}<input className="fi" value={m.unit} onChange={(e) => change({ ...m, unit: e.target.value })} /></label>}
        </div>
        <label className="small">{t("ds.metric.definition")}<textarea className="fi" value={m.definition} onChange={(e) => change({ ...m, definition: e.target.value })} /></label>
        <div className="small muted">{t("ds.metric.contract")} <code>day, segment, {m.kind === "rate" ? "numerator, denominator" : "value"}</code></div>
      </>}
    </>
  );
}

const fmt = (v: number, signed = false) => (signed && v > 0 ? "+" : "") + v.toLocaleString(uiLocale(), { maximumFractionDigits: 2 });

function Trend({ report: r }: { report: MetricReport }) {
  const [hover, setHover] = useState<number>();
  const values = r.points.map((p) => p.value);
  const lo = Math.min(...values), hi = Math.max(...values);
  const pad = (hi - lo || 1) * 0.15;
  const x = (i: number) => 64 + (i / (values.length - 1)) * 542;
  const y = (v: number) => 170 - 148 * (v - lo + pad) / (hi - lo + pad * 2);
  const active = hover ?? values.length - 1;
  const p = r.points[active];
  const line = values.map((v, i) => x(i) + "," + y(v)).join(" ");
  return (
    <section className="ds-metric-trend">
      <div className="ds-metric-row">
        <b>{t("ds.metric.trend")}</b>
        <span>{p.day} · {fmt(p.value)}{r.metric.unit} {p.denominator && `(${p.numerator}/${p.denominator})`}</span>
      </div>
      <svg viewBox="0 0 632 204" role="group" aria-label={t("ds.metric.trend")} onPointerLeave={() => setHover(undefined)}>
        {(lo === hi ? [lo] : [lo, (lo + hi) / 2, hi]).map((v) => <g key={v}>
          <line x1="64" x2="606" y1={y(v)} y2={y(v)} stroke="var(--border)" strokeDasharray="4 4" />
          <text x="55" y={y(v) + 4} textAnchor="end">{Math.abs(v) >= 100000 ? v.toExponential(1) : fmt(v)}</text>
        </g>)}
        <polygon points={`64,170 ${line} 606,170`} fill="var(--accent)" opacity="0.08" />
        <polyline points={line} fill="none" stroke="var(--accent)" strokeWidth="2.5" strokeLinejoin="round" />
        <line x1={x(active)} x2={x(active)} y1="15" y2="170" stroke="var(--accent)" opacity="0.45" />
        {r.points.map((point, i) => (
          <g key={point.day} onPointerEnter={() => setHover(i)} onFocus={() => setHover(i)} onBlur={() => setHover(undefined)} tabIndex={0}
            aria-label={point.day + " " + fmt(point.value) + r.metric.unit}>
            <rect x={x(i) - Math.min(18, 270 / (values.length - 1))} y="12" width={Math.min(36, 540 / (values.length - 1))} height="160" fill="transparent" />
            <circle cx={x(i)} cy={y(point.value)} r={active === i ? 5 : 3} stroke="var(--accent)" strokeWidth="2" fill={active === i ? "var(--accent)" : "var(--surface)"} />
            {(i === values.length - 1 || (i % Math.ceil(values.length / 7) === 0 && values.length - 1 - i >= Math.ceil(values.length / 12))) &&
              <text x={x(i)} y="194" textAnchor="middle">{point.day.slice(5)}</text>}
          </g>
        ))}
      </svg>
      <details><summary>{t("ds.metric.data")}</summary>
        {r.points.map((point) => <div key={point.day} className="ds-metric-row"><span>{point.day}</span><span>{fmt(point.value)}{r.metric.unit} {point.denominator && `(${point.numerator}/${point.denominator})`}</span></div>)}
      </details>
    </section>
  );
}

function Results({ report: r }: { report: MetricReport }) {
  const m = r.metric;
  const rate = m.kind === "rate";
  const latest = r.points[r.points.length - 1];
  const max = Math.max(...r.contributions.map((v) => Math.abs(v.impact))) || 1;
  return <>
    <header>
      <div className="ds-metric-row"><b>{m.name}</b><span className="small muted">{latest.day} · UTC+8</span></div>
      <div className="ds-metric-score"><strong>{fmt(latest.value)}{m.unit}</strong>
        <span>{t("ds.metric.delta")} {fmt(r.delta, true)} {rate ? t("ds.metric.pp") : m.unit}</span>
      </div>
      <div className="small muted">{m.definition} · {m.owner}</div>
    </header>
    <Trend report={r} />
    <section>
      <b>{t("ds.metric.contribution")} · {rate ? t("ds.metric.pp") : m.unit}</b>
      <div className="ds-metric-table"><table>
        <thead><tr><th>{m.dimension}</th><th>{t("ds.metric.prev")}</th><th>{t("ds.metric.last")}</th>
          {rate && <><th>{t("ds.metric.within")}</th><th>{t("ds.metric.mix")}</th></>}
          <th>{t("ds.metric.contribution")}</th></tr></thead>
        <tbody>{r.contributions.map((v) => <tr key={v.segment}>
          <td>{v.segment}</td><td>{fmt(v.previous)}{m.unit}</td><td>{fmt(v.current)}{m.unit}</td>
          {rate && <><td>{fmt(v.within, true)}</td><td>{fmt(v.mix, true)}</td></>}
          <td><span className="ds-impact" style={{ width: Math.abs(v.impact) * 52 / max }} />{fmt(v.impact, true)}</td>
        </tr>)}</tbody>
      </table></div>
      <span className="small muted">{t("ds.metric.note")}</span>
    </section>
    <div className="ds-metric-advice"><b>{t("ds.metric.model")}</b> · {r.advice ?? t("ds.metric.noModel")}
      {r.model && <div className="small muted">{r.model}</div>}
    </div>
    <footer className="small muted">{t("ds.metric.revision")} {r.revision} · {t("ds.metric.evidence")} {r.evidence}</footer>
  </>;
}

export function MetricsTab({ ds, agents, manage }: { ds: DataSourceView; agents: AgentView[]; manage: () => void }) {
  const metrics = (ds.verified ?? []).flatMap((q) => q.metric ? [q.metric] : []);
  const eligible = agents.filter((a) => a.kind !== "chat" && (!ds.agents?.length || ds.agents.includes(a.id)));
  const watches = (ds.verified ?? []).filter((q) => q.alert && q.metric);
  const [states, setStates] = useState<MetricAlertStates>({});
  usePolling(async () => setStates(await DataSourcesAPI.metricAlerts(ds.id)), 15000, { enabled: watches.length > 0 });
  const [agent, setAgent] = useState("");
  const selected = eligible.find((a) => a.id === agent)?.id ?? eligible[0]?.id;
  const [question, setQuestion] = useState(metrics[0]?.name ?? "");
  const [report, setReport] = useState<MetricReport>();
  const [busy, setBusy] = useState(false);
  const ready = !!selected && ds.enabled;
  const ask = async () => {
    if (busy || !ready || !question.trim()) return;
    setBusy(true);
    setReport(undefined);
    try {
      setReport(await DataSourcesAPI.ask(ds.id, selected, question.trim()));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="ds-metrics">
      <div className="ds-metric-row">
        <b><ChartLine size={16} /> {t("ds.metric.tab")}</b>
        <button className="btn sm" onClick={manage}>{t("ds.metric.manage")} <ArrowRight size={12} /></button>
      </div>
      {metrics.length === 0 ? <div className="small muted">{t("ds.metric.empty")}</div> : <>
        <form className="ds-metric-form" onSubmit={(e) => { e.preventDefault(); void ask(); }}>
          <select className="fi" disabled={busy} value={selected ?? ""} aria-label={t("ds.metric.agent")} onChange={(e) => { setAgent(e.target.value); setReport(undefined); }}>
            {eligible.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
          </select>
          <input className="fi" value={question} disabled={busy} aria-label={t("ds.metric.prompt")} placeholder={t("ds.metric.prompt")} onChange={(e) => { setQuestion(e.target.value); setReport(undefined); }} />
          <button className="btn pri" disabled={busy || !ready || !question.trim()}>{t(busy ? "ds.metric.busy" : "ds.metric.ask")}</button>
        </form>
        <div className="ds-metric-options">{metrics.map((m) => <button type="button" className="btn sm" key={m.name} disabled={busy} title={m.definition}
          onClick={() => { setQuestion(m.name); setReport(undefined); }}>{m.name}</button>)}</div>
        <div className="small muted">{t(ready ? "ds.metric.hint" : "ds.metric.noAgent")}</div>
        {watches.map(({ id, alert, metric }) => {
          if (!alert || !metric) return null;
          const row = states[id];
          return <div className="ds-metric-row ds-metric-alert" key={id}>
            <span>{metric.name} · {t(`ds.metric.${alert.rule}`)} {alert.threshold} {alertUnit(alert, metric)} · {alert.at} UTC+8</span>
            <b>{row?.day} {t(`ds.metric.${row?.status || "waiting"}` as Key)}</b>
          </div>;
        })}
        {ready && report && <Results key={report.evidence} report={report} />}
      </>}
    </section>
  );
}

function alertUnit(a: MetricAlert, m: BusinessMetric) {
  return m.kind === "rate" && (a.rule === "drop" || a.rule === "rise") ? t("ds.metric.pp") : m.unit;
}

export function AlertFields({ ds, metric, alert: a, change }: { ds: DataSourceView; metric: BusinessMetric; alert?: MetricAlert; change: (v?: MetricAlert) => void }) {
  const agents = useStore((s) => s.agents);
  const eligible = Object.values(agents).filter((agent) => agent.kind !== "chat" && (!ds.agents?.length || ds.agents.includes(agent.id)));
  return <>
    <label className="small">
      <input type="checkbox" checked={!!a} onChange={(e) => change(e.target.checked ? { agent: eligible[0]?.id ?? "", at: "09:00", rule: "drop", threshold: 5 } : undefined)} />
      {" "}{t("ds.metric.watch")}
    </label>
    {a && <>
      <div className="ds-inlineform-row">
        <label className="small">{t("ds.metric.agent")}
          <select className="fi" value={a.agent} onChange={(e) => change({ ...a, agent: e.target.value })}>
            {!eligible.some((v) => v.id === a.agent) && <option value={a.agent}>{t("ds.metric.noAgent")}</option>}
            {eligible.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}
          </select>
        </label>
        <label className="small">{t("ds.metric.time")}
          <input className="fi" type="time" value={a.at} onChange={(e) => change({ ...a, at: e.target.value })} />
        </label>
        <label className="small">{t("ds.metric.rule")}
          <select className="fi" value={a.rule} onChange={(e) => change({ ...a, rule: e.target.value as MetricAlert["rule"] })}>
            {(["below", "above", "drop", "rise"] as const).map((k) => <option key={k} value={k}>{t(`ds.metric.${k}`)}</option>)}
          </select>
        </label>
        <label className="small">{t("ds.metric.threshold")} · {alertUnit(a, metric)}
          <input className="fi" type="number" step="any" value={Number.isFinite(a.threshold) ? a.threshold : ""} onChange={(e) => change({ ...a, threshold: e.target.valueAsNumber })} />
        </label>
        {metric.kind === "rate" && <label className="small">{t("ds.metric.min")}
          <input className="fi" type="number" min="0" step="1" value={a.minSamples ?? ""} onChange={(e) => change({ ...a, minSamples: Number(e.target.value) })} />
        </label>}
      </div>
      <span className="small muted">{t("ds.metric.watchHelp")}</span>
    </>}
  </>;
}
