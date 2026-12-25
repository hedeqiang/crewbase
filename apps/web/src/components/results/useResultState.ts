import { useCallback, useRef, useState } from "react";
import type { DataSourceQueryResult } from "../../api";
import { isLogResult } from "../../lib/dataResults";
import { clearFilters, initialOptions, type ResultOptions, type ResultView } from "../../lib/resultRows";

const initialLogs: ResultOptions = { ...initialOptions, view: "logs" };

const initialIssues: ResultOptions = { ...initialLogs, issuesOnly: true };

interface Position {
  left: number | "end";
  top: number;
}

/** Owned by the turn, above both the preview and the dialog. Only remember
 *  presentation state, never a second copy of the results or a persisted filter. */
export function useResultState(id: string, result?: DataSourceQueryResult, issuesOnly = false) {
  const [byCall, setByCall] = useState(() => new Map<string, ResultOptions>());
  const scroll = useRef(new Map<string, Map<ResultView, Position>>());
  const previous = useRef(new Map<string, { options: ResultOptions; positions?: Map<ResultView, Position> }>());
  const defaults = result && isLogResult(result) ? (issuesOnly ? initialIssues : initialLogs) : initialOptions;
  const options = byCall.get(id) ?? defaults;

  function change(patch: Partial<ResultOptions>) {
    const chartChanged = "chartKind" in patch || "dimension" in patch || "metric" in patch;
    const reset = patch.filter !== undefined || patch.level !== undefined || patch.httpClass !== undefined
      || patch.sortCol !== undefined || patch.issuesOnly !== undefined || "trace" in patch;
    if (reset) scroll.current.delete(id);
    else if (chartChanged || (patch.expanded !== undefined && options.view !== "table") || patch.jsonPage !== undefined || patch.chartPage !== undefined || patch.includeMetadata !== undefined)
      scroll.current.get(id)?.delete(options.view);
    setByCall((prev) => {
      const current = prev.get(id) ?? defaults;
      const next = reset ? { ...current, chartPage: 0, jsonPage: 0 }
        : chartChanged ? { ...current, chartPage: 0 } : current;
      return new Map(prev).set(id, { ...next, ...patch });
    });
  }

  function traceID(key: string, value: string) {
    if (!options.trace) previous.current.set(id, { options, positions: scroll.current.get(id) });
    change({ ...clearFilters, trace: { key, value } });
  }

  function restoreFilters() {
    const saved = previous.current.get(id);
    if (!saved) return;
    change(saved.options);
    if (saved.positions) scroll.current.set(id, saved.positions);
    previous.current.delete(id);
  }

  // Scroll events can be frequent. Don't re-render the turn for each one.
  const restore = useCallback((el: HTMLElement | null) => {
    if (!el) return;
    const pos = scroll.current.get(id)?.get(options.view);
    el.scrollLeft = pos?.left === "end" ? el.scrollWidth : pos?.left ?? 0;
    el.scrollTop = pos?.top ?? 0;
  }, [id, options]);

  function remember(el: HTMLElement) {
    if (!el.isConnected) return;
    let positions = scroll.current.get(id);
    if (!positions) {
      positions = new Map();
      scroll.current.set(id, positions);
    }
    // The remaining rows can widen a column when opening the full table.
    const left = el.scrollLeft;
    const end = left > 1 && el.scrollWidth - el.clientWidth - left <= 1;
    positions.set(options.view, { left: end ? "end" : left, top: el.scrollTop });
  }
  return { options, change, traceID, restoreFilters, restore, remember };
}

export type ResultState = ReturnType<typeof useResultState>;
