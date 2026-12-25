import "../../styles/29a-ds-results.css";
import "../../styles/29-datasources.css";
import "../../styles/datasource-hub.css";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Database } from "lucide-react";
import { DataSourcesAPI, type DataSourceDriver, type DataSourceView, type SchemaSnapshot } from "../../api";
import { t } from "../../i18n";
import { toast, toastError, useStore } from "../../store";
import { leaveEditor } from "../../lib/editorGuard";
import { errMsg } from "../../lib/errors";
import { confirmDialog } from "../Confirm";
import { EmptyState } from "../EmptyState";
import { ConnectionModal } from "./datasources/ConnectionModal";
import { MetricsTab } from "./datasources/MetricsTab";
import { Playground } from "./datasources/Playground";
import { Management, Overview, Restrictions } from "./datasources/Overview";
import { AccessDialog } from "./datasources/AgentAccess";
import { updateSource } from "./datasources/updateSource";
import { SchemaTab } from "./datasources/SchemaTab";
import { SecurityTab } from "./datasources/SecurityTab";
import { SemanticsTab } from "./datasources/SemanticsTab";
import { PANEL_ID, StudioHeader, StudioTabs, tabId } from "./datasources/StudioHeader";
import { clearPlaygroundResult, getDraft, patchDraft, resetPlayground, runPlayground, switchQueryTarget } from "./datasources/usePlayground";
import { getTableBlockState, inspectQueryFor, sampleQueryFor, sqlTablePick, usesDatabase, usesIndex, type StudioTab } from "./datasources/util";

type ModalState = { initial: DataSourceView | null; preset?: DataSourceDriver };

/** a set of ids kept in state: which sources are being tested / synced */
function useIdSet(): [Set<string>, (id: string, on: boolean) => void] {
  const [ids, setIds] = useState<Set<string>>(() => new Set());
  const mark = useCallback((id: string, on: boolean) => {
    setIds((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  }, []);
  return [ids, mark];
}

export function DataSourcesPage() {
  const liveAgents = useStore((s) => s.agents);
  const agents = useMemo(() => Object.values(liveAgents), [liveAgents]);
  const [list, setList] = useState<DataSourceView[]>([]);
  const [loading, setLoading] = useState(true);
  const [listError, setListError] = useState("");
  const [detailError, setDetailError] = useState<{ id: string; error: string } | null>(null);
  const [selectedId, setSelectedId] = useState("");
  const [panel, setPanel] = useState<{ kind: "details" | "access"; id: string } | null>(null);
  const subject = panel && list.find((ds) => ds.id === panel.id);
  /** the schema with the source it belongs to: never shown for another one */
  const [schemaFor, setSchemaFor] = useState<{ id: string; snap: SchemaSnapshot | null } | null>(null);
  const [tab, setTab] = useState<StudioTab>("schema");
  const [modal, setModal] = useState<ModalState | null>(null);
  const [testingIds, markTesting] = useIdSet();
  const [syncingIds, markSyncing] = useIdSet();

  const selectedRef = useRef(selectedId);
  const detailSeq = useRef(0);

  const selected = useMemo(() => list.find((x) => x.id === selectedId) ?? null, [list, selectedId]);
  const schema = schemaFor && schemaFor.id === selectedId ? schemaFor.snap : null;

  const replaceInList = useCallback((ds: DataSourceView) => setList((prev) => prev.map((x) => (x.id === ds.id ? ds : x))), []);

  const loadList = useCallback(async () => {
    setLoading(true);
    setListError("");
    try {
      const r = await DataSourcesAPI.list();
      const items = r.datasources ?? [];
      setList(items);
      setSelectedId((prev) => items.some((item) => item.id === prev) ? prev : "");
    } catch (e) {
      setListError(errMsg(e));
    } finally {
      setLoading(false);
    }
  }, []);

  /** Loads one source's detail. Only the latest request may set the schema,
   *  and only while that source is still the selected one. */
  const loadDetail = useCallback(
    async (id: string) => {
      if (selectedRef.current !== id) return;
      setDetailError(null);
      const seq = ++detailSeq.current;
      const current = () => seq === detailSeq.current && selectedRef.current === id;
      try {
        const r = await DataSourcesAPI.get(id);
        if (!current()) return;
        replaceInList(r.datasource);
        setSchemaFor({ id, snap: r.schema ?? null });
      } catch (e) {
        if (current()) setDetailError({ id, error: errMsg(e) });
      }
    },
    [replaceInList],
  );

  useEffect(() => {
    void loadList();
  }, [loadList]);

  useEffect(() => {
    selectedRef.current = selectedId;
    if (selectedId) void loadDetail(selectedId);
  }, [selectedId, loadDetail]);

  const patchSource = useCallback(
    async (ds: DataSourceView, patch: Partial<DataSourceView>) => {
      const r = await updateSource(ds, patch);
      if (selectedRef.current === ds.id) {
        detailSeq.current++;
        if (schemaFor?.id !== ds.id) void loadDetail(ds.id);
      }
      if (["allowTables", "denyTables", "agents", "excludedAgents", "disableAgentAccess", "enabled", "allowAgentTargetSwitch", "maxRows", "blockExternalExport"].some((key) => key in patch)) {
        clearPlaygroundResult(ds.id);
      }
      replaceInList(r.datasource);
      return r.datasource;
    },
    [replaceInList, schemaFor, loadDetail],
  );

  const handleTest = async (ds: DataSourceView) => {
    markTesting(ds.id, true);
    try {
      const r = await DataSourcesAPI.test(ds);
      toast(r.ok ? t("ds.testOk", { ms: r.latencyMs, ver: r.version || ds.driver }) : t("ds.testFail", { err: r.error || t("ds.unknownErr") }));
      if (ds.id === selectedRef.current) await loadDetail(ds.id);
      else replaceInList((await DataSourcesAPI.get(ds.id)).datasource);
    } catch (e) {
      toastError(e);
    } finally {
      markTesting(ds.id, false);
    }
  };

  const handleSync = async (ds: DataSourceView) => {
    markSyncing(ds.id, true);
    try {
      const r = await DataSourcesAPI.sync(ds.id);
      replaceInList(r.datasource);
      if (selectedRef.current === ds.id) {
        detailSeq.current++; // an older detail load in flight must not undo this
        setDetailError(null);
        setSchemaFor({ id: ds.id, snap: r.schema });
      }
      toast(t("ds.syncedOk", { n: r.schema?.tables?.length ?? 0 }));
    } catch (e) {
      toastError(e);
    } finally {
      markSyncing(ds.id, false);
    }
  };

  const handleToggleEnabled = async (ds: DataSourceView) => {
    try {
      await patchSource(ds, { enabled: !ds.enabled });
      if (ds.enabled && selectedRef.current === ds.id && tab === "playground") setTab("security");
    } catch (e) {
      toastError(e);
    }
  };

  const handleDelete = async (ds: DataSourceView) => {
    if (!(await confirmDialog({ text: t("ds.deleteConfirm", { name: ds.name }), danger: true }))) return;
    try {
      await DataSourcesAPI.remove(ds.id);
      resetPlayground(ds);
      setPanel(null);
      if (selectedRef.current === ds.id) setSelectedId("");
      setList((prev) => prev.filter((v) => v.id !== ds.id));
    } catch (e) {
      toastError(e);
    }
  };

  const pickTarget = useCallback((name: string) => {
    if (!selected) return;
    if (usesDatabase(selected.driver) && (getDraft(selected.id).database ?? selected.database) !== selected.database) {
      switchQueryTarget(selected, { database: selected.database });
    }
    const draft = getDraft(selected.id);
    if (selected.driver === "aliyun_sls" && draft.project !== undefined && draft.project !== selected.database) {
      switchQueryTarget(selected, { project: selected.database ?? "", index: name });
    } else if (usesIndex(selected.driver)) {
      if (draft.index !== name) switchQueryTarget(selected, { index: name });
    } else if (draft.table !== name && !getTableBlockState(name, selected.allowTables, selected.denyTables).blocked) {
      clearPlaygroundResult(selected.id);
      patchDraft(selected.id, sqlTablePick(selected, draft, name, schema));
    }
  }, [selected, schema]);

  const jumpToPlayground = (ds: DataSourceView, q: { query: string; project?: string; database?: string; index: string }) => {
    if (!ds.enabled) return;
    setTab("playground");
    if (ds.driver === "aliyun_sls") {
      const project = q.project || ds.database || "";
      const index = q.index || (project === ds.database ? ds.defaultLogstore : "") || "";
      switchQueryTarget(ds, { project, index });
    } else if (usesDatabase(ds.driver)) {
      switchQueryTarget(ds, { database: q.database || ds.database });
    } else if (ds.driver === "elasticsearch") {
      switchQueryTarget(ds, { index: q.index });
    }
    patchDraft(ds.id, { query: q.query });
    void runPlayground(ds);
  };

  const activeDraft = getDraft(selectedId);
  const outsideSchema = selected && (activeDraft.project ?? activeDraft.database ?? selected.database) !== selected.database;

  useEffect(() => {
    if (tab !== "playground" || !selected || schemaFor?.id !== selected.id) return;
    const draft = getDraft(selected.id);
    if (draft.query.trim() || draft.lastRun) return;
    if (draft.table && !getTableBlockState(draft.table, selected.allowTables, selected.denyTables).blocked) {
      patchDraft(selected.id, { query: inspectQueryFor(selected, draft.table).query });
      return;
    }
    const sample = sampleQueryFor(selected, outsideSchema ? null : schema);
    const keepTarget = draft.index || (selected.driver === "aliyun_sls" && draft.project !== undefined);
    patchDraft(selected.id, keepTarget ? { query: sample.query } : sample);
  }, [selected, tab, schemaFor, schema, outsideSchema]);

  const studio = (ds: DataSourceView, next: StudioTab) => {
    setPanel(null);
    if (ds.id !== selectedId) setSchemaFor(null);
    setSelectedId(ds.id);
    setTab(!ds.enabled && next === "playground" ? "security" : next);
  };
  const manage = (ds: DataSourceView) => setPanel({ kind: "details", id: ds.id });
  const access = (ds: DataSourceView) => setPanel({ kind: "access", id: ds.id });
  const onTab = (next: StudioTab) => {
    if (next !== tab) leaveEditor(() => setTab(next));
  };

  return (
    <>
      <div className="ds-page">
        {listError && list.length > 0 && <div className="ds-load-error" role="alert">
          {listError}<button className="btn sm" onClick={() => void loadList()}>{t("common.retry")}</button>
        </div>}
        {!list.length && (loading || listError) ? (
          <div className="ds-empty" role="status">
            <EmptyState icon={<Database size={22} />} title={loading ? t("common.loading") : t("ds.loadFailed")}
              desc={listError} action={listError && <button className="btn sm" onClick={() => void loadList()}>{t("common.retry")}</button>} />
          </div>
        ) : (
          <div className="dx-overview" hidden={!!selected}>
            <Overview list={list} agents={agents} onStudio={studio} onManage={manage} onAccess={access}
              onAdd={(preset) => setModal({ initial: null, preset })} />
          </div>
        )}
        {selected && (
          <section className={"ds-main" + (tab === "playground" ? " is-playground" : "")}>
            <StudioHeader ds={selected} list={list}
              onBack={() => leaveEditor(() => setSelectedId(""))}
              onSwitch={(next) => leaveEditor(() => studio(next, tab))}
              onManage={() => manage(selected)} onAccess={() => access(selected)} />
            <StudioTabs ds={selected} schema={schema} tab={tab} onTab={onTab} />
            {detailError?.id === selected.id && <div className="ds-load-error" role="alert">
              <span>{t("ds.detailFailed")} · {detailError.error}</span>
              <button className="btn sm" onClick={() => void loadDetail(selected.id)}>{t("common.retry")}</button>
            </div>}
            <div id={PANEL_ID} role="tabpanel" aria-labelledby={tabId(tab)}
              className={"ds-body" + (tab === "schema" && (schema?.tables?.length ?? 0) > 0 ? " schema-mode" : "")}>
              {schemaFor?.id !== selected.id && !detailError ? <span className="small muted">{t("common.loading")}</span> : <>
                  {tab === "schema" && detailError?.id !== selected.id && (
                    <SchemaTab
                      key={selected.id}
                      ds={selected}
                      schema={schema}
                      syncing={syncingIds.has(selected.id)}
                      onSync={() => void handleSync(selected)}
                      onPatch={(patch) => patchSource(selected, patch)}
                      onOpenSecurity={() => onTab("security")}
                      initialTarget={outsideSchema ? "" : activeDraft.table ?? activeDraft.index}
                      onTarget={pickTarget}
                      onInspectTable={(name) => jumpToPlayground(selected, inspectQueryFor(selected, name))}
                    />
                  )}
                  {tab === "metrics" && <MetricsTab key={selected.id + selected.updatedAt} ds={selected} agents={agents} manage={() => setTab("semantics")} />}
                  {tab === "semantics" && (
                    <SemanticsTab
                      key={selected.id}
                      ds={selected}
                      schema={schema}
                      onSave={(patch) => patchSource(selected, patch)}
                      onRunVerified={(vq) => jumpToPlayground(selected, { query: vq.query, database: vq.database, project: vq.project, index: vq.index ?? "" })}
                    />
                  )}
                  {tab === "playground" && selected.enabled && (
                    <Playground key={selected.id} ds={selected} schema={schema} onGoTab={onTab} onReloadDetail={() => void loadDetail(selected.id)} />
                  )}
                  {tab === "security" && <SecurityTab key={selected.id} ds={selected} onAccess={() => access(selected)} onSave={(patch) => patchSource(selected, patch)} />}
              </>}
            </div>
          </section>
        )}
      </div>

      {subject && panel?.kind === "access" && <AccessDialog key={subject.id} ds={subject} agents={agents}
        limits={<Restrictions ds={subject} />} onClose={() => setPanel(null)}
        onSave={(patch) => patchSource(subject, patch)} />}
      {subject && panel?.kind === "details" && <Management ds={subject} onClose={() => setPanel(null)}
        testing={testingIds.has(subject.id)} syncing={syncingIds.has(subject.id)}
        onAccess={access} onStudio={(ds, next) => leaveEditor(() => studio(ds, next))}
        onToggle={() => void handleToggleEnabled(subject)}
        onEdit={() => { setPanel(null); setModal({ initial: subject }); }}
        onTest={() => void handleTest(subject)} onSync={() => void handleSync(subject)}
        onDelete={() => void handleDelete(subject)} />}

      {modal && (
        <ConnectionModal
          initial={modal.initial}
          presetDriver={modal.preset}
          onClose={() => setModal(null)}
          onSaved={async (saved) => {
            const prev = modal.initial;
            const scopeChanged = prev && (prev.driver !== saved.driver || prev.database !== saved.database
              || prev.url !== saved.url || prev.csvPath !== saved.csvPath
              || prev.host !== saved.host || prev.port !== saved.port || prev.username !== saved.username
              || (saved.driver === "postgres" && prev.schema !== saved.schema));
            if (scopeChanged) {
              if (prev.id === selectedRef.current) { detailSeq.current++; setSchemaFor(null); }
              resetPlayground(saved);
            } else if (saved.driver === "aliyun_sls" && prev?.defaultLogstore !== saved.defaultLogstore) {
              switchQueryTarget(saved, { project: saved.database ?? "", index: saved.defaultLogstore ?? "" });
            }
            if (prev) clearPlaygroundResult(prev.id);
            setModal(null);
            if (prev) replaceInList(saved);
            else setList((old) => [...old, saved]);
            await loadDetail(saved.id);
            if (!prev || scopeChanged) void handleSync(saved);
          }}
        />
      )}
    </>
  );
}
