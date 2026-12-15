import { Brain, Eye, Image as ImageIcon, Layers, Wrench } from "lucide-react";
import { useCallback, useMemo, useState } from "react";
import type { ModelInfo, ModelKind } from "../../api";
import { kfmt, modelKind, priceLong } from "../../format";
import { t } from "../../i18n";

const kinds: ModelKind[] = ["chat", "image", "video", "embedding"];
const icons = [["vision", Eye], ["tools", Wrench], ["reasoning", Brain], ["image-edit", ImageIcon], ["embedding", Layers]] as const;
type Row = Pick<ModelInfo, "id" | "name" | "kind" | "capabilities">;
export type ModelGroup<T> = { kind: ModelKind; list: T[] };

export function useModelList<T extends Row>(models: T[], kindOf?: (id: string) => ModelKind) {
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState<ModelKind | "all">("all");
  const clear = useCallback(() => {
    setQ("");
    setFilter("all");
  }, []);
  const query = q.trim().toLowerCase();
  const byKind = useMemo(() => {
    const buckets: Record<ModelKind, T[]> = { chat: [], image: [], video: [], embedding: [] };
    for (const m of models) buckets[kindOf?.(m.id) ?? modelKind(m)].push(m);
    return kinds.filter((k) => buckets[k].length).map((kind) => ({ kind, list: buckets[kind] }));
  }, [models, kindOf]);
  const active = byKind.some((g) => g.kind === filter) ? filter : "all";
  const groups = useMemo(() => {
    const selected = active === "all" ? byKind : byKind.filter((g) => g.kind === active);
    if (!query) return selected;
    const matches = (s: string) => s.toLowerCase().includes(query);
    return selected.map(({ kind, list }) => ({
      kind,
      list: list.filter((m) => matches(m.id) || (m.name && matches(m.name)) || m.capabilities?.some(matches)),
    })).filter((g) => g.list.length);
  }, [byKind, active, query]);
  const pills = byKind.length > 1 && (
    <div className="pvd-pills" role="group">
      <button type="button" className="pvd-pill" aria-pressed={active === "all"} onClick={() => setFilter("all")}>
        {t("pvd.filterAll")}<span className="n">{models.length}</span>
      </button>
      {byKind.map(({ kind, list }) => (
        <button key={kind} type="button" className="pvd-pill" aria-pressed={active === kind} onClick={() => setFilter(kind)}>
          {t(`set.kind.${kind}`)}<span className="n">{list.length}</span>
        </button>
      ))}
    </div>
  );
  return { q, setQ, clear, groups, pills, filtered: !!query || active !== "all" };
}

export function ModelBadges({ model, kind, showKind }: { model?: ModelInfo; kind: ModelKind; showKind?: boolean }) {
  const efforts = model?.efforts;
  return (
    <span className="pvd-badges">
      {icons.map(([cap, Icon]) => {
        if (!model?.capabilities?.includes(cap)) return null;
        const label = t(`set.cap.${cap}`);
        const tip = cap === "reasoning" && efforts && efforts.length > 1 ? `${label} (${efforts.join(" / ")})` : label;
        return (
          <span key={cap} className={"pvd-ibadge c-" + cap.split("-")[0]} title={tip} aria-label={tip}>
            <Icon size={13} />
          </span>
        );
      })}
      {kind === "chat" && model?.contextWindow ? (
        <span className="pvd-ctx-pill" title={[model.maxOutput ? t("mc.maxOut", { n: kfmt(model.maxOutput) }) : "", priceLong(model.pricing)].filter(Boolean).join(" · ") || undefined}>
          {kfmt(model.contextWindow)}
        </span>
      ) : null}
      {showKind && kind !== "chat" && <span className={"mkind sm k-" + kind}>{t(`set.kind.${kind}`)}</span>}
    </span>
  );
}
