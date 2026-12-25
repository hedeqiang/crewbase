import { useMemo, useState, type ReactNode } from "react";
import { ArrowRight, Ellipsis, Info, LayoutList, Pencil, Plus, RefreshCw, ShieldCheck, SquareTerminal, Trash2, Unplug, Users, X } from "lucide-react";
import type { AgentView, DataSourceDriver, DataSourceView } from "../../../api";
import { t, uiLocale, type Key } from "../../../i18n";
import { Dialog, DialogTitle } from "../../Dialog";
import { DriverBadge } from "../../DriverBadge";
import { EmptyState } from "../../EmptyState";
import { FilterSearch } from "../../FilterSearch";
import { Segments } from "../../Segments";
import { AccessSummary, AgentChooser } from "./AgentAccess";
import { allowed } from "./access";
import { accessLabel, DRIVERS, ENVS, usesDatabase, type StudioTab } from "./util";

type Source = DataSourceView;
type Actions = {
  onStudio: (ds: Source, tab: StudioTab) => void;
  onManage: (ds: Source) => void;
  onAccess: (ds: Source) => void;
};

function target(ds: Source) {
  if (ds.driver === "sqlite") return (ds.csvPath || ds.url)?.split(/[\\/]/).pop() || ds.name;
  if (ds.driver === "elasticsearch") return ds.database || t("ds.hub.pickIndex");
  if (ds.driver === "postgres" && ds.schema) return [ds.database, ds.schema].filter(Boolean).join(" / ");
  return ds.database || t("ds.hub.default");
}

function summary(ds: Source) {
  if (!ds.schemaSyncedAt && !ds.tableCount) return t("ds.notSynced");
  const n = ds.tableCount ?? 0;
  const count = ds.totalTableCount && ds.totalTableCount > n ? `${n}/${ds.totalTableCount}` : n;
  return t(ds.driver === "aliyun_sls" ? "ds.hub.stores" : ds.driver === "elasticsearch" ? "ds.hub.indices" : "ds.tablesCount", { n: count });
}

function status(ds: Source) {
  return !ds.enabled ? "off" : ds.lastStatus || "untested";
}

function dateLabel(value?: string) {
  if (!value) return "";
  const d = new Date(value);
  if (!Number.isFinite(d.valueOf())) return "";
  return d.toLocaleString(uiLocale(), { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });
}

function Status({ ds }: { ds: Source }) {
  const s = status(ds);
  return <span className="dx-status" data-status={s}>
    <i />{s === "off" ? t("ds.disabled") : t(`ds.hub.${s}`)}
  </span>;
}

function Pair({ title, children }: { title: string; children: ReactNode }) {
  return <div className="dx-pair"><span>{title}</span><span>{children}</span></div>;
}

export function Restrictions({ ds }: { ds: Source }) {
  const sls = ds.driver === "aliyun_sls";
  return <>
    <Pair title={t("ds.hub.target")}><span className="mono">{target(ds)}{sls && ds.defaultLogstore ? " / " + ds.defaultLogstore : ""}</span></Pair>
    {(sls || usesDatabase(ds.driver)) && <Pair title={t(sls ? "ds.ac.projects" : "ds.ac.databases")}>
      {t(ds.allowAgentTargetSwitch ? "ds.ac.allowSwitch" : "ds.ac.noSwitch")}
    </Pair>}
    <Pair title={t("ds.ac.include")}>{ds.allowTables?.join(", ") || t("ds.ac.noAllowList")}</Pair>
    <Pair title={t("ds.ac.exclude")}>{ds.denyTables?.join(", ") || t("ds.ac.none")}</Pair>
    <Pair title={t("ds.ac.queryLimits")}>{t("ds.ac.budget", { n: ds.maxRows || 500, s: ds.timeoutSec || 15 })}</Pair>
    <Pair title={t("ds.ac.export")}>{t(ds.blockExternalExport ? "ds.ac.blocked" : "ds.ac.notBlocked")}</Pair>
  </>;
}

function AgentViewPanel({ list, agents, onStudio, onManage, onAccess }: Actions & { list: Source[]; agents: AgentView[] }) {
  const [id, setId] = useState("");
  const [source, setSource] = useState("");
  const agent = agents.find((a) => a.id === id) ?? agents[0];
  const ds = list.find((v) => v.id === source) ?? list[0];
  if (!agent) return <EmptyState icon={<Users size={22} />} title={t("ds.ac.noAgents")} />;
  const access = allowed(ds, agent.id);
  return <>
    <div className="dx-between dx-inspect">
      <AgentChooser agents={agents} value={agent} onChange={setId} />
      <span className="small muted">{t("ds.ac.coverage", { n: list.filter((v) => allowed(v, agent.id)).length, total: list.length })}</span>
    </div>
    <div className="dx-perms">
      <div className="dx-sources">
        {list.map((v) => {
          const ok = allowed(v, agent.id);
          return <button key={v.id} type="button" aria-pressed={v.id === ds.id} className="dx-id" onClick={() => setSource(v.id)}>
            <DriverBadge driver={v.driver} /><div><b>{v.name}</b><small>{t(`ds.driver.${v.driver}`)}</small></div>
            <small className={ok ? "dx-good" : "muted"}>{t(!v.enabled ? "ds.disabled" : ok ? "ds.ac.granted" : "ds.ac.denied")}</small>
          </button>;
        })}
      </div>
      <div className="dx-inspector">
        <div className="dx-between"><h3>{ds.name}</h3>
          <button type="button" className="btn sm" onClick={() => onAccess(ds)}><Users size={14} />{t("ds.ac.adjust")}</button>
        </div>
        <div className="dx-notice" data-ok={access && ds.lastStatus !== "error"}>
          <Info size={16} />{t(!ds.enabled ? "ds.ac.inactive" : !access ? "ds.ac.deniedHint" : ds.lastStatus === "error" ? "ds.ac.failed" : "ds.ac.grantedHint", { name: agent.name })}
        </div>
        <Restrictions ds={ds} />
        <div className="dx-between">
          <button type="button" className="link" onClick={() => onManage(ds)}>{t("ds.hub.details")}</button>
          {ds.enabled && <button type="button" className="btn sm" onClick={() => onStudio(ds, "playground")}><SquareTerminal size={14} />{t("ds.tab.short.playground")}</button>}
        </div>
      </div>
    </div>
    <p className="dx-note"><Info size={14} />{t("ds.ac.hint")}</p>
  </>;
}

function Connections({ list, agents, onAccess, onManage, onStudio }: Actions & { list: Source[]; agents: AgentView[] }) {
  const byId = useMemo(() => new Map(agents.map((a) => [a.id, a])), [agents]);
  const [query, setQuery] = useState("");
  const [env, setEnv] = useState("");
  const [engine, setEngine] = useState("");
  const [filter, setFilter] = useState<"all" | "error" | "off">("all");
  const needle = query.trim().toLowerCase();
  const matches = list.filter((ds) =>
    (!env || (ds.env || "prod") === env) && (!engine || engine === ds.driver)
    && [ds.name, ds.description, ds.driver, t(`ds.driver.${ds.driver}`), target(ds), ds.defaultLogstore].some((s) => s?.toLowerCase().includes(needle)));
  const rows = matches.filter((v) => filter === "all" || status(v) === filter);
  const reset = () => { setQuery(""); setEnv(""); setEngine(""); setFilter("all"); };
  return <>
    <div className="dx-between dx-tools">
      <Segments>
        {(["all", "error", "off"] as const).map((key) => <button type="button" key={key} aria-pressed={key === filter} onClick={() => setFilter(key)}>
          {t(key === "off" ? "ds.disabled" : key === "error" ? "ds.hub.attention" : "ds.ac.listAll")}
          <small>{key === "all" ? matches.length : matches.filter((v) => status(v) === key).length}</small>
        </button>)}
      </Segments>
      <div className="dx-actions">
        <FilterSearch className="ds-search" label={t("ds.searchPh")} value={query} onChange={setQuery}
          onSubmit={() => { if (rows.length) onManage(rows[0]); }} />
        <select className="fi" value={engine} onChange={(e) => setEngine(e.target.value)} aria-label={t("ds.form.engine")}>
          <option value="">{t("ds.allEngines")}</option>
          {DRIVERS.map((v) => <option key={v} value={v}>{t(`ds.driver.${v}`)}</option>)}
        </select>
        <select className="fi" value={env} onChange={(e) => setEnv(e.target.value)} aria-label={t("ds.hub.env")}>
          <option value="">{t("ds.hub.env")}</option>
          {ENVS.map((v) => <option key={v} value={v}>{t(`ds.env.${v}`)}</option>)}
        </select>
      </div>
    </div>
    <div className="dx-table">
      <div className="dx-tr dx-th">
        <span>{t("ds.title")}</span><span>{t("ds.hub.target")}</span><span>{t("ds.hub.last")}</span><span>{t("ds.hub.people")}</span><span>{t("ds.hub.actions")}</span>
      </div>
      {!rows.length && <div className="ds-no-matches">{t("ds.noMatches")}<button type="button" className="btn sm" onClick={reset}>{t("ds.resetFilters")}</button></div>}
      {rows.map((ds) => {
        const store = ds.driver === "aliyun_sls" && ds.defaultLogstore;
        const inspect = status(ds) === "error";
        const manage = () => onManage(ds);
        return <div className="dx-tr" key={ds.id}>
          <button className="dx-id" type="button" onClick={manage} title={ds.name}>
            <DriverBadge driver={ds.driver} size="lg" />
            <div><b>{ds.name}</b><small>{t(`ds.driver.${ds.driver}`)} · {t(`ds.env.${ds.env || "prod"}` as Key)}</small></div>
          </button>
          <div className="dx-cell dx-target" title={target(ds)}><span className="mono">{target(ds)}</span><small>{store && store + " · "}{summary(ds)}</small></div>
          <div className="dx-cell"><Status ds={ds} />{ds.lastTestedAt && <small>{dateLabel(ds.lastTestedAt)}</small>}</div>
          <AccessSummary byId={byId} ds={ds} open={() => onAccess(ds)} />
          <div className="dx-actions">
            {inspect || !ds.enabled ? <button type="button" className="link" onClick={manage}>{t(inspect ? "ds.hub.inspect" : "ds.hub.manage")}</button>
              : <button type="button" className="btn sm ghost" onClick={() => onStudio(ds, "playground")}><SquareTerminal size={15} />{t("ds.hub.query")}</button>}
            <button type="button" className="ix" title={t("ds.hub.details")} aria-label={ds.name + " · " + t("ds.hub.details")} onClick={manage}><Ellipsis size={17} /></button>
          </div>
        </div>;
      })}
    </div>
    <div className="dx-between dx-footnote"><span className="dx-note"><ShieldCheck size={16} />{t("ds.hub.guard")}</span><small>{t("ds.hub.fresh")}</small></div>
  </>;
}

export function Overview({ onAdd, ...props }: Actions & { list: Source[]; agents: AgentView[]; onAdd: (driver?: DataSourceDriver) => void }) {
  const [inspect, setInspect] = useState(false);
  return <div className="dx-home">
    <div className="dx-between"><h2>{t("ds.title")}</h2>
      <button className="btn pri" type="button" onClick={() => onAdd()}><Plus size={16} />{t("ds.add")}</button>
    </div>
    {!props.list.length ? <div className="ds-empty">
      <EmptyState icon={<Unplug size={22} />} title={t("ds.emptyTitle")} desc={t("ds.emptyDesc")} />
      <div className="ds-quickstart">
        {DRIVERS.map((d) => <button key={d} type="button" className="ds-qcard" onClick={() => onAdd(d)}>
          <DriverBadge driver={d} size="lg" /><b>{t(`ds.driver.${d}`)}</b><span>{t(`ds.driverDesc.${d}`)}</span>
        </button>)}
      </div>
    </div> : <>
      <div className="dx-tabs">
        <button type="button" aria-pressed={!inspect} onClick={() => setInspect(false)}><LayoutList size={16} />{t("ds.hub.connections")}</button>
        <button type="button" aria-pressed={inspect} onClick={() => setInspect(true)}><Users size={16} />{t("ds.ac.title")}</button>
      </div>
      <div hidden={inspect}><Connections {...props} /></div>
      <div hidden={!inspect}>{inspect && <AgentViewPanel {...props} />}</div>
    </>}
  </div>;
}

export function Management({ ds, onClose, onEdit, onDelete, onAccess, onStudio, onToggle, onTest, onSync, testing, syncing }: Omit<Actions, "onManage"> & {
  ds: Source; onClose: () => void; onEdit: () => void; onDelete: () => void; onToggle: () => void;
  onTest: () => void; onSync: () => void; testing: boolean; syncing: boolean;
}) {
  const busy = testing || syncing;
  return <Dialog className="dx-drawer" onClose={onClose} portal>
    <div className="ds-mhead"><DialogTitle as="b">{t("ds.hub.details")}</DialogTitle>
      <button type="button" className="ix" onClick={onClose} aria-label={t("common.close")}><X size={16} /></button>
    </div>
    <div className="dx-manage">
      <div className="dx-between">
        <div className="dx-id"><DriverBadge driver={ds.driver} size="lg" /><div><b>{ds.name}</b><small>{t(`ds.driver.${ds.driver}`)} {ds.version}</small></div></div>
        <button type="button" disabled={busy} role="switch" aria-checked={ds.enabled} className={"ds-state-btn" + (ds.enabled ? " on" : "")} onClick={onToggle}>
          <i aria-hidden />{t(ds.enabled ? "ds.enabled" : "ds.disabled")}
        </button>
      </div>
      {ds.description && <p className="small">{ds.description}</p>}
      {ds.privilegeNote === "writable_guarded" && <div className="dx-notice">{t("ds.writableWarn")}</div>}
      <Pair title={t("ds.hub.last")}><Status ds={ds} /> {dateLabel(ds.lastTestedAt)}</Pair>
      {ds.lastStatus === "error" && <div className="dx-notice">{ds.lastError || t("ds.unknownErr")}</div>}
      <Pair title={t("ds.tab.schema")}>{summary(ds)} {dateLabel(ds.schemaSyncedAt)}</Pair>
      <div className="dx-actions">
        <button type="button" className="btn sm" disabled={busy} onClick={onTest}>{t(testing ? "ds.testing" : "ds.test")}</button>
        <button type="button" className="btn sm" disabled={busy} onClick={onSync}><RefreshCw size={13} />{t(syncing ? "ds.syncing" : "ds.sync")}</button>
        <button type="button" className="btn sm" disabled={busy} onClick={onEdit}><Pencil size={13} />{t("ds.edit")}</button>
      </div>
      <div className="dx-between"><b>{t("ds.ac.title")}</b><button className="link" type="button" disabled={busy} onClick={() => onAccess(ds)}>
        {accessLabel(ds)} <ArrowRight size={14} /></button></div>
      <Restrictions ds={ds} />
      <div className="dx-actions">
        <button className="btn sm" type="button" onClick={() => onStudio(ds, "security")}>{t("ds.tab.security")}</button>
        <button className="btn sm" type="button" onClick={() => onStudio(ds, "schema")}>{t("ds.tab.schema")}</button>
        <button className="btn sm pri" type="button" disabled={!ds.enabled} onClick={() => onStudio(ds, "playground")}>{t("ds.tab.short.playground")}</button>
      </div>
      <button type="button" className="btn ghost dx-bad" disabled={busy} onClick={onDelete}><Trash2 size={14} />{t("ds.delete")}</button>
    </div>
  </Dialog>;
}
