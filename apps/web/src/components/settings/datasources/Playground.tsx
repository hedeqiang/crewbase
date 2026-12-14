import { useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { CircleAlert, Logs, Play, RotateCcw, ShieldAlert, Sparkles } from "lucide-react";
import type { DataSourceView, SchemaSnapshot } from "../../../api";
import { getLang, t, type Key } from "../../../i18n";
import { DataResultView } from "../../DataResultView";
import { TargetField } from "./TargetField";
import { runPlayground, switchQueryTarget, usePlayground } from "./usePlayground";
import { formatQueryError, getTableBlockState, inputsChanged, inspectQueryFor, queryInputs, sampleQueryFor, usesDatabase, usesIndex, type StudioTab } from "./util";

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
  const source = useMemo(() => ({ id: ds.id }), [ds.id]);
  const stores = useMemo(() => project ? { ...source, project } : null, [source, project]);
  const isSQL = usesDatabase(ds.driver);
  const isES = ds.driver === "elasticsearch";
  const database = draft.database?.trim() ?? "";
  const defaultDB = ds.database ?? "";
  const atDefaultDB = !isSQL || database === defaultDB;
  const catalog = useMemo(() => ({ sourceId: ds.id }), [ds.id]);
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
    : isES ? !!defaultTarget && target !== defaultTarget : !atDefaultDB;
  const resetTarget = () => switchQueryTarget(ds, isSls ? { project: defaultDB, index: defaultTarget }
    : isES ? { index: defaultTarget } : { database: defaultDB }, schema);
  const runLogs = (issues: boolean) => void runPlayground(ds, { query: "*", issues });
  const runLabel = lastRun ? [
    isSls && t(`ds.range.${lastRun.inputs.from.slice(1)}` as Key),
    t("ds.playStarted", { time: new Date(lastRun.startedAt).toLocaleString(getLang() === "zh" ? "zh-CN" : "en-US", {
      month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
    }) }),
  ].filter(Boolean).join(" · ") : "";
  useLayoutEffect(() => {
    form.current?.parentElement?.scrollTo(0, 0);
  }, [lastRun, editing]);
  const fe = draft.err ? formatQueryError(draft.err) : null;

  return (
    <>
      <div ref={form} id={listId + "-form"} className={"ds-play-form" + (collapsed ? " is-collapsed" : "")}>
        {(isSls || isSQL || isES) && (
          <div className="ds-play-targets">
            {isSls && <>
              <TargetField query kind="project" request={source} value={draft.project ?? ""}
                onChange={(value) => {
                  if (value.trim() !== project) switchQueryTarget(ds, { project: value });
                  else set({ project: value });
                }} />
              <TargetField query kind="logstore" request={stores} value={draft.index}
                onChange={(index) => switchQueryTarget(ds, { index })} />
            </>}
            {isSQL && <TargetField query kind="database" request={catalog} value={draft.database ?? ""}
              onChange={(database) => switchQueryTarget(ds, { database }, schema)} />}
            {isES && <TargetField query kind="index" request={catalog} fallback={cachedIndices} value={draft.index}
              onChange={(index) => switchQueryTarget(ds, { index })} />}
          </div>
        )}
        <div className="ds-play-bar">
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
    </>
  );
}
