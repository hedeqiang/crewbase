import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { Check, ChevronLeft, ChevronRight, Search } from "lucide-react";
import type { AgentView, ModelRef, ModelsResponse } from "../api";
import { t } from "../i18n";
import { isComposing } from "../ime";
import { DEFAULT_EFFORTS, MODEL_EFFORTS, allModels, effortLabel, exhaustedHint, exhaustedLabel, findModel, isExhausted, modelLabel, modelMeta, modelOff, sameRef } from "../format";
import { useStore } from "../store";
import { ProviderMark } from "./ProviderMark";

/** An empty string selects the model's default. An empty list hides the menu. */
export function effortsFor(info: { efforts?: string[] | null } | undefined): string[] {
  const e = info?.efforts;
  if (e == null) return ["", ...DEFAULT_EFFORTS];
  if (e.length === 0) return [];
  return ["", ...MODEL_EFFORTS.filter((x) => e.includes(x))];
}

const KEY = "crewbase.modelEfforts";
const plain = (r: ModelRef) => `${r.provider}/${r.model}`;

function readEfforts(): Record<string, string> {
  try {
    return JSON.parse(localStorage.getItem(KEY) || "{}") ?? {};
  } catch {
    return {};
  }
}

/** The reasoning level this person last chose for a model, if any. */
export function savedEffort(r: ModelRef): string | undefined {
  const v = readEfforts()[plain(r)];
  return v === undefined ? undefined : v;
}

function saveEffort(r: ModelRef, e: string) {
  try {
    const all = readEfforts();
    all[plain(r)] = e;
    localStorage.setItem(KEY, JSON.stringify(all));
  } catch {
    /* private window: the choice still applies to this chat */
  }
}

/** A model with its remembered level (or the level it came with). */
function withEffort(r: ModelRef): ModelRef {
  const s = savedEffort(r);
  const e = s === undefined ? r.effort : s;
  return { provider: r.provider, model: r.model, effort: e || undefined };
}

type Sub = "model" | "effort" | null;

/**
 * The composer's model menu: two rows, 模型 › and 推理强度 ›, each opening
 * a flyout beside the menu. Every model keeps its own reasoning level.
 */
export function ModelPicker({
  models,
  agent,
  override,
  shown,
  setOverride,
  close,
}: {
  models: ModelsResponse | null;
  agent: AgentView;
  override: ModelRef | null;
  shown: ModelRef | null;
  setOverride: (r: ModelRef | null) => void;
  close: () => void;
}) {
  const [sub, setSub] = useState<Sub>(null);
  const [q, setQ] = useState("");
  const localAgents = useStore((s) => s.localAgents);
  const isOwner = useStore((s) => !s.me || s.me.role === "owner");
  const availLocal = !agent.primary && isOwner ? localAgents.filter((la) => la.installed && la.enabled) : [];
  const modelRow = useRef<HTMLButtonElement>(null);
  const effortRow = useRef<HTMLButtonElement>(null);
  // models switched off in Settings › Models are not offered
  const order = (agent.models ?? []).filter((r) => !modelOff(models, r));
  const others = allModels(models).filter((m) => !order.some((r) => sameRef(r, m.ref)));
  const total = availLocal.length + order.length + others.length;
  const needle = q.trim().toLowerCase();
  const hit = (...s: (string | undefined)[]) => !needle || s.some((x) => x?.toLowerCase().includes(needle));
  const isLocalShown = shown?.provider === "local";
  const effort = shown?.effort ?? "";
  const levels = shown && !isLocalShown ? effortsFor(findModel(models, shown)) : [];

  const pick = (r: ModelRef | null) => {
    setOverride(r ? (r.provider === "local" ? r : withEffort(r)) : null);
    close();
  };
  const setEffort = (e: string) => {
    if (!shown) return;
    saveEffort(shown, e);
    setOverride({ provider: shown.provider, model: shown.model, effort: e || undefined });
    close();
  };

  const row = (which: Exclude<Sub, null>, ref: RefObject<HTMLButtonElement | null>, label: string, value: ReactNode, disabled = false) => (
    <button
      ref={ref}
      className={"mi subrow" + (sub === which ? " on" : "")}
      type="button"
      disabled={disabled}
      aria-haspopup="menu"
      aria-expanded={sub === which}
      onMouseEnter={() => !disabled && setSub(which)}
      onClick={() => setSub(which)}
      onKeyDown={(e) => {
        if (isComposing(e)) return;
        if (e.key === "ArrowRight" || e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          setSub(which);
          // the search, else the first choice (not the back row shown on phones)
          requestAnimationFrame(() => (document.querySelector<HTMLElement>(".menu.flyout [data-autofocus]") ?? document.querySelector<HTMLElement>(".menu.flyout button.mi:not(.flback):not(:disabled)"))?.focus());
        }
      }}
    >
      <span className="g">{label}</span>
      <span className="val">{value}</span>
      <ChevronRight size={14} className="chev" />
    </button>
  );

  return (
    <>
      {row(
        "model",
        modelRow,
        t("comp.model"),
        override ? (
          <>
            <ProviderMark provider={override.provider} model={override.model} size={12} />
            {modelLabel(models, override)}
          </>
        ) : agent.localAgent ? (
          <>
            <ProviderMark provider="local" model={agent.localAgent} size={12} />
            {modelLabel(models, { provider: "local", model: agent.localAgent })}
          </>
        ) : (
          t("comp.modelAuto")
        ),
      )}
      {/* a model that takes no reasoning level (most media and
          non-reasoning models) has no such choice */}
      {levels.length > 0 && row("effort", effortRow, t("comp.effort"), effort ? effortLabel(effort) : t("effort.default"), !shown)}

      {sub === "model" && (
        <Flyout anchor={modelRow.current} onBack={() => setSub(null)} width={300}>
          {total > 8 && (
            <label className="flsearch">
              <Search size={13} />
              <input
                data-autofocus
                value={q}
                onChange={(e) => setQ(e.target.value)}
                onKeyDown={(e) => {
                  // Enter takes the first match, so a search can end without the mouse
                  if (e.key !== "Enter" || isComposing(e)) return;
                  e.preventDefault();
                  e.currentTarget.closest(".flyout")?.querySelector<HTMLElement>("button.mi:not(.flback):not(:disabled)")?.click();
                }}
                placeholder={t("comp.modelSearch")}
                aria-label={t("comp.modelSearch")}
              />
            </label>
          )}
          {availLocal.some((la) => hit(la.id, la.name, la.binary)) && <div className="mlbl">{t("la.group")}</div>}
          {availLocal
            .filter((la) => hit(la.id, la.name, la.binary))
            .map((la) => {
              const ref: ModelRef = { provider: "local", model: la.id };
              const checked = agent.localAgent === la.id && !override;
              return (
                <button key={`local/${la.id}`} className="mi" type="button" onClick={() => pick(ref)}>
                  <ProviderMark provider="local" model={la.id} size={16} />
                  <span className="g">
                    <span className="mp-h">
                      <span className="mp-n">{la.name}</span>
                      <span className="pill sm blue">{t("la.badge")}</span>
                    </span>
                    <span>{la.binary}</span>
                  </span>
                  <span className="ck">{checked && <Check size={14} />}</span>
                </button>
              );
            })}
          {(order.length > 0 || others.length > 0) && hit(t("comp.modelAuto")) && (
            <button className="mi" type="button" onClick={() => pick(null)}>
              <span className="g">
                {t("comp.modelAuto")}
                <span>{t("comp.modelAutoDesc")}</span>
              </span>
              <span className="ck">{!override && !agent.localAgent && <Check size={14} />}</span>
            </button>
          )}
          {order.some((r) => hit(r.model, modelLabel(models, r))) && <div className="mlbl">{t("comp.modelOrder", { name: agent.name })}</div>}
          {order
            .filter((r) => hit(r.model, modelLabel(models, r)))
            .map((r) => {
              const ex = isExhausted(models, r);
              const e = withEffort(r).effort;
              return (
                <button
                  key={plain(r)}
                  className={"mi" + (ex ? " ex" : "")}
                  type="button"
                  title={ex ? `${exhaustedLabel(ex)}${ex.until ? " · " + exhaustedHint(ex) : ""}` : undefined}
                  onClick={() => pick(r)}
                >
                  <ProviderMark provider={r.provider} model={r.model} size={16} />
                  <span className="g">
                    <span className="mp-h">
                      <span className="mp-n">{modelLabel(models, r)}</span>
                      {ex && <span className="pill sm amber">{exhaustedLabel(ex)}</span>}
                    </span>
                    <span>
                      {order[0] && sameRef(order[0], r) ? t("comp.modelPrimary") : t("comp.modelBackup")}
                      {e ? ` · ${effortLabel(e)}` : ""}
                      {ex?.until ? ` · ${exhaustedHint(ex)}` : ""}
                    </span>
                  </span>
                  <span className="ck">{override && sameRef(override, r) && <Check size={14} />}</span>
                </button>
              );
            })}
          {others.some((m) => hit(m.info.id, m.info.name, m.provider.id)) && <div className="mlbl">{t("comp.modelAll")}</div>}
          {others
            .filter((m) => hit(m.info.id, m.info.name, m.provider.id))
            .map((m) => {
              const ex = isExhausted(models, m.ref);
              const e = withEffort(m.ref).effort;
              return (
                <button
                  key={plain(m.ref)}
                  className={"mi" + (ex ? " ex" : "")}
                  type="button"
                  title={ex ? `${exhaustedLabel(ex)}${ex.until ? " · " + exhaustedHint(ex) : ""}` : undefined}
                  onClick={() => pick(m.ref)}
                >
                  <ProviderMark provider={m.ref.provider} model={m.ref.model} size={16} />
                  <span className="g">
                    <span className="mp-h">
                      <span className="mp-n">{m.info.name || m.info.id}</span>
                      {ex && <span className="pill sm amber">{exhaustedLabel(ex)}</span>}
                    </span>
                    <span>
                      {m.provider.id}
                      {modelMeta(m.info) ? ` · ${modelMeta(m.info)}` : ""}
                      {e ? ` · ${effortLabel(e)}` : ""}
                      {ex?.until ? ` · ${exhaustedHint(ex)}` : ""}
                    </span>
                  </span>
                  <span className="ck">{override && sameRef(override, m.ref) && <Check size={14} />}</span>
                </button>
              );
            })}
        </Flyout>
      )}

      {sub === "effort" && shown && (
        <Flyout anchor={effortRow.current} onBack={() => setSub(null)} width={200}>
          <div className="mlbl" title={modelLabel(models, shown)}>
            {modelLabel(models, shown)}
          </div>
          {levels.map((e) => (
            <button key={e} className="mi" type="button" aria-pressed={effort === e} onClick={() => setEffort(e)}>
              <span className="g">{e ? effortLabel(e) : t("effort.default")}</span>
              <span className="ck">{effort === e && <Check size={14} />}</span>
            </button>
          ))}
        </Flyout>
      )}
    </>
  );
}

/** A submenu placed beside its row: to the right when it fits, else left. */
function Flyout({ anchor, width, onBack, children }: { anchor: HTMLElement | null; width: number; onBack: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number; maxH: number; w: number } | null>(null);
  const [narrow, setNarrow] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    const menu = anchor?.closest(".menu") as HTMLElement | null;
    if (!el || !anchor || !menu) return;
    const place = () => {
      const r = anchor.getBoundingClientRect();
      const m = menu.getBoundingClientRect();
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      const maxH = Math.min(vh - 32, 520);
      const h = Math.min(el.scrollHeight, maxH);
      // beside the menu when the planned width fits on either side, else
      // (phones) over it, as wide as it, with a back row
      const over = m.right + 4 + width > vw - 8 && m.left - width - 4 < 8;
      setNarrow(over);
      const left = over ? m.left : m.right + 4 + width > vw - 8 ? m.left - width - 4 : m.right + 4;
      // line the flyout's first item up with the row, but keep it on screen
      let top = over ? m.bottom - h : r.top - 6;
      if (top + h > vh - 8) top = vh - 8 - h;
      setPos({ left, top: Math.max(8, top), maxH, w: over ? m.width : width });
    };
    place();
    const ro = new ResizeObserver(place);
    ro.observe(el);
    window.addEventListener("resize", place);
    return () => {
      ro.disconnect();
      window.removeEventListener("resize", place);
    };
  }, [anchor, width]);
  // autoFocus runs while the flyout is still hidden for measuring, and a
  // hidden field cannot take focus: focus the search once it is placed
  const placed = pos !== null;
  useEffect(() => {
    if (placed) ref.current?.querySelector<HTMLElement>("[data-autofocus]")?.focus({ preventScroll: true });
  }, [placed]);
  return (
    <div
      ref={ref}
      className="menu flyout"
      role="menu"
      style={{ width: pos?.w ?? width, left: pos?.left ?? -9999, top: pos?.top ?? -9999, maxHeight: pos?.maxH, visibility: pos ? "visible" : "hidden" }}
      onKeyDown={(e) => {
        if (e.key === "ArrowLeft") {
          if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return;
          e.preventDefault();
          onBack();
          // back on the row it came from, not lost with the flyout
          anchor?.focus();
        }
      }}
    >
      {narrow && (
        <button className="mi flback" type="button" onClick={onBack}>
          <ChevronLeft size={14} />
          <span className="g">{t("common.back")}</span>
        </button>
      )}
      {children}
    </div>
  );
}
