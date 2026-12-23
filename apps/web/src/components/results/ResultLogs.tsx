import { useState } from "react";
import { ChevronRight } from "lucide-react";
import type { DataSourceQueryResult } from "../../api";
import { t } from "../../i18n";
import { cellText } from "../../lib/resultRows";
import { isCollectionField, type LogProjection } from "../../lib/logEntries";
import { IdentifierActions, type FilterByID } from "./LogJSONView";
import { ResultTextDialog } from "./ResultTextDialog";
import type { ResultState } from "./useResultState";

interface LogProps {
  res: DataSourceQueryResult;
  logs: LogProjection;
  rows: unknown[][];
  state: ResultState;
}

function LogDetails({ res, logs, row, close, state }: Pick<LogProps, "res" | "logs" | "state"> & { row: unknown[]; close: () => void }) {
  const entry = logs.byRow.get(row)!;
  const filterByID: FilterByID | undefined = res.rows.length > 1 ? (key, value) => {
    state.traceID(key, value);
    close();
  } : undefined;
  const fields = res.columns.flatMap((c, i) => c.name === "__time__" || i === entry.body ? [] : [i]);
  const metadata = fields.filter((i) => isCollectionField(res.columns[i].name));
  const extra = fields.filter((i) => !isCollectionField(res.columns[i].name));
  const details = (indices: number[]) => (
    <dl className="ds-log-fields">
      {indices.map((i) => (
        <div key={i}>
          <dt>{res.columns[i].name}</dt>
          <dd>{cellText(row[i])}</dd>
        </div>
      ))}
    </dl>
  );
  return (
    <ResultTextDialog text={entry.raw} title={[entry.time && entry.time + " " + logs.zone, entry.level].filter(Boolean).join(" · ") || t("ds.res.logs")} onClose={close}
      filterByID={filterByID}>
      {entry.traceId && (
        <dl className="ds-log-fields">
          <div>
            <dt>traceId</dt>
            <dd>{entry.traceId}<IdentifierActions field="traceId" value={entry.traceId} filter={filterByID} /></dd>
          </div>
        </dl>
      )}
      {entry.body >= 0 && extra.length > 0 && details(extra)}
      {metadata.length > 0 && (
        <details className="ds-collection">
          <summary>{t("ds.res.collection", { n: metadata.length })}</summary>
          {details(metadata)}
        </details>
      )}
    </ResultTextDialog>
  );
}

export function ResultLogs({ res, logs, rows, state }: LogProps) {
  const [detail, setDetail] = useState<unknown[] | null>(null);
  return (
    <div className="ds-log-list" ref={state.restore} onScroll={(e) => state.remember(e.currentTarget)}>
      {rows.map((row, i) => {
        const { time, level, message, http } = logs.byRow.get(row)!;
        return (
          <button key={i} className="ds-log-line" type="button" onClick={() => setDetail(row)} aria-haspopup="dialog">
            <time title={time && time + " " + logs.zone}>{logs.day ? time.slice(11) : time && time + " " + logs.zone}</time>
            <span className="ds-level" data-level={level}>{level}</span>
            {http ? (
              <span className="ds-log-http">
                <span className="ds-http-status" data-class={Math.floor(http.status / 100)}>{http.status}</span>
                <b>{http.method}</b>
                <span className="ds-http-path">{http.path}</span>
                {http.error && <span className="ds-http-error">{http.error}</span>}
              </span>
            ) : <span className="ds-log-message">{message || t("ds.res.blank")}</span>}
            <ChevronRight size={14} />
          </button>
        );
      })}
      {detail && <LogDetails res={res} logs={logs} state={state} row={detail} close={() => setDetail(null)} />}
    </div>
  );
}
