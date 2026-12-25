import "../styles/29b-result-viewer.css";
import { useMemo, useState, type ReactNode } from "react";
import { BarChart3, FileJson, ListTree, Logs, Maximize2, Search, Table2, X } from "lucide-react";
import type { DataSourceQueryResult } from "../api";
import { t } from "../i18n";
import { isLogResult, resultRowsLabel, resultWarning } from "../lib/dataResults";
import { filterLogs, projectLogs } from "../lib/logEntries";
import { chartMetrics } from "../lib/resultCharts";
import { jsonSelection } from "../lib/resultJSON";
import { clearFilters, hasResultFilters, numericColumns, selectRows } from "../lib/resultRows";
import { Dialog, DialogTitle } from "./Dialog";
import { DriverBadge } from "./DriverBadge";
import { ResultActions } from "./results/ResultActions";
import { ResultLogs } from "./results/ResultLogs";
import { ResultPages } from "./results/ResultPages";
import { ResultTable } from "./results/ResultTable";
import { useResultState, type ResultState } from "./results/useResultState";

interface Props {
  res: DataSourceQueryResult;
  defaultQuestion?: string;
  emptyHint?: ReactNode;
  onSavedVerified?: () => void;
}

const PREVIEW_ROWS = 5;
const views = [
  { name: "logs", icon: Logs, label: "ds.res.logView" },
  { name: "table", icon: Table2, label: "ds.res.table" },
  { name: "chart", icon: BarChart3, label: "ds.res.chart" },
  { name: "json", icon: FileJson, label: "ds.res.json" },
  { name: "explain", icon: ListTree, label: "ds.res.explain" },
] as const;

/** Playground queries have their own lifetime. The chat owns its state one
 *  level higher so the same panel can move between preview and dialog. */
interface PlaygroundProps extends Props {
  runLabel: string;
  issuesOnly: boolean;
  editButton: ReactNode;
  restoreConditions?: () => void;
}

export function DataResultView({ runLabel, issuesOnly, editButton, restoreConditions, ...props }: PlaygroundProps) {
  const [large, setLarge] = useState(false);
  const state = useResultState(props.res.resultId ?? props.res.datasourceId, props.res, issuesOnly);
  const panel = <ResultPanel {...props} state={state} />;
  const stale = restoreConditions && (
    <div role="status" className="ds-stale">
      <span>{t("ds.playStale")}</span>
      <button type="button" className="btn sm ghost" onClick={restoreConditions}>{t("ds.playRestore")}</button>
    </div>
  );
  return (
    <>
      <div className="ds-run">
        <span>{runLabel}</span>
        {editButton}
        <button type="button" className="btn sm ghost" onClick={() => setLarge(true)} aria-haspopup="dialog">
          <Maximize2 size={14} />{t("ds.res.enlarge")}
        </button>
      </div>
      {large ? (
        <Dialog className="ds-viewer" portal onClose={() => setLarge(false)}>
          <div className="ds-viewer-head">
            <DialogTitle as="span" className="ds-run-title">{runLabel}</DialogTitle>
            <button type="button" data-autofocus className="ib" aria-label={t("common.close")} onClick={() => setLarge(false)}><X size={18} /></button>
          </div>
          {stale}
          <div className="ds-viewer-main">{panel}</div>
        </Dialog>
      ) : <>{stale}{panel}</>}
    </>
  );
}

export function ResultPanel({ res, preview = false, state, defaultQuestion, onSavedVerified, emptyHint }: Props & { state: ResultState; preview?: boolean }) {
  const { options, change } = state;
  const { view, filter, level, httpClass, issuesOnly, trace, sortCol, ascending, expanded } = options;
  const numeric = useMemo(() => numericColumns(res), [res]);
  const metrics = useMemo(() => chartMetrics(res, numeric), [res, numeric]);
  const logs = useMemo(() => isLogResult(res) ? projectLogs(res.columns, res.rows) : null, [res]);
  const errors = logs?.levels.find((item) => item.level === "ERROR")?.count;
  const rows = useMemo(() => {
    const source = logs ? filterLogs(res.rows, logs, level, httpClass, issuesOnly, trace) : res.rows;
    return selectRows(source, { filter, sortCol, ascending }, numeric);
  }, [res.rows, logs, filter, level, httpClass, issuesOnly, trace, sortCol, ascending, numeric]);
  const filtered = hasResultFilters(options);
  const json = view === "json" ? jsonSelection(res.columns, rows, logs, options.includeMetadata) : undefined;
  const limit = preview && (view === "table" || view === "logs") && rows.length > PREVIEW_ROWS;
  const visible = limit && !expanded ? rows.slice(0, PREVIEW_ROWS) : rows;
  const more = limit && (
    <button type="button" className="btn sm ghost" aria-expanded={expanded} onClick={() => change({ expanded: !expanded })}>
      {expanded ? t("ds.res.showLess", { n: PREVIEW_ROWS }) : t("ds.res.showAll", { n: rows.length })}
    </button>
  );
  const available = views.filter(({ name }) => {
    if (name === "logs") return logs;
    if (name === "chart") return metrics.length > 0;
    if (name === "explain") return res.explain;
    return true;
  });

  return (
    <div className="ds-res" data-preview={preview || undefined}>
      <div className="ds-res-meta">
        {!preview && <DriverBadge driver={res.driver} size="sm" />}
        <b title={res.datasourceName}>{res.datasourceName}</b>
        {(res.project || res.database) && <span className="mono ds-res-target" title={res.project || res.database}>{res.project || res.database}</span>}
        {res.index && <span className="mono" title={res.index}>{res.index}</span>}
        {view === "logs" && logs?.day && <span>{logs.day} {logs.zone}</span>}
        {((!preview && view !== "logs") || res.rows.length < res.rowCount) && <span>{resultRowsLabel(res)}</span>}
        {!!res.totalHits && res.totalHits > res.rowCount && <span>{t("ds.res.totalHits", { n: res.totalHits })}</span>}
        {view !== "logs" && <span>{t("ds.res.elapsed", { ms: res.durationMs })}</span>}
        {res.truncated && <span className="ds-res-pill warn">{t("ds.res.truncated")}</span>}
        {logs && ([4, 5] as const).map((code) => {
          const count = logs.httpCounts[code];
          if (!count || count === res.rows.length) return null;
          const label = t("ds.res.httpFilter", { code, n: count });
          return (
            <button key={code} type="button" className="ds-level ds-error-filter" data-level={code === 4 ? "WARN" : "ERROR"}
              aria-pressed={httpClass === code} title={label} aria-label={label}
              onClick={() => change({ httpClass: httpClass === code ? null : code })}>
              {code}xx · {count}
            </button>
          );
        })}
        {view === "logs" && errors && errors < res.rows.length && (
          <button type="button" className="ds-level ds-error-filter" data-level="ERROR" aria-pressed={level === "ERROR"}
            title={t("ds.res.onlyErrors", { n: errors })} aria-label={t("ds.res.onlyErrors", { n: errors })}
            onClick={() => change({ level: level === "ERROR" ? "" : "ERROR" })}>
            ERROR · {errors}
          </button>
        )}
      </div>
      <div className="ds-toolbar">
        <div className="ds-vseg" role="group" aria-label={t("ds.res.views")}>
          {available.map(({ name, icon: Icon, label }) => (
            <button key={name} type="button" aria-pressed={view === name} onClick={() => change({ view: name })}>
              <Icon size={13} />{t(logs && name === "table" ? "ds.res.rawTable" : label)}
            </button>
          ))}
        </div>
        <ResultActions res={res} rows={rows} state={state} json={json} defaultQuestion={defaultQuestion} onSavedVerified={onSavedVerified} />
      </div>
      {trace && (
        <div className="ds-focus-filter" role="status">
          <span>{t("ds.res.traceScope")} <code title={trace.value}>{trace.key} = {trace.value}</code></span>
          <button type="button" className="btn sm ghost" onClick={state.restoreFilters}>{t("ds.res.restoreFilters")}</button>
        </div>
      )}
      {issuesOnly && (
        <div className="ds-focus-filter" role="status">
          <span>{t("ds.res.issueScope", { n: res.rows.length })}</span>
          <button type="button" className="btn sm ghost" onClick={() => change(clearFilters)}>{t("ds.res.allLogs")}</button>
        </div>
      )}
      {view !== "explain" && (res.rows.length > 1 || filtered) && (
        <div className="ds-res-filter">
          <label>
            <Search size={14} />
            <input type="search" value={filter} aria-label={t("ds.res.filterPh")} placeholder={t("ds.res.filterPh")} onChange={(e) => change({ filter: e.target.value })}
              onKeyDown={(e) => {
                if (e.key !== "Escape" || !filter || e.nativeEvent.isComposing) return;
                e.preventDefault();
                e.stopPropagation();
                change({ filter: "" });
              }} />
          </label>
          {logs && logs.labelled > 0 && (logs.levels.length > 1 || logs.labelled < res.rows.length) && (
            <select value={level} aria-label={t("ds.res.logLevel")} onChange={(e) => change({ level: e.target.value })}>
              <option value="">{t("ds.res.allLevels")}</option>
              {logs.labelled < res.rows.length && logs.levels.length > 1 && (
                <option value="labelled">{t("ds.res.labelled", { n: logs.labelled })}</option>
              )}
              {logs.levels.map(({ level, count }) => <option key={level} value={level}>{level} ({count})</option>)}
              {logs.labelled < res.rows.length && (
                <option value="unlabelled">{t("ds.res.unlabelled", { n: res.rows.length - logs.labelled })}</option>
              )}
            </select>
          )}
          {(filtered || view === "logs") && (
            <span aria-live="polite">
              {filtered ? t("ds.res.matches", { rows: rows.length, total: res.rows.length })
                : t("ds.res.entries", { n: rows.length })}
            </span>
          )}
        </div>
      )}
      {view === "explain" ? (
        <pre className="ds-explain" ref={state.restore} onScroll={(e) => state.remember(e.currentTarget)}>{res.explain}</pre>
      ) : rows.length === 0 ? (
        <div className="ds-empty">
          {filtered ? t("ds.res.noMatches") : t("ds.res.empty")}
          {!filtered && emptyHint}
          {filtered && !trace && !issuesOnly && <button type="button" className="btn sm" onClick={() => change(clearFilters)}>{t("ds.res.clear")}</button>}
        </div>
      ) : view === "logs" && logs ? (
        <ResultLogs res={res} rows={visible} logs={logs} state={state} />
      ) : view === "table" ? (
        <ResultTable res={res} rows={visible} numeric={numeric} state={state} more={more} />
      ) : (
        <ResultPages res={res} rows={rows} metrics={metrics} state={state} json={json} />
      )}
      {view === "logs" && more && <div className="ds-res-more">{more}</div>}
      {!!res.warnings?.length && <div className="ds-warnbox">{res.warnings.map(resultWarning).join(" · ")}</div>}
    </div>
  );
}
