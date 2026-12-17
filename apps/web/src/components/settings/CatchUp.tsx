import { useState } from "react";
import { API } from "../../api";
import type { MissPolicy, TriggerState } from "../../api/types";
import { t, uiLocale } from "../../i18n";
import { openSession, toast, toastError, useStore, refreshSchedules } from "../../store";
import { confirmDialog } from "../Confirm";
import { needsRemoval, triggerTime, type MissedItem } from "../missed";
import { useMissed } from "../useMissedCount";

export function PolicyPicker({ value, change }: { value?: MissPolicy; change: (p: MissPolicy) => void }) {
  return (
    <label className="small">
      {t("catch.policy")}{" "}
      <select className="fi sm" value={value || "skip"} onChange={(e) => change(e.target.value as MissPolicy)}>
        {(["skip", "ask", "latest"] as const).map((p) => <option key={p} value={p}>{t(`catch.${p}`)}</option>)}
      </select>
    </label>
  );
}

export function TriggerNote({ job }: { job: TriggerState }) {
  const m = job.miss;
  if (!m && !job.scheduleError) return null;
  return (
    <div className="small">
      {m && <span>{new Date(m.at).toLocaleString(uiLocale())} · {t(`catch.${m.state}`)}</span>}
      {job.scheduleError && <div className="errt">{t("catch.failed")} · {job.scheduleError}</div>}
    </div>
  );
}

export function CatchUp() {
  const agents = useStore((s) => s.agents);
  const { items, failed, refresh } = useMissed(true);
  const [busy, setBusy] = useState(false);
  const remove = async (x: MissedItem) => {
    if (busy || !needsRemoval(x) || !(await confirmDialog(t("catch.removeConfirm", { name: x.name })))) return;
    setBusy(true);
    try {
      await API.cancelFollowup(x.agents[0], x.id);
      toast(t("catch.removed"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
      refresh();
    }
  };
  const decide = async (x: MissedItem, run: boolean) => {
    const m = x.miss;
    if (busy || !m?.token) return;
    if (run && !(await confirmDialog(t("catch.confirm", { name: x.name, time: new Date(m.at).toLocaleString(uiLocale()) })))) return;
    setBusy(true);
    try {
      await API.decideMiss(x.kind, x.id, x.agents[0] ?? "", m.token, run);
      toast(t(run ? "catch.started" : "catch.skipped"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
      refresh();
    }
  };
  if (!items.length && !failed) return null;
  return (
    <section aria-live="polite" className="schedule-attention">
      {items.length > 0 && <div className="vsec">{t("catch.title", { n: items.length })}</div>}
      {failed && <p className="small errt">{t("catch.loadError")} <button type="button" className="linkbtn" onClick={refreshSchedules}>{t("catch.refresh")}</button></p>}
      {items.map((x) => (
        <div key={x.kind + x.id} className="box form" style={{ overflowWrap: "anywhere" }}>
          <b>{x.name}</b>
          <div className="small">{t("catch.owner")} · {x.agents.map((id) => agents[id]?.name ?? id).join(", ") || t("wf.approval")}</div>
          {!x.miss && triggerTime(x) && <div className="small">{t(x.due ? "catch.due" : "catch.last", { time: new Date(triggerTime(x)!).toLocaleString(uiLocale()) })}</div>}
          <TriggerNote job={x} />
          {!!x.instructions.length && <details><summary>{t("catch.review")}</summary>
            {x.instructions.map((line, i) => <p key={i} className="small" style={{ whiteSpace: "pre-wrap" }}>{line}</p>)}
          </details>}
          <div className="acts sm">
            {x.session && <button type="button" className="linkbtn" onClick={() => x.session && openSession(x.session)}>{t("catch.origin")}</button>}
            {needsRemoval(x) && <button type="button" className="btn ghost sm" disabled={busy} onClick={() => void remove(x)}>{t("catch.remove")}</button>}
            {x.miss?.token && <>
              <button type="button" className="btn ghost sm" disabled={busy} onClick={() => void decide(x, false)}>{t("catch.dismiss")}</button>
              <button type="button" className="btn sm" disabled={busy} onClick={() => void decide(x, true)}>{t("catch.run")}</button>
            </>}
          </div>
        </div>
      ))}
    </section>
  );
}
