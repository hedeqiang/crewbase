import { FilterSearch } from "../../FilterSearch";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Database, Plus } from "lucide-react";
import { SidebarIcon } from "../../SidebarIcon";
import type { DataSourceDriver, DataSourceView } from "../../../api";
import { t, type Key } from "../../../i18n";
import { DriverBadge } from "../../DriverBadge";
import { DRIVERS, statusDotClass } from "./util";

const RAIL_KEY = "crewbase.ds.railCollapsed";

export function useRailCollapsed(): [boolean, () => void] {
  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(RAIL_KEY) === "1";
    } catch {
      return false;
    }
  });
  const toggle = () =>
    setCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(RAIL_KEY, next ? "1" : "0");
      } catch {
        /* ignore */
      }
      return next;
    });
  return [collapsed, toggle];
}

function tableSummary(ds: DataSourceView): string {
  if (ds.totalTableCount && ds.totalTableCount > (ds.tableCount ?? 0)) return t("ds.tablesRatio", { active: ds.tableCount ?? 0, total: ds.totalTableCount });
  if (ds.tableCount) return t("ds.tablesCount", { n: ds.tableCount });
  return t(`ds.driver.${ds.driver}` as Key);
}

/** The list of data sources: a side rail (collapsible to an icon strip) on
 *  wide screens, a strip across the top on narrow ones (CSS). */
export function Rail({
  list,
  selectedId,
  collapsed,
  onToggleCollapsed,
  onSelect,
  onAdd,
}: {
  list: DataSourceView[];
  selectedId: string;
  collapsed: boolean;
  onToggleCollapsed: () => void;
  onSelect: (id: string) => void;
  onAdd: () => void;
}) {
  const [search, setSearch] = useState("");
  const [engFilter, setEngFilter] = useState<"all" | DataSourceDriver>("all");

  const currentItem = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    currentItem.current?.scrollIntoView({ inline: "nearest", block: "nearest" });
  }, [selectedId, collapsed, search, engFilter]);

  const presentDrivers = useMemo(() => DRIVERS.filter((d) => list.some((x) => x.driver === d)), [list]);

  // the picked engine filter matches nothing any more: back to "all"
  useEffect(() => {
    if (engFilter !== "all" && !presentDrivers.includes(engFilter)) setEngFilter("all");
  }, [engFilter, presentDrivers]);

  const showSearch = list.length >= 4 || search.trim().length > 0;
  const showEngineFilters = (list.length >= 6 && presentDrivers.length >= 2) || engFilter !== "all";

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return list.filter((d) => {
      if (engFilter !== "all" && d.driver !== engFilter) return false;
      if (!q) return true;
      const fields = [d.name, d.database, d.host, d.url, d.description, d.schema, d.defaultLogstore,
        d.driver, t(`ds.driver.${d.driver}` as Key), d.env || "prod", t(`ds.env.${d.env || "prod"}` as Key)];
      return fields.some((value) => value?.toLowerCase().includes(q));
    });
  }, [list, search, engFilter]);

  if (collapsed) {
    return (
      <aside className="ds-rail collapsed" aria-label={t("ds.title")}>
        <div className="ds-rail-mini-head">
          <button type="button" className="ib" aria-label={t("ds.rail.expand")} title={t("ds.rail.expand")} aria-expanded={false} onClick={onToggleCollapsed}>
            <SidebarIcon side="left" size={18} />
          </button>
          <button type="button" className="ib ds-mini-add" aria-label={t("ds.add")} title={t("ds.add")} onClick={onAdd}>
            <Plus size={15} />
          </button>
        </div>
        <div className="ds-list mini">
          {list.map((ds) => (
            <button
              key={ds.id}
              type="button"
              ref={ds.id === selectedId ? currentItem : undefined}
              className={"ds-mini-item" + (ds.id === selectedId ? " sel" : "") + (!ds.enabled ? " off" : "")}
              title={`${ds.name} · ${t(`ds.driver.${ds.driver}` as Key)}`}
              aria-label={ds.name}
              aria-current={ds.id === selectedId || undefined}
              onClick={() => onSelect(ds.id)}
            >
              <DriverBadge driver={ds.driver} />
              <span className={statusDotClass(ds)} />
            </button>
          ))}
        </div>
      </aside>
    );
  }

  return (
    <aside className="ds-rail" aria-label={t("ds.title")}>
      <div className={"ds-rail-head" + (!showSearch && !showEngineFilters ? " bordered" : "")}>
        <span className="ds-rail-ttl">
          <Database size={16} />
          <span className="ds-rail-ttl-t">{t("ds.title")}</span>
          <span className="ds-rail-cnt">{list.length}</span>
        </span>
        <div className="ds-rail-hacts">
          <button type="button" className="btn sm pri ds-rail-add" title={t("ds.add")} onClick={onAdd}>
            <Plus size={13} />
            <span className="ds-rail-add-t">{t("ds.addShort")}</span>
          </button>
          <button type="button" className="ib" aria-label={t("ds.rail.collapse")} title={t("ds.rail.collapse")} aria-expanded onClick={onToggleCollapsed}>
            <SidebarIcon side="left" size={18} open />
          </button>
        </div>
      </div>

      {(showSearch || showEngineFilters) && (
        <div className="ds-rail-tools">
          {showSearch && (
            <FilterSearch className="ds-search" label={t("ds.searchPh")} value={search} onChange={setSearch} onSubmit={() => {
              const match = filtered.find((ds) => ds.name.toLowerCase() === search.trim().toLowerCase()) ?? filtered[0];
              if (match) onSelect(match.id);
            }} />
          )}
          {showEngineFilters && (
            <div className="ds-engbar">
              {(["all", ...presentDrivers] as const).map((d) => (
                <button key={d} type="button" className={"ds-engpill" + (engFilter === d ? " on" : "")} aria-pressed={engFilter === d} onClick={() => setEngFilter(d)}>
                  {d === "all" ? t("ds.allEngines") : t(`ds.driver.${d}` as Key)}
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      <div className="ds-list">
        {list.length > 0 && filtered.length === 0 && (
          <div className="ds-no-matches" role="status">
            <span className="small">{t("ds.noMatches")}</span>
            <button type="button" className="btn sm" onClick={() => { setSearch(""); setEngFilter("all"); }}>{t("ds.resetFilters")}</button>
          </div>
        )}
        {filtered.map((ds) => (
          <button
            key={ds.id}
            type="button"
            ref={ds.id === selectedId ? currentItem : undefined}
            className={"ds-item" + (ds.id === selectedId ? " sel" : "") + (!ds.enabled ? " off" : "")}
            aria-current={ds.id === selectedId || undefined}
            onClick={() => onSelect(ds.id)}
          >
            <DriverBadge driver={ds.driver} />
            <span className="ds-item-g">
              <span className="ds-item-top">
                <b>{ds.name}</b>
                <span className={statusDotClass(ds)} />
              </span>
              <span className="ds-item-meta">
                <span className={`ds-env e-${ds.env || "prod"}`}>{t(`ds.env.${ds.env || "prod"}` as Key)}</span>
                <span>{tableSummary(ds)}</span>
              </span>
            </span>
          </button>
        ))}
      </div>
    </aside>
  );
}
