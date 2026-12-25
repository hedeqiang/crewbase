import { ResultPager } from "./ResultPager";
import type { DataSourceQueryResult } from "../../api";
import { t } from "../../i18n";
import type { jsonSelection } from "../../lib/resultJSON";
import { resultPage } from "../../lib/resultRows";
import { ResultChart } from "./ResultChart";
import type { ResultState } from "./useResultState";

interface PageProps {
  res: DataSourceQueryResult;
  rows: unknown[][];
  state: ResultState;
  metrics: number[];
  json?: ReturnType<typeof jsonSelection>;
}

/** Limit the work per render, while keeping every matching row reachable. */
export function ResultPages({ res, rows, metrics, state, json }: PageProps) {
  const { options, change } = state;
  if (!json) return <ResultChart res={res} rows={rows} metrics={metrics} state={state} />;
  const size = 100;
  const { start, rows: slice, page } = resultPage(rows, options.jsonPage, size);
  const end = start + slice.length;
  const scrollProps = {
    ref: state.restore,
    onScroll: (e: React.UIEvent<HTMLElement>) => state.remember(e.currentTarget),
  };
  return (
    <>
      {json.bodies && (
        <label className="ds-json-scope">
          <input type="checkbox" checked={!!options.includeMetadata} onChange={(e) => change({ includeMetadata: e.target.checked })} />
          {t("ds.res.includeMeta")}
        </label>
      )}
      <pre className="ds-json" key={page} {...scrollProps}>
        {json.text(slice)}
      </pre>
      <ResultPager start={start} end={end} page={page} total={rows.length} change={(jsonPage) => change({ jsonPage })} />
    </>
  );
}
