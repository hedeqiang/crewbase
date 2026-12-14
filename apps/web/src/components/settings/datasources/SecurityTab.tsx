import { useUnsavedSettings } from "../unsaved";
import { useState } from "react";
import { Check, RotateCcw } from "lucide-react";
import type { AgentView, DataSourceView } from "../../../api";
import { t } from "../../../i18n";
import { toast, toastError } from "../../../store";
import { usesDatabase } from "./util";
import { Avatar } from "../../Avatar";

interface SecForm {
  maxRows: string;
  timeoutSec: string;
  autoMaskPii: boolean;
  blockExport: boolean;
  allowAgentTargetSwitch: boolean;
  allowStr: string;
  denyStr: string;
  agents: string[];
}

const splitList = (s: string) =>
  s
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);

function formFrom(ds: DataSourceView): SecForm {
  return {
    maxRows: String(ds.maxRows ?? 500),
    timeoutSec: String(ds.timeoutSec ?? 15),
    autoMaskPii: !!ds.autoMaskPii,
    blockExport: !!ds.blockExternalExport,
    allowAgentTargetSwitch: !!ds.allowAgentTargetSwitch,
    allowStr: (ds.allowTables ?? []).join(", "),
    denyStr: (ds.denyTables ?? []).join(", "),
    agents: ds.agents ?? [],
  };
}

/** What would be saved: validated limits and trimmed lists. */
function normalize(f: SecForm) {
  return {
    maxRows: Number(f.maxRows),
    timeoutSec: Number(f.timeoutSec),
    autoMaskPii: f.autoMaskPii,
    blockExternalExport: f.blockExport,
    allowAgentTargetSwitch: f.allowAgentTargetSwitch,
    allowTables: splitList(f.allowStr),
    denyTables: splitList(f.denyStr),
    agents: f.agents,
  };
}

function sameForm(a: SecForm, b: SecForm): boolean {
  const x = normalize(a);
  const y = normalize(b);
  return (
    x.maxRows === y.maxRows &&
    x.timeoutSec === y.timeoutSec &&
    x.autoMaskPii === y.autoMaskPii &&
    x.blockExternalExport === y.blockExternalExport &&
    x.allowAgentTargetSwitch === y.allowAgentTargetSwitch &&
    x.allowTables.join("\n") === y.allowTables.join("\n") &&
    x.denyTables.join("\n") === y.denyTables.join("\n") &&
    [...x.agents].sort().join("\n") === [...y.agents].sort().join("\n")
  );
}

/** Guardrails and agent access. The form is local until saved: it is seeded
 *  once per data source (the page keys this by id) and never overwritten by
 *  later prop changes, so toggling "enabled" in the header keeps edits. */
export function SecurityTab({
  ds,
  agents,
  onSave,
}: {
  ds: DataSourceView;
  agents: AgentView[];
  onSave: (patch: Partial<DataSourceView>) => Promise<unknown>;
}) {
  const [form, setForm] = useState<SecForm>(() => formFrom(ds));
  const [saving, setSaving] = useState(false);
  const set = (patch: Partial<SecForm>) => setForm((f) => ({ ...f, ...patch }));
  const dirty = !sameForm(form, formFrom(ds));

  useUnsavedSettings(dirty);
  const limits = [
    { key: "maxRows", label: t("ds.sec.maxRows"), min: 10, max: 5000 },
    { key: "timeoutSec", label: t("ds.sec.timeout"), min: 3, max: 120 },
  ] as const;
  const fields = limits.map((field) => {
    const value = Number(form[field.key]);
    return { ...field, invalid: !Number.isInteger(value) || value < field.min || value > field.max };
  });
  const canSave = dirty && !saving && !fields.some((f) => f.invalid);

  const toggleAgent = (id: string) => set({ agents: form.agents.includes(id) ? form.agents.filter((x) => x !== id) : [...form.agents, id] });

  const save = async () => {
    if (!canSave) return;
    const patch = normalize(form);
    setSaving(true);
    try {
      await onSave(patch);
      setForm((latest) => latest !== form ? latest : {
        maxRows: String(patch.maxRows),
        timeoutSec: String(patch.timeoutSec),
        autoMaskPii: patch.autoMaskPii,
        blockExport: patch.blockExternalExport,
        allowAgentTargetSwitch: patch.allowAgentTargetSwitch,
        allowStr: patch.allowTables.join(", "),
        denyStr: patch.denyTables.join(", "),
        agents: patch.agents,
      });
      toast(t("ds.sec.saved"));
    } catch (e) {
      toastError(e);
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <section className="ds-secbox">
        <div className="ds-secbox-h">
          <div>
            <b>{t("ds.sec.guardTitle")}</b>
          </div>
        </div>
        <div className="ds-secgrid">
          {fields.map(({ key, label, min, max, invalid }) => (
            <label key={key} className="ds-field">
              <span className="ds-flabel">{label}</span>
              <input className="fi" type="number" min={min} max={max} required value={form[key]} aria-invalid={invalid}
                aria-describedby={invalid ? "ds-limit-" + key : undefined} onChange={(e) => set({ [key]: e.target.value })} />
              {invalid && <span id={"ds-limit-" + key} className="small errt" role="alert">{t("common.integerRange", { min, max })}</span>}
            </label>
          ))}
        </div>
        <label className="small ds-inline ds-check">
          <input type="checkbox" checked={form.autoMaskPii} onChange={(e) => set({ autoMaskPii: e.target.checked })} />
          {t("ds.sec.autoMask")}
        </label>
        <label className="small ds-inline ds-check">
          <input type="checkbox" checked={form.blockExport} onChange={(e) => set({ blockExport: e.target.checked })} />
          {t("ds.sec.blockExport")}
        </label>
        {(ds.driver === "aliyun_sls" || usesDatabase(ds.driver)) && (
          <label className="small ds-inline ds-check">
            <input type="checkbox" checked={form.allowAgentTargetSwitch} onChange={(e) => set({ allowAgentTargetSwitch: e.target.checked })} />
            {t(ds.driver === "aliyun_sls" ? "ds.sls.agentProjects" : "ds.target.agentDatabases")}
          </label>
        )}
        <label className="ds-field">
          <span className="ds-flabel">{t("ds.sec.allowTables")}</span>
          <input className="fi mono" value={form.allowStr} placeholder="orders, users, app-events-*" onChange={(e) => set({ allowStr: e.target.value })} />
        </label>
        <label className="ds-field">
          <span className="ds-flabel">{t("ds.sec.denyTables")}</span>
          <input className="fi mono" value={form.denyStr} placeholder="payroll*, *.audit_secrets" onChange={(e) => set({ denyStr: e.target.value })} />
        </label>
      </section>

      <section className="ds-secbox">
        <div className="ds-secbox-h">
          <div>
            <b>{t("ds.sec.agentsTitle")}</b>
            <p>{t("ds.sec.agentsSub")}</p>
          </div>
          {form.agents.length === 0 && <span className="ds-env e-prod">{t("ds.sec.allAgents")}</span>}
        </div>
        <div className="ds-agentgrid">
          {agents.map((ag) => {
            const on = form.agents.includes(ag.id);
            return (
              <button key={ag.id} type="button" className={"ds-agentchip" + (on ? " on" : "")} aria-pressed={on} onClick={() => toggleAgent(ag.id)}>
                <Avatar agent={ag} size={18} />
                <span>{ag.name}</span>
                {on && <Check size={12} />}
              </button>
            );
          })}
        </div>
      </section>

      <div className="ds-savebar">
        {dirty && (
          <span className="ds-dirty" role="status">
            <i aria-hidden />
            {t("ds.sec.unsaved")}
          </span>
        )}
        <button type="button" className="btn ghost" disabled={!dirty || saving} onClick={() => setForm(formFrom(ds))}>
          <RotateCcw size={13} />
          {t("ds.sec.reset")}
        </button>
        <button type="button" className="btn pri" disabled={!canSave} onClick={() => void save()}>
          {t("ds.sec.save")}
        </button>
      </div>
    </>
  );
}
