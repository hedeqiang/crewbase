import { useLayoutEffect, useRef, type ReactNode } from "react";
import { ChartLine, BookOpen, Check, Pencil, RefreshCw, Shield, ShieldAlert, ShieldCheck, Table2, Terminal, Trash2 } from "lucide-react";
import type { DataSourceView, SchemaSnapshot } from "../../../api";
import { getLang, t, type Key } from "../../../i18n";
import { DriverBadge } from "../../DriverBadge";
import { getTableBlockState, type StudioTab } from "./util";

export const tabId = (k: StudioTab) => `ds-tab-${k}`;
export const PANEL_ID = "ds-tabpanel";

function tableCountLabel(ds: DataSourceView, schema: SchemaSnapshot | null): string | number {
  const tbls = schema?.tables ?? [];
  if (tbls.length === 0) return ds.tableCount ?? 0;
  const active = tbls.filter((tb) => !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked).length;
  return active < tbls.length ? `${active}/${tbls.length}` : tbls.length;
}

export function StudioHeader({
  ds,
  testing,
  syncing,
  onTest,
  onSync,
  onEdit,
  onToggleEnabled,
  onDelete,
}: {
  ds: DataSourceView;
  testing: boolean;
  syncing: boolean;
  onTest: () => void;
  onSync: () => void;
  onEdit: () => void;
  onToggleEnabled: () => void;
  onDelete: () => void;
}) {
  const locale = getLang() === "zh" ? "zh-CN" : "en-US";
  const writable = ds.privilegeNote === "writable_guarded";
  return (
    <header className="ds-head">
      <div className="ds-head-top">
        <div className="ds-head-l">
          <DriverBadge driver={ds.driver} />
          <div className="ds-head-row">
            <h2>{ds.name}</h2>
            <span className={`ds-env e-${ds.env || "prod"}`}>{t(`ds.env.${ds.env || "prod"}` as Key)}</span>
            <span className={"ds-shield" + (writable ? " warn" : "")}>
              {writable ? <ShieldAlert size={11} /> : <ShieldCheck size={11} />}
              {writable ? t("ds.writableWarn") : t("ds.readonlyBadge")}
            </span>
          </div>
        </div>
        <div className="ds-head-acts">
          <button type="button" className="btn sm" disabled={testing} onClick={onTest}>
            <Check size={13} />
            {testing ? t("ds.testing") : t("ds.test")}
          </button>
          <button type="button" className="btn sm pri" disabled={syncing} onClick={onSync}>
            <RefreshCw size={13} className={syncing ? "spin-ic" : ""} />
            {syncing ? t("ds.syncing") : t("ds.sync")}
          </button>
          <button type="button" className="btn sm ghost" onClick={onEdit}>
            <Pencil size={13} />
            {t("ds.edit")}
          </button>
          <button type="button" role="switch" aria-checked={ds.enabled} className={"ds-state-btn" + (ds.enabled ? " on" : "")} onClick={onToggleEnabled}>
            <i aria-hidden />
            {ds.enabled ? t("ds.enabled") : t("ds.disabled")}
          </button>
          <button type="button" className="ix" title={t("ds.delete")} aria-label={t("ds.delete")} onClick={onDelete}>
            <Trash2 size={14} />
          </button>
        </div>
      </div>
      <div className="ds-head-sub">
        <span>{t(`ds.driver.${ds.driver}` as Key)}</span>
        {ds.version && <span>v{ds.version}</span>}
        <span>
          {ds.schemaSyncedAt
            ? t("ds.lastSynced", {
                t: new Date(ds.schemaSyncedAt).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false }),
              })
            : t("ds.notSynced")}
        </span>
        {ds.description && <span className="ds-head-desc">{ds.description}</span>}
      </div>
    </header>
  );
}

export function StudioTabs({
  ds,
  schema,
  tab,
  onTab,
}: {
  ds: DataSourceView;
  schema: SchemaSnapshot | null;
  tab: StudioTab;
  onTab: (tab: StudioTab) => void;
}) {
  const active = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    active.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [tab, ds.id]);
  const item = (k: StudioTab, icon: ReactNode, label: string, n?: ReactNode) => (
    <button type="button" ref={tab === k ? active : undefined} role="tab" tabIndex={tab === k ? 0 : -1} id={tabId(k)} aria-label={label} title={label} aria-selected={tab === k} aria-controls={PANEL_ID} onClick={() => onTab(k)}>
      {icon}
      <span className="ds-tab-label">{label}</span>
      <span className="ds-tab-short">{k === "metrics" ? label : t(`ds.tab.short.${k}`)}</span>
      {n !== undefined && <span className="n">{n}</span>}
    </button>
  );
  return (
    <div className="ds-tabs" role="tablist">
      {item("schema", <Table2 size={14} />, t("ds.tab.schema"), tableCountLabel(ds, schema))}
      {item("metrics", <ChartLine size={14} />, t("ds.metric.tab"), ds.verified?.filter((q) => q.metric).length ?? 0)}
      {item("semantics", <BookOpen size={14} />, t("ds.tab.semantics"), (ds.glossary?.length ?? 0) + (ds.verified?.length ?? 0))}
      {item("playground", <Terminal size={14} />, t("ds.tab.playground"))}
      {item("security", <Shield size={14} />, t("ds.tab.security"))}
    </div>
  );
}
