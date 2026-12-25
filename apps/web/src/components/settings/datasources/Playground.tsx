import { useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { CircleAlert, LockKeyhole, Logs, Play, RotateCcw, ShieldAlert, Sparkles, Table2 } from "lucide-react";
import type { DataSourceView, SchemaSnapshot } from "../../../api";
import { t, type Key, uiLocale } from "../../../i18n";
import { DataResultView } from "../../DataResultView";
import { FilterSearch } from "../../FilterSearch";
import { TargetField } from "./TargetField";
import { clearPlaygroundResult, runPlayground, switchQueryTarget, usePlayground } from "./usePlayground";
import { formatQueryError, getTableBlockState, inputsChanged, inspectQueryFor, queryInputs, sampleQueryFor, sqlTablePick, usesDatabase, usesIndex, type StudioTab } from "./util";

export function Playground({
  ds,
  schema,
  onGoTab,
  onReloadDetail,
}: {
  ds: DataSourceView;
  schema: SchemaSnapshot | null;
  onGoTab: (tab: StudioTab) => void;
  onReloadDetail: () => void;
}) {
  const { draft, set } = usePlayground(ds);
  const listId = useId();
  const isSls = ds.driver === "aliyun_sls";
  const project = draft.project?.trim() ?? "";
  const source = useMemo(() => ({ sourceId: ds.id, kind: "projects" as const }), [ds.id]);
  const stores = useMemo(() => project ? { sourceId: ds.id, kind: "logstores" as const, project } : null, [ds.id, project]);
  const isSQL = usesDatabase(ds.driver);
  const isES = ds.driver === "elasticsearch";
  const database = draft.database?.trim() ?? "";
  const defaultDB = ds.database ?? "";
  const atDefaultDB = !isSQL || database === defaultDB;
  const [aliases, setAliases] = useState(false);
  const databaseList = useMemo(() => ({ sourceId: ds.id, kind: "databases" as const }), [ds.id]);
  const schemas = useMemo(() => ({ sourceId: ds.id, kind: "schemas" as const, database }), [ds.id, database]);
  const schemaFilter = ds.driver === "postgres" ? (draft.schemaFilter ?? ds.schema ?? "") : "";
  const tables = useMemo(() => (defaultDB && !database && isSQL) ? null : ({
    sourceId: ds.id, kind: "tables" as const, database: isSQL ? database : undefined, schema: schemaFilter || undefined,
  }), [ds.id, defaultDB, database, schemaFilter, isSQL]);
  const indexList = useMemo(() => ({ sourceId: ds.id, kind: aliases ? "aliases" as const : "indices" as const }), [ds.id, aliases]);
  const cachedIndices = useMemo(() => isES ? schema?.tables
    .filter((tb) => !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked)
    .map((tb) => tb.name) : undefined, [isES, schema, ds.allowTables, ds.denyTables]);
  const defaultTarget = usesIndex(ds.driver) ? sampleQueryFor(ds, schema).index : "";
  const { lastRun, result } = draft;
  const [editing, setEditing] = useState<number>();
  const form = useRef<HTMLDivElement>(null);
  const stale = lastRun && inputsChanged(lastRun.inputs, queryInputs(ds.driver, draft));
  const collapsed = !!lastRun && !stale && editing !== lastRun.startedAt;
  const target = draft.index.trim();
  const table = !usesIndex(ds.driver) && draft.table && !getTableBlockState(draft.table, ds.allowTables, ds.denyTables).blocked
    ? draft.table : undefined;
  const blocked = usesIndex(ds.driver) && !!target && target.split(",").some((name) =>
    getTableBlockState(name.trim(), ds.allowTables, ds.denyTables).blocked);
  const disabled = draft.running || blocked || (usesIndex(ds.driver) && !target)
    || (isSls && !project) || (isSQL && !!defaultDB && !database);
  const changedTarget = isSls ? project !== defaultDB || target !== defaultTarget
    : isES ? !!defaultTarget && target !== defaultTarget : !atDefaultDB || (ds.driver === "postgres" && schemaFilter !== (ds.schema ?? ""));
  const resetTarget = () => {
    setAliases(false);
    switchQueryTarget(ds, isSls ? { project: defaultDB, index: defaultTarget }
      : isES ? { index: defaultTarget } : { database: defaultDB }, schema);
  };
  const runLogs = (issues: boolean) => void runPlayground(ds, { query: "*", issues });
  const runLabel = lastRun ? [
    isSls && t(`ds.range.${lastRun.inputs.from.slice(1)}` as Key),
    t("ds.playStarted", { time: new Date(lastRun.startedAt).toLocaleString(uiLocale(), {
      month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
    }) }),
  ].filter(Boolean).join(" · ") : "";
  useLayoutEffect(() => {
    form.current?.parentElement?.scrollTo(0, 0);
  }, [lastRun, editing]);
  const fe = draft.err ? formatQueryError(draft.err) : null;

  const [search, setSearch] = useState("");
  const atSource = isSls ? project === defaultDB : atDefaultDB && !aliases && (!schemaFilter || schemaFilter === ds.schema);
  const objects = atSource ? schema?.tables ?? [] : [];
  const selected = usesIndex(ds.driver) ? target : table;
  const active = objects.find((tb) => tb.name === selected && !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked);
  const status = isSls && active?.columns?.find((c) => c.name === "status");
  const numericStatus = status && /^(long|double)$/i.test(status.type);
  const latency = isSls && active?.columns?.some((c) => c.name === "request_time" && /^(long|double)$/i.test(c.type));
  const needle = search.trim().toLowerCase();
  const matching = objects.filter((tb) => tb.name.toLowerCase().includes(needle));
  const pick = (name: string) => {
    if (name === selected || getTableBlockState(name, ds.allowTables, ds.denyTables).blocked) return;
    if (usesIndex(ds.driver)) switchQueryTarget(ds, { index: name });
    else {
      clearPlaygroundResult(ds.id);
      set(sqlTablePick(ds, draft, name, atSource ? schema : null));
    }
  };

  return (
    <>
      {objects.length > 0 && <aside className="dx-catalog">
        <FilterSearch className="ds-search" label={t("ds.hub.findObject")} value={search} onChange={setSearch} />
        <h4>{t(isSls ? "ds.hub.logs" : isES ? "ds.hub.indexes" : "ds.tree.allTables")}</h4>
        <div className="dx-objects">
          {matching.slice(0, 200).map((tb) => {
            const locked = getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked;
            return <button key={tb.name} type="button" title={tb.name} disabled={locked} aria-pressed={selected === tb.name}
              onClick={() => pick(tb.name)}>
              {locked ? <LockKeyhole size={14} /> : <Table2 size={14} />}<span>{tb.name}</span>
            </button>;
          })}
          {matching.length > 200 && <small>{t("ds.hub.refine")}</small>}
          {!matching.length && <small>{t("ds.ac.noMatch")}</small>}
        </div>
        {!!active?.columns?.length && <>
          <h4>{t("ds.hub.fields")}</h4>
          <div className="dx-fields">
            {active.columns.map((c) => <span key={c.name} className="mono" title={c.name + " · " + c.type}>{c.name}</span>)}
          </div>
        </>}
      </aside>}
      <div className="dx-editor">
      <div className="dx-between dx-constraints">
        <b>{isSls ? t("ds.driver.aliyun_sls") : isES ? "Elasticsearch DSL" : "SQL"}</b>
        <span>{t("ds.ac.budget", { n: ds.maxRows || 500, s: ds.timeoutSec || 15 })}</span>
      </div>
      <div ref={form} id={listId + "-form"} className={"ds-play-form" + (collapsed ? " is-collapsed" : "")}>
        <div className={"ds-play-targets" + (ds.driver === "postgres" ? " pg" : "")}>
            {isSls && <>
              <TargetField query kind="project" request={source} value={draft.project ?? ""}
                onChange={(value) => {
                  if (value.trim() !== project) switchQueryTarget(ds, { project: value });
                  else set({ project: value });
                }} />
              <TargetField query kind="logstore" request={stores} value={draft.index}
                onChange={(index) => switchQueryTarget(ds, { index })} />
            </>}
            {isSQL && <TargetField query kind="database" request={databaseList} value={draft.database ?? ""}
              onChange={(database) => switchQueryTarget(ds, { database }, schema)} />}
            {ds.driver === "postgres" && <TargetField query kind="schema" request={schemas} value={schemaFilter}
              onChange={(schemaFilter) => switchQueryTarget(ds, { database, schemaFilter }, schema)} />}
            {!usesIndex(ds.driver) && <TargetField query kind="table" request={tables} value={table ?? ""}
              onChange={(name) => name ? pick(name) : set({ table: undefined })} />}
            {isES && <TargetField query kind={aliases ? "alias" : "index"} request={indexList}
              fallback={aliases ? undefined : cachedIndices} value={draft.index}
              onChange={(index) => switchQueryTarget(ds, { index })} />}
        </div>
        <div className="ds-play-bar">
          {isES && <button className="btn sm ghost" type="button" onClick={() => {
            setAliases(!aliases);
            switchQueryTarget(ds, { index: "" });
          }}>{t(aliases ? "ds.catalog.indices" : "ds.catalog.aliases")}</button>}
          {isSls && (
            <label className="small ds-inline">
              <span className="muted">{t("ds.playRange")}</span>
              <select className="fi sm ds-play-input ds-play-sel" value={draft.from} onChange={(e) => set({ from: e.target.value })}>
                <option value="-15m">{t("ds.range.15m")}</option>
                <option value="-1h">{t("ds.range.1h")}</option>
                <option value="-6h">{t("ds.range.6h")}</option>
                <option value="-24h">{t("ds.range.24h")}</option>
                <option value="-7d">{t("ds.range.7d")}</option>
              </select>
            </label>
          )}
          <button
            type="button"
            className="btn sm ghost"
            onClick={() => {
              const s = table ? inspectQueryFor(ds, table) : sampleQueryFor(ds, atDefaultDB ? schema : null);
              if (isSls) set({ query: "* | SELECT count(*) AS total_logs" });
              else set({ query: s.query, index: target ? draft.index : s.index });
            }}
          >
            <Sparkles size={12} />
            {table ? <span className="ds-play-insert" title={table}>{t("ds.playInsertTable", { name: table })}</span> : t("ds.playSample")}
          </button>
          {changedTarget && (
            <button type="button" className="btn sm ghost ds-reset-target" onClick={resetTarget}>
              <RotateCcw size={12} />{t("ds.target.reset")}
            </button>
          )}
          {!usesIndex(ds.driver) && (
            <label className="small ds-inline ds-check">
              <input type="checkbox" checked={draft.explain} onChange={(e) => set({ explain: e.target.checked })} />
              {t("ds.playExplain")}
            </label>
          )}
        </div>

        {(numericStatus || (status && status.indexed) || latency) && <div className="dx-examples">
          {numericStatus && <button type="button" className="btn sm" onClick={() => set({ query: "status >= 500 and status < 600" })}>{t("ds.hub.httpErrors")}</button>}
          {status && status.indexed && <button type="button" className="btn sm" onClick={() => set({ query: "* | SELECT status, count(*) AS requests GROUP BY status ORDER BY requests DESC" })}>{t("ds.hub.byStatus")}</button>}
          {latency && <button type="button" className="btn sm"
            onClick={() => set({ query: "request_time > 1" })}>{t("ds.hub.slow")}</button>}
        </div>}
        <textarea
          className="ds-play-editor"
          value={draft.query}
          aria-label={t("ds.tab.playground")}
          placeholder={ds.driver === "elasticsearch" ? t("ds.playEsPh") : isSls ? t("ds.playSlsPh") : t("ds.playSqlPh")}
          onChange={(e) => set({ query: e.target.value })}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
              e.preventDefault();
              if (!disabled) void runPlayground(ds);
            }
          }}
        />

        <div className="ds-play-foot">
          {isSls && (
            <div className="ds-presets">
              <button type="button" className="btn sm" disabled={disabled} onClick={() => runLogs(false)}>
                <Logs size={13} />{t("ds.playRecent")}
              </button>
              <button type="button" className="btn sm" disabled={disabled} title={t("ds.playIssuesHint")} onClick={() => runLogs(true)}>
                <CircleAlert size={13} />{t("ds.playIssues")}
              </button>
            </div>
          )}
          <span className="small muted">{t("ds.playHint")}</span>
          <button type="button" className="btn sm pri" disabled={disabled || !draft.query.trim()} onClick={() => void runPlayground(ds)}>
            <Play size={12} />
            {draft.running ? t("ds.playRunning") : t("ds.playRun")}
          </button>
        </div>
        {blocked && <div role="alert" className="ds-testbanner err">{t("ds.err.tableDenied", { name: target })}</div>}
      </div>
      {fe && (
        <div className="ds-testbanner err" role="alert">
          <div className="ds-testbanner-l">
            <ShieldAlert size={14} className="ds-ic-fixed" />
            <span>{fe.message}</span>
          </div>
          {fe.action && (
            <button type="button" className="btn sm ghost" onClick={() => onGoTab(fe.action!)}>
              {fe.action === "schema" ? t("ds.err.goSchema") : t("ds.err.goSecurity")}
            </button>
          )}
        </div>
      )}
      {result && lastRun && (
        <DataResultView key={result.resultId ?? lastRun.startedAt} res={result} onSavedVerified={onReloadDetail}
          runLabel={runLabel} issuesOnly={lastRun.issues}
          restoreConditions={stale ? () => set(lastRun.inputs) : undefined}
          editButton={!stale && (
            <button type="button" className="btn sm ghost ds-edit-conditions" aria-expanded={!collapsed} aria-controls={listId + "-form"}
              onClick={() => setEditing(collapsed ? lastRun.startedAt : undefined)}>
              {t(collapsed ? "ds.playEdit" : "ds.playCollapse")}
            </button>
          )}
          emptyHint={isSls && !stale && /^error$/i.test(lastRun.inputs.query) && (
            <>
              <span>{t("ds.playEmptyError")}</span>
              <button type="button" className="btn sm" disabled={disabled} onClick={() => runLogs(true)}>{t("ds.playIssues")}</button>
            </>
          )}
        />
      )}
      </div>
    </>
  );
}
