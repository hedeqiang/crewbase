import { Plus, Search, X } from "lucide-react";
import { useMemo, useRef, useState, type ReactNode } from "react";
import type { ModelInfo, ModelKind } from "../../api";
import { classifyModelId, priceLong, priceShort } from "../../format";
import { t, type Key } from "../../i18n";
import { isComposing } from "../../ime";

import { ModelBadges, useModelList } from "./ModelList";

const idRe = /^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,159}$/;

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
  extra,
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
  const [typed, setTyped] = useState("");
  const listRef = useRef<HTMLDivElement>(null);
  const rows = useMemo(() => {
    const byId = new Map<string, ModelInfo | { id: string; kind: ModelKind }>(models.map((m) => [m.id, m]));
    for (const id of extra ?? []) if (!byId.has(id)) byId.set(id, { id, kind: classifyModelId(id) });
    return [...byId.values()];
  }, [models, extra]);
  const { q, setQ, clear, groups, pills, filtered } = useModelList(rows, kindOf);
  const shown = groups.flatMap(({ list }) => list);
  const nPicked = rows.filter(({ id }) => picked.has(id)).length;
  const allShownOn = shown.length > 0 && shown.every(({ id }) => picked.has(id));

  const setShown = (on: boolean) => {
    const n = new Set(picked);
    for (const { id } of shown) {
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
    clear();
    requestAnimationFrame(() => listRef.current?.scrollTo({ top: listRef.current.scrollHeight }));
  };

  const row = (item: (typeof rows)[number], k: ModelKind) => {
    const { id } = item;
    const m = "provider" in item ? item : undefined;
    const on = picked.has(id);
    const named = m?.name && m.name !== id;
    const price = priceShort(m?.pricing);
    return (
      <label key={id} className={"ap-m" + (on ? " on" : "")}>
        <input type="checkbox" checked={on} onChange={() => toggle(id)} />
        <span className="ap-mn">
          {named ? (
            <>
              <b>{m.name}</b>
              <span className="mono">{id}</span>
            </>
          ) : (
            <span className="mono">{id}</span>
          )}
        </span>
        {!m && <span className="ap-tag">{t("mc.manual")}</span>}
        <ModelBadges model={m} kind={k} />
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
            {t("mc.count", { n: nPicked, m: rows.length })}
            {filtered ? ` · ${t("mc.matching", { k: shown.length })}` : ""}
          </span>
          <button type="button" className="btn sm ghost" disabled={!shown.length} onClick={() => setShown(!allShownOn)}>
            {allShownOn ? (filtered ? t("mc.noneShown") : t("ap.none")) : filtered ? t("mc.allShown") : t("ap.all")}
          </button>
        </div>
        {pills}
      </div>

      <div className="ap-ml" ref={listRef}>
        {shown.length === 0 && <div className="small mcl-empty">{rows.length ? t("mc.noMatch") : t("mc.empty")}</div>}
        {groups.map(({kind, list}) => (
          <div key={kind} className="mcl-g">
            {groups.length > 1 && (
              <div className="mcl-gh">
                <span className={"mkind sm k-" + kind}>{t(`set.kind.${kind}` as Key)}</span>
                <span className="small">{list.filter(({id}) => picked.has(id)).length} / {list.length}</span>
              </div>
            )}
            {list.map((item) => row(item,kind))}
          </div>
        ))}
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
