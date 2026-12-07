import { Brain, Eye, Image as ImageIcon, Layers, Plus, Search, Wrench, X } from "lucide-react";
import { useMemo, useRef, useState, type ReactNode } from "react";
import type { ModelInfo, ModelKind } from "../../api";
import { classifyModelId, kfmt, modelKind, priceLong, priceShort } from "../../format";
import { t, type Key } from "../../i18n";
import { isComposing } from "../../ime";

const KINDS: ModelKind[] = ["chat", "image", "video", "embedding"];
const CAP_ORDER = ["vision", "tools", "reasoning", "image-edit", "embedding"] as const;
const idRe = /^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,159}$/;

const capName = (c: string) => (t(`set.cap.${c}` as Key) === `set.cap.${c}` ? c : t(`set.cap.${c}` as Key));

function CapIcon({ cap }: { cap: string }) {
  switch (cap) {
    case "vision":
      return <Eye size={13} />;
    case "tools":
      return <Wrench size={13} />;
    case "reasoning":
      return <Brain size={13} />;
    case "image-edit":
      return <ImageIcon size={13} />;
    case "embedding":
      return <Layers size={13} />;
    default:
      return null;
  }
}

/** Model ids typed by hand: one per line or separated by commas / spaces. */
export function parseIds(s: string): string[] {
  return [...new Set(s.split(/[\s,，]+/).map((x) => x.trim()).filter(Boolean))];
}

/** A searchable checklist of models: filter by id / name and kind, select all
 *  or none of what is shown, grouped by kind, each row displaying capability
 *  icon badges, context pill, and pricing. Supports `full` mode for the
 *  full-height split workspace in AddProvider. */
export function ModelChecklist({
  models,
  extra = [],
  picked,
  setPicked,
  kindOf,
  kindSelect,
  onAdd,
  addPlaceholder,
  autoFocus,
  full,
}: {
  /** the provider's listing */
  models: ModelInfo[];
  /** ids not in the listing (already enabled, or typed by hand) */
  extra?: string[];
  picked: Set<string>;
  setPicked: (s: Set<string>) => void;
  /** kind for grouping (default: the listing's, else by id) */
  kindOf?: (id: string) => ModelKind;
  /** a per-row control to mark the kind by hand */
  kindSelect?: (id: string) => ReactNode;
  /** offer "add a model id by hand"; called with the new ids */
  onAdd?: (ids: string[]) => void;
  addPlaceholder?: string;
  autoFocus?: boolean;
  /** fill the parent flex column cleanly instead of capping list height at 320px */
  full?: boolean;
}) {
  const [q, setQ] = useState("");
  const [kindFilter, setKindFilter] = useState<"all" | ModelKind>("all");
  const [typed, setTyped] = useState("");
  const listRef = useRef<HTMLDivElement>(null);
  const info = useMemo(() => new Map(models.map((m) => [m.id, m])), [models]);
  const ids = useMemo(() => [...models.map((m) => m.id), ...extra.filter((x) => !info.has(x))], [models, extra, info]);
  const kind = (id: string): ModelKind => kindOf?.(id) ?? (info.has(id) ? modelKind(info.get(id)) : classifyModelId(id));

  const kindCounts = useMemo(() => {
    const c: Record<ModelKind, number> = { chat: 0, image: 0, video: 0, embedding: 0 };
    for (const id of ids) {
      const k = kind(id);
      c[k] = (c[k] ?? 0) + 1;
    }
    return c;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ids, info, kindOf]);

  const presentKinds = useMemo(() => KINDS.filter((k) => kindCounts[k] > 0), [kindCounts]);
  const activeFilter = kindFilter === "all" || kindCounts[kindFilter] > 0 ? kindFilter : "all";

  const ql = q.trim().toLowerCase();
  const shown = ids.filter((id) => {
    if (activeFilter !== "all" && kind(id) !== activeFilter) return false;
    if (!ql) return true;
    const m = info.get(id);
    return (
      id.toLowerCase().includes(ql) ||
      (m?.name ?? "").toLowerCase().includes(ql) ||
      (m?.capabilities ?? []).some((c) => c.toLowerCase().includes(ql))
    );
  });
  const shownKinds = KINDS.filter((k) => shown.some((id) => kind(id) === k));
  const nPicked = ids.filter((id) => picked.has(id)).length;
  const allShownOn = shown.length > 0 && shown.every((id) => picked.has(id));

  const setShown = (on: boolean) => {
    const n = new Set(picked);
    for (const id of shown) {
      if (on) n.add(id);
      else n.delete(id);
    }
    setPicked(n);
  };
  const toggle = (id: string) => {
    const n = new Set(picked);
    if (n.has(id)) n.delete(id);
    else n.add(id);
    setPicked(n);
  };
  const typedIds = parseIds(typed);
  const typedBad = typedIds.filter((x) => !idRe.test(x));
  const addTyped = () => {
    if (!onAdd || !typedIds.length || typedBad.length) return;
    onAdd(typedIds);
    setTyped("");
    setQ("");
    setKindFilter("all");
    requestAnimationFrame(() => listRef.current?.scrollTo({ top: listRef.current.scrollHeight }));
  };

  const row = (id: string) => {
    const m = info.get(id);
    const k = kind(id);
    const on = picked.has(id);
    const named = m?.name && m.name !== id;
    const caps = m?.capabilities ?? [];
    const iconCaps = CAP_ORDER.filter((c) => caps.includes(c));
    const price = priceShort(m?.pricing);
    return (
      <label key={id} className={"ap-m" + (on ? " on" : "")}>
        <input type="checkbox" checked={on} onChange={() => toggle(id)} />
        <span className="ap-mn">
          {named ? (
            <>
              <b>{m!.name}</b>
              <span className="mono">{id}</span>
            </>
          ) : (
            <span className="mono">{id}</span>
          )}
        </span>
        {!m && <span className="ap-tag">{t("mc.manual")}</span>}
        <span className="pvd-badges">
          {iconCaps.map((c) => {
            const tip =
              c === "reasoning" && (m?.efforts ?? []).length > 1
                ? `${capName(c)} (${(m?.efforts ?? []).join(" / ")})`
                : capName(c);
            return (
              <span key={c} className={"pvd-ibadge c-" + c.split("-")[0]} title={tip} aria-label={tip}>
                <CapIcon cap={c} />
              </span>
            );
          })}
          {k === "chat" && m?.contextWindow ? (
            <span
              className="pvd-ctx-pill"
              title={[m.maxOutput ? t("mc.maxOut", { n: kfmt(m.maxOutput) }) : "", priceLong(m.pricing) || ""].filter(Boolean).join(" · ") || undefined}
            >
              {kfmt(m.contextWindow)}
            </span>
          ) : null}
        </span>
        {k === "chat" && price && (
          <span className="ap-meta" title={priceLong(m?.pricing) || undefined}>
            {price}
          </span>
        )}
        {kindSelect?.(id)}
      </label>
    );
  };

  return (
    <div className={"mcl" + (full ? " full" : "")}>
      <div className="mcl-top">
        <div className="mcl-bar">
          <label className="search mcl-q">
            <Search size={14} />
            <input
              autoFocus={autoFocus}
              value={q}
              placeholder={t("mc.search")}
              aria-label={t("mc.search")}
              onChange={(e) => setQ(e.target.value)}
              onKeyDown={(e) => {
                if (!isComposing(e) && e.key === "Escape" && q) {
                  e.preventDefault();
                  e.stopPropagation();
                  setQ("");
                }
              }}
            />
            {q && (
              <button type="button" className="ib sm" aria-label={t("mc.clear")} onClick={() => setQ("")}>
                <X size={12} />
              </button>
            )}
          </label>
          <span className="small mcl-n">
            {t("mc.count", { n: nPicked, m: ids.length })}
            {ql || activeFilter !== "all" ? ` · ${t("mc.matching", { k: shown.length })}` : ""}
          </span>
          <button type="button" className="btn sm ghost" disabled={!shown.length} onClick={() => setShown(!allShownOn)}>
            {allShownOn ? (ql || activeFilter !== "all" ? t("mc.noneShown") : t("ap.none")) : ql || activeFilter !== "all" ? t("mc.allShown") : t("ap.all")}
          </button>
        </div>
        {presentKinds.length > 1 && (
          <div className="pvd-pills mcl-pills" role="group">
            <button type="button" className="pvd-pill" aria-pressed={activeFilter === "all"} onClick={() => setKindFilter("all")}>
              {t("pvd.filterAll")}
              <span className="n">{ids.length}</span>
            </button>
            {presentKinds.map((k) => (
              <button key={k} type="button" className="pvd-pill" aria-pressed={activeFilter === k} onClick={() => setKindFilter(k)}>
                {t(`set.kind.${k}` as Key)}
                <span className="n">{kindCounts[k]}</span>
              </button>
            ))}
          </div>
        )}
      </div>

      <div className="ap-ml" ref={listRef}>
        {shown.length === 0 && <div className="small mcl-empty">{ids.length ? t("mc.noMatch") : t("mc.empty")}</div>}
        {shownKinds.length > 1 && activeFilter === "all"
          ? shownKinds.map((k) => {
              const list = shown.filter((id) => kind(id) === k);
              if (!list.length) return null;
              return (
                <div key={k} className="mcl-g">
                  <div className="mcl-gh">
                    <span className={"mkind sm k-" + k}>{t(`set.kind.${k}` as Key)}</span>
                    <span className="small">
                      {list.filter((id) => picked.has(id)).length} / {list.length}
                    </span>
                  </div>
                  {list.map(row)}
                </div>
              );
            })
          : shown.map(row)}
      </div>

      {onAdd && (
        <div className="mcl-foot">
          <div className="mcl-add">
            <input
              className="fi sm mono"
              value={typed}
              placeholder={addPlaceholder || t("mc.addPh")}
              aria-label={t("mc.addPh")}
              onChange={(e) => setTyped(e.target.value)}
              onKeyDown={(e) => {
                if (!isComposing(e) && e.key === "Enter") {
                  e.preventDefault();
                  addTyped();
                }
              }}
            />
            <button type="button" className="btn sm" disabled={!typedIds.length || typedBad.length > 0} onClick={addTyped}>
              <Plus size={13} /> {t("mc.add")}
            </button>
          </div>
          {typedBad.length > 0 && <p className="small dngt">{t("mc.badId", { id: typedBad[0] })}</p>}
        </div>
      )}
    </div>
  );
}
