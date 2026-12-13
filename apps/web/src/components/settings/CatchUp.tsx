import { useState } from "react";
import { API } from "../../api";
import type { MissPolicy, TriggerState } from "../../api/types";
import { t } from "../../i18n";
import { openSession, toast, toastError, useStore } from "../../store";
import { confirmDialog } from "../Confirm";
import type { MissedItem } from "../missed";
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
      {m && <span>{new Date(m.at).toLocaleString()} · {t(`catch.${m.state}`)}</span>}
      {job.scheduleError && <div className="errt">{t("catch.failed")} · {job.scheduleError}</div>}
    </div>
  );
}

export function CatchUp() {
  const agents = useStore((s) => s.agents);
  const { items, failed, refresh } = useMissed(true);
  const [busy, setBusy] = useState(false);
  const decide = async (x: MissedItem, run: boolean) => {
    const m = x.miss;
    if (busy || !m?.token) return;
    if (run && !(await confirmDialog(t("catch.confirm", { name: x.name, time: new Date(m.at).toLocaleString() })))) return;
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
    <section aria-live="polite">
      <div className="vsec">{t("catch.title", { n: items.length })}</div>
      {failed && <p className="small errt">{t("catch.loadError")} <button type="button" className="linkbtn" onClick={refresh}>{t("catch.refresh")}</button></p>}
      {items.map((x) => (
        <div key={x.kind + x.id} className="box form" style={{ overflowWrap: "anywhere" }}>
          <b>{x.name}</b>
          <div className="small">{t("catch.owner")} · {x.agents.map((id) => agents[id]?.name ?? id).join(", ") || t("wf.approval")}</div>
          <TriggerNote job={x} />
          {!!x.instructions.length && <details><summary>{t("catch.review")}</summary>
            {x.instructions.map((line, i) => <p key={i} className="small" style={{ whiteSpace: "pre-wrap" }}>{line}</p>)}
          </details>}
          <div className="acts sm">
            {x.session && <button type="button" className="linkbtn" onClick={() => x.session && openSession(x.session)}>{t("catch.origin")}</button>}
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
