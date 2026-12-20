import { Skeleton } from "../Skeleton";
import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Plus, RefreshCw, X } from "lucide-react";
import { API, parseRef, refString, type ModelKind, type TaskRoute } from "../../api";
import { t, type Key } from "../../i18n";
import { allModels, effortLabel, findModel, findProvider, modelLabel, modelMeta, modelOff, providerName, until } from "../../format";
import { refreshModels, toast, toastError, useStore } from "../../store";
import { effortsFor } from "../ModelPicker";
import { ProviderMark } from "../ProviderMark";
import { useSettingsData } from "../Settings";
import { errMsg } from "../../lib/errors";
import { backgroundRoutes, createTaskRoutes } from "./taskRoutes";

const taskRoutes = createTaskRoutes(API);

/** 模型 › 路由与切换. */
export function Routing() {
  const models = useStore((s) => s.models);
  const all = useMemo(() => allModels(models), [models]);
  return (
    <div className="vb">
      <DefaultOrder />
      <Background />
      <Exhausted />
      <Routes />
      {models?.switches !== undefined && (
        <p className="small" style={{ marginTop: 16 }}>
          {t("set.switches", { n: models.switches })}
        </p>
      )}
      {all.length === 0 && <p className="small">{t("set.noProviders")}</p>}
    </div>
  );
}

function ModelName({ ref_ }: { ref_: string }) {
  const models = useStore((s) => s.models);
  const r = parseRef(ref_);
  if (!r) return <span className="mono">{ref_}</span>;
  return (
    <>
      <ProviderMark provider={r.provider} model={r.model} size={16} />
      <span className="rtn">{modelLabel(models, r)}</span>
      {effortLabel(r.effort) && <span className="pill sm">{effortLabel(r.effort)}</span>}
    </>
  );
}

/** Image / video tasks pick image / video models; every other task a chat model. */
const taskKind = (task: string): ModelKind => (task === "image" || task === "video" ? task : "chat");

function ModelSelect({ value, onChange, placeholder, label, disabled, kind = "chat" }: { value: string; onChange: (v: string) => void; placeholder?: string; label?: string; disabled?: boolean; kind?: ModelKind }) {
  const models = useStore((s) => s.models);
  const all = useMemo(() => allModels(models, kind), [models, kind]);
  return (
    <span className="ssel">
      <select aria-label={label} disabled={disabled} value={value} onChange={(e) => onChange(e.target.value)}>
        {placeholder !== undefined && <option value="">{placeholder}</option>}
        {!all.some((m) => refString(m.ref) === value) && value && <option value={value}>{value}</option>}
        {all.map((m) => (
          <option key={refString(m.ref)} value={refString(m.ref)}>
            {m.info.name || m.info.id} · {m.provider.id}
            {modelMeta(m.info) ? ` · ${modelMeta(m.info)}` : ""}
          </option>
        ))}
      </select>
    </span>
  );
}

/** The jobs Crewbase runs in the background with a model, and what each
 *  does without one. */
const BACKGROUND: { task: string; what: Key; without: Key }[] = [
  { task: "title", what: "bg.title", without: "bg.titleOff" },
  { task: "suggest", what: "bg.suggest", without: "bg.suggestOff" },
  { task: "summarize", what: "bg.summarize", without: "bg.summarizeOff" },
  { task: "brief", what: "bg.brief", without: "bg.briefOff" },
];

const isBackground = (task: string) => BACKGROUND.some((b) => b.task === task);

/** 后台任务用的模型: titles, suggestions, summaries, briefs — one model each
 *  (the same rules as 按任务分流 below, the first one of each task). */
function Background() {
  const models = useStore((s) => s.models);
  const suggestionsOn = useStore((s) => s.profile.promptSuggestions !== false);
  const [saving, setSaving] = useState(false);
  const [data, setData] = useState<{ routes: TaskRoute[]; inUse: Record<string, string> } | null>(null);
  const request = useRef(0);
  const load = async () => {
    const id = ++request.current;
    try {
      const r = await taskRoutes.load();
      if (id === request.current) setData({ routes: r.routes ?? [], inUse: r.inUse ?? {} });
    } catch (e) {
      if (id === request.current) toastError(e);
    }
  };
  useEffect(() => {
    void load();
    const on = () => void load();
    window.addEventListener("crewbase:routes", on);
    return () => window.removeEventListener("crewbase:routes", on);
  }, []);
  if (!data) return null;
  const set = async (task: string, model: string) => {
    setSaving(true);
    try {
      await taskRoutes.update((latest) => backgroundRoutes(latest, task, model));
      await load();
      toast(t("panel.saved"));
      window.dispatchEvent(new Event("crewbase:task-routes"));
    } catch (e) {
      toastError(e);
    } finally {
      setSaving(false);
    }
  };
  return (
    <>
      <div className="vsec">{t("bg.title_")}</div>
      <p className="small" style={{ margin: "0 0 8px" }}>
        {t("bg.desc")}
      </p>
      <div className="sbox">
        {BACKGROUND.map((b) => {
          const using = data.inUse[b.task] ?? "";
          const suggest = b.task === "suggest";
          const configured = data.routes.find((r) => r.task === b.task)?.model ?? "";
          const inherited = suggest && !configured && parseRef(using);
          const label = t(`rt.task.${b.task}` as Key);
          return (
            <div className="srow bgrow" key={b.task}>
              <div className="bgw">
                <b>{label}</b>
                <span className="small muted">{t(b.what)}</span>
                {suggest && !suggestionsOn ? <span className="small muted">{t("bg.suggestDisabled")}</span>
                  : inherited ? <span className="small muted">{t("bg.suggestUsing", { model: modelLabel(models, inherited) })}</span>
                  : !using && <span className="small amber-t">{t(suggest && configured ? "bg.suggestUnavailable" : b.without)}</span>}
              </div>
              <ModelSelect label={label} disabled={saving} value={suggest ? configured : using} onChange={(v) => void set(b.task, v)} placeholder={t(suggest ? "bg.followTitle" : "bg.none")} />
            </div>
          );
        })}
      </div>
    </>
  );
}

function DefaultOrder() {
  const models = useStore((s) => s.models);
  const [st, patch] = useSettingsData();
  const [adding, setAdding] = useState("");
  const order = st?.defaultModels ?? [];
  const save = (next: string[]) => void patch({ defaultModels: next });
  const move = (i: number, j: number) => {
    if (j < 0 || j >= order.length) return;
    const next = [...order];
    const [x] = next.splice(i, 1);
    next.splice(j, 0, x);
    save(next);
  };
  return (
    <>
      <div className="vsec">{t("rt.defaultOrder")}</div>
      <p className="small" style={{ margin: "0 0 8px" }}>
        {t("rt.defaultOrderDesc")}
      </p>
      <div className="route wide">
        {!st && <Skeleton />}
        {order.map((m, i) => {
          const r = parseRef(m);
          const off = !!r && modelOff(models, r);
          return (
          <div className={"rt" + (off ? " off" : "")} key={m + i}>
            <span className="n">{i + 1}</span>
            <ModelName ref_={m} />
            {off ? (
              <span className="pill" title={t("set.modelOffHint")}>{t("set.modelOffSkipped")}</span>
            ) : (
              <span className="pill">{i === 0 ? t("comp.modelPrimary") : t("comp.modelBackup")}</span>
            )}
            <button className="ix" type="button" aria-label={t("panel.up")} disabled={i === 0} onClick={() => move(i, i - 1)}>
              <ArrowUp size={13} />
            </button>
            <button className="ix" type="button" aria-label={t("panel.down")} disabled={i === order.length - 1} onClick={() => move(i, i + 1)}>
              <ArrowDown size={13} />
            </button>
            <button className="ix" type="button" aria-label={t("panel.remove")} disabled={order.length === 1} onClick={() => save(order.filter((_, j) => j !== i))}>
              <X size={13} />
            </button>
          </div>
          );
        })}
        {st && (
          <div className="addrow">
            <ModelSelect value={adding} onChange={setAdding} placeholder={t("panel.addModel")} />
            <button
              className="btn"
              type="button"
              disabled={!adding || order.includes(adding)}
              onClick={() => {
                save([...order, adding]);
                setAdding("");
              }}
            >
              <Plus size={13} />
              {t("rt.add")}
            </button>
          </div>
        )}
      </div>
    </>
  );
}

function Exhausted() {
  const models = useStore((s) => s.models);
  const ex = models?.exhausted ?? [];
  const [busy, setBusy] = useState<string | null>(null);
  const reset = async (m: string) => {
    setBusy(m);
    try {
      await API.resetModel(m);
      await refreshModels();
      toast(t("rt.resetDone", { model: m }));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(null);
    }
  };
  return (
    <>
      <div className="vsec">{t("rt.exhausted")}</div>
      {ex.length === 0 ? (
        <p className="small" style={{ margin: 0 }}>
          {t("rt.exhaustedNone")}
        </p>
      ) : (
        <div className="sbox">
          {ex.map((x) => (
            <div className="srow" key={x.model}>
              <div className="g">
                <b className="mono">{x.model}</b>
                <span>
                  {t((`chat.reason.${x.reason}` as Key) in REASONS ? (`chat.reason.${x.reason}` as Key) : "chat.reason.other")} ·{" "}
                  {t("rt.until", { time: until(x.until) })}
                </span>
              </div>
              <div className="c">
                <button className="btn" type="button" disabled={busy === x.model} onClick={() => reset(x.model)}>
                  <RefreshCw size={13} className={busy === x.model ? "spin" : undefined} />
                  {t("rt.recheck")}
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </>
  );
}
const REASONS: Record<string, true> = {
  "chat.reason.quota_exhausted": true,
  "chat.reason.rate_limited": true,
  "chat.reason.unavailable": true,
  "chat.reason.model_unavailable": true,
};

/** The model part of "provider/model" ("magpie/deepseek/deepseek-flash" and
 *  "deepseek/deepseek-flash" are both DeepSeek Flash). */
const modelPart = (full: string) => {
  const ref = plainRef(full);
  const i = ref.indexOf("/");
  const p = ref.slice(0, i);
  return p === "magpie" || p === "openrouter" ? ref.slice(i + 1) : ref;
};
const sameModel = (a: string, b: string) => modelPart(a) === modelPart(b);
const viaOf = (ref: string) => {
  const p = ref.slice(0, ref.indexOf("/"));
  return p === "magpie" || p === "openrouter" ? t("rt.via", { name: providerName(p) }) : t("rt.direct");
};

/** "provider/model" without its reasoning level. */
const plainRef = (ref: string) => {
  const r = parseRef(ref);
  return r ? refString(r, false) : ref;
};

/** A rule's reasoning level, beside its model: the levels that model
 *  takes (默认 = the model's own), nothing when it takes none. */
function EffortSelect({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const models = useStore((s) => s.models);
  const r = parseRef(value);
  if (!r) return null;
  const levels = effortsFor(findModel(models, r));
  if (levels.length === 0) return null;
  const cur = r.effort && levels.includes(r.effort) ? r.effort : "";
  return (
    <span className="ssel rteff">
      <select aria-label={t("comp.effort")} title={t("comp.effort")} value={cur} onChange={(e) => onChange(refString({ ...r, effort: e.target.value || undefined }))}>
        {levels.map((x) => (
          <option key={x} value={x}>
            {x ? effortLabel(x) : t("effort.default")}
          </option>
        ))}
      </select>
    </span>
  );
}

function Routes() {
  const models = useStore((s) => s.models);
  // a new model keeps the rule's reasoning level when it takes that level
  const keepEffort = (next: string, prev: string) => {
    const n = parseRef(next);
    const e = parseRef(prev)?.effort;
    if (!n || !e) return next;
    return effortsFor(findModel(models, n)).includes(e) ? refString({ ...n, effort: e }) : next;
  };
  // a rule whose provider is not connected is skipped by the router: say so
  const offline = (full: string) => {
    if (!full || !models) return false;
    const ref = plainRef(full);
    const i = ref.indexOf("/");
    const p = findProvider(models, ref.slice(0, i));
    return !p || (p.models.length > 0 && !p.models.some((m) => m.id === ref.slice(i + 1) && m.enabled !== false));
  };
  const [routes, setRoutes] = useState<TaskRoute[] | null>(null);
  const [tasks, setTasks] = useState<string[]>([]);
  const [err, setErr] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  // every edit takes a number; a save's answer is only shown if no newer
  // edit was made meanwhile, and saves go one after another
  const edits = useRef(0);
  const load = async () => {
    const n = edits.current;
    try {
      const r = await taskRoutes.load();
      if (n !== edits.current) return;
      setErr(null);
      setRoutes(r.routes ?? []);
      setTasks(r.tasks ?? []);
      setDirty(false);
    } catch (e) {
      if (n === edits.current) setErr(errMsg(e));
    }
  };
  const pending = useRef(false);
  pending.current = dirty;
  useEffect(() => {
    void load();
    const on = () => {
      // another screen changed the rules: take them, unless a row here is still being filled in
      if (!pending.current) void load();
    };
    window.addEventListener("crewbase:task-routes", on);
    return () => window.removeEventListener("crewbase:task-routes", on);
  }, []);
  // a change is saved as it is made (an incomplete row without a model stays
  // in UI state while edits to other complete rows are persisted right away)
  const completeOf = (list: TaskRoute[]) => list.filter((x) => !isBackground(x.task) && x.task && x.model);
  const edit = (next: TaskRoute[]) => {
    const n = ++edits.current;
    const prevComplete = completeOf(routes ?? []);
    const complete = completeOf(next);
    const hasIncomplete = next.some((x) => !isBackground(x.task) && (!x.task || !x.model));
    setRoutes(next);
    setDirty(hasIncomplete);
    if (JSON.stringify(complete) !== JSON.stringify(prevComplete)) {
      void save(complete, next, hasIncomplete, n);
    }
  };
  const save = async (list: TaskRoute[], draft: TaskRoute[], hasIncomplete: boolean, n: number) => {
    try {
      // the background tasks' rules belong to another section and may have
      // changed since this one loaded: keep the latest ones
      const r = await taskRoutes.update((latest) => [...latest.filter((x) => isBackground(x.task)), ...list]);
      if (n === edits.current) {
        if (hasIncomplete) {
          const savedBg = (r.routes ?? []).filter((x) => isBackground(x.task));
          const savedNonBg = (r.routes ?? []).filter((x) => !isBackground(x.task));
          let k = 0;
          const merged = draft.filter((x) => !isBackground(x.task)).map((x) => (x.task && x.model ? (savedNonBg[k++] ?? x) : x));
          setRoutes([...savedBg, ...merged, ...savedNonBg.slice(k)]);
          setDirty(true);
        } else {
          setRoutes(r.routes ?? []);
          setDirty(false);
        }
      }
      toast(t("panel.saved"));
      window.dispatchEvent(new Event("crewbase:routes"));
    } catch (e) {
      toastError(e);
      // what is on screen was not saved: show what is
      if (n === edits.current) void load();
    }
  };
  // The same model reached another way (directly vs through a gateway) is
  // a spare route: while it is not connected and the other one is, it
  // stays in the rules but is not shown (removing the row removes both).
  const hidden = (i: number) => {
    const r = routes?.[i];
    if (!routes || !r?.model || !offline(r.model)) return false;
    return routes.some((x, j) => j !== i && x.task === r.task && sameModel(x.model, r.model) && !offline(x.model));
  };
  const free = tasks.filter((k) => !isBackground(k));
  const taskLabel = (k: string) => {
    const key = `rt.task.${k}` as Key;
    return t(key) === key ? k : t(key);
  };
  return (
    <>
      <div className="vsec">{t("rt.routes")}</div>
      <p className="small" style={{ margin: "0 0 8px" }}>
        {t("rt.routesDesc")}
      </p>
      {err && <p className="small errt">{err}</p>}
      {routes && (
        <div className="sbox">
          {routes.every((r) => isBackground(r.task)) && (
            <div className="srow">
              <span className="small">{t("rt.routesNone")}</span>
            </div>
          )}
          {routes.map((r, i) => (hidden(i) || isBackground(r.task) ? null : (
            <div className="srow routerow" key={i}>
              <span className="ssel">
                <select
                  value={r.task}
                  onChange={(e) => {
                    const task = e.target.value;
                    // a model of the wrong kind cannot stay on the row
                    edit(routes.map((x, j) => (j === i ? { task, model: taskKind(task) === taskKind(x.task) ? x.model : "" } : x)));
                  }}
                >
                  {[...new Set([...tasks.filter((k) => !isBackground(k)), r.task])].filter(Boolean).map((k) => (
                    <option key={k} value={k}>
                      {taskLabel(k)}
                    </option>
                  ))}
                </select>
              </span>
              <span className="arrow">→</span>
              <ModelSelect
                kind={taskKind(r.task)}
                value={plainRef(r.model)}
                onChange={(v) => edit(routes.map((x, j) => (j === i ? { ...x, model: keepEffort(v, x.model) } : x)))}
                placeholder={taskKind(r.task) === "chat" ? t("rt.pickModel") : t(taskKind(r.task) === "image" ? "rt.pickImageModel" : "rt.pickVideoModel")}
              />
              {taskKind(r.task) === "chat" && (
                <EffortSelect value={r.model} onChange={(v) => edit(routes.map((x, j) => (j === i ? { ...x, model: v } : x)))} />
              )}
              {/* the same model reached two ways (directly, through a gateway): say which this row is */}
              {r.model && routes.some((x, j) => j !== i && !hidden(j) && x.task === r.task && sameModel(x.model, r.model)) && (
                <span className="pill sm">{viaOf(r.model)}</span>
              )}
              {offline(r.model) && (
                <span className="pill sm amber" title={t("rt.offlineTip")}>
                  {t("rt.offline")}
                </span>
              )}
              <button className="ix" type="button" aria-label={t("panel.remove")} onClick={() => edit(routes.filter((_, j) => j !== i && !(hidden(j) && routes[j].task === r.task && sameModel(routes[j].model, r.model))))}>
                <X size={13} />
              </button>
            </div>
          )))}
        </div>
      )}
      {routes && (
        <div className="acts">
          <button
            className="btn"
            type="button"
            disabled={free.length === 0}
            onClick={() => {
              edit([...routes, { task: free.find((k) => !routes.some((r) => r.task === k)) ?? free[0], model: "" }]);
            }}
          >
            <Plus size={13} />
            {t("rt.addRoute")}
          </button>
          {dirty && <span className="small muted">{t("rt.pickToSave")}</span>}
        </div>
      )}
    </>
  );
}

