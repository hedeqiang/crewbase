import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { BookmarkPlus, Check, Code2, Copy, Download, Ellipsis, Send, X } from "lucide-react";
import { DataSourcesAPI, type DataSourceQueryResult } from "../../api";
import { t } from "../../i18n";
import { useCopy } from "../../clipboard";
import { tableTSV } from "../../lib/tableCopy";
import type { jsonSelection } from "../../lib/resultJSON";
import { hasResultFilters, resultCSV } from "../../lib/resultRows";
import { toast, toastError } from "../../store";
import { Dialog, DialogTitle } from "../Dialog";
import { LarkSendModal } from "../LarkSendModal";
import { Popover, useMenu } from "../Popover";
import { ResultTextDialog } from "./ResultTextDialog";
import type { ResultState } from "./useResultState";

function formatFileTimestamp(): string {
  const d = new Date();
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}`;
}

function downloadCSV(res: DataSourceQueryResult, rows: unknown[][]) {
  const blob = new Blob(["\ufeff" + resultCSV(res.columns, rows)], { type: "text/csv;charset=utf-8;" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  const base = (res.datasourceName || "query").replace(/[\\/:*?"<>|]+/g, "_");
  a.download = `${base}-${formatFileTimestamp()}.csv`;
  a.click();
  URL.revokeObjectURL(url);
}

interface ActionProps {
  res: DataSourceQueryResult;
  rows: unknown[][];
  json?: ReturnType<typeof jsonSelection>;
  state: ResultState;
  defaultQuestion?: string;
  onSavedVerified?: () => void;
}

function BookmarkDialog({ res, defaultQuestion, onSavedVerified, close }: Pick<ActionProps, "res" | "defaultQuestion" | "onSavedVerified"> & { close: () => void }) {
  const [question, setQuestion] = useState(defaultQuestion?.trim().slice(0, 120) ?? "");
  const [saving, setSaving] = useState(false);
  async function save() {
    if (!question.trim() || saving) return;
    setSaving(true);
    try {
      await DataSourcesAPI.addVerified(res.datasourceId, { question: question.trim(), query: res.query, database: res.database, project: res.project, index: res.index });
      toast(t("ds.savedVerified"));
      close();
      onSavedVerified?.();
    } catch (error) {
      toastError(error);
    } finally {
      setSaving(false);
    }
  }
  return (
    <Dialog portal scrimClassName="ds-dialog-scrim" onClose={close} className="ds-modal">
      <div className="ds-mhead">
        <DialogTitle as="b">{t("ds.res.saveShort")}</DialogTitle>
        <button className="ib" type="button" onClick={close} aria-label={t("common.close")}><X size={16} /></button>
      </div>
      <form onSubmit={(e) => { e.preventDefault(); void save(); }}>
        <div className="ds-mbody">
          <input className="fi" aria-label={t("ds.verifiedQPh")} placeholder={t("ds.verifiedQPh")} value={question} onChange={(e) => setQuestion(e.target.value)} />
        </div>
        <div className="ds-mfoot">
          <button type="button" className="btn sm ghost" onClick={close}>{t("common.cancel")}</button>
          <button type="submit" className="btn sm pri" disabled={saving || !question.trim()}>{t("common.save")}</button>
        </div>
      </form>
    </Dialog>
  );
}

function CopyResult({ res, rows, state, json }: ActionProps) {
  const { copied, copy } = useCopy();
  const plan = state.options.view === "explain" && res.explain;
  const label = copied ? t("msg.copied") : plan ? t("ds.res.copyExplain")
    : t(json ? "ds.res.copyJSON" : "msg.copyRows", { n: rows.length });
  function onCopy() {
    const text = plan || json?.text() || tableTSV(res.columns.map((c) => c.name), rows);
    void copy(text).then((ok) => ok || toast(t("msg.copyFailed")));
  }
  return (
    <button type="button" className="btn sm ghost" disabled={!plan && !rows.length} title={label} aria-label={label} onClick={onCopy}>
      {copied ? <Check size={15} /> : <Copy size={15} />}
    </button>
  );
}

export function ResultActions({ res, rows, state, json, defaultQuestion, onSavedVerified }: ActionProps) {
  const [dialog, setDialog] = useState<"query" | "lark" | "bookmark" | null>(null);
  const menu = useMenu();
  const actions = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!menu.open) return;
    const frame = requestAnimationFrame(() => actions.current?.querySelector("button")?.focus({ preventScroll: true }));
    return () => cancelAnimationFrame(frame);
  }, [menu.open]);
  const { view } = state.options;
  const filtered = hasResultFilters(state.options);
  const exportLabel = filtered ? t("ds.res.exportMatches", { n: rows.length })
    : res.rows.length < res.rowCount ? t("ds.res.exportPreview", { n: rows.length })
    : t("ds.res.exportRows", { n: rows.length });
  const close = () => setDialog(null);
  function choose(action: typeof dialog) {
    menu.close();
    menu.anchor?.focus({ preventScroll: true });
    setDialog(action);
  }

  function onMenuKey(e: KeyboardEvent<HTMLDivElement>) {
    if (e.key === "Escape" || e.key === "Tab") {
      e.stopPropagation();
      if (e.key === "Escape") e.preventDefault();
      choose(null);
      return;
    }
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
    e.preventDefault();
    const items = Array.from(e.currentTarget.querySelectorAll("button"));
    const index = items.findIndex((item) => item === document.activeElement);
    const next = e.key === "Home" ? 0 : e.key === "End" ? items.length - 1 : index + (e.key === "ArrowDown" ? 1 : -1);
    items[(next + items.length) % items.length]?.focus();
  }

  return (
    <div className="ds-res-acts">
      <button type="button" className="btn sm ghost" title={t("ds.res.showQuery")} aria-label={t("ds.res.showQuery")} onClick={() => setDialog("query")}>
        <Code2 size={15} /><span>{t("ds.res.statement")}</span><span className="ds-compact">{t("ds.res.shortStatement")}</span>
      </button>
      {(res.rows.length > 0 || view === "explain") && (
        <CopyResult key={view} res={res} rows={rows} state={state} json={json} />
      )}
      {res.rows.length > 0 && (
        <button type="button" className="btn sm ghost" disabled={!rows.length} title={exportLabel} aria-label={exportLabel} onClick={() => downloadCSV(res, rows)}>
          <Download size={15} /><span>{t("ds.res.exportShort")}</span><span className="ds-compact">CSV</span>
        </button>
      )}
      {res.datasourceId && (
        <button ref={menu.ref} className="btn sm ghost" type="button" aria-label={t("ds.res.more")} title={t("ds.res.more")} aria-expanded={menu.open} aria-haspopup="menu" onClick={menu.toggle}>
          <Ellipsis size={16} />
        </button>
      )}
      <Popover open={menu.open} anchor={menu.anchor} onClose={menu.close} align="end" width={252}>
        <div ref={actions} onKeyDown={onMenuKey}>
          {res.datasourceId && (
            <>
              <button className="mi" type="button" role="menuitem" onClick={() => choose("bookmark")}>
                <BookmarkPlus size={15} />{t("ds.res.saveShort")}
              </button>
              <button className="mi" type="button" role="menuitem" onClick={() => choose("lark")}>
                <Send size={15} /><span className="g">{t("ds.lark.btn")}<span>{t("ds.res.larkOriginal")}</span></span>
              </button>
            </>
          )}
        </div>
      </Popover>
      {dialog === "query" && <ResultTextDialog title={res.driver === "elasticsearch" ? `POST /${res.index || ""}/_search` : t("ds.res.showQuery")} text={res.query} onClose={close} />}
      {dialog === "bookmark" && <BookmarkDialog res={res} defaultQuestion={defaultQuestion} onSavedVerified={onSavedVerified} close={close} />}
      {dialog === "lark" && <LarkSendModal res={res} defaultTitle={defaultQuestion} onClose={close} />}
    </div>
  );
}
