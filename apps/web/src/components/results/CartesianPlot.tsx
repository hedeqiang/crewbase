import { useEffect, useMemo, useRef, useState } from "react";
import { t, uiLocale } from "../../i18n";
import { chartTicks, type ChartPlan, type ChartPoint } from "../../lib/resultCharts";

function tickLabel(n: number) {
  return Math.abs(n) >= 1e6 || (n !== 0 && Math.abs(n) < 0.001)
    ? n.toExponential(2) : n.toLocaleString(uiLocale(), { maximumSignificantDigits: 5 });
}

function axisLabel(point: ChartPoint, rows: ChartPoint[], chars: number) {
  let s = point.label;
  if (point.time != null && /^\d{4}-\d\d-\d\d/.test(s)) {
    const start = rows[0].label, end = rows[rows.length - 1].label;
    if (s.length > 10 && start.slice(0, 10) === end.slice(0, 10)) s = s.slice(11, 19);
    else if (start.slice(0, 4) === end.slice(0, 4)) s = s.slice(5, 10);
  }
  const letters = Array.from(s);
  if (/\P{ASCII}/u.test(s)) chars = Math.max(2, Math.floor(chars * 0.6));
  return letters.length <= chars ? s : letters.slice(0, chars - 1).join("") + "…";
}

function layout(chart: ChartPlan, width: number, height: number) {
  const { points, kind, high, low, sequential } = chart;
  const line = kind === "line";
  const first = points[0].time ?? 0;
  const span = (points[points.length - 1].time ?? 0) - first;
  const bottom = height - 26, top = 12;
  const ticks = chartTicks(low, high, height < 145 ? 3 : 4);
  const min = ticks[0], max = ticks[ticks.length - 1];
  const left = Math.max(...ticks.map((v) => tickLabel(v).length)) * 7 + 12;
  const plot = Math.max(40, width - left - 9);
  const stride = plot / points.length;
  const y = (n: number) => bottom - (n - min) / (max - min) * (bottom - top);
  const xs = points.map((p, i) => left + (line
    ? plot * (sequential ? (p.time! - first) / span : i / (points.length - 1))
    : stride * (i + 0.5)));
  const labels: number[] = [];
  const minGap = Math.min(96, Math.max(52, plot / 8));
  for (let i = 0; i < xs.length; i++) {
    if (i > 0 && xs[i] - xs[labels[labels.length - 1]] < minGap) continue;
    if (i > 0 && i < xs.length - 1 && xs[xs.length - 1] - xs[i] < minGap) continue;
    labels.push(i);
  }
  const axis = labels.map((i) => {
    const text = axisLabel(points[i], points, Math.floor(minGap / 7));
    const half = Array.from(text).reduce((w, ch) => w + (ch.charCodeAt(0) > 127 ? 6 : 3.5), 0);
    // Keep the edge labels inside the plot without shifting their data points.
    return { i, text, x: Math.max(left + half, Math.min(xs[i], left + plot - half)) };
  });
  const path = line ? points.map(({ value }, i) => value == null ? ""
    : (points[i - 1]?.value == null ? "M" : "L") + xs[i] + "," + y(value)).join(" ") : "";
  return { bottom, top, left, plot, stride, y, xs, axis, ticks, path, line };
}

export function CartesianPlot({ chart, title }: { chart: ChartPlan; title: string }) {
  const box = useRef<HTMLDivElement>(null);
  const [{ width, height }, setSize] = useState({ width: 520, height: 196 });
  useEffect(() => {
    const observer = new ResizeObserver(([{ contentRect }]) => {
      setSize({ width: Math.max(200, Math.floor(contentRect.width)), height: Math.max(112, Math.floor(contentRect.height)) });
    });
    observer.observe(box.current!);
    return () => observer.disconnect();
  }, []);
  const { points } = chart;
  const [hovered, setHovered] = useState<number>();
  const { top, bottom, left, plot, stride, y, xs, axis, ticks, path, line } = useMemo(
    () => layout(chart, width, height), [chart, width, height],
  );
  const current = Math.min(hovered ?? (line ? points.length - 1 : 0), points.length - 1);
  const focus = points[current];
  const description = focus.label + " · " + title + " " + (focus.value == null ? t("ds.plot.null") : focus.labelValue);
  const bar = Math.min(58, stride * 0.62);
  function pick(e: React.PointerEvent<SVGSVGElement>) {
    const rect = e.currentTarget.getBoundingClientRect();
    const x = (e.clientX - rect.left) * width / rect.width;
    let lo = 0, hi = xs.length - 1;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (x > (xs[mid] + xs[mid + 1]) / 2) lo = mid + 1;
      else hi = mid;
    }
    setHovered(lo);
  }
  return (
    <>
      <div className="ds-xy-value" title={description}>
        <span>{focus.label}</span><b>{focus.value == null ? t("ds.plot.null") : focus.labelValue}</b>
      </div>
      <div className="ds-xy" ref={box}>
        <svg viewBox={`0 0 ${width} ${height}`} role="slider" tabIndex={0} aria-label={title}
          aria-valuemin={1} aria-valuemax={points.length} aria-valuenow={current + 1} aria-valuetext={description}
          onPointerDown={pick} onPointerMove={pick} onKeyDown={(e) => {
            const moves: Record<string, number> = { ArrowLeft: current - 1, ArrowDown: current - 1, ArrowRight: current + 1, ArrowUp: current + 1, Home: 0, End: points.length - 1 };
            if (moves[e.key] == null) return;
            e.preventDefault();
            setHovered(Math.max(0, Math.min(moves[e.key], points.length - 1)));
          }}>
          {ticks.map((tick, i) => (
            <g key={i}>
              <line x1={left} x2={left + plot} y1={y(tick)} y2={y(tick)} stroke="var(--border2)" strokeDasharray="3 4" />
              <text x={left - 8} y={y(tick) + 4} textAnchor="end">{tickLabel(tick)}</text>
            </g>
          ))}
          <line x1={left} x2={left + plot} y1={y(0)} y2={y(0)} stroke="var(--muted)" opacity=".5" />
          {axis.map(({ i, x, text }) => (
            <text key={i} x={x} y={height - 6} textAnchor="middle">{text}</text>
          ))}
          {line ? (
            <>
              <path d={path} stroke="var(--accent)" fill="none" strokeWidth={2.3} strokeLinejoin="round" strokeLinecap="round" />
              <line x1={xs[current]} x2={xs[current]} y1={top} y2={bottom} stroke="var(--accent)" strokeDasharray="3 3" opacity=".6" />
              {points.length <= 60 && points.map((p, i) => p.value != null &&
                <circle key={i} cx={xs[i]} cy={y(p.value)} r="2.5" fill="var(--accent)" />)}
              {focus.value != null && <circle cx={xs[current]} cy={y(focus.value)} r="5" fill="var(--accent)" stroke="var(--surface)" strokeWidth="2" />}
            </>
          ) : points.map(({ value }, i) => value != null && (
            <rect key={i} x={xs[i] - bar / 2} y={Math.min(y(value), y(0))} width={bar}
              height={Math.abs(y(value) - y(0))} rx={Math.min(4, bar / 5)}
              fill={value < 0 ? "var(--amber)" : "var(--accent)"} opacity={current === i ? 1 : 0.67} />
          ))}
        </svg>
      </div>
    </>
  );
}
