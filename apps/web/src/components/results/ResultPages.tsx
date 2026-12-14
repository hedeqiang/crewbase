import { ResultPager } from "./ResultPager";
import type { DataSourceQueryResult } from "../../api";
import { t } from "../../i18n";
import type { LogProjection } from "../../lib/logEntries";
import { formatLogJSON } from "../../lib/logJSON";
import { resultPage } from "../../lib/resultRows";
import { ResultChart } from "./ResultChart";
import type { ResultState } from "./useResultState";

interface PageProps {
  res: DataSourceQueryResult;
  rows: unknown[][];
  state: ResultState;
  metrics: number[];
  logs: LogProjection | null;
}

/** Limit the work per render, while keeping every matching row reachable. */
export function ResultPages({ res, rows, metrics, state, logs }: PageProps) {
  const { options, change } = state;
  if (options.view === "chart") return <ResultChart res={res} rows={rows} metrics={metrics} state={state} />;
  const size = 100;
  const { start, rows: slice, page } = resultPage(rows, options.jsonPage, size);
  const end = start + slice.length;
  // Use one representation for the entire selection, even across pages.
  // A mixed stream always keeps every original field.
  const bodies = logs && rows.every((row) => logs.byRow.get(row)?.json);
  const bodyJSON = bodies && !options.includeMetadata
    ? "[" + slice.map((row) => logs.byRow.get(row)!.raw).join(",") + "]" : null;
  const scrollProps = {
    ref: state.restore,
    onScroll: (e: React.UIEvent<HTMLElement>) => state.remember(e.currentTarget),
  };
  return (
    <>
      {bodies && (
        <label className="ds-json-scope">
          <input type="checkbox" checked={!!options.includeMetadata} onChange={(e) => change({ includeMetadata: e.target.checked })} />
          {t("ds.res.includeMeta")}
        </label>
      )}
      <pre className="ds-json" key={page} {...scrollProps}>
        {bodyJSON ? (formatLogJSON(bodyJSON)?.pretty ?? bodyJSON)
          : JSON.stringify(slice.map((row) => Object.fromEntries(res.columns.map((c, i) => [c.name, row[i]]))), null, 2)}
      </pre>
      <ResultPager start={start} end={end} page={page} total={rows.length} change={(jsonPage) => change({ jsonPage })} />
    </>
  );
}
