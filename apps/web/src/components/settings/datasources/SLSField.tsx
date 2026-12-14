import { Check, ChevronDown, RefreshCw } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { DataSourcesAPI, type SLSDiscoveryRequest, type SLSOptions } from "../../../api";
import { t } from "../../../i18n";
import { isComposing } from "../../../ime";

interface Props {
  kind: "project" | "logstore";
  request: SLSDiscoveryRequest | null;
  value: string;
  onChange: (name: string) => void;
}

// Each field owns its request: a denied ListProject does not prevent
// ListLogStores for a manually entered project. Never cache credentials.
function useOptions(request: SLSDiscoveryRequest | null) {
  const [retry, refresh] = useState(0);
  const job = useMemo(() => ({ request, retry, id: Symbol() }), [request, retry]);
  const [result, setResult] = useState<{ id: symbol; data: SLSOptions }>();
  useEffect(() => {
    const { request, id } = job;
    if (!request) return;
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      const data = await DataSourcesAPI.discoverSLS(request, controller.signal)
        .catch((): SLSOptions => ({ names: [], issue: "failed" }));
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

export function SLSField({ kind, request, value, onChange }: Props) {
  const project = kind === "project";
  const label = project ? "Project" : "Logstore";
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const [active, setActive] = useState(-1);
  const { data, loading, reload } = useOptions(request);
  const items = useMemo(() => {
    const query = filter.trim().toLowerCase();
    return (data?.names ?? []).filter((item) => item.toLowerCase().includes(query));
  }, [data, filter]);
  const visible = open && items.length > 0;
  const title = t("ds.sls.refresh", { name: label });
  const hint = data?.issue ? t(`ds.sls.${data.issue}`)
    : data && !data.names?.length ? t("ds.sls.empty")
      : data && open && !items.length ? t("ds.sls.noMatch") : "";

  useLayoutEffect(() => {
    const field = input.current, list = menu.current;
    if (!visible || !list || !field) return;
    const bounds = field.closest(".ds-mbody")!.getBoundingClientRect();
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
    <div className="ds-field ds-sls-field">
      <label className="ds-flabel" htmlFor={id}>
        {project ? t("ds.form.slsProject") : t("ds.sls.store")}
        {loading ? <span role="status">{t("ds.sls.loading")}</span>
          : !!data?.names?.length && <span aria-hidden="true">{t("ds.sls.available", { n: data.names.length })}</span>}
      </label>
      <div className="ds-sls-row">
        <div className="ds-sls-box">
          <input ref={input} id={id} className="fi" role="combobox" autoComplete="off" spellCheck={false}
            aria-autocomplete="list" aria-expanded={visible} aria-busy={loading} aria-controls={visible ? id + "-list" : undefined}
            aria-activedescendant={visible && active >= 0 ? id + "-" + active : undefined}
            aria-describedby={hint ? id + "-hint" : undefined} required={project}
            value={value} placeholder={project ? t("ds.sls.choose") : t("ds.sls.storePh")}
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
                const last = (open ? items.length : data?.names?.length ?? 0) - 1;
                if (last >= 0) setActive(e.key === "ArrowDown" ? (open ? Math.min(last, active + 1) : 0)
                  : (!open || active < 0 ? last : Math.max(0, active - 1)));
              } else if (e.key === "Enter" && visible && items[active]) {
                e.preventDefault();
                pick(items[active]);
              }
            }} />
          <button type="button" className="ds-sls-toggle" tabIndex={-1} aria-label={t("ds.sls.show", { name: label })}
            onMouseDown={(e) => e.preventDefault()} onClick={() => {
              input.current?.focus();
              if (visible && !filter) setOpen(false);
              else show();
            }}>
            <ChevronDown size={15} />
          </button>
          {visible && (
            <div className="ds-sls-menu" ref={menu} id={id + "-list"} role="listbox" aria-label={label}>
              {items.map((name, i) => (
                <div key={name} id={id + "-" + i} role="option" aria-selected={name === value} className={active === i ? "active" : ""}
                  onMouseDown={(e) => e.preventDefault()} onClick={() => pick(name)}>
                  <span>{name}</span>{name === value && <Check size={14} />}
                </div>
              ))}
            </div>
          )}
        </div>
        <button type="button" className="btn ds-sls-refresh" aria-label={title} title={title} onClick={reload} disabled={loading || !request}>
          <RefreshCw size={14} className={loading ? "is-loading" : undefined} />
        </button>
      </div>
      {hint && <span id={id + "-hint"} className="ds-sls-hint" role="status">{hint}</span>}
    </div>
  );
}
