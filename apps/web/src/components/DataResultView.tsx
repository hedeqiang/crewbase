import "../styles/29-datasources.css";
import { useEffect, useMemo, useState } from "react";
import { ArrowDown, ArrowUp, BarChart3, BookmarkPlus, Check, Code2, Copy, Download, FileJson, Send, ShieldAlert, Table2 } from "lucide-react";
import { DataSourcesAPI, type DataSourceDriver, type DataSourceQueryResult } from "../api";
import { t } from "../i18n";
import { toast } from "../store";
import { LarkSendModal } from "./LarkSendModal";
import mysqlIcon from "../assets/datasources/mysql.svg";
import mysqlDarkIcon from "../assets/datasources/mysql-dark.svg";
import postgresIcon from "../assets/datasources/postgres.svg";
import elasticsearchIcon from "../assets/datasources/elasticsearch.svg";
import elasticsearchDarkIcon from "../assets/datasources/elasticsearch-dark.svg";
import clickhouseIcon from "../assets/datasources/clickhouse.svg";
import sqliteIcon from "../assets/datasources/sqlite.svg";
import alibabacloudIcon from "@lobehub/icons-static-svg/icons/alibabacloud-color.svg";

const DRIVER_ICON: Record<DataSourceDriver, { light: string; dark?: string }> = {
  mysql: { light: mysqlIcon, dark: mysqlDarkIcon },
  postgres: { light: postgresIcon },
  elasticsearch: { light: elasticsearchIcon, dark: elasticsearchDarkIcon },
  clickhouse: { light: clickhouseIcon },
  sqlite: { light: sqliteIcon },
  aliyun_sls: { light: alibabacloudIcon },
};

export function DriverBadge({ driver, size = "md" }: { driver: DataSourceDriver; size?: "sm" | "md" | "lg" }) {
  const ic = DRIVER_ICON[driver];
  return (
    <span className={`ds-badge d-${driver}` + (size === "sm" ? " sm" : size === "lg" ? " lg" : "")} aria-hidden="true">
      {ic?.dark ? (
        <>
          <img className="ds-ic-light" src={ic.light} alt="" draggable={false} />
          <img className="ds-ic-dark" src={ic.dark} alt="" draggable={false} />
        </>
      ) : ic ? (
        <img src={ic.light} alt="" draggable={false} />
      ) : null}
    </span>
  );
}

function isNumVal(v: any): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

function csvEscape(v: any): string {
  if (v === null || v === undefined) return "";
  const s = typeof v === "object" ? JSON.stringify(v) : String(v);
  if (/[",\n\r]/.test(s)) return `"${s.replace(/"/g, '""')}"`;
  return s;
}

function formatFileTimestamp(): string {
  const d = new Date();
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}`;
}

function downloadCSV(res: DataSourceQueryResult) {
  const lines = [
    res.columns.map((c) => csvEscape(c.name)).join(","),
    ...res.rows.map((r) => res.columns.map((_, i) => csvEscape(r[i])).join(",")),
  ];
  const blob = new Blob(["\ufeff" + lines.join("\n")], { type: "text/csv;charset=utf-8;" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  const base = (res.datasourceName || "query").replace(/[\\/:*?"<>|]+/g, "_");
  a.download = `${base}-${formatFileTimestamp()}.csv`;
  a.click();
  URL.revokeObjectURL(url);
}

function pickDefaultMetricCol(columns: DataSourceQueryResult["columns"], numericCols: number[], query?: string): number {
  if (numericCols.length === 0) return -1;
  if (numericCols.length === 1) return numericCols[0];

  // 1. Prefer column referenced in SQL ORDER BY clause
  if (query) {
    const m = query.match(/order\s+by\s+[`"\[]?([a-zA-Z0-9_.\u4e00-\u9fa5]+)[`"\]]?/i);
    if (m) {
      const target = m[1].toLowerCase().split(".").pop() ?? "";
      const hit = numericCols.find((i) => columns[i]?.name.toLowerCase() === target);
      if (hit !== undefined) return hit;
    }
  }

  // 2. Prefer primary business metrics over plain counts/ids
  const metricRe = /(gmv|aov|amount|revenue|sales|total|sum|avg|rate|ratio|price|profit|cost|margin|budget|latency|duration|score|value|pay)/i;
  const preferred = numericCols.find((i) => metricRe.test(columns[i]?.name ?? ""));
  if (preferred !== undefined) return preferred;

  // 3. Avoid pure ID columns when another numeric column exists
  const nonId = numericCols.find((i) => !/(^|_)id$/i.test(columns[i]?.name ?? ""));
  return nonId ?? numericCols[0];
}

export function DataResultView({
  res,
  compact = false,
  defaultQuestion,
  onSavedVerified,
}: {
  res: DataSourceQueryResult;
  compact?: boolean;
  defaultQuestion?: string;
  onSavedVerified?: () => void;
}) {
  const [view, setView] = useState<"table" | "chart" | "json" | "explain">("table");
  const [showQuery, setShowQuery] = useState(false);
  const [expanded, setExpanded] = useState(!compact);
  const [filter, setFilter] = useState("");
  const [sortCol, setSortCol] = useState<number>(-1);
  const [sortAsc, setSortAsc] = useState(true);
  const [copied, setCopied] = useState(false);
  const [savingVq, setSavingVq] = useState(false);
  const [vqQuestion, setVqQuestion] = useState("");
  const [vqOpen, setVqOpen] = useState(false);
  const [larkOpen, setLarkOpen] = useState(false);

  // Reset transient per-result UI whenever a fresh query result arrives
  useEffect(() => {
    setVqOpen(false);
    setVqQuestion("");
    setFilter("");
    setSortCol(-1);
    setView((prev) => (prev === "explain" && !res.explain ? "table" : prev));
  }, [res]);

  const numericCols = useMemo(() => {
    const idx: number[] = [];
    for (let c = 0; c < res.columns.length; c++) {
      const sample = res.rows.slice(0, 20).map((r) => r[c]).filter((x) => x !== null && x !== undefined);
      if (sample.length > 0 && sample.every(isNumVal)) idx.push(c);
    }
    return idx;
  }, [res]);

  const labelCols = useMemo(() => {
    const numSet = new Set(numericCols);
    const idx: number[] = [];
    for (let c = 0; c < res.columns.length; c++) {
      if (!numSet.has(c)) idx.push(c);
    }
    return idx;
  }, [res, numericCols]);

  const defaultValIdx = useMemo(() => pickDefaultMetricCol(res.columns, numericCols, res.query), [res.columns, numericCols, res.query]);
  const [dimIdx, setDimIdx] = useState<number>(() => labelCols[0] ?? 0);
  const [valIdx, setValIdx] = useState<number>(() => defaultValIdx);

  useEffect(() => {
    setValIdx(defaultValIdx);
    setDimIdx(labelCols[0] ?? 0);
  }, [res, defaultValIdx, labelCols]);

  const effDim = labelCols.includes(dimIdx) ? dimIdx : (labelCols[0] ?? 0);
  const effVal = numericCols.includes(valIdx) ? valIdx : defaultValIdx;

  const filteredRows = useMemo(() => {
    const q = filter.trim().toLowerCase();
    let list = q
      ? res.rows.filter((r) => r.some((cell) => cell !== null && cell !== undefined && String(cell).toLowerCase().includes(q)))
      : res.rows;
    if (sortCol >= 0 && sortCol < res.columns.length) {
      list = [...list].sort((a, b) => {
        const av = a[sortCol];
        const bv = b[sortCol];
        if (av === bv) return 0;
        if (av === null || av === undefined) return 1;
        if (bv === null || bv === undefined) return -1;
        const cmp = isNumVal(av) && isNumVal(bv) ? av - bv : String(av).localeCompare(String(bv));
        return sortAsc ? cmp : -cmp;
      });
    }
    return list;
  }, [res, filter, sortCol, sortAsc]);

  const visibleRows = expanded ? filteredRows : filteredRows.slice(0, 8);
  const canCollapse = compact && filteredRows.length > 8;

  const toggleSort = (i: number) => {
    if (sortCol === i) setSortAsc(!sortAsc);
    else {
      setSortCol(i);
      setSortAsc(true);
    }
  };

  const copyQuery = () => {
    void navigator.clipboard?.writeText(res.query);
    setCopied(true);
    toast(t("ds.res.copied"));
    setTimeout(() => setCopied(false), 1500);
  };

  const saveVerified = async () => {
    if (!vqQuestion.trim() || !res.datasourceId) return;
    setSavingVq(true);
    try {
      await DataSourcesAPI.addVerified(res.datasourceId, {
        question: vqQuestion.trim(),
        query: res.query,
        index: res.index,
      });
      toast(t("ds.savedVerified"));
      setVqOpen(false);
      setVqQuestion("");
      onSavedVerified?.();
    } catch (e: any) {
      toast(e?.message ?? String(e));
    } finally {
      setSavingVq(false);
    }
  };

  const chartData = useMemo(() => {
    if (effVal < 0) return [];
    const items = res.rows.slice(0, 20).map((r, i) => ({
      label: r[effDim] !== null && r[effDim] !== undefined ? String(r[effDim]) : `#${i + 1}`,
      value: isNumVal(r[effVal]) ? r[effVal] : Number(r[effVal]) || 0,
    }));
    return items;
  }, [res, effDim, effVal]);
  const maxVal = Math.max(1e-9, ...chartData.map((d) => Math.abs(d.value)));

  return (
    <div className={"ds-res" + (compact ? " inchat" : "")}>
      <div className="ds-res-head">
        <div className="ds-res-meta">
          <DriverBadge driver={res.driver} size="sm" />
          <b>{res.datasourceName}</b>
          {res.index && <span className="ds-res-pill mono">{res.index}</span>}
          <span className="ds-res-pill">{t("ds.res.rows", { n: res.rowCount })}</span>
          {!!res.totalHits && res.totalHits > res.rowCount && <span className="ds-res-pill">{t("ds.res.totalHits", { n: res.totalHits })}</span>}
          <span className="ds-res-pill">{res.durationMs}ms</span>
          {res.truncated && <span className="ds-res-pill warn">{t("ds.res.truncated")}</span>}
          {(res.maskedColumns?.length ?? 0) > 0 && (
            <span className="ds-res-pill ok" title={res.maskedColumns!.join(", ")}>
              <ShieldAlert size={11} />
              {t("ds.res.masked", { n: res.maskedColumns!.length })}
            </span>
          )}
        </div>

        <div className="ds-res-acts">
          <button type="button" className="btn sm ghost" onClick={() => setShowQuery(!showQuery)}>
            <Code2 size={12} />
            {showQuery ? t("ds.res.hideQuery") : t("ds.res.showQuery")}
          </button>
          <div className="ds-vseg" role="tablist">
            <button type="button" role="tab" className={view === "table" ? "on" : ""} onClick={() => setView("table")}>
              <Table2 size={11} />
              {t("ds.res.table")}
            </button>
            <button type="button" role="tab" className={view === "chart" ? "on" : ""} onClick={() => setView("chart")}>
              <BarChart3 size={11} />
              {t("ds.res.chart")}
            </button>
            <button type="button" role="tab" className={view === "json" ? "on" : ""} onClick={() => setView("json")}>
              <FileJson size={11} />
              {t("ds.res.json")}
            </button>
            {res.explain && (
              <button type="button" role="tab" className={view === "explain" ? "on" : ""} onClick={() => setView("explain")}>
                {t("ds.res.explain")}
              </button>
            )}
          </div>
          {res.rows.length > 0 && (
            <button type="button" className="btn sm ghost" title={t("ds.res.exportCsv")} onClick={() => downloadCSV(res)}>
              <Download size={12} />
              {t("ds.res.exportShort")}
            </button>
          )}
          {res.datasourceId && (
            <button
              type="button"
              className="btn sm ghost"
              title={t("ds.lark.modalTitle")}
              onClick={() => setLarkOpen(true)}
            >
              <Send size={12} />
              {t("ds.lark.btn")}
            </button>
          )}
          {res.datasourceId && (
            <button
              type="button"
              className={"btn sm " + (vqOpen ? "pri" : "ghost")}
              title={t("ds.saveVerified")}
              onClick={() => {
                const next = !vqOpen;
                setVqOpen(next);
                if (next && !vqQuestion.trim() && defaultQuestion?.trim()) {
                  setVqQuestion(defaultQuestion.trim().slice(0, 120));
                }
              }}
            >
              <BookmarkPlus size={12} />
              {t("ds.res.saveShort")}
            </button>
          )}
        </div>
      </div>

      {showQuery && (
        <div className="ds-qdrawer">
          <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 6 }}>
            <span className="small muted">
              {res.driver === "elasticsearch"
                ? `POST /${res.index || ""}/_search`
                : res.driver === "aliyun_sls"
                  ? `SLS · ${res.index || ""}`
                  : "SQL"}
            </span>
            <button type="button" className="btn sm ghost" onClick={copyQuery}>
              {copied ? <Check size={12} /> : <Copy size={12} />}
              {copied ? t("ds.res.copied") : t("ds.res.copy")}
            </button>
          </div>
          <pre>{res.query}</pre>
        </div>
      )}

      {vqOpen && (
        <div className="ds-qdrawer ds-vq-savebar">
          <input
            className="fi"
            value={vqQuestion}
            placeholder={t("ds.verifiedQPh")}
            onChange={(e) => setVqQuestion(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") void saveVerified();
              if (e.key === "Escape") setVqOpen(false);
            }}
          />
          <button type="button" className="btn sm ghost" onClick={() => setVqOpen(false)}>
            {t("common.cancel")}
          </button>
          <button type="button" className="btn sm pri" disabled={savingVq || !vqQuestion.trim()} onClick={() => void saveVerified()}>
            {t("common.save")}
          </button>
        </div>
      )}

      {view === "table" && (
        <>
          {res.rows.length > 1 && (
            <div className="ds-res-filter">
              <input value={filter} placeholder={t("ds.res.filterPh")} onChange={(e) => setFilter(e.target.value)} />
              <span className="small muted">{t("ds.res.rows", { n: filteredRows.length })}</span>
            </div>
          )}
          {res.rows.length === 0 ? (
            <div style={{ padding: 18, textAlign: "center" }} className="small muted">
              {t("ds.res.empty")}
            </div>
          ) : (
            <div className="ds-tblwrap">
              <table className="ds-dtbl">
                <thead>
                  <tr>
                    {res.columns.map((c, i) => {
                      const isNum = numericCols.includes(i);
                      return (
                        <th key={`${c.name}-${i}`} className={isNum ? "num" : ""} onClick={() => toggleSort(i)}>
                          <span style={{ display: "inline-flex", alignItems: "center", gap: 4 }}>
                            {c.name}
                            {c.masked && <ShieldAlert size={11} />}
                            {sortCol === i && (sortAsc ? <ArrowUp size={11} /> : <ArrowDown size={11} />)}
                          </span>
                        </th>
                      );
                    })}
                  </tr>
                </thead>
                <tbody>
                  {visibleRows.map((row, r) => (
                    <tr key={r}>
                      {res.columns.map((col, c) => {
                        const v = row[c];
                        const isNull = v === null || v === undefined;
                        const isNum = isNumVal(v);
                        const txt = isNull ? "NULL" : typeof v === "object" ? JSON.stringify(v) : isNum ? v.toLocaleString() : String(v);
                        return (
                          <td key={c} className={(isNum ? "num" : "") + (col.masked ? " masked" : "") + (isNull ? " null" : "")} title={txt}>
                            {txt}
                          </td>
                        );
                      })}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {canCollapse && (
            <div className="ds-res-more">
              <button type="button" className="btn sm ghost" onClick={() => setExpanded(!expanded)}>
                {expanded ? t("ds.res.showLess") : t("ds.res.showAll", { n: filteredRows.length })}
              </button>
            </div>
          )}
        </>
      )}

      {view === "chart" && (
        <div className="ds-chart">
          {numericCols.length === 0 || res.rows.length === 0 ? (
            <div className="small muted">{t("ds.res.noChart")}</div>
          ) : (
            <>
              <div className="ds-chart-ctrl">
                <label>
                  {t("ds.res.dimCol")}{" "}
                  <select value={effDim} onChange={(e) => setDimIdx(Number(e.target.value))}>
                    {res.columns.map((c, i) => (
                      <option key={i} value={i}>
                        {c.name}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  {t("ds.res.valCol")}{" "}
                  <select value={effVal} onChange={(e) => setValIdx(Number(e.target.value))}>
                    {numericCols.map((i) => (
                      <option key={i} value={i}>
                        {res.columns[i].name}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
              <div className="ds-bars">
                {chartData.map((d, i) => (
                  <div key={i} className="ds-barrow">
                    <span className="ds-barlbl" title={d.label}>
                      {d.label}
                    </span>
                    <span className="ds-bartrk">
                      <i style={{ width: `${Math.max(2, Math.round((Math.abs(d.value) / maxVal) * 100))}%` }} />
                    </span>
                    <span className="ds-barval">{d.value.toLocaleString()}</span>
                  </div>
                ))}
              </div>
            </>
          )}
        </div>
      )}

      {view === "json" && (
        <div className="ds-qdrawer" style={{ borderBottom: 0 }}>
          <pre style={{ maxHeight: 340 }}>{JSON.stringify(res.rows.slice(0, 100).map((r) => Object.fromEntries(res.columns.map((c, i) => [c.name, r[i]]))), null, 2)}</pre>
        </div>
      )}

      {view === "explain" && res.explain && (
        <div className="ds-qdrawer" style={{ borderBottom: 0 }}>
          <pre style={{ maxHeight: 300 }}>{res.explain}</pre>
        </div>
      )}

      {(res.warnings?.length ?? 0) > 0 && <div className="ds-warnbox">{res.warnings!.join(" · ")}</div>}
      {larkOpen && <LarkSendModal res={res} defaultTitle={defaultQuestion} onClose={() => setLarkOpen(false)} />}
    </div>
  );
}
