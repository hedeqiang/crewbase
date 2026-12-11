import { useId } from "react";
import { Play, ShieldAlert, Sparkles } from "lucide-react";
import type { DataSourceView, SchemaSnapshot } from "../../../api";
import { t } from "../../../i18n";
import { DataResultView } from "../../DataResultView";
import { runPlayground, usePlayground } from "./usePlayground";
import { formatQueryError, getTableBlockState, sampleQueryFor, usesIndex, type StudioTab } from "./util";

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
  const { draft, set } = usePlayground(ds.id);
  const listId = useId();
  const isSls = ds.driver === "aliyun_sls";
  const fe = draft.err ? formatQueryError(draft.err) : null;

  return (
    <>
      <div className="ds-play-bar">
        {usesIndex(ds.driver) && (
          <div className="ds-play-idx">
            <span className="small muted">{isSls ? t("ds.playLogstore") : t("ds.playIndex")}</span>
            <input
              className="fi ds-play-input"
              list={listId}
              value={draft.index}
              placeholder={isSls ? t("ds.playLogstorePh") : t("ds.playIndexPh")}
              aria-label={isSls ? t("ds.playLogstore") : t("ds.playIndex")}
              onChange={(e) => set({ index: e.target.value })}
            />
            <datalist id={listId}>
              {(schema?.tables ?? [])
                .filter((tb) => !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked)
                .map((tb) => (
                  <option key={tb.name} value={tb.name} />
                ))}
            </datalist>
          </div>
        )}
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
            const s = sampleQueryFor(ds, schema);
            set(s.index ? { query: s.query, index: s.index } : { query: s.query });
          }}
        >
          <Sparkles size={12} />
          {t("ds.playSample")}
        </button>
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
            void runPlayground(ds);
          }
        }}
      />

      <div className="ds-play-foot">
        <span className="small muted">{t("ds.playHint")}</span>
        <button type="button" className="btn sm pri" disabled={draft.running || !draft.query.trim()} onClick={() => void runPlayground(ds)}>
          <Play size={12} />
          {draft.running ? t("ds.playRunning") : t("ds.playRun")}
        </button>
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
      {draft.result && <DataResultView res={draft.result} onSavedVerified={onReloadDetail} />}
    </>
  );
}
