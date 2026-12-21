import { useCallback, useSyncExternalStore } from "react";
import { DataSourcesAPI, type DataSourceQueryResult, type DataSourceView, type SchemaSnapshot } from "../../../api";
import { inspectQueryFor, queryInputs, sampleQueryFor, usesDatabase, usesIndex, type QueryInputs } from "./util";
import { errMsg } from "../../../lib/errors";
import { normalizeRows } from "../../../lib/dataResults";

/** One data source's playground: what is typed, the last answer, whether a
 *  query is in flight. Kept per source id for the life of the page load, so
 *  switching sources and back keeps each one's work. */
export interface PlaygroundDraft extends QueryInputs {
  table?: string;
  schemaFilter?: string;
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

export function resetPlayground(ds: DataSourceView) {
  runSeq.set(ds.id, (runSeq.get(ds.id) ?? 0) + 1);
  drafts.set(ds.id, { ...EMPTY, index: ds.driver === "aliyun_sls" ? sampleQueryFor(ds).index : "" });
  for (const fn of listeners) fn();
}

/** Keep the editor, but discard rows and pending replies from the old access scope. */
export function clearPlaygroundResult(id: string) {
  if (!drafts.has(id)) return;
  runSeq.set(id, (runSeq.get(id) ?? 0) + 1);
  patchDraft(id, { result: null, lastRun: undefined, running: false, err: "" });
}

function withTarget(ds: DataSourceView, draft: PlaygroundDraft): PlaygroundDraft {
  if (usesDatabase(ds.driver)) return { ...draft, database: draft.database ?? ds.database };
  if (ds.driver !== "aliyun_sls") return draft;
  return { ...draft, project: draft.project ?? ds.database, index: draft === EMPTY ? sampleQueryFor(ds).index : draft.index };
}

type QueryTarget = Partial<Pick<PlaygroundDraft, "database" | "project" | "index" | "schemaFilter">>;

/** Cancel stale responses even when the new scope has a table or store with the same name. */
export function switchQueryTarget(ds: DataSourceView, target: QueryTarget, schema?: SchemaSnapshot | null) {
  runSeq.set(ds.id, (runSeq.get(ds.id) ?? 0) + 1);
  const draft = withTarget(ds, getDraft(ds.id));
  let query = draft.query;
  if (usesDatabase(ds.driver) && (target.database !== draft.database || target.schemaFilter !== draft.schemaFilter)) {
    // Generated previews belong to the old database. Never rewrite user SQL.
    const previous = draft.table ? inspectQueryFor(ds, draft.table)
      : sampleQueryFor(ds, draft.database === ds.database ? schema : null);
    if (query.trim() === previous.query) {
      query = sampleQueryFor(ds, target.database === ds.database && (target.schemaFilter ?? ds.schema) === ds.schema ? schema : null).query;
    }
  }
  patchDraft(ds.id, {
    ...draft, query, index: "", table: undefined, schemaFilter: undefined, ...target,
    running: false, result: null, lastRun: undefined, err: "",
  });
}

/** Runs a query against `ds`. The source id and driver are captured before
 *  the request, and the answer is filed under that id only, so a source
 *  picked while it runs never shows another source's rows. */
export async function runPlayground(ds: DataSourceView, override?: QueryTarget & { query?: string; issues?: boolean }) {
  const id = ds.id;
  const driver = ds.driver;
  const cur = withTarget(ds, getDraft(id));
  const changedProject = override?.project !== undefined && override.project.trim() !== cur.project?.trim();
  const next = { ...cur, ...override, index: override?.index ?? (changedProject ? "" : cur.index) };
  const inputs = queryInputs(driver, next);
  const { query, database, project, index, from, explain } = inputs;
  if (!query || (usesIndex(driver) && !index) || project === "" || (usesDatabase(driver) && ds.database && !database)) return;
  const lastRun = { inputs, startedAt: Date.now(), issues: !!override?.issues };
  const seq = (runSeq.get(id) ?? 0) + 1;
  runSeq.set(id, seq);
  patchDraft(id, { query: next.query, database, project, index: next.index, running: true, err: "" });
  let patch: Partial<PlaygroundDraft>;
  try {
    const result = await DataSourcesAPI.query(id, {
      query,
      ...(database ? { database } : {}),
      ...(project ? { project } : {}),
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

export function usePlayground(ds: DataSourceView) {
  const dsId = ds.id;
  const draft = useSyncExternalStore(subscribe, () => getDraft(dsId));
  const set = useCallback((patch: Partial<PlaygroundDraft>) =>
    patchDraft(dsId, { ...withTarget(ds, getDraft(dsId)), ...patch }), [dsId, ds]);
  return { draft: withTarget(ds, draft), set };
}
