import { useEffect, useMemo, useState } from "react";
import { Clock, Pencil, Play, Plus, Trash2 } from "lucide-react";
import { API, type DataSourceView, type GlossaryTerm, type ImGateway, type SchemaSnapshot, type VerifiedQuery } from "../../../api";
import { t } from "../../../i18n";
import { toast, toastError } from "../../../store";
import { confirmDialog } from "../../Confirm";
import { AlertFields, MetricFields } from "./MetricsTab";
import { getTableBlockState, usesDatabase, usesIndex } from "./util";

const splitList = (s: string) =>
  s
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);

/** Glossary and verified queries. Mounted per data source (keyed by id by
 *  the page), so a half-typed term never lands on another source. */
export function SemanticsTab({
  ds,
  schema,
  onSave,
  onRunVerified,
}: {
  ds: DataSourceView;
  schema: SchemaSnapshot | null;
  onSave: (patch: Partial<DataSourceView>) => Promise<unknown>;
  onRunVerified: (vq: VerifiedQuery) => void;
}) {
  return (
    <>
      <GlossarySection ds={ds} schema={schema} onSave={onSave} />
      <VerifiedSection ds={ds} onSave={onSave} onRunVerified={onRunVerified} />
    </>
  );
}

async function save(onSave: (patch: Partial<DataSourceView>) => Promise<unknown>, patch: Partial<DataSourceView>): Promise<boolean> {
  try {
    await onSave(patch);
    return true;
  } catch (e) {
    toastError(e);
    return false;
  }
}

function GlossarySection({
  ds,
  schema,
  onSave,
}: {
  ds: DataSourceView;
  schema: SchemaSnapshot | null;
  onSave: (patch: Partial<DataSourceView>) => Promise<unknown>;
}) {
  const [open, setOpen] = useState(false);
  const [editId, setEditId] = useState("");
  const [term, setTerm] = useState("");
  const [def, setDef] = useState("");
  const [tables, setTables] = useState("");

  const syncedTables = useMemo(
    () => (schema?.tables ?? []).filter((tb) => !getTableBlockState(tb.name, ds.allowTables, ds.denyTables).blocked).map((tb) => tb.name),
    [schema, ds.allowTables, ds.denyTables],
  );
  const picked = useMemo(() => splitList(tables), [tables]);

  const togglePicked = (tbl: string) => {
    const lc = tbl.toLowerCase();
    const exists = picked.some((x) => x.toLowerCase() === lc);
    setTables((exists ? picked.filter((x) => x.toLowerCase() !== lc) : [...picked, tbl]).join(", "));
  };

  const reset = () => {
    setEditId("");
    setTerm("");
    setDef("");
    setTables("");
    setOpen(false);
  };

  const startEdit = (g: GlossaryTerm) => {
    setEditId(g.id);
    setTerm(g.term);
    setDef(g.definition);
    setTables((g.tables ?? []).join(", "));
    setOpen(true);
  };

  const submit = async () => {
    if (!term.trim() || !def.trim()) return;
    const item: GlossaryTerm = { id: editId, term: term.trim(), definition: def.trim(), tables: picked };
    const next = editId ? (ds.glossary ?? []).map((x) => (x.id === editId ? item : x)) : [item, ...(ds.glossary ?? [])];
    if (await save(onSave, { glossary: next })) reset();
  };

  const remove = async (g: GlossaryTerm) => {
    if (!(await confirmDialog({ text: t("ds.glossaryDeleteConfirm", { term: g.term }), danger: true }))) return;
    if ((await save(onSave, { glossary: (ds.glossary ?? []).filter((x) => x.id !== g.id) })) && editId === g.id) reset();
  };

  return (
    <section className="ds-secbox">
      <div className="ds-secbox-h">
        <div>
          <b>{t("ds.glossaryTitle")}</b>
          <p>{t("ds.glossarySub")}</p>
        </div>
        <button type="button" className="btn sm" aria-expanded={open} onClick={() => (open ? reset() : setOpen(true))}>
          <Plus size={12} />
          {t("ds.glossaryAdd")}
        </button>
      </div>

      {open && (
        <div className="ds-inlineform">
          {editId && <span className="small muted">{t("ds.glossaryEdit")}</span>}
          <div className="ds-inlineform-row">
            <input className="fi" value={term} placeholder={t("ds.glossaryTermPh")} aria-label={t("ds.glossaryTermPh")} onChange={(e) => setTerm(e.target.value)} />
            <input className="fi mono" value={tables} placeholder={t("ds.glossaryTablesPh")} aria-label={t("ds.glossaryTablesPh")} onChange={(e) => setTables(e.target.value)} />
          </div>
          {syncedTables.length > 0 && (
            <div className="ds-tbl-chips">
              <span className="small muted">{t("ds.glossaryPickTables")}</span>
              {syncedTables.slice(0, 14).map((tb) => {
                const on = picked.some((x) => x.toLowerCase() === tb.toLowerCase());
                return (
                  <button key={tb} type="button" className={"ds-tbl-chip" + (on ? " on" : "")} aria-pressed={on} onClick={() => togglePicked(tb)}>
                    {tb}
                  </button>
                );
              })}
            </div>
          )}
          <textarea className="fi" rows={2} value={def} placeholder={t("ds.glossaryDefPh")} aria-label={t("ds.glossaryDefPh")} onChange={(e) => setDef(e.target.value)} />
          <div className="ds-form-acts">
            <button type="button" className="btn sm ghost" onClick={reset}>
              {t("common.cancel")}
            </button>
            <button type="button" className="btn sm pri" disabled={!term.trim() || !def.trim()} onClick={() => void submit()}>
              {t("common.save")}
            </button>
          </div>
        </div>
      )}

      {(ds.glossary?.length ?? 0) === 0 ? (
        <p className="small muted ds-note">{t("ds.glossaryEmpty")}</p>
      ) : (
        <div className="ds-gloss-list">
          {ds.glossary!.map((g) => (
            <div key={g.id} className="ds-gloss-card">
              <div className="ds-card-h">
                <b>{g.term}</b>
                <div className="ds-card-acts">
                  <button type="button" className="ix" title={t("ds.glossaryEdit")} aria-label={t("ds.glossaryEdit") + " · " + g.term} onClick={() => startEdit(g)}>
                    <Pencil size={13} />
                  </button>
                  <button type="button" className="ix" title={t("ds.glossaryDelete")} aria-label={t("ds.glossaryDelete") + " · " + g.term} onClick={() => void remove(g)}>
                    <Trash2 size={13} />
                  </button>
                </div>
              </div>
              <div className="small">{g.definition}</div>
              {(g.tables?.length ?? 0) > 0 && (
                <div className="ds-samples">
                  {g.tables!.map((tb) => (
                    <span key={tb} className="ds-sample">
                      {tb}
                    </span>
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

function VerifiedSection({
  ds,
  onSave,
  onRunVerified,
}: {
  ds: DataSourceView;
  onSave: (patch: Partial<DataSourceView>) => Promise<unknown>;
  onRunVerified: (vq: VerifiedQuery) => void;
}) {
  const [open, setOpen] = useState(false);
  const [editId, setEditId] = useState("");
  const [question, setQuestion] = useState("");
  const [query, setQuery] = useState("");
  const [index, setIndex] = useState("");
  const [database, setDatabase] = useState("");
  const [project, setProject] = useState("");
  const [note, setNote] = useState("");
  const [alert, setAlert] = useState<VerifiedQuery["alert"]>();
  const [metric, setMetric] = useState<VerifiedQuery["metric"]>();
  const [plan, setPlan] = useState<VerifiedQuery["briefSchedule"]>();
  const [brief, setBrief] = useState<VerifiedQuery["brief"]>();
  const [gateways, setGateways] = useState<ImGateway[]>([]);
  const showBrief = open && !!brief;
  const canBind = ["mysql", "postgres", "sqlite"].includes(ds.driver) && !ds.blockExternalExport;
  const validBrief = !brief || ((!plan || !!plan.at) && !!brief.gateway && /^oc_[A-Za-z0-9_-]+$/.test(brief.chat) && /^[\p{L}\p{N}_-]{1,40}$/u.test(brief.metric));
  useEffect(() => {
    if (!showBrief) return;
    let active = true;
    API.imConfig().then(({ gateways }) => {
      if (active) setGateways((gateways ?? []).filter((g) => g.platform === "feishu"));
    }, (err) => { if (active) toastError(err); });
    return () => { active = false; };
  }, [showBrief]);
  const gateway = gateways.find((g) => g.id === brief?.gateway);

  const reset = () => {
    setEditId("");
    setQuestion("");
    setQuery("");
    setIndex("");
    setDatabase("");
    setProject("");
    setNote("");
    setAlert(undefined);
    setMetric(undefined);
    setPlan(undefined);
    setBrief(undefined);
    setOpen(false);
  };

  const startEdit = (vq: VerifiedQuery) => {
    setEditId(vq.id);
    setQuestion(vq.question);
    setQuery(vq.query);
    setIndex(vq.index ?? "");
    setDatabase(vq.database ?? "");
    setProject(vq.project ?? "");
    setNote(vq.note ?? "");
    setAlert(vq.alert);
    setMetric(vq.metric);
    setPlan(vq.briefSchedule);
    setBrief(vq.brief);
    setOpen(true);
  };

  const submit = async () => {
    if (!question.trim() || !query.trim() || !validBrief) return;
    const item: VerifiedQuery = {
      id: editId,
      question: question.trim(),
      query: query.trim(),
      database: usesDatabase(ds.driver) ? database.trim() || undefined : undefined,
      project: ds.driver === "aliyun_sls" ? project.trim() || undefined : undefined,
      index: index.trim() || undefined,
      note: note.trim() || undefined,
      alert: metric && alert ? { ...alert, minSamples: metric.kind === "rate" ? alert.minSamples : undefined, briefOnBreach: !!(brief && plan && alert.briefOnBreach) } : undefined,
      metric: metric && { ...metric, aliases: splitList(metric.aliases?.join(",") ?? "") },
      brief,
      briefSchedule: brief ? plan : undefined,
    };
    const next = editId ? (ds.verified ?? []).map((x) => (x.id === editId ? item : x)) : [item, ...(ds.verified ?? [])];
    if (await save(onSave, { verified: next })) reset();
  };

  const remove = async (vq: VerifiedQuery) => {
    if (!(await confirmDialog({ text: t("ds.verifiedDeleteConfirm", { q: vq.question }), danger: true }))) return;
    if ((await save(onSave, { verified: (ds.verified ?? []).filter((x) => x.id !== vq.id) })) && editId === vq.id) reset();
  };

  const indexPh = ds.driver === "aliyun_sls" ? t("ds.playLogstorePh") : t("ds.playIndexPh");

  return (
    <section className="ds-secbox">
      <div className="ds-secbox-h">
        <div>
          <b>{t("ds.verifiedTitle")}</b>
          <p>{t("ds.verifiedSub")}</p>
        </div>
        <button type="button" className="btn sm" aria-expanded={open} onClick={() => (open ? reset() : setOpen(true))}>
          <Plus size={12} />
          {t("ds.verifiedAdd")}
        </button>
      </div>

      {open && (
        <div className="ds-inlineform">
          {editId && <span className="small muted">{t("ds.verifiedEdit")}</span>}
          <input className="fi" value={question} placeholder={t("ds.verifiedQPh")} aria-label={t("ds.verifiedQPh")} onChange={(e) => setQuestion(e.target.value)} />
          {usesDatabase(ds.driver) && <input className="fi" value={database} placeholder={t("ds.target.editDatabase")} aria-label={t("ds.form.database")} onChange={(e) => setDatabase(e.target.value)} />}
          {ds.driver === "aliyun_sls" && <input className="fi" value={project} placeholder={t("ds.sls.editProject")} aria-label="Project" onChange={(e) => setProject(e.target.value)} />}
          {usesIndex(ds.driver) && <input className="fi mono" value={index} placeholder={indexPh} aria-label={indexPh} onChange={(e) => setIndex(e.target.value)} />}
          <textarea className="fi mono" rows={3} value={query} placeholder={t("ds.verifiedSqlPh")} aria-label={t("ds.verifiedSqlPh")} onChange={(e) => setQuery(e.target.value)} />
          <input className="fi" value={note} placeholder={t("ds.verifiedNotePh")} aria-label={t("ds.verifiedNotePh")} onChange={(e) => setNote(e.target.value)} />
          {(["mysql", "postgres", "sqlite"].includes(ds.driver) || metric) && (
            <MetricFields metric={metric} change={(m) => {
              if (!m) setAlert(undefined);
              setMetric(m);
              if (m && brief) setBrief({ ...brief, metric: m.name });
            }} />
          )}
          {metric && <AlertFields ds={ds} metric={metric} alert={alert} change={setAlert} />}
          {(canBind || brief) && (
            <label className="small">
              <input type="checkbox" checked={!!brief} onChange={(e) => { setPlan(undefined); setBrief(e.target.checked ? { metric: metric?.name ?? "", chat: "", gateway: "" } : undefined); }} />
              {" "}{t(metric ? "ds.metric.bind" : "ds.briefToggle")}
            </label>
          )}
          {brief && (
            <>
              {!metric && <div className="small muted">{t("ds.briefHelp")}</div>}
              <input className="fi" aria-label={t("ds.briefMetric")} placeholder={t("ds.briefMetric")} readOnly={!!metric} value={brief.metric} onChange={(e) => setBrief({ ...brief, metric: e.target.value.trim() })} />
              <div className="ds-inlineform-row">
                <select className="fi" aria-label={t("ds.briefGateway")} value={brief.gateway} onChange={(e) => setBrief({ ...brief, gateway: e.target.value, chat: "" })}>
                  <option value="">{t("ds.briefGateway")}</option>
                  {brief.gateway && !gateway && <option value={brief.gateway}>{brief.gateway}</option>}
                  {gateways.map((g) => <option key={g.id} value={g.id}>{g.id}</option>)}
                </select>
                <input className="fi mono" value={brief.chat} placeholder={t("ds.briefChat")} aria-label={t("ds.briefChat")} onChange={(e) => setBrief({ ...brief, chat: e.target.value.trim() })} />
              </div>
              {gateway?.channel.startsWith("oc_") && gateway.channel !== brief.chat && (
                <button type="button" className="btn sm ghost" onClick={() => setBrief({ ...brief, chat: gateway.channel })}>
                  {t("ds.briefUseChannel", { chat: gateway.channel })}
                </button>
              )}
              <label className="small">
                <input type="checkbox" checked={!!plan} onChange={(e) => setPlan(e.target.checked ? { at: "09:00" } : undefined)} />
                {" "}{t("ds.plan")}
              </label>
              {plan && <>
                <div className="row">
                  <input className="fi" type="time" required aria-label={t("ds.plan")} value={plan.at} onChange={(e) => setPlan({ ...plan, at: e.target.value })} />
                  <select className="fi" aria-label={t("ds.frequency")} value={plan.weekdays ? "weekdays" : "daily"} onChange={(e) => setPlan({ ...plan, weekdays: e.target.value === "weekdays" })}>
                    <option value="daily">{t("ds.dailyBrief")}</option>
                    <option value="weekdays">{t("ds.weekdayBrief")}</option>
                  </select>
                </div>
                {alert && <label className="small">
                  <input type="checkbox" checked={!!alert.briefOnBreach} onChange={(e) => setAlert({ ...alert, briefOnBreach: e.target.checked })} />
                  {" "}{t("ds.metric.gate")}
                </label>}
                <div className="small muted">{t("ds.planHelp")}</div>
              </>}
              {(!canBind || !gateway?.enabled || !gateway.relayReplies || !gateway.defaultAgent) && <div className="small muted">{t("ds.briefSetup")}</div>}
              {!!brief.metric && validBrief && <div className="small">{t(metric ? "ds.metric.command" : "ds.briefCommand", { metric: brief.metric })}</div>}
            </>
          )}
          <div className="ds-form-acts">
            <button type="button" className="btn sm ghost" onClick={reset}>
              {t("common.cancel")}
            </button>
            <button type="button" className="btn sm pri" disabled={!!alert && (!alert.agent || !alert.at || !Number.isFinite(alert.threshold)) || !question.trim() || !query.trim() || !validBrief} onClick={() => void submit()}>
              {t("common.save")}
            </button>
          </div>
        </div>
      )}

      {(ds.verified?.length ?? 0) === 0 ? (
        <p className="small muted ds-note">{t("ds.verifiedEmpty")}</p>
      ) : (
        <div className="ds-vq-list">
          {ds.verified!.map((vq) => (
            <div key={vq.id} className="ds-vq-card">
              <div className="ds-card-h">
                <b>{vq.question}</b>
                <div className="ds-card-acts">
                  <button type="button" className="btn sm ghost" onClick={() => onRunVerified(vq)}>
                    <Play size={11} />
                    {t("ds.runInPlay")}
                  </button>
                  <button
                    type="button"
                    className="btn sm ghost"
                    title={t("ds.lark.scheduleBtn")}
                    onClick={() => {
                      void navigator.clipboard?.writeText(t("ds.lark.schedulePrompt", { ds: ds.name, q: vq.question }));
                      toast(t("ds.lark.scheduleCopied"));
                    }}
                  >
                    <Clock size={11} />
                    {t("ds.lark.scheduleBtn")}
                  </button>
                  <button type="button" className="ix" title={t("ds.verifiedEdit")} aria-label={t("ds.verifiedEdit") + " · " + vq.question} onClick={() => startEdit(vq)}>
                    <Pencil size={13} />
                  </button>
                  <button type="button" className="ix" title={t("ds.verifiedDelete")} aria-label={t("ds.verifiedDelete") + " · " + vq.question} onClick={() => void remove(vq)}>
                    <Trash2 size={13} />
                  </button>
                </div>
              </div>
              {vq.metric && <div className="small">{vq.metric.name} · {vq.metric.owner} · {vq.metric.definition}</div>}
              {vq.briefSchedule && <div className="small">{t("ds.plan")} · {t(vq.briefSchedule.weekdays ? "ds.weekdayBrief" : "ds.dailyBrief")} {vq.briefSchedule.at}</div>}
              {vq.brief && <div className="small">{t(vq.metric ? "ds.metric.command" : "ds.briefCommand", { metric: vq.brief.metric })} · {vq.brief.gateway} · {vq.brief.chat}</div>}
              {vq.note && <div className="small muted">{vq.note}</div>}
              <pre className="ds-vq-code">{vq.index || vq.project || vq.database ? `[${[vq.database, vq.project, vq.index].filter(Boolean).join(" / ")}]\n${vq.query}` : vq.query}</pre>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
