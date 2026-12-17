import "../../styles/29c-result-chart.css";
import { ChartBar, ChartColumn, ChartLine, ChartPie, WandSparkles } from "lucide-react";
import { useMemo, useState } from "react";
import type { DataSourceQueryResult } from "../../api";
import { t, type Key, uiLocale } from "../../i18n";
import { barPageSize, planChart, type ChartMode, type ChartPlan, type ChartPoint } from "../../lib/resultCharts";
import { hasResultFilters, resultPage } from "../../lib/resultRows";
import { CartesianPlot } from "./CartesianPlot";
import { ResultPager } from "./ResultPager";
import type { ResultState } from "./useResultState";

const modes = [
  ["auto", WandSparkles], ["line", ChartLine], ["column", ChartColumn], ["bar", ChartBar], ["pie", ChartPie],
] as const;

const names: Record<ChartMode | "number", Key> = {
  auto: "ds.plot.auto", line: "ds.plot.line", column: "ds.plot.column",
  bar: "ds.plot.bar", pie: "ds.plot.pie", number: "ds.plot.number",
};

const hints: Partial<Record<ChartMode, Key>> = {
  line: "ds.plot.lineHint", column: "ds.plot.columnHint", pie: "ds.plot.pieHint",
};

interface Props {
  res: DataSourceQueryResult;
  rows: unknown[][];
  state: ResultState;
  metrics: number[];
}

export function ResultChart({ res, rows, state, metrics }: Props) {
  const { options, change } = state;
  const chart = useMemo(() => planChart(res, rows, metrics, options), [res, rows, metrics, options]);
  if (!metrics.length) return <div className="ds-empty">{t("ds.res.noChart")}</div>;
  const { points, metric, dimension, kind, recommend, allowed } = chart;
  const selected = options.chartKind ?? "auto";
  const fallback = selected !== "auto" && !allowed[selected];
  const { page, start, rows: pagePoints } = resultPage(points, options.chartPage, barPageSize);
  const title = res.columns[metric].name;
  const plotKey = [metric, dimension, kind, page, options.filter, options.sortCol, options.ascending].join("/");
  return (
    <>
      <div className="ds-chart" ref={state.restore} onScroll={(e) => state.remember(e.currentTarget)}>
        <div className="ds-chart-ctrl">
          <div className="ds-plot-modes" role="group" aria-label={t("ds.plot.type")}>
            {modes.map(([mode, Icon]) => {
              const disabled = mode !== "auto" && !allowed[mode];
              return (
                <button key={mode} type="button" disabled={disabled} aria-label={t(names[mode])}
                  title={t(disabled ? hints[mode] ?? names[mode] : names[mode])}
                  aria-pressed={mode === (fallback ? "auto" : selected)} onClick={() => change({ chartKind: mode })}>
                  <Icon size={14} aria-hidden />
                  <span>{t(names[mode])}{mode === "auto" && (fallback || selected === "auto") && " · " + t(names[recommend])}</span>
                </button>
              );
            })}
          </div>
          <div className="ds-plot-fields">
            <label>{t("ds.res.dimCol")}
              <select value={dimension} onChange={(e) => change({ dimension: Number(e.target.value) })}>
                <option value={-1}>{t("ds.res.rowNumber")}</option>
                {chart.dimensions.map((i) => <option key={i} value={i}>{res.columns[i].name}</option>)}
              </select>
            </label>
            <label>{t("ds.res.valCol")}
              <select value={metric} onChange={(e) => {
                const idx = Number(e.target.value);
                change({ metric: idx, dimension: idx === dimension ? undefined : options.dimension });
              }}>
                {metrics.map((i) => <option key={i} value={i}>{res.columns[i].name}</option>)}
              </select>
            </label>
          </div>
        </div>
        {fallback && <div className="ds-plot-note" role="status">{t("ds.plot.fallback", { type: t(names[kind]) })}</div>}
        {chart.partial && <div className="ds-plot-note">{t("ds.plot.partial")}</div>}
        {chart.mixedUnits && <div className="ds-plot-note">{t("ds.plot.units")}</div>}
        {hasResultFilters(options) && <div className="ds-plot-note">{t("ds.plot.filtered", { n: points.length })}</div>}
        {points.every((p) => p.value == null) ? <div className="ds-empty">{t("ds.plot.missing")}</div>
          : kind === "number" ? (
            <div className="ds-plot-number">
              <span>{dimension < 0 ? title : points[0].label + " · " + title}</span>
              <b>{points[0].labelValue}</b>
            </div>
          ) : kind === "pie" ? <Pie key={plotKey} chart={chart} title={title} />
            : kind === "bar" ? <Bars chart={chart} pagePoints={pagePoints} />
              : <CartesianPlot key={plotKey} chart={chart} title={title} />}
      </div>
      {kind === "bar" && <ResultPager start={start} end={start + pagePoints.length} total={points.length}
        page={page} change={(chartPage) => change({ chartPage })} />}
    </>
  );
}

// Positive and negative bars share one zero line, including across pages.
function Bars({ chart: { points, low, high }, pagePoints }: { chart: ChartPlan; pagePoints: ChartPoint[] }) {
  const range = high - low || 1;
  const zero = -low / range * 100;
  const chars = points.reduce((max, p) => Math.max(max, p.labelValue.length), 2);
  return (
    <div className="ds-bars">
      {pagePoints.map(({ label, value, labelValue }, i) => {
        const width = Math.abs(value ?? 0) / range * 100;
        const negative = value != null && value < 0;
        return (
          <div key={i} className="ds-barrow">
            <span className="ds-barlbl" title={label}>{label}</span>
            <span className="ds-bartrk">
              <i className={negative ? "negative" : ""} style={{ marginLeft: (negative ? zero - width : zero) + "%", width: width + "%" }} />
            </span>
            <span className="ds-barval" style={{ width: chars + "ch" }}>{labelValue}</span>
          </div>
        );
      })}
    </div>
  );
}

const colors = ["--accent", "--seg-tools", "--seg-skills", "--seg-messages", "--seg-memory", "--seg-toolio", "--ok", "--text2"];
const color = (i: number) => "var(" + colors[i] + ")";
function share(p: ChartPoint, total: number) {
  const fraction = (p.value ?? 0) / total;
  if (fraction > 0 && fraction < 0.0001) return "<0.01%";
  if (fraction < 1 && fraction > 0.9999) return ">99.99%";
  return fraction.toLocaleString(uiLocale(), { style: "percent", maximumFractionDigits: 2 });
}

function Pie({ chart: { points, total }, title }: { chart: ChartPlan; title: string }) {
  const [index, setIndex] = useState<number | null>(null);
  const active = index == null ? null : points[index];
  // Do not print a rounded sum for DECIMAL or 64-bit amounts.
  const exact = Number.isSafeInteger(total) && points.every((p) => Number.isSafeInteger(p.value) && !p.labelValue.includes("."));
  const slices = points.map((p, i) => ({
    size: (p.value ?? 0) / total * 100,
    offset: points.slice(0, i).reduce((sum, prev) => sum + (prev.value ?? 0), 0) / total * 100,
  }));
  return (
    <div className="ds-pie" onPointerLeave={() => setIndex(null)}>
      <div className="ds-ring" aria-hidden>
        <svg viewBox="0 0 160 160">
          {slices.map(({ size, offset }, i) => size > 0 && (
            <circle key={i} cx="80" cy="80" r="65" fill="none" stroke={color(i)}
              strokeWidth={index === i ? 28 : 24} pathLength={100}
              strokeDasharray={`${size} ${100 - size}`} strokeDashoffset={-offset} transform="rotate(-90 80 80)"
              opacity={index == null || i === index ? 1 : 0.55} onPointerEnter={() => setIndex(i)} />
          ))}
        </svg>
        <div><span>{active?.label ?? t("ds.plot.total")}</span>
          <b>{active ? share(active, total) : exact ? total.toLocaleString(uiLocale()) : "100%"}</b>
        </div>
      </div>
      <div className="ds-pie-labels" role="group" aria-label={title}>
        {points.map((p, i) => (
          <button key={i} type="button" aria-pressed={index === i} onFocus={() => setIndex(i)} onBlur={() => setIndex(null)}
            onPointerEnter={() => setIndex(i)} onClick={() => setIndex(i)} onKeyDown={(e) => { if (e.key === "Escape") setIndex(null); }}>
            <i style={{ background: color(i) }} />
            <span title={p.label}>{p.label}</span>
            <b>{p.labelValue}</b>
            <span>{share(p, total)}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
