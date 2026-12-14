import { Check, ChevronDown, RefreshCw, Star } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { DataSourcesAPI, type SLSDiscoveryRequest, type TargetOptions } from "../../../api";
import { t } from "../../../i18n";
import { isComposing } from "../../../ime";

import { catalogKey, catalogOptions, filterTargets, preferences, rankTargets, updateTargets, type CatalogAction, type CatalogSource } from "./catalog";

type OptionsRequest = SLSDiscoveryRequest | CatalogSource | null;

interface Props {
  kind: "project" | "logstore" | "database" | "index" | "schema" | "table" | "alias";
  fallback?: string[];
  request: OptionsRequest;
  value: string;
  query?: boolean;
  onChange: (name: string) => void;
}

// Each field owns its request: a denied ListProject does not prevent
// ListLogStores for a manually entered project. Never cache credentials.
function useOptions(request: OptionsRequest) {
  const [retry, refresh] = useState<{ request: OptionsRequest }>();
  const job = useMemo(() => ({ request, retry, id: Symbol() }), [request, retry]);
  const [result, setResult] = useState<{ id: symbol; data: TargetOptions }>();
  useEffect(() => {
    const { request, id } = job;
    if (!request) return;
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      const result = "sourceId" in request
        ? catalogOptions(request, job.retry?.request === request, controller.signal)
        : DataSourcesAPI.discoverSLS(request, controller.signal);
      const data = await result.catch((): TargetOptions => ({ names: [], issue: "failed" }));
      if (!controller.signal.aborted) setResult({ id, data });
    }, 450);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [job]);
  const data = result?.id === job.id ? result.data : undefined;
  return { data, loading: !!request && !data, reload: () => refresh({ request }) };
}

export function TargetField({ kind, request, value, onChange, fallback, query = false }: Props) {
  const project = kind === "project";
  const label = {
    project: "Project", logstore: "Logstore", database: t("ds.form.database"), index: t("ds.playIndex"),
    schema: "Schema", table: t("ds.catalog.table"), alias: t("ds.catalog.alias"),
  }[kind];
  const disabled = query && kind === "logstore" && !request;
  const placeholder = kind === "schema" ? t("ds.catalog.schemaPh") : kind === "table" ? t("ds.catalog.tablePh")
    : kind === "alias" ? t("ds.catalog.aliasPh") : kind === "database" ? t("ds.target.databasePh") : kind === "index" ? t("ds.playIndexPh")
    : disabled ? t("ds.sls.projectFirst") : project ? t("ds.sls.choose")
    : query ? t("ds.playLogstorePh") : t("ds.sls.storePh");
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const [active, setActive] = useState(-1);
  const { data, loading, reload } = useOptions(request);
  const cached = !!data?.issue && !data.names?.length && !!fallback?.length;
  const names = cached ? fallback : data?.names;
  const key = request && "sourceId" in request ? catalogKey(request) : "";
  const [updated, setUpdated] = useState<{ key: string; value: ReturnType<typeof preferences> }>();
  const prefs = useMemo(() => updated?.key === key ? updated.value : preferences(key), [key, updated]);
  const favorite = prefs.favorites.includes(value);
  function remember(name: string, action: CatalogAction) {
    if (!key || !names?.includes(name)) return;
    try {
      const value = updateTargets(prefs, name, action);
      localStorage.setItem(key, JSON.stringify(value));
      setUpdated({ key, value });
    } catch { /* The catalog also works with private storage disabled. */ }
  }
  const ranked = useMemo(() => rankTargets(names ?? [], prefs), [names, prefs]);
  const matches = useMemo(() => filterTargets(ranked, filter, data?.keywords), [ranked, filter, data]);
  const items = useMemo(() => matches.slice(0, 200), [matches]);
  const visible = open && items.length > 0;
  const title = t("ds.sls.refresh", { name: label });
  const hint = cached ? t("ds.target.cached")
    : data?.issue ? t(`ds.sls.${data.issue}`)
    : data && !data.names?.length ? t("ds.sls.empty")
      : open && matches.length > items.length ? t("ds.catalog.narrow")
      : data && open && !items.length ? t("ds.sls.noMatch") : "";

  useLayoutEffect(() => {
    const field = input.current, list = menu.current;
    if (!visible || !list || !field) return;
    const bounds = (field.closest(".ds-mbody, .ds-body") ?? document.documentElement).getBoundingClientRect();
    const rect = field.getBoundingClientRect();
    const above = rect.top - bounds.top, below = bounds.bottom - rect.bottom;
    const up = below < 192 && above > below;
    list.classList.toggle("up", up);
    list.style.maxHeight = Math.max(64, Math.min(188, (up ? above : below) - 8)) + "px";
    if (active >= 0) list.children[active]?.scrollIntoView({ block: "nearest" });
  }, [visible, active, items]);

  function show(text = "") {
    setFilter(text);
    setActive(-1);
    setOpen(true);
  }

  function pick(name: string) {
    remember(name, "recent");
    onChange(name);
    setOpen(false);
    input.current?.focus();
  }

  return (
    <div className="ds-field ds-target-field">
      <div className="ds-target-label">
      <label className="ds-flabel" htmlFor={id}>
        {query ? label : project ? t("ds.form.slsProject") : t("ds.sls.store")}
        {loading ? <span role="status">{t("ds.sls.loading")}</span>
          : !!names?.length && <span aria-hidden="true">{t("ds.sls.available", { n: names.length })}</span>}
      </label>
      {key && value && names?.includes(value) && (
        <button type="button" className="ds-target-star" aria-pressed={favorite}
          title={t(favorite ? "ds.catalog.unpin" : "ds.catalog.pin", { name: value })}
          aria-label={t(favorite ? "ds.catalog.unpin" : "ds.catalog.pin", { name: value })}
          onClick={() => remember(value, "favorite")}>
          <Star size={13} fill={favorite ? "currentColor" : "none"} />
        </button>
      )}
      </div>
      <div className="ds-target-row">
        <div className="ds-target-box">
          <input ref={input} id={id} className="fi" role="combobox" autoComplete="off" spellCheck={false}
            aria-autocomplete="list" aria-expanded={visible} aria-busy={loading} aria-controls={visible ? id + "-list" : undefined}
            aria-activedescendant={visible && active >= 0 ? id + "-" + active : undefined}
            aria-describedby={hint ? id + "-hint" : undefined} required={project || (query && (kind === "logstore" || kind === "index" || kind === "alias"))} disabled={disabled}
            value={kind === "table" && open && filter ? filter : value} placeholder={placeholder}
            title={value || undefined} onClick={() => { if (!open) show(); }} onBlur={() => { if (kind === "table" && open && filter.trim()) onChange(filter.trim()); setOpen(false); }}
            onChange={(e) => { if (kind !== "table" || !e.target.value) onChange(e.target.value); show(e.target.value); }}
            onKeyDown={(e) => {
              if (isComposing(e)) return;
              if (e.key === "Escape" && open) {
                e.preventDefault();
                e.stopPropagation();
                setOpen(false);
              } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                if (!open) show();
                const last = Math.min(200, open ? items.length : names?.length ?? 0) - 1;
                if (last >= 0) setActive(e.key === "ArrowDown" ? (open ? Math.min(last, active + 1) : 0)
                  : (!open || active < 0 ? last : Math.max(0, active - 1)));
              } else if (e.key === "Enter" && visible && items[active]) {
                e.preventDefault();
                pick(items[active]);
              }
            }} />
          <button type="button" className="ds-target-toggle" disabled={disabled} tabIndex={-1} aria-label={t("ds.sls.show", { name: label })}
            onMouseDown={(e) => e.preventDefault()} onClick={() => {
              input.current?.focus();
              if (visible && !filter) setOpen(false);
              else show();
            }}>
            <ChevronDown size={15} />
          </button>
          {visible && (
            <div className="ds-target-menu" ref={menu} id={id + "-list"} role="listbox" aria-label={label}>
              {items.map((name, i) => (
                <div key={name} id={id + "-" + i} role="option" aria-selected={name === value} className={active === i ? "active" : ""}
                  onMouseDown={(e) => e.preventDefault()} onClick={() => pick(name)}>
                  <span>{name}</span>
                  {prefs.favorites.includes(name) ? <Star size={12} fill="currentColor" aria-label={t("ds.catalog.pinned")} />
                    : prefs.recent.includes(name) ? <small>{t("ds.catalog.recent")}</small> : null}
                  {name === value && <Check size={14} />}
                </div>
              ))}
            </div>
          )}
        </div>
        <button type="button" className="btn ds-target-refresh" aria-label={title} title={title} onClick={reload} disabled={loading || !request}>
          <RefreshCw size={14} className={loading ? "is-loading" : undefined} />
        </button>
      </div>
      {hint && <span id={id + "-hint"} className="ds-target-hint" role="status">{hint}</span>}
    </div>
  );
}
