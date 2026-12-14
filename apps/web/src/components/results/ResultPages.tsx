import { ChevronLeft, ChevronRight } from "lucide-react";
import type { DataSourceQueryResult } from "../../api";
import { t } from "../../i18n";
import type { LogProjection } from "../../lib/logEntries";
import { formatLogJSON } from "../../lib/logJSON";
import { cellText, displayCell, pickDefaultMetricCol, resultPage } from "../../lib/resultRows";
import type { ResultState } from "./useResultState";

interface PageProps {
  res: DataSourceQueryResult;
  rows: unknown[][];
  state: ResultState;
  numeric: number[];
  logs: LogProjection | null;
}

/** Limit the work per render, while keeping every matching row reachable. */
export function ResultPages({ res, rows, numeric, state, logs }: PageProps) {
  const { options, change } = state;
  const json = options.view === "json";
  const pageKey = json ? "jsonPage" : "chartPage";
  const size = json ? 100 : 20;
  const { start, rows: slice, page } = resultPage(rows, options[pageKey], size);
  const end = start + slice.length;
  // Use one representation for the entire selection, even across pages.
  // A mixed stream always keeps every original field.
  const bodies = json && logs && rows.every((row) => logs.byRow.get(row)?.json);
  const bodyJSON = bodies && !options.includeMetadata
    ? "[" + slice.map((row) => logs.byRow.get(row)!.raw).join(",") + "]" : null;
  const scrollProps = {
    ref: state.restore,
    onScroll: (e: React.UIEvent<HTMLElement>) => state.remember(e.currentTarget),
  };
  if (!json && !numeric.length) return <div className="ds-empty">{t("ds.res.noChart")}</div>;
  const metric = options.metric ?? pickDefaultMetricCol(res.columns, numeric, res.query);
  const dimension = options.dimension ?? res.columns.findIndex((_, i) => !numeric.includes(i));
  // Only the geometry is approximate. Labels, sorting and downloads keep the exact value.
  const max = json ? 0 : Math.max(...slice.map((row) => Math.abs(Number(row[metric]))));

  return (
    <>
      {bodies && (
        <label className="ds-json-scope">
          <input type="checkbox" checked={!!options.includeMetadata} onChange={(e) => change({ includeMetadata: e.target.checked })} />
          {t("ds.res.includeMeta")}
        </label>
      )}
      {json ? (
        <pre className="ds-json" key={page} {...scrollProps}>
          {bodyJSON ? (formatLogJSON(bodyJSON)?.pretty ?? bodyJSON)
            : JSON.stringify(slice.map((row) => Object.fromEntries(res.columns.map((c, i) => [c.name, row[i]]))), null, 2)}
        </pre>
      ) : (
        <div className="ds-chart" key={page} {...scrollProps}>
          <div className="ds-chart-ctrl">
            <label>
              {t("ds.res.dimCol")}
              <select value={dimension} onChange={(e) => change({ dimension: Number(e.target.value) })}>
                <option value={-1}>{t("ds.res.rowNumber")}</option>
                {res.columns.map((c, i) => i !== metric && <option key={i} value={i}>{c.name}</option>)}
              </select>
            </label>
            <label>
              {t("ds.res.valCol")}
              <select value={metric} onChange={(e) => {
                const idx = Number(e.target.value);
                change({ metric: idx, dimension: idx === dimension ? -1 : dimension });
              }}>
                {numeric.map((i) => <option key={i} value={i}>{res.columns[i].name}</option>)}
              </select>
            </label>
          </div>
          <div className="ds-bars">
            {slice.map((row, i) => {
              const label = dimension === -1 ? `#${start + i + 1}` : cellText(row[dimension]);
              const value = row[metric];
              const width = max ? Math.abs(Number(value)) / max * 100 : 0;
              return (
                <div key={i} className="ds-barrow">
                  <span className="ds-barlbl" title={label}>{label}</span>
                  <span className="ds-bartrk">
                    <i className={Number(value) < 0 ? "negative" : ""} style={{ width: `${width}%` }} />
                  </span>
                  <span className="ds-barval">{displayCell(value)}</span>
                </div>
              );
            })}
          </div>
        </div>
      )}
      {rows.length > size && (
        <div className="ds-pages">
          <button type="button" className="ib" aria-label={t("ds.res.prevPage")} disabled={page === 0} onClick={() => change({ [pageKey]: page - 1 })}><ChevronLeft size={15} /></button>
          <span aria-live="polite">{t("ds.res.range", { start: start + 1, end, total: rows.length })}</span>
          <button type="button" className="ib" aria-label={t("ds.res.nextPage")} disabled={end >= rows.length} onClick={() => change({ [pageKey]: page + 1 })}><ChevronRight size={15} /></button>
        </div>
      )}
    </>
  );
}
