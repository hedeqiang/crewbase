import { useLayoutEffect, useRef, type ReactNode } from "react";
import { ChartLine, BookOpen, ChevronLeft, Ellipsis, Users, Shield, ShieldAlert, ShieldCheck, Table2, Terminal } from "lucide-react";
import type { DataSourceView, SchemaSnapshot } from "../../../api";
import { t, type Key } from "../../../i18n";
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

export function StudioHeader({ ds, list, onBack, onSwitch, onAccess, onManage }: {
  ds: DataSourceView;
  list: DataSourceView[];
  onBack: () => void;
  onSwitch: (ds: DataSourceView) => void;
  onAccess: () => void;
  onManage: () => void;
}) {
  const writable = ds.privilegeNote === "writable_guarded";
  return (
    <header className="ds-head">
      <div className="ds-titlebar drag">
        <button type="button" className="dx-back nodrag" onClick={onBack}><ChevronLeft size={15} />{t("ds.title")}</button>
      </div>
      <div className="ds-head-top">
        <div className="ds-head-l">
          <DriverBadge driver={ds.driver} size="lg" />
          <div className="ds-head-row">
            <h2>{ds.name}</h2>
            <span className={`ds-env e-${ds.env || "prod"}`}>{t(`ds.env.${ds.env || "prod"}` as Key)}</span>
            <span className={"ds-shield" + (writable ? " warn" : "")}>
              {writable ? <ShieldAlert size={12} /> : <ShieldCheck size={12} />}
              {t(!ds.enabled ? "ds.disabled" : writable ? "ds.writableWarn" : "ds.readonlyBadge")}
            </span>
          </div>
        </div>
        <div className="ds-head-acts">
          <button type="button" className="btn sm" onClick={onAccess}><Users size={14} />{t("ds.ac.title")}</button>
          <select className="fi" aria-label={t("ds.hub.switch")} value={ds.id} onChange={(e) => {
            const next = list.find((d) => d.id === e.target.value);
            if (next) onSwitch(next);
          }}>
            {list.map((d) => <option key={d.id} value={d.id}>{d === ds ? t("ds.hub.switch") : d.name}</option>)}
          </select>
          <button type="button" className="ix" title={t("ds.hub.details")} aria-label={t("ds.hub.details")} onClick={onManage}><Ellipsis size={17} /></button>
        </div>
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
    <button type="button" ref={tab === k ? active : undefined} role="tab" disabled={!ds.enabled && k === "playground"} tabIndex={tab === k ? 0 : -1} id={tabId(k)} aria-label={label} title={label} aria-selected={tab === k} aria-controls={PANEL_ID} onClick={() => onTab(k)}>
      {icon}
      <span className="ds-tab-label">{label}</span>
      <span className="ds-tab-short">{k === "metrics" ? label : t(`ds.tab.short.${k}`)}</span>
      {n !== undefined && <span className="n">{n}</span>}
    </button>
  );
  return (
    <div className="ds-tabs" role="tablist" onKeyDown={(e) => {
      if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
      const tabs = [...e.currentTarget.querySelectorAll<HTMLButtonElement>("button:enabled")];
      const index = tabs.indexOf(e.target as HTMLButtonElement);
      if (index < 0) return;
      e.preventDefault();
      const next = tabs[(index + (e.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length];
      next.focus();
      next.click();
    }}>
      {item("playground", <Terminal size={14} />, t("ds.tab.playground"))}
      {item("schema", <Table2 size={14} />, t("ds.tab.schema"), tableCountLabel(ds, schema))}
      {item("metrics", <ChartLine size={14} />, t("ds.metric.tab"), ds.verified?.filter((q) => q.metric).length ?? 0)}
      {item("semantics", <BookOpen size={14} />, t("ds.tab.semantics"), (ds.glossary?.length ?? 0) + (ds.verified?.length ?? 0))}
      {item("security", <Shield size={14} />, t("ds.tab.security"))}
    </div>
  );
}
