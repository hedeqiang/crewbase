import { useCallback, useSyncExternalStore } from "react";
import { DataSourcesAPI, type DataSourceQueryResult, type DataSourceView } from "../../../api";
import { queryInputs, usesIndex, type QueryInputs } from "./util";
import { errMsg } from "../../../lib/errors";
import { normalizeRows } from "../../../lib/dataResults";

/** One data source's playground: what is typed, the last answer, whether a
 *  query is in flight. Kept per source id for the life of the page load, so
 *  switching sources and back keeps each one's work. */
export interface PlaygroundDraft extends QueryInputs {
  table?: string;
  lastRun?: { inputs: QueryInputs; startedAt: number; issues: boolean };
  result: DataSourceQueryResult | null;
  err: string;
  running: boolean;
}

const EMPTY: PlaygroundDraft = Object.freeze({ query: "", index: "", from: "-1h", explain: false, result: null, err: "", running: false });

const drafts = new Map<string, PlaygroundDraft>();
/** the latest run per source; an older run that resolves later is dropped */
const runSeq = new Map<string, number>();
const listeners = new Set<() => void>();

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function getDraft(id: string): PlaygroundDraft {
  return (id && drafts.get(id)) || EMPTY;
}

/** Writes to one source's draft, by id: never "whatever is selected now". */
export function patchDraft(id: string, patch: Partial<PlaygroundDraft>) {
  if (!id) return;
  drafts.set(id, { ...getDraft(id), ...patch });
  for (const fn of listeners) fn();
}

/** A new project can have identically named stores. Invalidate pending runs
 * and results before displaying a different scope under the same source id. */
export function resetPlayground(ds: DataSourceView) {
  runSeq.set(ds.id, (runSeq.get(ds.id) ?? 0) + 1);
  drafts.set(ds.id, { ...EMPTY, index: ds.defaultLogstore ?? "" });
  for (const fn of listeners) fn();
}

/** Runs a query against `ds`. The source id and driver are captured before
 *  the request, and the answer is filed under that id only, so a source
 *  picked while it runs never shows another source's rows. */
export async function runPlayground(ds: DataSourceView, override?: { query?: string; index?: string; issues?: boolean }) {
  const id = ds.id;
  const driver = ds.driver;
  const cur = getDraft(id);
  const inputs = queryInputs(driver, { ...cur, ...override });
  const { query, index, from, explain } = inputs;
  if (!query || (driver === "aliyun_sls" && !index)) return;
  const lastRun = { inputs, startedAt: Date.now(), issues: !!override?.issues };
  const seq = (runSeq.get(id) ?? 0) + 1;
  runSeq.set(id, seq);
  patchDraft(id, { query: override?.query ?? cur.query, index: override?.index ?? cur.index, running: true, err: "" });
  let patch: Partial<PlaygroundDraft>;
  try {
    const result = await DataSourcesAPI.query(id, {
      query,
      index: usesIndex(driver) ? index : undefined,
      from: from || undefined,
      to: driver === "aliyun_sls" ? "now" : undefined,
      explain,
    });
    patch = { result: normalizeRows(result), lastRun, err: "" };
  } catch (e) {
    patch = { result: null, lastRun: undefined, err: errMsg(e) };
  }
  if (runSeq.get(id) !== seq) return;
  patchDraft(id, { ...patch, running: false });
}

export function usePlayground(dsId: string) {
  const draft = useSyncExternalStore(subscribe, () => getDraft(dsId));
  const set = useCallback((patch: Partial<PlaygroundDraft>) => patchDraft(dsId, patch), [dsId]);
  return { draft, set };
}
