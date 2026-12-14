import { Check, ChevronDown, RefreshCw } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { DataSourcesAPI, type SLSDiscoveryRequest, type TargetOptions } from "../../../api";
import { t } from "../../../i18n";
import { isComposing } from "../../../ime";

type OptionsRequest = SLSDiscoveryRequest | { sourceId: string } | null;

interface Props {
  kind: "project" | "logstore" | "database" | "index";
  fallback?: string[];
  request: OptionsRequest;
  value: string;
  query?: boolean;
  onChange: (name: string) => void;
}

// Each field owns its request: a denied ListProject does not prevent
// ListLogStores for a manually entered project. Never cache credentials.
function useOptions(request: OptionsRequest) {
  const [retry, refresh] = useState(0);
  const job = useMemo(() => ({ request, retry, id: Symbol() }), [request, retry]);
  const [result, setResult] = useState<{ id: symbol; data: TargetOptions }>();
  useEffect(() => {
    const { request, id } = job;
    if (!request) return;
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      const result = "sourceId" in request
        ? DataSourcesAPI.queryTargets(request.sourceId, controller.signal)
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
  return { data, loading: !!request && !data, reload: () => refresh((n) => n + 1) };
}

export function TargetField({ kind, request, value, onChange, fallback, query = false }: Props) {
  const project = kind === "project";
  const label = kind === "database" ? t("ds.form.database") : kind === "index" ? t("ds.playIndex") : project ? "Project" : "Logstore";
  const disabled = query && kind === "logstore" && !request;
  const placeholder = kind === "database" ? t("ds.target.databasePh") : kind === "index" ? t("ds.playIndexPh")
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
  const items = useMemo(() => {
    const search = filter.trim().toLowerCase();
    return (names ?? []).filter((item) => item.toLowerCase().includes(search));
  }, [names, filter]);
  const visible = open && items.length > 0;
  const title = t("ds.sls.refresh", { name: label });
  const hint = cached ? t("ds.target.cached")
    : data?.issue ? t(`ds.sls.${data.issue}`)
    : data && !data.names?.length ? t("ds.sls.empty")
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
    onChange(name);
    setOpen(false);
    input.current?.focus();
  }

  return (
    <div className="ds-field ds-target-field">
      <label className="ds-flabel" htmlFor={id}>
        {query ? label : project ? t("ds.form.slsProject") : t("ds.sls.store")}
        {loading ? <span role="status">{t("ds.sls.loading")}</span>
          : !!names?.length && <span aria-hidden="true">{t("ds.sls.available", { n: names.length })}</span>}
      </label>
      <div className="ds-target-row">
        <div className="ds-target-box">
          <input ref={input} id={id} className="fi" role="combobox" autoComplete="off" spellCheck={false}
            aria-autocomplete="list" aria-expanded={visible} aria-busy={loading} aria-controls={visible ? id + "-list" : undefined}
            aria-activedescendant={visible && active >= 0 ? id + "-" + active : undefined}
            aria-describedby={hint ? id + "-hint" : undefined} required={project || (query && kind !== "database")} disabled={disabled}
            value={value} placeholder={placeholder}
            title={value || undefined} onClick={() => { if (!open) show(); }} onBlur={() => setOpen(false)}
            onChange={(e) => { onChange(e.target.value); show(e.target.value); }}
            onKeyDown={(e) => {
              if (isComposing(e)) return;
              if (e.key === "Escape" && open) {
                e.preventDefault();
                e.stopPropagation();
                setOpen(false);
              } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                if (!open) show();
                const last = (open ? items.length : names?.length ?? 0) - 1;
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
                  <span>{name}</span>{name === value && <Check size={14} />}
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
