import { useLayoutEffect, useMemo, useState } from "react";
import { ChevronDown, ChevronRight, Database, Eye, EyeOff, Folder, FolderOpen, Play, RefreshCw, Search, Shield, Table2 } from "lucide-react";
import type { DataSourceView, MaskMode, SchemaSnapshot } from "../../../api";
import { t } from "../../../i18n";
import { toast, toastError } from "../../../store";
import { EmptyState } from "../../EmptyState";
import { applyTableToggle, getTableBlockState, isWildcardBlock, type TableBlockState } from "./util";

type Entry = { table: SchemaSnapshot["tables"][number]; block: TableBlockState };
type Group = { key: string; label: string; kind: "db" | "folder"; items: { entry: Entry; shortName: string }[] };

/** Organize tables into a collapsible tree:
 *  1) schema-qualified names (public.users, shop.orders) group by schema;
 *  2) flat lists of 8+ tables sharing prefix_ group by prefix;
 *  3) otherwise everything sits under one database/root node. */
function buildTree(tables: Entry[], ds: DataSourceView): Group[] {
  if (tables.length === 0) return [];
  if (tables.some((x) => x.table.name.includes("."))) {
    const map = new Map<string, Group["items"]>();
    for (const entry of tables) {
      const dot = entry.table.name.indexOf(".");
      const grp = dot > 0 ? entry.table.name.slice(0, dot) : ds.database || t("ds.tree.otherGroup");
      const shortName = dot > 0 ? entry.table.name.slice(dot + 1) : entry.table.name;
      map.set(grp, [...(map.get(grp) ?? []), { entry, shortName }]);
    }
    return Array.from(map.entries()).map(([label, items]) => ({ key: "s:" + label, label, kind: "folder", items }));
  }
  if (tables.length >= 8) {
    const prefixOf = (name: string) => {
      const idx = name.indexOf("_");
      return idx >= 2 && idx < name.length - 1 ? name.slice(0, idx) : "";
    };
    const countsByPrefix = new Map<string, number>();
    for (const entry of tables) {
      const pfx = prefixOf(entry.table.name);
      if (pfx) countsByPrefix.set(pfx, (countsByPrefix.get(pfx) ?? 0) + 1);
    }
    const valid = new Set(Array.from(countsByPrefix.entries()).filter(([, c]) => c >= 2).map(([k]) => k));
    if (valid.size >= 2) {
      const grouped = new Map<string, Group["items"]>();
      const ungrouped: Group["items"] = [];
      for (const entry of tables) {
        const pfx = prefixOf(entry.table.name);
        if (pfx && valid.has(pfx)) grouped.set(pfx, [...(grouped.get(pfx) ?? []), { entry, shortName: entry.table.name }]);
        else ungrouped.push({ entry, shortName: entry.table.name });
      }
      const out: Group[] = Array.from(grouped.entries()).map(([pfx, items]) => ({ key: "p:" + pfx, label: `${pfx}_*`, kind: "folder", items }));
      if (ungrouped.length > 0) out.push({ key: "p:__other", label: t("ds.tree.otherGroup"), kind: "folder", items: ungrouped });
      return out;
    }
  }
  return [
    {
      key: "root",
      label: ds.database || ds.name || t("ds.tree.allTables"),
      kind: "db",
      items: tables.map((entry) => ({ entry, shortName: entry.table.name })),
    },
  ];
}

/** Schema & masking. Mounted per data source (keyed by id by the page), so
 *  the picked table, filters and batch selection never carry over. */
export function SchemaTab({
  ds,
  schema,
  syncing,
  onSync,
  onPatch,
  onOpenSecurity,
  onInspectTable,
  initialTarget,
  onTarget,
}: {
  ds: DataSourceView;
  schema: SchemaSnapshot | null;
  syncing: boolean;
  onSync: () => void;
  onPatch: (patch: Partial<DataSourceView>) => Promise<unknown>;
  onOpenSecurity: () => void;
  onInspectTable: (name: string) => void;
  initialTarget: string;
  onTarget: (name: string) => void;
}) {
  const [q, setQ] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | "active" | "disabled">("all");
  const [selTbl, setSelTbl] = useState(initialTarget);
  const [togglingTbl, setTogglingTbl] = useState("");
  const [batchMode, setBatchMode] = useState(false);
  const [checkedTbls, setCheckedTbls] = useState<string[]>([]);
  const [batchBusy, setBatchBusy] = useState(false);
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});

  const annotated = useMemo<Entry[]>(
    () => (schema?.tables ?? []).map((tb) => ({ table: tb, block: getTableBlockState(tb.name, ds.allowTables, ds.denyTables) })),
    [schema, ds.allowTables, ds.denyTables],
  );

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
  const activeBlock: TableBlockState = activeEntry?.block ?? { blocked: false };

  // Carry a deliberate pick (including a search with a single hit) to the
  // playground. Merely visiting Schema must not overwrite a custom index.
  const target = active?.name;
  useLayoutEffect(() => {
    if (target && (selTbl === target || (q.trim() && tables.length === 1))) onTarget(target);
  }, [target, q, tables.length, selTbl, onTarget]);

  const treeGroups = useMemo(() => buildTree(tables, ds), [tables, ds]);

  const visibleNames = useMemo(() => tables.map((x) => x.table.name), [tables]);
  const allVisibleChecked = visibleNames.length > 0 && visibleNames.every((n) => checkedTbls.includes(n));

  const updateMask = async (key: string, mode: MaskMode) => {
    try {
      await onPatch({ maskRules: { ...(ds.maskRules ?? {}), [key.toLowerCase()]: mode } });
      toast(t("ds.maskSaved"));
    } catch (e) {
      toastError(e);
    }
  };

  const toggleTable = async (name: string, enable: boolean) => {
    const next = applyTableToggle(ds, [name], enable);
    if (next.wildSkipped) {
      toast(t("ds.tbl.disabledByRule", { rule: next.wildSkipped }));
      return;
    }
    setTogglingTbl(name);
    try {
      await onPatch({ denyTables: next.denyTables, allowTables: next.allowTables });
      toast(enable ? t("ds.tbl.enabledToast", { name }) : t("ds.tbl.disabledToast", { name }));
    } catch (e) {
      toastError(e);
    } finally {
      setTogglingTbl("");
    }
  };

  const runBatch = async (enable: boolean) => {
    if (checkedTbls.length === 0) return;
    const next = applyTableToggle(ds, checkedTbls, enable);
    setBatchBusy(true);
    try {
      await onPatch({ denyTables: next.denyTables, allowTables: next.allowTables });
      toast(
        next.wildSkipped
          ? t("ds.tbl.disabledByRule", { rule: next.wildSkipped })
          : enable
            ? t("ds.tbl.batchEnabledToast", { n: checkedTbls.length })
            : t("ds.tbl.batchDisabledToast", { n: checkedTbls.length }),
      );
      setCheckedTbls([]);
      setBatchMode(false);
    } catch (e) {
      toastError(e);
    } finally {
      setBatchBusy(false);
    }
  };

  if (!schema || (schema.tables?.length ?? 0) === 0) {
    return (
      <EmptyState
        compact
        icon={<Table2 size={22} />}
        title={t("ds.schemaEmptyTitle")}
        desc={t("ds.schemaEmpty")}
        action={
          <button type="button" className="btn sm pri" disabled={syncing} onClick={onSync}>
            <RefreshCw size={13} className={syncing ? "spin-ic" : ""} />
            {syncing ? t("ds.syncing") : t("ds.sync")}
          </button>
        }
      />
    );
  }

  return (
    <div className="ds-schema-split">
      <div className="ds-tbl-rail">
        <label className="ds-search">
          <Search size={12} aria-hidden />
          <input value={q} placeholder={t("ds.schemaSearch")} aria-label={t("ds.schemaSearch")} onChange={(e) => setQ(e.target.value)} />
        </label>
        <div className="ds-tbl-filters">
          <div className="ds-tbl-fgrp" role="group">
            <button type="button" className={statusFilter === "all" ? "on" : ""} aria-pressed={statusFilter === "all"} onClick={() => setStatusFilter("all")}>
              {t("ds.tbl.filterAll")} <em>{counts.total}</em>
            </button>
            <button type="button" className={statusFilter === "active" ? "on" : ""} aria-pressed={statusFilter === "active"} onClick={() => setStatusFilter("active")}>
              {t("ds.tbl.filterActive")} <em>{counts.active}</em>
            </button>
            <button
              type="button"
              className={(statusFilter === "disabled" ? "on " : "") + (counts.disabled > 0 ? "warn" : "")}
              aria-pressed={statusFilter === "disabled"}
              onClick={() => setStatusFilter("disabled")}
            >
              {t("ds.tbl.filterDisabled")} <em>{counts.disabled}</em>
            </button>
          </div>
          {counts.total > 1 && (
            <button
              type="button"
              className={"ds-batch-btn" + (batchMode ? " on" : "")}
              aria-pressed={batchMode}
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
            <label className="small ds-inline ds-check">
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
            <div className="small muted ds-tbl-empty">{t("ds.tbl.emptyFilter")}</div>
          ) : (
            treeGroups.map((grp) => {
              const isOpen = q.trim().length > 0 || !collapsedGroups[grp.key];
              const activeInGrp = grp.items.filter((x) => !x.entry.block.blocked).length;
              return (
                <div key={grp.key} className="ds-tree-node" role="treeitem" aria-expanded={isOpen}>
                  <button type="button" className="ds-tree-grp" onClick={() => setCollapsedGroups((prev) => ({ ...prev, [grp.key]: !prev[grp.key] }))}>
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
                    <span className="ds-tree-cnt">{activeInGrp < grp.items.length ? `${activeInGrp}/${grp.items.length}` : grp.items.length}</span>
                  </button>
                  {isOpen && (
                    <div className="ds-tree-children" role="group">
                      {grp.items.map(({ entry: { table: tb, block }, shortName }) => (
                        <div key={tb.name} className={"ds-tbl-row" + (active?.name === tb.name ? " on" : "") + (block.blocked ? " off" : "")}>
                          {batchMode && (
                            <input
                              type="checkbox"
                              className="ds-tbl-chk"
                              aria-label={tb.name}
                              checked={checkedTbls.includes(tb.name)}
                              onChange={() => setCheckedTbls((prev) => (prev.includes(tb.name) ? prev.filter((x) => x !== tb.name) : [...prev, tb.name]))}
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
                              aria-label={(block.blocked ? t("ds.tbl.enableAction") : t("ds.tbl.disableAction")) + " · " + tb.name}
                              title={block.blocked ? t("ds.tbl.enableTip") : t("ds.tbl.disableTip")}
                              disabled={togglingTbl === tb.name}
                              className="ds-tbl-sw"
                              onClick={() => void toggleTable(tb.name, block.blocked)}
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
                onClick={() => void toggleTable(active.name, activeBlock.blocked)}
              >
                {activeBlock.blocked ? <Eye size={12} /> : <EyeOff size={12} />}
                {activeBlock.blocked ? t("ds.tbl.enableAction") : t("ds.tbl.disableAction")}
              </button>
              <button type="button" className="btn sm ghost" disabled={activeBlock.blocked} onClick={() => onInspectTable(active.name)}>
                <Play size={11} />
                {t("ds.runInPlay")}
              </button>
            </div>
          </div>
          {activeBlock.blocked && (
            <div className="ds-disabled-bar">
              <div className="ds-disabled-bar-l">
                <EyeOff size={13} className="ds-ic-fixed" />
                <span>{isWildcardBlock(activeBlock) ? t("ds.tbl.disabledByRule", { rule: activeBlock.byDenyRule! }) : t("ds.tbl.disabledNotice")}</span>
              </div>
              {isWildcardBlock(activeBlock) && (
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
                          aria-label={t("ds.col.mask") + " · " + c.name}
                          onChange={(e) => void updateMask(ruleKey, e.target.value as MaskMode)}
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
