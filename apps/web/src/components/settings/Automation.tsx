import { Segments } from "../Segments";
import { Switch } from "./Switch";
import "../../styles/22a-chat-to-routine.css";
import { CatchUp, PolicyPicker, TriggerNote } from "./CatchUp";
import { EmptyState } from "../EmptyState";
import { Skeleton } from "../Skeleton";
import { Markdown } from "../Markdown";
import { Activity, Suspense, useEffect, useId, useRef, useState } from "react";
import { lazyRetry } from "../../lib/chunks";
import { CalendarClock, ChevronRight, Pencil, Play, Plus, Trash, X } from "lucide-react";
import { API, refString, type Routine, type RoutineDelivery, type RoutineRun } from "../../api";
import { t, type Key } from "../../i18n";
import { ago, effortLabel, modeLabel, plainPreview, until } from "../../format";
import { openSession, toast, toastError, useStore, refreshSchedules } from "../../store";
import { effortsFor } from "../ModelPicker";
import { routineModelName, routineModelPatch, routineModels } from "../../lib/routineModel";
import { invalidClock, nextDateExample } from "../../lib/scheduleInput";
import { Avatar } from "../Avatar";
import { Head } from "./Head";
import { confirmDialog } from "../Confirm";
import { consumeAutomationFocus, openAutomation, scheduleLabel, type AutomationTab } from "../scheduleUtil";
import { usePolling } from "../../lib/usePolling";
import { errMsg } from "../../lib/errors";

export { openAutomation, scheduleLabel };

// the conversation imports this file (做成例行): the workflows and autonomy tabs load when opened
const Workflows = lazyRetry(() => import("./Workflows").then((m) => ({ default: m.Workflows })));
const GoalsDash = lazyRetry(() => import("../AutonomyViews").then((m) => ({ default: m.GoalsDash })));
const HeartbeatDash = lazyRetry(() => import("../AutonomyViews").then((m) => ({ default: m.HeartbeatDash })));

type Tab = AutomationTab;

/** 设置 › 自动化: 例行巡检、工作流、长程目标、主动脉搏与晨报. */
export function Automation() {
  const [focus] = useState(() => consumeAutomationFocus());
  const [tab, selectTab] = useState<Tab>(focus?.tab ?? "routines");
  // Keep an opened editor's draft across tabs. Activity disconnects polling
  // and other effects while hidden. Unvisited tabs still load on demand.
  const [visited, setVisited] = useState(() => new Set([tab]));
  const setTab = (next: Tab) => {
    if (!visited.has(next)) setVisited((prev) => new Set(prev).add(next));
    selectTab(next);
  };
  const unreadNudges = useStore((s) => s.unreadNudges);
  return (
    <>
      <Head
        title={t("set.auto")}
        sub={t("sub.auto")}
        right={
          <Segments>
            <button type="button" aria-pressed={tab === "routines"} onClick={() => setTab("routines")}>
              {t("auto.routines")}
            </button>
            <button type="button" aria-pressed={tab === "workflows"} onClick={() => setTab("workflows")}>
              {t("auto.workflows")}
            </button>
            <button type="button" aria-pressed={tab === "goals"} onClick={() => setTab("goals")}>
              {t("auto.goals")}
            </button>
            <button type="button" aria-pressed={tab === "heartbeat"} onClick={() => setTab("heartbeat")}>
              {t("auto.heartbeat")}
              {unreadNudges > 0 ? ` (${unreadNudges})` : ""}
            </button>
          </Segments>
        }
      />
      <CatchUp />
      {visited.has("routines") && (
        <Activity mode={tab === "routines" ? "visible" : "hidden"}>
          <Routines focus={focus?.tab === "routines" ? focus.id : undefined} />
        </Activity>
      )}
      {visited.has("workflows") && (
        <Activity mode={tab === "workflows" ? "visible" : "hidden"}>
          <Suspense fallback={<Skeleton kind="rows" />}>
            <Workflows focus={focus?.tab === "workflows" ? focus.id : undefined} />
          </Suspense>
        </Activity>
      )}
      {tab === "goals" && (
        <Suspense fallback={<Skeleton kind="rows" />}>
          <GoalsDash focus={focus?.tab === "goals" ? focus.id : undefined} />
        </Suspense>
      )}
      {tab === "heartbeat" && (
        <Suspense fallback={<Skeleton kind="rows" />}>
          <HeartbeatDash focus={focus?.tab === "heartbeat" ? focus.id : undefined} />
        </Suspense>
      )}
    </>
  );
}

const PRESETS = ["daily 08:30", "every 1h", "weekly mon 09:00", "webhook"];

const RUN_TONE: Record<string, string> = { running: "blue", quiet: "", attention: "amber", incomplete: "amber", failed: "red", completed: "ok", waiting: "amber", rejected: "red", cancelled: "" };
export function runPill(status: string) {
  const k = `auto.st.${status}` as Key;
  return <span className={"pill " + (RUN_TONE[status] ?? "")}>{t(k) === k ? status : t(k)}</span>;
}

/** A schedule spec with one-click presets (巡检 form, the draft card in a conversation). */
export function ScheduleField({ value, onChange, presets = PRESETS, hint = t("auto.scheduleHint", { date: nextDateExample() }) }: { value: string; onChange: (v: string) => void; presets?: string[]; hint?: string }) {
  const [touched, setTouched] = useState(false);
  const invalid = touched && invalidClock(value);
  const hintId = useId();
  return (
    <div>
      <input className="fi sm mono" value={value} aria-label={t("auto.schedule")} aria-invalid={invalid} aria-describedby={hintId}
        onBlur={() => setTouched(true)} onChange={(e) => onChange(e.target.value)} />
      <div className="chips">
        {presets.map((p) => (
          <button key={p} type="button" className="chip" aria-pressed={value === p} onClick={() => onChange(p)}>
            {scheduleLabel(p)}
          </button>
        ))}
      </div>
      <span id={hintId} className={invalid ? "small errt" : "small"} aria-live="polite">{invalid ? t("auto.badClock") : hint}</span>
    </div>
  );
}

export function AgentSelect({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const agents = useStore((s) => s.agents);
  const list = Object.values(agents)
    .filter((a) => a.kind !== "chat")
    .sort((a, b) => a.name.localeCompare(b.name));
  return (
    <span className="ssel">
      <select aria-label={t("auto.agent")} value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">{t("auto.pickAgent")}</option>
        {list.map((a) => (
          <option key={a.id} value={a.id}>
            {a.name}
            {a.role ? ` · ${a.role}` : ""}
          </option>
        ))}
      </select>
    </span>
  );
}

export function RoutineModelField({ agent, value = "", onChange }: { agent?: string; value?: string; onChange: (model: string) => void }) {
  const id = useId();
  const models = useStore((s) => s.models);
  const order = useStore((s) => agent ? s.agents[agent]?.models : null);
  const { options, localOnly, selected, base, effort } = routineModels(models, order, value);
  const levels = selected ? effortsFor(selected.info) : [];
  const oldEffort = !!effort && !levels.includes(effort);
  const missing = !!models && !!value && (!selected || oldEffort);
  return (
    <>
      <label className="fl" htmlFor={id}>{t("auto.model")}</label>
      <div className="routine-model">
        <select id={id} className="fi sm" title={value || t("auto.modelAuto")} value={selected ? base : value} onChange={(e) => onChange(e.target.value)}>
          <option value="">{t("auto.modelAuto")}</option>
          {value && !selected && <option value={value} disabled>{value}</option>}
          {options.map(({ ref, info }) => (
            <option key={refString(ref)} value={refString(ref)}>{info.name || info.id} · {ref.provider}</option>
          ))}
        </select>
        {missing && <div className="small" role="status">{t("auto.modelMissing")}</div>}
        {localOnly && <div className="small">{t("auto.modelLocal")}</div>}
        {models && !options.length && <div className="small">{t("auto.modelNone")}</div>}
      </div>
      {selected && (levels.length > 1 || oldEffort) && (
        <>
          <label className="fl" htmlFor={id + "-effort"}>{t("comp.effort")}</label>
          <select id={id + "-effort"} className="fi sm" value={effort}
            onChange={(e) => onChange(refString({ ...selected.ref, effort: e.target.value }))}>
            {oldEffort && <option value={effort} disabled>{effortLabel(effort) || effort} · {t("rt.offline")}</option>}
            {(levels.length ? levels : [""]).map((level) => (
              <option key={level} value={level}>{level ? effortLabel(level) : t("effort.default")}</option>
            ))}
          </select>
        </>
      )}
    </>
  );
}

export function ModeSeg({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const cur = value === "read-only" ? "ask" : value || "sandbox";
  return (
    <Segments>
      {(["sandbox", "ask"] as const).map((m) => (
        <button key={m} type="button" aria-pressed={cur === m} onClick={() => onChange(m)}>
          {modeLabel(m)}
        </button>
      ))}
    </Segments>
  );
}

// ---------------------------------------------------------------- routines

function Routines({ focus }: { focus?: string }) {
  const models = useStore((s) => s.models);
  const agents = useStore((s) => s.agents);
  const [list, setList] = useState<Routine[] | null>(null);
  const [edit, setEdit] = useState<Partial<Routine> | null>(null);
  const [secret, setSecret] = useState<{ name: string; secret: string } | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState<Record<string, boolean>>({});
  const load = () => API.routines().then((r) => {
    setErr(null);
    setList(r.routines ?? []);
  }, (e) => setErr(errMsg(e)));
  const scheduleTick = useStore((s) => s.scheduleTick);
  useEffect(() => { void load(); }, [scheduleTick]);
  useEffect(() => {
    if (focus && list?.some((r) => r.id === focus)) document.querySelector(`[data-routine="${CSS.escape(focus)}"]`)?.scrollIntoView({ block: "center" });
  }, [focus, list]);

  const toggle = async (r: Routine) => {
    if (busy[r.id]) return;
    setBusy((b) => ({ ...b, [r.id]: true }));
    try {
      await API.patchRoutine(r.id, { enabled: !r.enabled });
      await load();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy((b) => ({ ...b, [r.id]: false }));
    }
  };
  const runNow = async (r: Routine) => {
    if (busy[r.id]) return;
    setBusy((b) => ({ ...b, [r.id]: true }));
    try {
      await API.runRoutine(r.id);
      toast(t("auto.started", { name: r.name }));
      setOpen(r.id);
      window.setTimeout(load, 800);
    } catch (e) {
      toastError(e);
    } finally {
      setBusy((b) => ({ ...b, [r.id]: false }));
    }
  };
  const del = async (r: Routine) => {
    if (busy[r.id]) return;
    if (!(await confirmDialog(t("auto.deleteConfirm", { name: r.name })))) return;
    setBusy((b) => ({ ...b, [r.id]: true }));
    try {
      await API.deleteRoutine(r.id);
      await load();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy((b) => ({ ...b, [r.id]: false }));
    }
  };
  const saved = (r: Routine, created: boolean) => {
    setEdit(null);
    if (r.secret) setSecret({ name: r.name, secret: r.secret });
    toast(created ? t("auto.created", { name: r.name }) : t("panel.saved"));
    void load();
  };

  return (
    <div className="vb">
      <div className="vsec row">
        <span>{t("auto.routines")}</span>
        <span className="sp" />
        {!edit && (
          <button className="btn" type="button" disabled={Object.keys(agents).length === 0} onClick={() => setEdit({ mode: "sandbox", schedule: "daily 08:30", enabled: true })}>
            <Plus size={13} />
            {t("auto.newRoutine")}
          </button>
        )}
      </div>
      <p className="small" style={{ margin: "0 0 10px" }}>
        {t("auto.routinesDesc")}
      </p>
      {secret && (
        <div className="box rulenote warnbox">
          <div style={{ minWidth: 0, flex: 1 }}>
            <b>{t("auto.secretTitle", { name: secret.name })}</b>
            <code className="cmd">{secret.secret}</code>
            <span className="small">{t("auto.secretNote")}</span>
          </div>
          <button className="ix" type="button" aria-label={t("common.close")} onClick={() => setSecret(null)}>
            <X size={13} />
          </button>
        </div>
      )}
      {edit && <RoutineForm key={edit.id ?? "new"} init={edit} onCancel={() => setEdit(null)} onSaved={saved} />}
      {err && <p className="small errt" role="alert">{err} <button type="button" className="btn sm" onClick={refreshSchedules}>{t("common.retry")}</button></p>}
      {!list && !err && <Skeleton kind="rows" />}
      {!err && list && list.length === 0 && !edit && <EmptyState icon={<CalendarClock size={22} />} title={t("auto.noRoutines")} desc={t("es.routinesDesc")} />}
      <div className="cards">
        {list?.map((r) => {
          const a = agents[r.agent];
          const isBusy = !!busy[r.id];
          return (
            <div className={"rcard" + (r.enabled ? "" : " off") + (focus === r.id ? " focus" : "")} key={r.id} data-routine={r.id}>
              <div className="rch">
                <Avatar agent={a} size={30} />
                <div className="g">
                  <b title={r.name}>{r.name}</b>
                  <span className="small">
                    {a?.name ?? r.agent} · {scheduleLabel(r.schedule)} · {modeLabel(r.mode)}
                  </span>
                  <span className="small routine-model-name" title={r.model}>{t("auto.model")} · {r.model ? routineModelName(models, r.model, effortLabel) : t("auto.modelAuto")}</span>
                </div>
                <Switch checked={r.enabled} aria-label={t("auto.enabled")} disabled={isBusy} onToggle={() => toggle(r)} />
              </div>
              <p className="rprompt">{r.prompt}</p>
              <TriggerNote job={r} />
              <div className="rmeta small">
                {r.enabled && r.nextRun && <span>{t("auto.nextRun", { time: until(r.nextRun) })}</span>}
                {r.lastRun && <span>{t("auto.lastRun", { time: ago(r.lastRun) })}</span>}
              </div>
              <div className="acts sm">
                <button className="btn" type="button" disabled={isBusy} onClick={() => void runNow(r)}>
                  <Play size={12} />
                  {t("auto.runNow")}
                </button>
                <button className="btn ghost" type="button" aria-expanded={open === r.id} onClick={() => setOpen(open === r.id ? null : r.id)}>
                  <ChevronRight size={12} className="chv" />
                  {t("auto.runs")}
                </button>
                <span className="sp" />
                <button className="ix" type="button" aria-label={t("auto.edit")} title={t("auto.edit")} disabled={isBusy || !!edit} onClick={() => setEdit(r)}>
                  <Pencil size={13} />
                </button>
                <button className="ix" type="button" aria-label={t("common.delete")} title={t("common.delete")} disabled={isBusy} onClick={() => void del(r)}>
                  <Trash size={13} />
                </button>
              </div>
              {open === r.id && <RoutineRuns r={r} />}
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function RoutineForm({ init, onCancel, onSaved }: { init: Partial<Routine>; onCancel: () => void; onSaved: (r: Routine, created: boolean) => void }) {
  const [f, setF] = useState<Partial<Routine>>(init);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const set = (p: Partial<Routine>) => {
    setErr(null);
    setF((x) => ({ ...x, ...p }));
  };
  const cancel = async () => {
    if (JSON.stringify(f) === JSON.stringify(init) || await confirmDialog(t("files.discard"))) onCancel();
  };
  const isNew = !init.id;
  const save = async () => {
    if (busy) return;
    if (!f.name?.trim() || !f.agent || !f.prompt?.trim() || !f.schedule?.trim()) {
      setErr(t("auto.required"));
      return;
    }
    if (invalidClock(f.schedule)) {
      setErr(t("auto.badClock"));
      return;
    }
    setBusy(true);
    try {
      const fields: Partial<Routine> = {
        name: f.name.trim(), prompt: f.prompt, schedule: f.schedule.trim(), mode: f.mode,
        missPolicy: f.schedule === "webhook" ? "skip" : f.missPolicy,
      };
      const r = isNew
        ? await API.createRoutine({ ...fields, agent: f.agent, model: f.model })
        : await API.patchRoutine(init.id!, { ...fields, ...routineModelPatch(init.model, f.model) });
      onSaved(r, isNew);
    } catch (e) {
      setErr(errMsg(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="box form">
      <b>{isNew ? t("auto.newRoutine") : t("auto.editRoutine", { name: init.name ?? "" })}</b>
      <div className="fgrid">
        <label className="fl">{t("auto.name")}</label>
        <input className="fi sm" aria-label={t("auto.name")} value={f.name ?? ""} placeholder={t("auto.namePh")} onChange={(e) => set({ name: e.target.value })} />
        <label className="fl">{t("auto.agent")}</label>
        {isNew && !init.agent ? <AgentSelect value={f.agent ?? ""} onChange={(v) => set({ agent: v })} /> : <AgentName id={f.agent ?? ""} />}
        <RoutineModelField agent={f.agent} value={f.model} onChange={(model) => set({ model })} />
        <label className="fl">{t("auto.prompt")}</label>
        <textarea className="fi sm" aria-label={t("auto.prompt")} rows={3} value={f.prompt ?? ""} placeholder={t("auto.promptPh")} onChange={(e) => set({ prompt: e.target.value })} />
        <label className="fl">{t("auto.schedule")}</label>
        <ScheduleField value={f.schedule ?? ""} onChange={(v) => set({ schedule: v })} />
        {f.schedule !== "webhook" && <><span /><PolicyPicker value={f.missPolicy} change={(missPolicy) => set({ missPolicy })} /></>}
        <label className="fl">{t("na.mode")}</label>
        <div>
          <ModeSeg value={f.mode || "sandbox"} onChange={(v) => set({ mode: v })} />
          <div className="small" style={{ marginTop: 4 }}>
            {t("auto.modeHint")}
          </div>
        </div>
      </div>
      {err && <div className="ferr">{err}</div>}
      <div className="acts">
        <button className="btn pri" type="button" disabled={busy} onClick={save}>
          {isNew ? t("auto.create") : t("common.save")}
        </button>
        <button className="btn ghost" type="button" disabled={busy} onClick={() => void cancel()}>
          {t("common.cancel")}
        </button>
      </div>
    </div>
  );
}

function AgentName({ id }: { id: string }) {
  const a = useStore((s) => s.agents[id]);
  return (
    <span className="uchip static">
      <Avatar agent={a} size={18} />
      {a?.name ?? id}
    </span>
  );
}

export function RoutineRuns({ r }: { r: Routine }) {
  const [runs, setRuns] = useState<RoutineRun[] | null>(null);
  const rid = useRef(r.id);
  rid.current = r.id;
  const poll = usePolling(async () => {
    const id = r.id;
    try {
      const x = await API.routineRuns(id);
      if (rid.current === id) setRuns(x.runs ?? []);
    } catch (e) {
      if (rid.current === id) setRuns([]);
      throw e; // backs off
    }
  }, 4000);
  // another routine: ask for its runs at once
  useEffect(() => poll(), [poll, r.id]);
  if (!runs) return <Skeleton />;
  return (
    <div className="runs">
      {runs.length === 0 && <p className="small">{t("auto.noRuns")}</p>}
      {runs.slice(0, 10).map((x) => (
        <RoutineResult key={x.input || x.key + x.started} run={x} session={r.session} />
      ))}
    </div>
  );
}

function deliveryNote({ channel, status, reason, code, sent, total }: RoutineDelivery) {
  if (status === "sent") return t("auto.deliverySent", { channel, sent, total });
  let message = t("auto.deliveryFailed", { channel });
  if (status === "muted") message = t("auto.deliveryMuted", { channel });
  if (status === "denied") message = t(reason === "target" ? "auto.deliveryTarget" : "auto.deliveryDenied", { channel });
  if (code) message += " · " + t("auto.deliveryCode", { code });
  if (total) message += " · " + t("auto.deliveryParts", { sent, total });
  return message;
}

function RoutineResult({ run, session }: { run: RoutineRun; session: string }) {
  const [open, setOpen] = useState(false);
  const report = run.status !== "quiet" && run.summary;
  return (
    <div className="routine-result">
      <div className="runrow">
        {runPill(run.status)}
        <span className="small tm">{ago(run.started)}</span>
        <span className="g small">{run.status === "quiet" ? t("auto.quietNote") : !open && plainPreview(run.summary?.slice(0, 400) || "")}</span>
        {report && (
          <button className="btn sm ghost" type="button" aria-expanded={open} onClick={() => setOpen(!open)}>
            {t(open ? "auto.hideReport" : "auto.viewReport")}
          </button>
        )}
        {session && (
          <button className="btn sm ghost" type="button" onClick={() => openSession(session)}>
            {t("appr.open")}
          </button>
        )}
      </div>
      {run.deliveries?.map((d) => (
        <div className="small" key={d.channel}>{deliveryNote(d)}</div>
      ))}
      {open && report && <Markdown text={report} />}
    </div>
  );
}

