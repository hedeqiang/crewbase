import "../../styles/29-datasources.css";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  BookOpen,
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Database,
  Eye,
  EyeOff,
  FileSpreadsheet,
  Folder,
  FolderOpen,
  PanelLeftClose,
  PanelLeftOpen,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Search,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Table2,
  Terminal,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import {
  DataSourcesAPI,
  type AgentView,
  type DataSourceDriver,
  type DataSourceQueryResult,
  type DataSourceSaveReq,
  type DataSourceTestResult,
  type DataSourceView,
  type GlossaryTerm,
  type MaskMode,
  type SchemaSnapshot,
  type VerifiedQuery,
} from "../../api";
import { getLang, t, type Key } from "../../i18n";
import { toast, useStore } from "../../store";
import { Avatar } from "../Avatar";
import { DataResultView, DriverBadge } from "../DataResultView";

const DRIVERS: DataSourceDriver[] = ["mysql", "postgres", "elasticsearch", "clickhouse", "aliyun_sls", "sqlite"];
const ENVS = ["prod", "staging", "warehouse", "local"] as const;
const DEFAULT_PORT: Record<DataSourceDriver, number> = {
  mysql: 3306,
  postgres: 5432,
  elasticsearch: 9200,
  clickhouse: 8123,
  aliyun_sls: 0,
  sqlite: 0,
};

type StudioTab = "schema" | "semantics" | "playground" | "security";

interface PlaygroundDraft {
  query: string;
  index: string;
  from: string;
  explain: boolean;
  result: DataSourceQueryResult | null;
  err: string;
}

const playgroundCache = new Map<string, PlaygroundDraft>();

function formatQueryError(raw: string): { message: string; action?: "schema" | "security" } {
  const s = raw.trim();
  const denyMatch = s.match(/access to "([^"]+)" is denied by data source policy/i);
  if (denyMatch) {
    return { message: t("ds.err.tableDenied", { name: denyMatch[1] }), action: "schema" };
  }
  const allowMatch = s.match(/access to "([^"]+)" is not in this data source's allowed/i);
  if (allowMatch) {
    return { message: t("ds.err.tableNotAllowed", { name: allowMatch[1] }), action: "security" };
  }
  const stmtMatch = s.match(/statement starting with "([^"]+)" is blocked/i);
  if (stmtMatch) {
    return { message: t("ds.err.readOnlyStmt", { kw: stmtMatch[1] }) };
  }
  if (/multiple SQL statements are not permitted/i.test(s)) {
    return { message: t("ds.err.multiStmt") };
  }
  const fnMatch = s.match(/function ([a-z0-9_]+)\(\) is blocked in read-only mode/i);
  if (fnMatch) {
    return { message: t("ds.err.blockedFn", { fn: fnMatch[1] }) };
  }
  if (/row-locking FOR UPDATE\/SHARE/i.test(s)) {
    return { message: t("ds.err.rowLock") };
  }
  if (/INTO clause is blocked in read-only mode/i.test(s)) {
    return { message: t("ds.err.intoBlocked") };
  }
  if (/write\/admin endpoints are blocked/i.test(s)) {
    return { message: t("ds.err.esWriteBlocked") };
  }
  return { message: s };
}

function matchTablePattern(pattern: string, name: string): boolean {
  const p = pattern.trim().toLowerCase();
  if (!p) return false;
  if (p === name) return true;
  const esc = p.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\*/g, ".*").replace(/\?/g, ".");
  return new RegExp(`^${esc}$`).test(name);
}

function getTableBlockState(
  tableName: string,
  allowTables?: string[],
  denyTables?: string[],
): { blocked: boolean; byDenyRule?: string; notInAllow?: boolean } {
  const norm = tableName.trim().toLowerCase();
  const dot = norm.lastIndexOf(".");
  const short = dot >= 0 ? norm.slice(dot + 1) : norm;

  for (const d of denyTables ?? []) {
    if (matchTablePattern(d, norm) || matchTablePattern(d, short)) {
      return { blocked: true, byDenyRule: d };
    }
  }
  const allow = (allowTables ?? []).filter((x) => x.trim().length > 0);
  if (allow.length > 0) {
    const allowed = allow.some((a) => matchTablePattern(a, norm) || matchTablePattern(a, short));
    if (!allowed) {
      return { blocked: true, notInAllow: true };
    }
  }
  return { blocked: false };
}

function sampleQueryFor(ds: DataSourceView, schema?: SchemaSnapshot | null): { query: string; index: string } {
  const all = schema?.tables ?? [];
  const firstEnabled = all.find((tb) => !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked);
  const firstTbl = (firstEnabled ?? all[0])?.name ?? "";
  if (ds.driver === "elasticsearch") {
    return {
      index: firstTbl || "*",
      query: JSON.stringify(
        {
          size: 10,
          query: { match_all: {} },
        },
        null,
        2,
      ),
    };
  }
  if (ds.driver === "aliyun_sls") {
    return {
      index: firstTbl,
      query: "* | SELECT count(*) AS total_logs LIMIT 20",
    };
  }
  if (firstTbl) {
    const q = ds.driver === "mysql" ? `\`${firstTbl}\`` : firstTbl.includes(".") ? firstTbl : `"${firstTbl}"`;
    return { query: `SELECT *\nFROM ${q}\nLIMIT 20`, index: "" };
  }
  return { query: ds.driver === "mysql" ? "SHOW TABLES" : "SELECT 1 AS ok", index: "" };
}

export function DataSourcesPage() {
  const liveAgents = useStore((s) => s.agents);
  const [list, setList] = useState<DataSourceView[]>([]);
  const [loading, setLoading] = useState(true);
  const [selectedId, setSelectedId] = useState("");
  const [schema, setSchema] = useState<SchemaSnapshot | null>(null);
  const [tab, setTab] = useState<StudioTab>("schema");
  const [search, setSearch] = useState("");
  const [engFilter, setEngFilter] = useState<"all" | DataSourceDriver>("all");
  const [railCollapsed, setRailCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem("crewbase.ds.railCollapsed") === "1";
    } catch {
      return false;
    }
  });

  const toggleRail = () => {
    setRailCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem("crewbase.ds.railCollapsed", next ? "1" : "0");
      } catch {
        /* ignore */
      }
      return next;
    });
  };

  // Modal state
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<DataSourceView | null>(null);
  const [presetDriver, setPresetDriver] = useState<DataSourceDriver>("mysql");

  // Operation busy states
  const [testing, setTesting] = useState(false);
  const [syncing, setSyncing] = useState(false);

  // Playground state
  const [pgQuery, setPgQuery] = useState("");
  const [pgIndex, setPgIndex] = useState("");
  const [pgFrom, setPgFrom] = useState("-1h");
  const [pgExplain, setPgExplain] = useState(false);
  const [pgRunning, setPgRunning] = useState(false);
  const [pgResult, setPgResult] = useState<DataSourceQueryResult | null>(null);
  const [pgErr, setPgErr] = useState("");

  const loadList = useCallback(async (keepId?: string) => {
    try {
      const r = await DataSourcesAPI.list();
      const items = r.datasources ?? [];
      setList(items);
      setSelectedId((prev) => {
        const want = keepId ?? prev;
        if (want && items.some((x) => x.id === want)) return want;
        return items[0]?.id ?? "";
      });
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadList();
  }, [loadList]);

  const loadDetail = useCallback(async (id: string) => {
    if (!id) {
      setSchema(null);
      return;
    }
    try {
      const r = await DataSourcesAPI.get(id);
      setSchema(r.schema ?? null);
      setList((prev) => prev.map((x) => (x.id === id ? r.datasource : x)));
    } catch {
      setSchema(null);
    }
  }, []);

  useEffect(() => {
    const cached = selectedId ? playgroundCache.get(selectedId) : undefined;
    setPgQuery(cached?.query ?? "");
    setPgIndex(cached?.index ?? "");
    setPgFrom(cached?.from ?? "-1h");
    setPgExplain(cached?.explain ?? false);
    setPgResult(cached?.result ?? null);
    setPgErr(cached?.err ?? "");
    if (selectedId) void loadDetail(selectedId);
  }, [selectedId, loadDetail]);

  useEffect(() => {
    if (!selectedId) return;
    playgroundCache.set(selectedId, {
      query: pgQuery,
      index: pgIndex,
      from: pgFrom,
      explain: pgExplain,
      result: pgResult,
      err: pgErr,
    });
  }, [selectedId, pgQuery, pgIndex, pgFrom, pgExplain, pgResult, pgErr]);

  const selected = useMemo(() => list.find((x) => x.id === selectedId) ?? null, [list, selectedId]);

  const presentDrivers = useMemo(
    () => DRIVERS.filter((d) => list.some((x) => x.driver === d)),
    [list],
  );

  // If the currently selected engine filter no longer matches any datasource, reset to "all".
  useEffect(() => {
    if (engFilter !== "all" && !presentDrivers.includes(engFilter)) {
      setEngFilter("all");
    }
  }, [engFilter, presentDrivers]);

  const showSearch = list.length >= 4 || search.trim().length > 0;
  const showEngineFilters = (list.length >= 6 && presentDrivers.length >= 2) || engFilter !== "all";

  const filteredList = useMemo(() => {
    const q = search.trim().toLowerCase();
    return list.filter((d) => {
      if (engFilter !== "all" && d.driver !== engFilter) return false;
      if (q && !`${d.name} ${d.database ?? ""} ${d.host ?? ""} ${d.url ?? ""} ${d.description ?? ""}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [list, search, engFilter]);

  const openAdd = (driver: DataSourceDriver = "mysql") => {
    setEditing(null);
    setPresetDriver(driver);
    setModalOpen(true);
  };

  const openEdit = (ds: DataSourceView) => {
    setEditing(ds);
    setPresetDriver(ds.driver);
    setModalOpen(true);
  };

  const handleTest = async (ds: DataSourceView) => {
    setTesting(true);
    try {
      const r = await DataSourcesAPI.test(ds);
      if (r.ok) {
        toast(t("ds.testOk", { ms: r.latencyMs, ver: r.version || ds.driver }));
      } else {
        toast(t("ds.testFail", { err: r.error || "unknown error" }));
      }
      await loadDetail(ds.id);
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setTesting(false);
    }
  };

  const handleSync = async (ds: DataSourceView) => {
    setSyncing(true);
    try {
      const r = await DataSourcesAPI.sync(ds.id);
      setSchema(r.schema);
      setList((prev) => prev.map((x) => (x.id === ds.id ? r.datasource : x)));
      toast(t("ds.syncedOk", { n: r.schema?.tables?.length ?? 0 }));
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setSyncing(false);
    }
  };

  const handleToggleEnabled = async (ds: DataSourceView) => {
    try {
      const r = await DataSourcesAPI.update(ds.id, { ...ds, enabled: !ds.enabled });
      setList((prev) => prev.map((x) => (x.id === ds.id ? r.datasource : x)));
    } catch (e: any) {
      toast(e?.message ?? String(e));
    }
  };

  const handleDelete = async (ds: DataSourceView) => {
    if (!window.confirm(t("ds.deleteConfirm", { name: ds.name }))) return;
    try {
      await DataSourcesAPI.remove(ds.id);
      await loadList("");
    } catch (e: any) {
      toast(e?.message ?? String(e));
    }
  };

  const runPlayground = async (overrideQuery?: string, overrideIndex?: string) => {
    if (!selected) return;
    const q = (overrideQuery ?? pgQuery).trim();
    const idx = (overrideIndex ?? pgIndex).trim();
    if (!q) return;
    setPgRunning(true);
    setPgErr("");
    try {
      const res = await DataSourcesAPI.query(selected.id, {
        query: q,
        index: selected.driver === "elasticsearch" || selected.driver === "aliyun_sls" ? idx : undefined,
        from: selected.driver === "aliyun_sls" ? pgFrom : undefined,
        to: selected.driver === "aliyun_sls" ? "now" : undefined,
        explain: selected.driver !== "elasticsearch" && selected.driver !== "aliyun_sls" ? pgExplain : false,
      });
      setPgResult(res);
    } catch (e: any) {
      setPgResult(null);
      setPgErr(e?.message ?? String(e));
    } finally {
      setPgRunning(false);
    }
  };

  const jumpToPlayground = (query: string, index = "") => {
    setPgQuery(query);
    setPgIndex(index);
    setTab("playground");
    void runPlayground(query, index);
  };

  const locale = getLang() === "zh" ? "zh-CN" : "en-US";

  return (
    <div className="ds-page">
      <div className={"ds-layout" + (railCollapsed ? " rail-collapsed" : "")}>
        {/* Left rail (collapsible to compact 56px icon strip) */}
        <aside className={"ds-rail" + (railCollapsed ? " collapsed" : "")}>
          {railCollapsed ? (
            <>
              <div className="ds-rail-mini-head">
                <button
                  type="button"
                  className="ib"
                  aria-label={t("ds.rail.expand")}
                  title={t("ds.rail.expand")}
                  onClick={toggleRail}
                >
                  <PanelLeftOpen size={15} />
                </button>
                <button
                  type="button"
                  className="ib ds-mini-add"
                  aria-label={t("ds.add")}
                  title={t("ds.add")}
                  onClick={() => openAdd("mysql")}
                >
                  <Plus size={15} />
                </button>
              </div>
              <div className="ds-list mini">
                {list.map((ds) => (
                  <button
                    key={ds.id}
                    type="button"
                    className={"ds-mini-item" + (ds.id === selectedId ? " sel" : "") + (!ds.enabled ? " off" : "")}
                    title={`${ds.name} · ${t(`ds.driver.${ds.driver}` as Key)}`}
                    aria-label={ds.name}
                    onClick={() => setSelectedId(ds.id)}
                  >
                    <DriverBadge driver={ds.driver} />
                    <span className={"ds-dot" + (ds.lastStatus === "ok" ? " ok" : ds.lastStatus === "error" ? " error" : "")} />
                  </button>
                ))}
              </div>
            </>
          ) : (
            <>
              <div className={"ds-rail-head" + (!showSearch && !showEngineFilters ? " bordered" : "")}>
                <span className="ds-rail-ttl">
                  <Database size={16} />
                  {t("ds.title")}
                  <span className="ds-rail-cnt">{list.length}</span>
                </span>
                <div className="ds-rail-hacts">
                  <button type="button" className="btn sm pri" onClick={() => openAdd("mysql")}>
                    <Plus size={13} />
                    {t("ds.addShort")}
                  </button>
                  <button
                    type="button"
                    className="ib"
                    aria-label={t("ds.rail.collapse")}
                    title={t("ds.rail.collapse")}
                    onClick={toggleRail}
                  >
                    <PanelLeftClose size={15} />
                  </button>
                </div>
              </div>

              {(showSearch || showEngineFilters) && (
                <div className="ds-rail-tools">
                  {showSearch && (
                    <label className="ds-search">
                      <Search size={13} aria-hidden />
                      <input value={search} placeholder={t("ds.searchPh")} onChange={(e) => setSearch(e.target.value)} />
                    </label>
                  )}
                  {showEngineFilters && (
                    <div className="ds-engbar">
                      {(["all", ...presentDrivers] as const).map((d) => (
                        <button key={d} type="button" className={"ds-engpill" + (engFilter === d ? " on" : "")} onClick={() => setEngFilter(d)}>
                          {d === "all" ? t("ds.allEngines") : t(`ds.driver.${d}` as Key)}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              )}

              <div className="ds-list">
                {filteredList.map((ds) => (
                  <button
                    key={ds.id}
                    type="button"
                    className={"ds-item" + (ds.id === selectedId ? " sel" : "") + (!ds.enabled ? " off" : "")}
                    onClick={() => setSelectedId(ds.id)}
                  >
                    <DriverBadge driver={ds.driver} />
                    <span className="ds-item-g">
                      <span className="ds-item-top">
                        <b>{ds.name}</b>
                        <span className={"ds-dot" + (ds.lastStatus === "ok" ? " ok" : ds.lastStatus === "error" ? " error" : "")} />
                      </span>
                      <span className="ds-item-meta">
                        <span className={`ds-env e-${ds.env || "prod"}`}>{t(`ds.env.${ds.env || "prod"}` as Key)}</span>
                        <span>
                          {ds.totalTableCount && ds.totalTableCount > (ds.tableCount ?? 0)
                            ? t("ds.tablesRatio", { active: ds.tableCount ?? 0, total: ds.totalTableCount })
                            : ds.tableCount
                              ? t("ds.tablesCount", { n: ds.tableCount })
                              : t(`ds.driver.${ds.driver}` as Key)}
                        </span>
                      </span>
                    </span>
                  </button>
                ))}
              </div>
            </>
          )}
        </aside>

        {/* Right studio */}
        <section className="ds-main">
          {!selected ? (
            <div className="ds-empty">
              <div className="ds-empty-ic">
                <Database size={22} />
              </div>
              <h3>{loading ? t("common.loading") : t("ds.emptyTitle")}</h3>
              <p>{t("ds.emptyDesc")}</p>
              <div className="ds-quickstart">
                {DRIVERS.map((d) => (
                  <button key={d} type="button" className="ds-qcard" onClick={() => openAdd(d)}>
                    <DriverBadge driver={d} size="lg" />
                    <b>{t(`ds.driver.${d}` as Key)}</b>
                    <span>{t(`ds.driverDesc.${d}` as Key)}</span>
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <>
              <header className="ds-head">
                <div className="ds-head-top">
                  <div className="ds-head-l">
                    <DriverBadge driver={selected.driver} />
                    <div className="ds-head-row">
                      <h2>{selected.name}</h2>
                      <span className={`ds-env e-${selected.env || "prod"}`}>{t(`ds.env.${selected.env || "prod"}` as Key)}</span>
                      <span className={"ds-shield" + (selected.privilegeNote === "writable_guarded" ? " warn" : "")}>
                        {selected.privilegeNote === "writable_guarded" ? <ShieldAlert size={11} /> : <ShieldCheck size={11} />}
                        {selected.privilegeNote === "writable_guarded" ? t("ds.writableWarn") : t("ds.readonlyBadge")}
                      </span>
                    </div>
                  </div>
                  <div className="ds-head-acts">
                    <button type="button" className="btn sm" disabled={testing} onClick={() => void handleTest(selected)}>
                      <Check size={13} />
                      {testing ? t("ds.testing") : t("ds.test")}
                    </button>
                    <button type="button" className="btn sm pri" disabled={syncing} onClick={() => void handleSync(selected)}>
                      <RefreshCw size={13} className={syncing ? "spin-ic" : ""} />
                      {syncing ? t("ds.syncing") : t("ds.sync")}
                    </button>
                    <button type="button" className="btn sm ghost" onClick={() => openEdit(selected)}>
                      <Pencil size={13} />
                      {t("ds.edit")}
                    </button>
                    <button
                      type="button"
                      className={"ds-state-btn" + (selected.enabled ? " on" : "")}
                      onClick={() => void handleToggleEnabled(selected)}
                    >
                      <i aria-hidden />
                      {selected.enabled ? t("ds.enabled") : t("ds.disabled")}
                    </button>
                    <button type="button" className="ix" title={t("ds.delete")} aria-label={t("ds.delete")} onClick={() => void handleDelete(selected)}>
                      <Trash2 size={14} />
                    </button>
                  </div>
                </div>
                <div className="ds-head-sub">
                  <span>{t(`ds.driver.${selected.driver}` as Key)}</span>
                  {selected.version && <span>v{selected.version}</span>}
                  <span>
                    {selected.schemaSyncedAt
                      ? t("ds.lastSynced", { t: new Date(selected.schemaSyncedAt).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false }) })
                      : t("ds.notSynced")}
                  </span>
                  {selected.description && <span className="ds-head-desc">{selected.description}</span>}
                </div>
              </header>

              <div className="ds-tabs" role="tablist">
                <button type="button" role="tab" aria-selected={tab === "schema"} onClick={() => setTab("schema")}>
                  <Table2 size={14} />
                  {t("ds.tab.schema")}
                  <span className="n">
                    {(() => {
                      const tbls = schema?.tables ?? [];
                      const total = tbls.length;
                      if (total === 0) return selected.tableCount ?? 0;
                      const activeCnt = tbls.filter((tb) => !getTableBlockState(tb.name, selected.allowTables, selected.denyTables).blocked).length;
                      return activeCnt < total ? `${activeCnt}/${total}` : total;
                    })()}
                  </span>
                </button>
                <button type="button" role="tab" aria-selected={tab === "semantics"} onClick={() => setTab("semantics")}>
                  <BookOpen size={14} />
                  {t("ds.tab.semantics")}
                  <span className="n">{(selected.glossary?.length ?? 0) + (selected.verified?.length ?? 0)}</span>
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={tab === "playground"}
                  onClick={() => {
                    setTab("playground");
                    if (!pgQuery.trim()) {
                      const s = sampleQueryFor(selected, schema);
                      setPgQuery(s.query);
                      if (s.index && !pgIndex) setPgIndex(s.index);
                    }
                  }}
                >
                  <Terminal size={14} />
                  {t("ds.tab.playground")}
                </button>
                <button type="button" role="tab" aria-selected={tab === "security"} onClick={() => setTab("security")}>
                  <Shield size={14} />
                  {t("ds.tab.security")}
                </button>
              </div>

              <div className={"ds-body" + (tab === "schema" && (schema?.tables?.length ?? 0) > 0 ? " schema-mode" : "")}>
                {tab === "schema" && (
                  <SchemaTab
                    ds={selected}
                    schema={schema}
                    onSync={() => void handleSync(selected)}
                    onUpdateMask={async (key, mode) => {
                      const nextRules = { ...(selected.maskRules ?? {}) };
                      nextRules[key.toLowerCase()] = mode;
                      const r = await DataSourcesAPI.update(selected.id, { ...selected, maskRules: nextRules });
                      setList((prev) => prev.map((x) => (x.id === selected.id ? r.datasource : x)));
                      toast(t("ds.maskSaved"));
                    }}
                    onToggleTable={async (tblName, enable) => {
                      const norm = tblName.trim().toLowerCase();
                      const dot = norm.lastIndexOf(".");
                      const short = dot >= 0 ? norm.slice(dot + 1) : norm;
                      let nextDeny = [...(selected.denyTables ?? [])];
                      let nextAllow = [...(selected.allowTables ?? [])];

                      if (!enable) {
                        const alreadyDenied = nextDeny.some((d) => matchTablePattern(d, norm) || matchTablePattern(d, short));
                        if (!alreadyDenied) nextDeny.push(tblName);
                      } else {
                        // Check if a wildcard denylist pattern blocks this table
                        const wildDeny = nextDeny.find(
                          (d) => (d.includes("*") || d.includes("?")) && (matchTablePattern(d, norm) || matchTablePattern(d, short)),
                        );
                        if (wildDeny) {
                          toast(t("ds.tbl.disabledByRule", { rule: wildDeny }));
                          return;
                        }
                        nextDeny = nextDeny.filter((d) => {
                          const dl = d.trim().toLowerCase();
                          return dl !== norm && dl !== short;
                        });
                        const cleanAllow = nextAllow.filter((a) => a.trim().length > 0);
                        if (cleanAllow.length > 0 && !cleanAllow.some((a) => matchTablePattern(a, norm) || matchTablePattern(a, short))) {
                          nextAllow = [...cleanAllow, tblName];
                        }
                      }

                      const r = await DataSourcesAPI.update(selected.id, {
                        ...selected,
                        denyTables: nextDeny,
                        allowTables: nextAllow,
                      });
                      setList((prev) => prev.map((x) => (x.id === selected.id ? r.datasource : x)));
                      toast(enable ? t("ds.tbl.enabledToast", { name: tblName }) : t("ds.tbl.disabledToast", { name: tblName }));
                    }}
                    onBatchToggleTables={async (tblNames, enable) => {
                      if (tblNames.length === 0) return;
                      let nextDeny = [...(selected.denyTables ?? [])];
                      let nextAllow = [...(selected.allowTables ?? [])];
                      let wildSkipped = "";

                      for (const tblName of tblNames) {
                        const norm = tblName.trim().toLowerCase();
                        const dot = norm.lastIndexOf(".");
                        const short = dot >= 0 ? norm.slice(dot + 1) : norm;
                        if (!enable) {
                          const alreadyDenied = nextDeny.some((d) => matchTablePattern(d, norm) || matchTablePattern(d, short));
                          if (!alreadyDenied) nextDeny.push(tblName);
                        } else {
                          const wildDeny = nextDeny.find(
                            (d) => (d.includes("*") || d.includes("?")) && (matchTablePattern(d, norm) || matchTablePattern(d, short)),
                          );
                          if (wildDeny) {
                            wildSkipped = wildDeny;
                            continue;
                          }
                          nextDeny = nextDeny.filter((d) => {
                            const dl = d.trim().toLowerCase();
                            return dl !== norm && dl !== short;
                          });
                          const cleanAllow = nextAllow.filter((a) => a.trim().length > 0);
                          if (cleanAllow.length > 0 && !cleanAllow.some((a) => matchTablePattern(a, norm) || matchTablePattern(a, short))) {
                            nextAllow = [...cleanAllow, tblName];
                          }
                        }
                      }

                      const r = await DataSourcesAPI.update(selected.id, {
                        ...selected,
                        denyTables: nextDeny,
                        allowTables: nextAllow,
                      });
                      setList((prev) => prev.map((x) => (x.id === selected.id ? r.datasource : x)));
                      if (wildSkipped) {
                        toast(t("ds.tbl.disabledByRule", { rule: wildSkipped }));
                      } else {
                        toast(enable ? t("ds.tbl.batchEnabledToast", { n: tblNames.length }) : t("ds.tbl.batchDisabledToast", { n: tblNames.length }));
                      }
                    }}
                    onOpenSecurity={() => setTab("security")}
                    onInspectTable={(tblName) => {
                      if (selected.driver === "elasticsearch") {
                        jumpToPlayground(JSON.stringify({ size: 10, query: { match_all: {} } }, null, 2), tblName);
                      } else if (selected.driver === "aliyun_sls") {
                        jumpToPlayground("*", tblName);
                      } else {
                        const q = selected.driver === "mysql" ? `\`${tblName}\`` : tblName.includes(".") ? tblName : `"${tblName}"`;
                        jumpToPlayground(`SELECT *\nFROM ${q}\nLIMIT 20`);
                      }
                    }}
                  />
                )}

                {tab === "semantics" && (
                  <SemanticsTab
                    ds={selected}
                    schema={schema}
                    onSave={async (patch) => {
                      const r = await DataSourcesAPI.update(selected.id, { ...selected, ...patch });
                      setList((prev) => prev.map((x) => (x.id === selected.id ? r.datasource : x)));
                    }}
                    onRunVerified={(vq) => jumpToPlayground(vq.query, vq.index ?? "")}
                  />
                )}

                {tab === "playground" && (
                  <>
                    <div className="ds-play-bar">
                      {(selected.driver === "elasticsearch" || selected.driver === "aliyun_sls") && (
                        <div style={{ display: "flex", alignItems: "center", gap: 6, flex: 1, minWidth: 200 }}>
                          <span className="small muted">{selected.driver === "aliyun_sls" ? t("ds.playLogstore") : t("ds.playIndex")}</span>
                          <input
                            className="fi"
                            style={{ height: 30, flex: 1, fontFamily: "var(--mono)", fontSize: 12 }}
                            list="ds-es-indices"
                            value={pgIndex}
                            placeholder={selected.driver === "aliyun_sls" ? t("ds.playLogstorePh") : t("ds.playIndexPh")}
                            onChange={(e) => setPgIndex(e.target.value)}
                          />
                          <datalist id="ds-es-indices">
                            {(schema?.tables ?? [])
                              .filter((tb) => !getTableBlockState(tb.name, selected.allowTables, selected.denyTables).blocked)
                              .map((tb) => (
                                <option key={tb.name} value={tb.name} />
                              ))}
                          </datalist>
                        </div>
                      )}
                      {selected.driver === "aliyun_sls" && (
                        <label className="small" style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                          <span className="muted">{t("ds.playRange")}</span>
                          <select className="fi sm" style={{ height: 30, fontSize: 12, width: "auto" }} value={pgFrom} onChange={(e) => setPgFrom(e.target.value)}>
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
                          const s = sampleQueryFor(selected, schema);
                          setPgQuery(s.query);
                          if (s.index) setPgIndex(s.index);
                        }}
                      >
                        <Sparkles size={12} />
                        {t("ds.playSample")}
                      </button>
                      {selected.driver !== "elasticsearch" && selected.driver !== "aliyun_sls" && (
                        <label className="small" style={{ display: "inline-flex", alignItems: "center", gap: 5, cursor: "pointer" }}>
                          <input type="checkbox" checked={pgExplain} onChange={(e) => setPgExplain(e.target.checked)} />
                          {t("ds.playExplain")}
                        </label>
                      )}
                    </div>

                    <textarea
                      className="ds-play-editor"
                      value={pgQuery}
                      placeholder={
                        selected.driver === "elasticsearch"
                          ? t("ds.playEsPh")
                          : selected.driver === "aliyun_sls"
                            ? t("ds.playSlsPh")
                            : t("ds.playSqlPh")
                      }
                      onChange={(e) => setPgQuery(e.target.value)}
                      onKeyDown={(e) => {
                        if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                          e.preventDefault();
                          void runPlayground();
                        }
                      }}
                    />

                    <div className="ds-play-foot">
                      <span className="small muted">{t("ds.playHint")}</span>
                      <button type="button" className="btn sm pri" disabled={pgRunning || !pgQuery.trim()} onClick={() => void runPlayground()}>
                        <Play size={12} />
                        {pgRunning ? t("ds.playRunning") : t("ds.playRun")}
                      </button>
                    </div>

                    {pgErr && (() => {
                      const fe = formatQueryError(pgErr);
                      return (
                        <div className="ds-testbanner err">
                          <div className="ds-testbanner-l">
                            <ShieldAlert size={14} style={{ flex: "none" }} />
                            <span>{fe.message}</span>
                          </div>
                          {fe.action && (
                            <button type="button" className="btn sm ghost" onClick={() => setTab(fe.action!)}>
                              {fe.action === "schema" ? t("ds.err.goSchema") : t("ds.err.goSecurity")}
                            </button>
                          )}
                        </div>
                      );
                    })()}
                    {pgResult && <DataResultView res={pgResult} onSavedVerified={() => void loadDetail(selected.id)} />}
                  </>
                )}

                {tab === "security" && (
                  <SecurityTab
                    ds={selected}
                    agents={Object.values(liveAgents)}
                    onSave={async (patch) => {
                      const r = await DataSourcesAPI.update(selected.id, { ...selected, ...patch });
                      setList((prev) => prev.map((x) => (x.id === selected.id ? r.datasource : x)));
                      toast(t("ds.sec.saved"));
                    }}
                  />
                )}
              </div>
            </>
          )}
        </section>
      </div>

      {modalOpen && (
        <ConnectionModal
          initial={editing}
          presetDriver={presetDriver}
          onClose={() => setModalOpen(false)}
          onSaved={async (saved) => {
            setModalOpen(false);
            await loadList(saved.id);
            await loadDetail(saved.id);
            // Auto-sync schema right after creating a brand new source for instant delight!
            if (!editing) {
              void handleSync(saved);
            }
          }}
        />
      )}
    </div>
  );
}

function SchemaTab({
  ds,
  schema,
  onSync,
  onUpdateMask,
  onToggleTable,
  onBatchToggleTables,
  onOpenSecurity,
  onInspectTable,
}: {
  ds: DataSourceView;
  schema: SchemaSnapshot | null;
  onSync: () => void;
  onUpdateMask: (key: string, mode: MaskMode) => Promise<void>;
  onToggleTable: (tableName: string, enable: boolean) => Promise<void>;
  onBatchToggleTables: (tableNames: string[], enable: boolean) => Promise<void>;
  onOpenSecurity: () => void;
  onInspectTable: (name: string) => void;
}) {
  const [q, setQ] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | "active" | "disabled">("all");
  const [selTbl, setSelTbl] = useState("");
  const [togglingTbl, setTogglingTbl] = useState("");
  const [batchMode, setBatchMode] = useState(false);
  const [checkedTbls, setCheckedTbls] = useState<string[]>([]);
  const [batchBusy, setBatchBusy] = useState(false);
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});

  useEffect(() => {
    setCollapsedGroups({});
  }, [ds.id]);

  const annotated = useMemo(() => {
    const list = schema?.tables ?? [];
    return list.map((tb) => ({
      table: tb,
      block: getTableBlockState(tb.name, ds.allowTables, ds.denyTables),
    }));
  }, [schema, ds.allowTables, ds.denyTables]);

  const counts = useMemo(() => {
    const total = annotated.length;
    const disabled = annotated.filter((x) => x.block.blocked).length;
    return { total, active: total - disabled, disabled };
  }, [annotated]);

  const tables = useMemo(() => {
    const term = q.trim().toLowerCase();
    return annotated.filter(({ table: tb, block }) => {
      if (statusFilter === "active" && block.blocked) return false;
      if (statusFilter === "disabled" && !block.blocked) return false;
      if (!term) return true;
      return (
        tb.name.toLowerCase().includes(term) ||
        (tb.comment ?? "").toLowerCase().includes(term) ||
        tb.columns.some((c) => c.name.toLowerCase().includes(term) || (c.comment ?? "").toLowerCase().includes(term))
      );
    });
  }, [annotated, q, statusFilter]);

  const activeEntry = tables.find((x) => x.table.name === selTbl) ?? tables[0] ?? null;
  const active = activeEntry?.table ?? null;
  const activeBlock = activeEntry?.block ?? { blocked: false };

  // Organize tables into a collapsible vertical tree:
  // 1) Schema-qualified names (e.g. public.users, shop.orders) group by schema.
  // 2) Flat lists with >= 8 tables and shared prefix_ group by prefix.
  // 3) Otherwise wrap cleanly under a single database/root node.
  const treeGroups = useMemo(() => {
    type Entry = (typeof tables)[number];
    type Group = { key: string; label: string; kind: "db" | "folder"; items: { entry: Entry; shortName: string }[] };
    if (tables.length === 0) return [] as Group[];

    const hasSchemaDot = tables.some((x) => x.table.name.includes("."));
    if (hasSchemaDot) {
      const map = new Map<string, { entry: Entry; shortName: string }[]>();
      for (const entry of tables) {
        const dot = entry.table.name.indexOf(".");
        const grp = dot > 0 ? entry.table.name.slice(0, dot) : ds.database || t("ds.tree.otherGroup");
        const shortName = dot > 0 ? entry.table.name.slice(dot + 1) : entry.table.name;
        const arr = map.get(grp) ?? [];
        arr.push({ entry, shortName });
        map.set(grp, arr);
      }
      return Array.from(map.entries()).map(([label, items]) => ({
        key: "s:" + label,
        label,
        kind: "folder" as const,
        items,
      }));
    }

    if (tables.length >= 8) {
      const countsByPrefix = new Map<string, number>();
      for (const entry of tables) {
        const idx = entry.table.name.indexOf("_");
        if (idx >= 2 && idx < entry.table.name.length - 1) {
          const pfx = entry.table.name.slice(0, idx);
          countsByPrefix.set(pfx, (countsByPrefix.get(pfx) ?? 0) + 1);
        }
      }
      const validPrefixes = new Set(Array.from(countsByPrefix.entries()).filter(([, c]) => c >= 2).map(([k]) => k));
      if (validPrefixes.size >= 2) {
        const grouped = new Map<string, { entry: Entry; shortName: string }[]>();
        const ungrouped: { entry: Entry; shortName: string }[] = [];
        for (const entry of tables) {
          const idx = entry.table.name.indexOf("_");
          const pfx = idx >= 2 ? entry.table.name.slice(0, idx) : "";
          if (pfx && validPrefixes.has(pfx)) {
            const arr = grouped.get(pfx) ?? [];
            arr.push({ entry, shortName: entry.table.name });
            grouped.set(pfx, arr);
          } else {
            ungrouped.push({ entry, shortName: entry.table.name });
          }
        }
        const out: Group[] = Array.from(grouped.entries()).map(([pfx, items]) => ({
          key: "p:" + pfx,
          label: `${pfx}_*`,
          kind: "folder" as const,
          items,
        }));
        if (ungrouped.length > 0) {
          out.push({ key: "p:__other", label: t("ds.tree.otherGroup"), kind: "folder", items: ungrouped });
        }
        return out;
      }
    }

    const rootLabel = ds.database || ds.name || t("ds.tree.allTables");
    return [
      {
        key: "root",
        label: rootLabel,
        kind: "db" as const,
        items: tables.map((entry) => ({ entry, shortName: entry.table.name })),
      },
    ];
  }, [tables, ds.database, ds.name]);

  const toggleGroup = (key: string) => {
    setCollapsedGroups((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  const triggerToggle = async (tableName: string, enable: boolean) => {
    setTogglingTbl(tableName);
    try {
      await onToggleTable(tableName, enable);
    } catch (e) {
      toast((e as Error).message);
    } finally {
      setTogglingTbl("");
    }
  };

  const toggleChecked = (name: string) => {
    setCheckedTbls((prev) => (prev.includes(name) ? prev.filter((x) => x !== name) : [...prev, name]));
  };

  const visibleNames = useMemo(() => tables.map((x) => x.table.name), [tables]);
  const allVisibleChecked = visibleNames.length > 0 && visibleNames.every((n) => checkedTbls.includes(n));

  const runBatch = async (enable: boolean) => {
    if (checkedTbls.length === 0) return;
    setBatchBusy(true);
    try {
      await onBatchToggleTables(checkedTbls, enable);
      setCheckedTbls([]);
      setBatchMode(false);
    } catch (e) {
      toast((e as Error).message);
    } finally {
      setBatchBusy(false);
    }
  };

  if (!schema || (schema.tables?.length ?? 0) === 0) {
    return (
      <div className="ds-secbox" style={{ alignItems: "center", textAlign: "center", padding: 32 }}>
        <Table2 size={22} className="muted" />
        <p className="small muted" style={{ margin: 0, maxWidth: "46ch" }}>
          {t("ds.schemaEmpty")}
        </p>
        <button type="button" className="btn sm pri" onClick={onSync}>
          <RefreshCw size={13} />
          {t("ds.sync")}
        </button>
      </div>
    );
  }

  return (
    <div className="ds-schema-split">
      <div className="ds-tbl-rail">
        <label className="ds-search">
          <Search size={12} aria-hidden />
          <input value={q} placeholder={t("ds.schemaSearch")} onChange={(e) => setQ(e.target.value)} />
        </label>
        <div className="ds-tbl-filters">
          <div className="ds-tbl-fgrp" role="group">
            <button type="button" className={statusFilter === "all" ? "on" : ""} onClick={() => setStatusFilter("all")}>
              {t("ds.tbl.filterAll")} <em>{counts.total}</em>
            </button>
            <button type="button" className={statusFilter === "active" ? "on" : ""} onClick={() => setStatusFilter("active")}>
              {t("ds.tbl.filterActive")} <em>{counts.active}</em>
            </button>
            <button
              type="button"
              className={(statusFilter === "disabled" ? "on " : "") + (counts.disabled > 0 ? "warn" : "")}
              onClick={() => setStatusFilter("disabled")}
            >
              {t("ds.tbl.filterDisabled")} <em>{counts.disabled}</em>
            </button>
          </div>
          {counts.total > 1 && (
            <button
              type="button"
              className={"ds-batch-btn" + (batchMode ? " on" : "")}
              onClick={() => {
                setBatchMode(!batchMode);
                setCheckedTbls([]);
              }}
            >
              {batchMode ? t("ds.tbl.batchDone") : t("ds.tbl.batchMode")}
            </button>
          )}
        </div>
        {batchMode && (
          <div className="ds-batch-bar">
            <label className="small" style={{ display: "inline-flex", alignItems: "center", gap: 5, cursor: "pointer" }}>
              <input
                type="checkbox"
                className="ds-tbl-chk"
                checked={allVisibleChecked}
                onChange={() => setCheckedTbls(allVisibleChecked ? [] : visibleNames)}
              />
              {t("ds.tbl.selectAll")}
            </label>
            <div className="ds-batch-bar-acts">
              <button type="button" className="btn sm ghost" disabled={batchBusy || checkedTbls.length === 0} onClick={() => void runBatch(true)}>
                {t("ds.tbl.enableSelected", { n: checkedTbls.length })}
              </button>
              <button type="button" className="btn sm ghost" disabled={batchBusy || checkedTbls.length === 0} onClick={() => void runBatch(false)}>
                {t("ds.tbl.disableSelected", { n: checkedTbls.length })}
              </button>
            </div>
          </div>
        )}
        <div className="ds-tbl-list" role="tree">
          {treeGroups.length === 0 ? (
            <div className="small muted" style={{ padding: "14px 8px", textAlign: "center" }}>
              {t("ds.tbl.emptyFilter")}
            </div>
          ) : (
            treeGroups.map((grp) => {
              const isOpen = q.trim().length > 0 || !collapsedGroups[grp.key];
              const activeInGrp = grp.items.filter((x) => !x.entry.block.blocked).length;
              return (
                <div key={grp.key} className="ds-tree-node" role="treeitem" aria-expanded={isOpen}>
                  <button type="button" className="ds-tree-grp" onClick={() => toggleGroup(grp.key)}>
                    {isOpen ? <ChevronDown size={13} className="ds-tree-chv" /> : <ChevronRight size={13} className="ds-tree-chv" />}
                    {grp.kind === "db" ? (
                      <Database size={13} className="ds-tree-ic" />
                    ) : isOpen ? (
                      <FolderOpen size={13} className="ds-tree-ic" />
                    ) : (
                      <Folder size={13} className="ds-tree-ic" />
                    )}
                    <span className="ds-tree-lbl" title={grp.label}>
                      {grp.label}
                    </span>
                    <span className="ds-tree-cnt">
                      {activeInGrp < grp.items.length ? `${activeInGrp}/${grp.items.length}` : grp.items.length}
                    </span>
                  </button>
                  {isOpen && (
                    <div className="ds-tree-children" role="group">
                      {grp.items.map(({ entry: { table: tb, block }, shortName }) => (
                        <div
                          key={tb.name}
                          className={"ds-tbl-row" + (active?.name === tb.name ? " on" : "") + (block.blocked ? " off" : "")}
                        >
                          {batchMode && (
                            <input
                              type="checkbox"
                              className="ds-tbl-chk"
                              checked={checkedTbls.includes(tb.name)}
                              onChange={() => toggleChecked(tb.name)}
                            />
                          )}
                          <button type="button" className="ds-tbl-pick" onClick={() => setSelTbl(tb.name)}>
                            <Table2 size={12} className="ds-tbl-ic" />
                            <span className="ds-tbl-name" title={tb.name}>
                              {shortName}
                            </span>
                            <em>{tb.columns?.length ?? 0}</em>
                          </button>
                          {!batchMode && (
                            <button
                              type="button"
                              role="switch"
                              aria-checked={!block.blocked}
                              aria-label={block.blocked ? t("ds.tbl.enableAction") : t("ds.tbl.disableAction")}
                              title={block.blocked ? t("ds.tbl.enableTip") : t("ds.tbl.disableTip")}
                              disabled={togglingTbl === tb.name}
                              className="ds-tbl-sw"
                              onClick={() => void triggerToggle(tb.name, block.blocked)}
                            />
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      </div>

      {active && (
        <div className="ds-col-pane">
          <div className="ds-col-head">
            <div className="ds-col-title">
              <b>{active.name}</b>
              <span className={"ds-tbl-pill " + (activeBlock.blocked ? "off" : "ok")}>
                {activeBlock.blocked ? t("ds.tbl.badgeDisabled") : t("ds.tbl.badgeActive")}
              </span>
              <span className="small muted">
                {t("ds.rowsEst", { n: active.rowCount ?? 0 })}
                {active.comment ? ` · ${active.comment}` : ""}
              </span>
            </div>
            <div className="ds-col-acts">
              <button
                type="button"
                className={"btn sm " + (activeBlock.blocked ? "pri" : "ghost")}
                disabled={togglingTbl === active.name}
                onClick={() => void triggerToggle(active.name, activeBlock.blocked)}
              >
                {activeBlock.blocked ? <Eye size={12} /> : <EyeOff size={12} />}
                {activeBlock.blocked ? t("ds.tbl.enableAction") : t("ds.tbl.disableAction")}
              </button>
              <button
                type="button"
                className="btn sm ghost"
                disabled={activeBlock.blocked}
                onClick={() => onInspectTable(active.name)}
              >
                <Play size={11} />
                {t("ds.runInPlay")}
              </button>
            </div>
          </div>
          {activeBlock.blocked && (
            <div className="ds-disabled-bar">
              <div className="ds-disabled-bar-l">
                <EyeOff size={13} style={{ flex: "none" }} />
                <span>
                  {activeBlock.byDenyRule && (activeBlock.byDenyRule.includes("*") || activeBlock.byDenyRule.includes("?"))
                    ? t("ds.tbl.disabledByRule", { rule: activeBlock.byDenyRule })
                    : t("ds.tbl.disabledNotice")}
                </span>
              </div>
              {activeBlock.byDenyRule && (activeBlock.byDenyRule.includes("*") || activeBlock.byDenyRule.includes("?")) && (
                <button type="button" className="btn sm ghost" onClick={onOpenSecurity}>
                  <Shield size={12} />
                  {t("ds.tab.security")}
                </button>
              )}
            </div>
          )}
          <div className={"ds-col-scroll" + (activeBlock.blocked ? " dim" : "")}>
            <table className="ds-col-tbl">
              <thead>
                <tr>
                  <th>{t("ds.col.name")}</th>
                  <th>{t("ds.col.type")}</th>
                  <th>{t("ds.col.meta")}</th>
                  <th>{t("ds.col.mask")}</th>
                </tr>
              </thead>
              <tbody>
                {active.columns.map((c) => {
                  const ruleKey = `${active.name}.${c.name}`.toLowerCase();
                  const curMask: MaskMode = ds.maskRules?.[ruleKey] ?? ds.maskRules?.[c.name.toLowerCase()] ?? c.autoMask ?? "none";
                  return (
                    <tr key={c.name}>
                      <td>
                        <div className="ds-cname-cell">
                          <span>{c.name}</span>
                          {c.primaryKey && <span className="ds-ktag pk">PK</span>}
                          {c.foreignKey && (
                            <span className="ds-ktag fk" title={c.foreignKey}>
                              FK→{c.foreignKey}
                            </span>
                          )}
                          {c.indexed && !c.primaryKey && <span className="ds-ktag idx">IDX</span>}
                        </div>
                      </td>
                      <td className="mono muted">{c.type}</td>
                      <td>
                        {c.comment && <div>{c.comment}</div>}
                        {c.keywordPath && c.keywordPath !== c.name && <div className="small muted mono">{t("ds.aggPath", { path: c.keywordPath })}</div>}
                        {(c.samples?.length ?? 0) > 0 && (
                          <div className="ds-samples">
                            {c.samples!.map((sv) => (
                              <span key={sv} className="ds-sample">
                                {sv}
                              </span>
                            ))}
                          </div>
                        )}
                      </td>
                      <td>
                        <select
                          className={"ds-masksel" + (curMask !== "none" ? " active" : "")}
                          value={curMask}
                          onChange={(e) => void onUpdateMask(ruleKey, e.target.value as MaskMode)}
                        >
                          <option value="none">{t("ds.mask.none")}</option>
                          <option value="mask">{t("ds.mask.mask")}</option>
                          <option value="hash">{t("ds.mask.hash")}</option>
                          <option value="redact">{t("ds.mask.redact")}</option>
                        </select>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}

function SemanticsTab({
  ds,
  schema,
  onSave,
  onRunVerified,
}: {
  ds: DataSourceView;
  schema: SchemaSnapshot | null;
  onSave: (patch: Partial<DataSourceView>) => Promise<void>;
  onRunVerified: (vq: VerifiedQuery) => void;
}) {
  const [addG, setAddG] = useState(false);
  const [editGId, setEditGId] = useState("");
  const [gTerm, setGTerm] = useState("");
  const [gDef, setGDef] = useState("");
  const [gTables, setGTables] = useState("");

  const [addV, setAddV] = useState(false);
  const [editVId, setEditVId] = useState("");
  const [vQ, setVQ] = useState("");
  const [vSql, setVSql] = useState("");
  const [vIdx, setVIdx] = useState("");
  const [vNote, setVNote] = useState("");

  const syncedTables = useMemo(
    () => (schema?.tables ?? []).filter((tb) => !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked).map((tb) => tb.name),
    [schema, ds.allowTables, ds.denyTables],
  );

  const selectedTableList = useMemo(
    () =>
      gTables
        .split(",")
        .map((x) => x.trim())
        .filter(Boolean),
    [gTables],
  );

  const toggleGlossaryTable = (tbl: string) => {
    const exists = selectedTableList.some((x) => x.toLowerCase() === tbl.toLowerCase());
    const next = exists ? selectedTableList.filter((x) => x.toLowerCase() !== tbl.toLowerCase()) : [...selectedTableList, tbl];
    setGTables(next.join(", "));
  };

  const resetGlossaryForm = () => {
    setEditGId("");
    setGTerm("");
    setGDef("");
    setGTables("");
    setAddG(false);
  };

  const startEditGlossary = (g: GlossaryTerm) => {
    setEditGId(g.id);
    setGTerm(g.term);
    setGDef(g.definition);
    setGTables((g.tables ?? []).join(", "));
    setAddG(true);
  };

  const saveGlossary = async () => {
    if (!gTerm.trim() || !gDef.trim()) return;
    const item: GlossaryTerm = {
      id: editGId,
      term: gTerm.trim(),
      definition: gDef.trim(),
      tables: selectedTableList,
    };
    const nextList = editGId
      ? (ds.glossary ?? []).map((x) => (x.id === editGId ? item : x))
      : [item, ...(ds.glossary ?? [])];
    await onSave({ glossary: nextList });
    resetGlossaryForm();
  };

  const removeGlossary = async (id: string) => {
    await onSave({ glossary: (ds.glossary ?? []).filter((x) => x.id !== id) });
    if (editGId === id) resetGlossaryForm();
  };

  const resetVerifiedForm = () => {
    setEditVId("");
    setVQ("");
    setVSql("");
    setVIdx("");
    setVNote("");
    setAddV(false);
  };

  const startEditVerified = (vq: VerifiedQuery) => {
    setEditVId(vq.id);
    setVQ(vq.question);
    setVSql(vq.query);
    setVIdx(vq.index ?? "");
    setVNote(vq.note ?? "");
    setAddV(true);
  };

  const saveVerified = async () => {
    if (!vQ.trim() || !vSql.trim()) return;
    const item: VerifiedQuery = {
      id: editVId,
      question: vQ.trim(),
      query: vSql.trim(),
      index: vIdx.trim() || undefined,
      note: vNote.trim() || undefined,
    };
    const nextList = editVId
      ? (ds.verified ?? []).map((x) => (x.id === editVId ? item : x))
      : [item, ...(ds.verified ?? [])];
    await onSave({ verified: nextList });
    resetVerifiedForm();
  };

  const removeVerified = async (id: string) => {
    await onSave({ verified: (ds.verified ?? []).filter((x) => x.id !== id) });
    if (editVId === id) resetVerifiedForm();
  };

  return (
    <>
      <section className="ds-secbox">
        <div className="ds-secbox-h">
          <div>
            <b>{t("ds.glossaryTitle")}</b>
            <p>{t("ds.glossarySub")}</p>
          </div>
          <button
            type="button"
            className="btn sm"
            onClick={() => {
              if (addG) resetGlossaryForm();
              else setAddG(true);
            }}
          >
            <Plus size={12} />
            {t("ds.glossaryAdd")}
          </button>
        </div>

        {addG && (
          <div className="ds-inlineform">
            {editGId && <span className="small muted">{t("ds.glossaryEdit")}</span>}
            <div className="ds-inlineform-row">
              <input className="fi" value={gTerm} placeholder={t("ds.glossaryTermPh")} onChange={(e) => setGTerm(e.target.value)} />
              <input className="fi mono" value={gTables} placeholder={t("ds.glossaryTablesPh")} onChange={(e) => setGTables(e.target.value)} />
            </div>
            {syncedTables.length > 0 && (
              <div className="ds-tbl-chips">
                <span className="small muted">{t("ds.glossaryPickTables")}</span>
                {syncedTables.slice(0, 14).map((tb) => {
                  const on = selectedTableList.some((x) => x.toLowerCase() === tb.toLowerCase());
                  return (
                    <button key={tb} type="button" className={"ds-tbl-chip" + (on ? " on" : "")} onClick={() => toggleGlossaryTable(tb)}>
                      {tb}
                    </button>
                  );
                })}
              </div>
            )}
            <textarea className="fi" rows={2} value={gDef} placeholder={t("ds.glossaryDefPh")} onChange={(e) => setGDef(e.target.value)} />
            <div style={{ display: "flex", justifyContent: "flex-end", gap: 6 }}>
              <button type="button" className="btn sm ghost" onClick={resetGlossaryForm}>
                {t("common.cancel")}
              </button>
              <button type="button" className="btn sm pri" disabled={!gTerm.trim() || !gDef.trim()} onClick={() => void saveGlossary()}>
                {t("common.save")}
              </button>
            </div>
          </div>
        )}

        {(ds.glossary?.length ?? 0) === 0 ? (
          <p className="small muted" style={{ margin: 0 }}>
            {t("ds.glossaryEmpty")}
          </p>
        ) : (
          <div className="ds-gloss-list">
            {ds.glossary!.map((g) => (
              <div key={g.id} className="ds-gloss-card">
                <div className="ds-card-h">
                  <b>{g.term}</b>
                  <div style={{ display: "flex", gap: 2 }}>
                    <button type="button" className="ix" title={t("ds.glossaryEdit")} onClick={() => startEditGlossary(g)}>
                      <Pencil size={13} />
                    </button>
                    <button type="button" className="ix" onClick={() => void removeGlossary(g.id)}>
                      <Trash2 size={13} />
                    </button>
                  </div>
                </div>
                <div className="small">{g.definition}</div>
                {(g.tables?.length ?? 0) > 0 && (
                  <div className="ds-samples">
                    {g.tables!.map((tb) => (
                      <span key={tb} className="ds-sample">
                        {tb}
                      </span>
                    ))}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="ds-secbox">
        <div className="ds-secbox-h">
          <div>
            <b>{t("ds.verifiedTitle")}</b>
            <p>{t("ds.verifiedSub")}</p>
          </div>
          <button
            type="button"
            className="btn sm"
            onClick={() => {
              if (addV) resetVerifiedForm();
              else setAddV(true);
            }}
          >
            <Plus size={12} />
            {t("ds.verifiedAdd")}
          </button>
        </div>

        {addV && (
          <div className="ds-inlineform">
            {editVId && <span className="small muted">{t("ds.verifiedEdit")}</span>}
            <input className="fi" value={vQ} placeholder={t("ds.verifiedQPh")} onChange={(e) => setVQ(e.target.value)} />
            {(ds.driver === "elasticsearch" || ds.driver === "aliyun_sls") && (
              <input className="fi mono" value={vIdx} placeholder={ds.driver === "aliyun_sls" ? t("ds.playLogstorePh") : t("ds.playIndexPh")} onChange={(e) => setVIdx(e.target.value)} />
            )}
            <textarea className="fi mono" rows={3} value={vSql} placeholder={t("ds.verifiedSqlPh")} onChange={(e) => setVSql(e.target.value)} />
            <input className="fi" value={vNote} placeholder={t("ds.verifiedNotePh")} onChange={(e) => setVNote(e.target.value)} />
            <div style={{ display: "flex", justifyContent: "flex-end", gap: 6 }}>
              <button type="button" className="btn sm ghost" onClick={resetVerifiedForm}>
                {t("common.cancel")}
              </button>
              <button type="button" className="btn sm pri" disabled={!vQ.trim() || !vSql.trim()} onClick={() => void saveVerified()}>
                {t("common.save")}
              </button>
            </div>
          </div>
        )}

        {(ds.verified?.length ?? 0) === 0 ? (
          <p className="small muted" style={{ margin: 0 }}>
            {t("ds.verifiedEmpty")}
          </p>
        ) : (
          <div className="ds-vq-list">
            {ds.verified!.map((vq) => (
              <div key={vq.id} className="ds-vq-card">
                <div className="ds-card-h">
                  <b>{vq.question}</b>
                  <div style={{ display: "flex", gap: 4 }}>
                    <button type="button" className="btn sm ghost" onClick={() => onRunVerified(vq)}>
                      <Play size={11} />
                      {t("ds.runInPlay")}
                    </button>
                    <button
                      type="button"
                      className="btn sm ghost"
                      title={t("ds.lark.scheduleBtn")}
                      onClick={() => {
                        const cmd = t("ds.lark.schedulePrompt", { ds: ds.name, q: vq.question });
                        void navigator.clipboard?.writeText(cmd);
                        toast(t("ds.lark.scheduleCopied"));
                      }}
                    >
                      <Clock size={11} />
                      {t("ds.lark.scheduleBtn")}
                    </button>
                    <button type="button" className="ix" title={t("ds.verifiedEdit")} onClick={() => startEditVerified(vq)}>
                      <Pencil size={13} />
                    </button>
                    <button type="button" className="ix" onClick={() => void removeVerified(vq.id)}>
                      <Trash2 size={13} />
                    </button>
                  </div>
                </div>
                {vq.note && <div className="small muted">{vq.note}</div>}
                <pre className="ds-vq-code">{vq.index ? `[${vq.index}]\n${vq.query}` : vq.query}</pre>
              </div>
            ))}
          </div>
        )}
      </section>
    </>
  );
}

function SecurityTab({
  ds,
  agents,
  onSave,
}: {
  ds: DataSourceView;
  agents: AgentView[];
  onSave: (patch: Partial<DataSourceView>) => Promise<void>;
}) {
  const [maxRows, setMaxRows] = useState(ds.maxRows ?? 500);
  const [timeoutSec, setTimeoutSec] = useState(ds.timeoutSec ?? 15);
  const [autoMaskPii, setAutoMaskPii] = useState(ds.autoMaskPii);
  const [blockExport, setBlockExport] = useState(!!ds.blockExternalExport);
  const [allowStr, setAllowStr] = useState((ds.allowTables ?? []).join(", "));
  const [denyStr, setDenyStr] = useState((ds.denyTables ?? []).join(", "));
  const [selAgents, setSelAgents] = useState<string[]>(ds.agents ?? []);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setMaxRows(ds.maxRows ?? 500);
    setTimeoutSec(ds.timeoutSec ?? 15);
    setAutoMaskPii(ds.autoMaskPii);
    setBlockExport(!!ds.blockExternalExport);
    setAllowStr((ds.allowTables ?? []).join(", "));
    setDenyStr((ds.denyTables ?? []).join(", "));
    setSelAgents(ds.agents ?? []);
  }, [ds.id, ds.updatedAt]);

  const toggleAgent = (id: string) => {
    setSelAgents((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const save = async () => {
    setSaving(true);
    try {
      await onSave({
        maxRows: Math.max(10, Math.min(5000, Number(maxRows) || 500)),
        timeoutSec: Math.max(3, Math.min(120, Number(timeoutSec) || 15)),
        autoMaskPii,
        blockExternalExport: blockExport,
        allowTables: allowStr.split(",").map((x) => x.trim()).filter(Boolean),
        denyTables: denyStr.split(",").map((x) => x.trim()).filter(Boolean),
        agents: selAgents,
      });
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <section className="ds-secbox">
        <div className="ds-secbox-h">
          <div>
            <b>{t("ds.sec.guardTitle")}</b>
          </div>
        </div>
        <div className="ds-secgrid">
          <div className="ds-field">
            <label>{t("ds.sec.maxRows")}</label>
            <input className="fi" type="number" min={10} max={5000} value={maxRows} onChange={(e) => setMaxRows(Number(e.target.value))} />
          </div>
          <div className="ds-field">
            <label>{t("ds.sec.timeout")}</label>
            <input className="fi" type="number" min={3} max={120} value={timeoutSec} onChange={(e) => setTimeoutSec(Number(e.target.value))} />
          </div>
        </div>
        <label className="small" style={{ display: "inline-flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
          <input type="checkbox" checked={autoMaskPii} onChange={(e) => setAutoMaskPii(e.target.checked)} />
          {t("ds.sec.autoMask")}
        </label>
        <label className="small" style={{ display: "inline-flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
          <input type="checkbox" checked={blockExport} onChange={(e) => setBlockExport(e.target.checked)} />
          {t("ds.sec.blockExport")}
        </label>
        <div className="ds-field">
          <label>{t("ds.sec.allowTables")}</label>
          <input className="fi mono" value={allowStr} placeholder="orders, users, app-events-*" onChange={(e) => setAllowStr(e.target.value)} />
        </div>
        <div className="ds-field">
          <label>{t("ds.sec.denyTables")}</label>
          <input className="fi mono" value={denyStr} placeholder="payroll*, *.audit_secrets" onChange={(e) => setDenyStr(e.target.value)} />
        </div>
      </section>

      <section className="ds-secbox">
        <div className="ds-secbox-h">
          <div>
            <b>{t("ds.sec.agentsTitle")}</b>
            <p>{t("ds.sec.agentsSub")}</p>
          </div>
          {selAgents.length === 0 && <span className="ds-env e-prod">{t("ds.sec.allAgents")}</span>}
        </div>
        <div className="ds-agentgrid">
          {agents.map((ag) => {
            const on = selAgents.includes(ag.id);
            return (
              <button key={ag.id} type="button" className={"ds-agentchip" + (on ? " on" : "")} onClick={() => toggleAgent(ag.id)}>
                <Avatar agent={ag} size={18} />
                <span>{ag.name}</span>
                {on && <Check size={12} />}
              </button>
            );
          })}
        </div>
      </section>

      <div style={{ display: "flex", justifyContent: "flex-end" }}>
        <button type="button" className="btn pri" disabled={saving} onClick={() => void save()}>
          {t("ds.sec.save")}
        </button>
      </div>
    </>
  );
}

interface DriverDraft {
  host: string;
  port: number;
  database: string;
  schema: string;
  username: string;
  password: string;
  tlsMode: string;
  url: string;
  csvPath: string;
  authType: string;
}

function emptyDriverDraft(d: DataSourceDriver): DriverDraft {
  return {
    host: d === "mysql" || d === "postgres" || d === "clickhouse" ? "127.0.0.1" : "",
    port: DEFAULT_PORT[d],
    database: "",
    schema: "",
    username: "",
    password: "",
    tlsMode: d === "postgres" ? "prefer" : "disable",
    url: "",
    csvPath: "",
    authType: "basic",
  };
}

function ConnectionModal({
  initial,
  presetDriver,
  onClose,
  onSaved,
}: {
  initial: DataSourceView | null;
  presetDriver: DataSourceDriver;
  onClose: () => void;
  onSaved: (ds: DataSourceView) => void;
}) {
  const initDriver = initial?.driver ?? presetDriver;
  const [driver, setDriver] = useState<DataSourceDriver>(initDriver);
  const [uri, setUri] = useState("");
  const [name, setName] = useState(initial?.name ?? "");
  const [env, setEnv] = useState(initial?.env ?? (initDriver === "sqlite" ? "local" : "prod"));
  const [description, setDescription] = useState(initial?.description ?? "");
  const [host, setHost] = useState(initial?.host ?? emptyDriverDraft(initDriver).host);
  const [port, setPort] = useState(initial?.port ?? DEFAULT_PORT[initDriver]);
  const [database, setDatabase] = useState(initial?.database ?? "");
  const [schema, setSchema] = useState(initial?.schema ?? "");
  const [username, setUsername] = useState(initial?.username ?? "");
  const [password, setPassword] = useState("");
  const [tlsMode, setTlsMode] = useState(initial?.tlsMode ?? emptyDriverDraft(initDriver).tlsMode);
  const [url, setUrl] = useState(initial?.url ?? "");
  const [csvPath, setCsvPath] = useState(initial?.csvPath ?? "");
  const [authType, setAuthType] = useState(initial?.authType ?? "basic");
  const [testing, setTesting] = useState(false);
  const [testRes, setTestRes] = useState<DataSourceTestResult | null>(null);
  const [saving, setSaving] = useState(false);
  const [uploading, setUploading] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);
  const draftsRef = useRef<Partial<Record<DataSourceDriver, DriverDraft>>>({});

  const applyDraft = (dr: DriverDraft) => {
    setHost(dr.host);
    setPort(dr.port);
    setDatabase(dr.database);
    setSchema(dr.schema);
    setUsername(dr.username);
    setPassword(dr.password);
    setTlsMode(dr.tlsMode);
    setUrl(dr.url);
    setCsvPath(dr.csvPath);
    setAuthType(dr.authType);
  };

  const pickDriver = (d: DataSourceDriver) => {
    if (d === driver) return;
    if (!initial) {
      // Save current driver's draft and load target driver's isolated draft (no credential leakage!)
      draftsRef.current[driver] = { host, port, database, schema, username, password, tlsMode, url, csvPath, authType };
      applyDraft(draftsRef.current[d] ?? emptyDriverDraft(d));
      if (d === "sqlite") setEnv("local");
      else if (env === "local") setEnv("prod");
    } else {
      setPort(DEFAULT_PORT[d]);
    }
    setDriver(d);
    setTestRes(null);
  };

  const hasRequiredConn = useMemo(() => {
    if (driver === "sqlite") return Boolean(url.trim() || csvPath.trim());
    if (driver === "elasticsearch") return Boolean(url.trim());
    if (driver === "aliyun_sls") {
      return Boolean((url.trim() || host.trim()) && database.trim() && username.trim() && (password.trim() || initial?.hasPassword));
    }
    return Boolean(host.trim());
  }, [driver, url, csvPath, host, database, username, password, initial?.hasPassword]);

  const buildPayload = (): DataSourceSaveReq => ({
    ...(initial ?? {}),
    name: name.trim() || `${t(`ds.driver.${driver}` as Key)} ${database || host || "DB"}`.trim(),
    driver,
    env,
    description: description.trim(),
    enabled: initial ? initial.enabled : true,
    autoMaskPii: initial ? initial.autoMaskPii : true,
    host: host.trim(),
    port: Number(port) || DEFAULT_PORT[driver],
    database: database.trim(),
    schema: schema.trim(),
    username: username.trim(),
    password: password || undefined,
    tlsMode,
    url: url.trim(),
    csvPath: csvPath.trim(),
    authType,
  });

  const parseUri = async () => {
    if (!uri.trim()) return;
    try {
      const p = await DataSourcesAPI.parseUri(uri.trim());
      const nextDriver = p.driver ?? driver;
      const base = emptyDriverDraft(nextDriver);
      applyDraft({
        host: p.host ? String(p.host) : base.host,
        port: p.port ? Number(p.port) : base.port,
        database: p.database ? String(p.database) : "",
        schema: p.schema ? String(p.schema) : "",
        username: p.username ? String(p.username) : "",
        password: p.password ? String(p.password) : "",
        tlsMode: p.tlsMode ? String(p.tlsMode) : base.tlsMode,
        url: p.url ? String(p.url) : "",
        csvPath: "",
        authType: p.authType ? String(p.authType) : base.authType,
      });
      setDriver(nextDriver);
      if (!name && (p.database || p.host)) setName(String(p.database || p.host));
      setUri("");
      setTestRes(null);
    } catch (e: any) {
      toast(e?.message ?? String(e));
    }
  };

  const handleUpload = async (file: File) => {
    setUploading(true);
    try {
      const r = await DataSourcesAPI.uploadFile(file);
      const ext = file.name.toLowerCase();
      if (ext.endsWith(".csv") || ext.endsWith(".tsv")) {
        setCsvPath(r.path);
        setUrl("");
      } else {
        setUrl(r.path);
        setCsvPath("");
      }
      if (!name.trim()) setName(file.name.replace(/\.[^.]+$/, ""));
      toast(t("ds.form.uploaded", { name: r.name }));
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setUploading(false);
    }
  };

  const doTest = async () => {
    setTesting(true);
    setTestRes(null);
    try {
      setTestRes(await DataSourcesAPI.test(buildPayload()));
    } catch (e: any) {
      setTestRes({ ok: false, latencyMs: 0, error: e?.message ?? String(e) });
    } finally {
      setTesting(false);
    }
  };

  const doSave = async () => {
    setSaving(true);
    try {
      const payload = buildPayload();
      const r = initial ? await DataSourcesAPI.update(initial.id, payload) : await DataSourcesAPI.create(payload);
      onSaved(r.datasource);
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="scrim" role="presentation" onClick={onClose}>
      <div className="modal ds-modal" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
        <div className="ds-mhead">
          <b>{initial ? t("ds.edit") : t("ds.add")}</b>
          <button type="button" className="ix" aria-label={t("common.close")} onClick={onClose}>
            <X size={14} />
          </button>
        </div>

        <div className="ds-mbody">
          <div className="ds-engpick">
            {DRIVERS.map((d) => (
              <button key={d} type="button" className={"ds-engopt" + (driver === d ? " on" : "")} onClick={() => pickDriver(d)}>
                <DriverBadge driver={d} size="sm" />
                <span>{t(`ds.driver.${d}` as Key)}</span>
              </button>
            ))}
          </div>

          {!initial && driver !== "sqlite" && driver !== "aliyun_sls" && (
            <div className="ds-field">
              <label>{t("ds.form.uriLabel")}</label>
              <div className="ds-uribar">
                <input
                  className="fi"
                  value={uri}
                  placeholder={t("ds.form.uriPh")}
                  onChange={(e) => setUri(e.target.value)}
                  onKeyDown={(e) => e.key === "Enter" && void parseUri()}
                />
                <button type="button" className="btn sm" onClick={() => void parseUri()}>
                  {t("ds.form.uriParse")}
                </button>
              </div>
            </div>
          )}

          <div className="ds-fgrid">
            <div className="ds-field">
              <label>{t("ds.form.name")}</label>
              <input className="fi" value={name} placeholder={t("ds.form.namePh")} onChange={(e) => setName(e.target.value)} />
            </div>
            <div className="ds-field">
              <label>{t("ds.form.env")}</label>
              <select className="fi" value={env} onChange={(e) => setEnv(e.target.value)}>
                {ENVS.map((ev) => (
                  <option key={ev} value={ev}>
                    {t(`ds.env.${ev}` as Key)}
                  </option>
                ))}
              </select>
            </div>
            <div className="ds-field span2">
              <label>{t("ds.form.desc")}</label>
              <input className="fi" value={description} placeholder={t("ds.form.descPh")} onChange={(e) => setDescription(e.target.value)} />
            </div>

            {(driver === "mysql" || driver === "postgres" || driver === "clickhouse") && (
              <>
                <div className="ds-field">
                  <label>{t("ds.form.host")}</label>
                  <input className="fi mono" value={host} onChange={(e) => setHost(e.target.value)} />
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.port")}</label>
                  <input className="fi mono" type="number" value={port} onChange={(e) => setPort(Number(e.target.value))} />
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.database")}</label>
                  <input className="fi mono" value={database} placeholder={driver === "postgres" ? "postgres" : driver === "clickhouse" ? "default" : "shop"} onChange={(e) => setDatabase(e.target.value)} />
                </div>
                {driver === "postgres" && (
                  <div className="ds-field">
                    <label>{t("ds.form.schema")}</label>
                    <input className="fi mono" value={schema} placeholder="public" onChange={(e) => setSchema(e.target.value)} />
                  </div>
                )}
                <div className="ds-field">
                  <label>{t("ds.form.tls")}</label>
                  <select className="fi" value={tlsMode} onChange={(e) => setTlsMode(e.target.value)}>
                    <option value="disable">disable</option>
                    <option value="prefer">prefer</option>
                    <option value="require">require</option>
                    <option value="skip-verify">skip-verify</option>
                  </select>
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.username")}</label>
                  <input className="fi mono" value={username} onChange={(e) => setUsername(e.target.value)} />
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.password")}</label>
                  <input
                    className="fi mono"
                    type="password"
                    value={password}
                    placeholder={initial?.hasPassword ? t("ds.form.passwordKeep") : "••••••••"}
                    onChange={(e) => setPassword(e.target.value)}
                  />
                </div>
              </>
            )}

            {driver === "elasticsearch" && (
              <>
                <div className="ds-field span2">
                  <label>{t("ds.form.url")}</label>
                  <input className="fi mono" value={url} placeholder="http://127.0.0.1:9200" onChange={(e) => setUrl(e.target.value)} />
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.authType")}</label>
                  <select className="fi" value={authType} onChange={(e) => setAuthType(e.target.value)}>
                    <option value="none">{t("ds.form.authNone")}</option>
                    <option value="basic">{t("ds.form.authBasic")}</option>
                    <option value="apikey">{t("ds.form.authApikey")}</option>
                    <option value="bearer">{t("ds.form.authBearer")}</option>
                  </select>
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.tls")}</label>
                  <select className="fi" value={tlsMode} onChange={(e) => setTlsMode(e.target.value)}>
                    <option value="disable">disable</option>
                    <option value="require">require</option>
                    <option value="skip-verify">skip-verify</option>
                  </select>
                </div>
                {authType === "basic" && (
                  <div className="ds-field">
                    <label>{t("ds.form.username")}</label>
                    <input className="fi mono" value={username} placeholder="elastic" onChange={(e) => setUsername(e.target.value)} />
                  </div>
                )}
                {authType !== "none" && (
                  <div className={"ds-field" + (authType !== "basic" ? " span2" : "")}>
                    <label>{t("ds.form.password")}</label>
                    <input
                      className="fi mono"
                      type="password"
                      value={password}
                      placeholder={initial?.hasPassword ? t("ds.form.passwordKeep") : "••••••••"}
                      onChange={(e) => setPassword(e.target.value)}
                    />
                  </div>
                )}
              </>
            )}

            {driver === "aliyun_sls" && (
              <>
                <div className="ds-field">
                  <label>{t("ds.form.slsEndpoint")}</label>
                  <input className="fi mono" value={url || host} placeholder="cn-hangzhou.log.aliyuncs.com" onChange={(e) => { setUrl(e.target.value); setHost(e.target.value); }} />
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.slsProject")}</label>
                  <input className="fi mono" value={database} placeholder="prod-app-logs" onChange={(e) => setDatabase(e.target.value)} />
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.slsAk")}</label>
                  <input className="fi mono" value={username} placeholder="LTAI5t..." onChange={(e) => setUsername(e.target.value)} />
                </div>
                <div className="ds-field">
                  <label>{t("ds.form.slsSk")}</label>
                  <input
                    className="fi mono"
                    type="password"
                    value={password}
                    placeholder={initial?.hasPassword ? t("ds.form.passwordKeep") : "••••••••"}
                    onChange={(e) => setPassword(e.target.value)}
                  />
                </div>
                <div className="ds-field span2">
                  <label>{t("ds.form.slsSts")}</label>
                  <input className="fi mono" value={schema} placeholder={t("ds.form.slsStsPh")} onChange={(e) => setSchema(e.target.value)} />
                </div>
              </>
            )}

            {driver === "sqlite" && (
              <div className="ds-field span2">
                <label>{t("ds.form.filePath")}</label>
                <div className="ds-uribar">
                  <input
                    className="fi mono"
                    value={csvPath || url}
                    placeholder={t("ds.form.filePathPh")}
                    onChange={(e) => {
                      const v = e.target.value;
                      if (v.toLowerCase().endsWith(".csv") || v.toLowerCase().endsWith(".tsv")) {
                        setCsvPath(v);
                        setUrl("");
                      } else {
                        setUrl(v);
                        setCsvPath("");
                      }
                    }}
                  />
                  <input
                    ref={fileRef}
                    type="file"
                    accept=".csv,.tsv,.sqlite,.sqlite3,.db"
                    style={{ display: "none" }}
                    onChange={(e) => {
                      const f = e.target.files?.[0];
                      if (f) void handleUpload(f);
                      e.target.value = "";
                    }}
                  />
                  <button type="button" className="btn sm" disabled={uploading} onClick={() => fileRef.current?.click()}>
                    {uploading ? <FileSpreadsheet size={12} /> : <Upload size={12} />}
                    {uploading ? t("ds.form.uploading") : t("ds.form.uploadBtn")}
                  </button>
                </div>
              </div>
            )}
          </div>

          {testRes && (
            <div className={"ds-testbanner " + (testRes.ok ? "ok" : "err")}>
              {testRes.ok ? (
                <>
                  <ShieldCheck size={14} />
                  <span>
                    {t("ds.testOk", { ms: testRes.latencyMs, ver: testRes.version || driver })}
                    {testRes.tableCount ? ` · ${t("ds.tablesCount", { n: testRes.tableCount })}` : ""}
                    {testRes.privilegeNote === "writable_guarded" ? ` · ${t("ds.writableWarn")}` : ""}
                  </span>
                </>
              ) : (
                <>
                  <ShieldAlert size={14} />
                  <span>{t("ds.testFail", { err: testRes.error || "failed" })}</span>
                </>
              )}
            </div>
          )}
        </div>

        <div className="ds-mfoot">
          <button type="button" className="btn sm" disabled={testing || !hasRequiredConn} onClick={() => void doTest()}>
            <Check size={13} />
            {testing ? t("ds.testing") : t("ds.test")}
          </button>
          <div style={{ display: "flex", gap: 8 }}>
            <button type="button" className="btn sm ghost" onClick={onClose}>
              {t("common.cancel")}
            </button>
            <button type="button" className="btn sm pri" disabled={saving || !name.trim() || !hasRequiredConn} onClick={() => void doSave()}>
              {t("common.save")}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
