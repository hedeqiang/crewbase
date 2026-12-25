import { useEffect, useMemo, useState } from "react";
import { ChevronLeft, ChevronRight, FileQuestion, FolderOpen, X } from "lucide-react";
import { API, useRawFile } from "../api";
import { t } from "../i18n";
import { FileTable, fileTable, PreviewCopy } from "./FileTable";
import { ImagePreview } from "./ImagePreview";
import { useOpenWorkspace } from "./useOpenWorkspace";
import type { PDFDocumentProxy } from "../lib/pdf";
import { attachmentKind, fileType, textPreview, type PreviewFile } from "../lib/attachmentKind";
import { Dialog, DialogTitle } from "./Dialog";
import { AttachmentDownload, FileIcon, fmtSize } from "./Attachments";
import { PdfReader } from "./PdfView";
import "../styles/attachment-preview.css";

type PageTarget = { page?: number; doc?: PDFDocumentProxy };
type Props = PageTarget & { agent: string; files: PreviewFile[]; at: number; onSelect: (i: number) => void; onClose: () => void };

export default function AttachmentPreview({ agent, files, at, onSelect, onClose, page, doc }: Props) {
  const file = files[at];
  const [attempt, retry] = useState(0);
  const move = (delta: number) => onSelect((at + files.length + delta) % files.length);
  return (
    <Dialog portal className="att-preview" onClose={onClose} onKeyDown={(e) => {
      if (files.length < 2 || e.nativeEvent.isComposing || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
      if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
      if ((e.target as Element).closest("video, audio, .pdfpages, .att-zoomed, .att-source")) return;
      e.preventDefault();
      e.currentTarget.focus({ preventScroll: true });
      move(e.key === "ArrowLeft" ? -1 : 1);
    }}>
      <Content key={JSON.stringify([agent, file.preview ?? file.path ?? at, attempt])} retry={() => retry(attempt + 1)} agent={agent} file={file} onClose={onClose} page={page} doc={doc} />
      {files.length > 1 && (
        <div className="att-pager">
          <button type="button" className="ix" aria-label={t("att.prev")} onClick={() => move(-1)}><ChevronLeft size={17} /></button>
          <span aria-live="polite">{t("att.index", { i: at + 1, n: files.length })}</span>
          <button type="button" className="ix" aria-label={t("att.next")} onClick={() => move(1)}><ChevronRight size={17} /></button>
        </div>
      )}
    </Dialog>
  );
}

function Content({ agent, file, onClose, page, doc, retry }: PageTarget & { agent: string; file: PreviewFile; onClose: () => void; retry: () => void }) {
  const open = useOpenWorkspace(agent);
  const { name, path, preview } = file;
  const kind = attachmentKind(file);
  const needsRaw = !preview && !doc && kind !== "office" && kind !== "file";
  const { url, failed } = useRawFile(needsRaw && path ? agent : undefined, path ?? "");
  const src = preview ?? url;
  const [broken, setBroken] = useState(false);
  const meta = [fileType(name), fmtSize(file.size), file.state === "up" && t("att.uploading"), file.state === "err" && t("att.notUploaded")].filter(Boolean).join(" · ");
  function body() {
    if (failed || broken) return <Unavailable message={t("att.unavailable")} retry={retry} />;
    if (file.state === "err" && (!preview || kind === "office")) return <Unavailable message={t("att.officeWait")} />;
    if (kind === "file") return <Unavailable message={t("att.noPreview")} />;
    const loading = <span className="spin" role="status" aria-label={t("common.loading")} />;
    if (kind === "office") {
      return path ? <SourcePreview agent={agent} src={path} office retry={retry} /> : loading;
    }
    if (kind === "pdf") return <PdfReader src={src} initialPage={page} opened={doc} />;
    if (!src) return loading;
    switch (kind) {
      case "image": return <ImagePreview src={src} name={name} onError={() => setBroken(true)} />;
      case "audio": return <audio controls src={src} onError={() => setBroken(true)} />;
      case "video": return <video playsInline controls src={src} onError={() => setBroken(true)} />;
      case "text": return <SourcePreview agent={agent} src={src} name={name} retry={retry} />;
    }
  }
  return (
    <>
      <div className="att-toolbar">
        <FileIcon name={name} mime={file.mime} size={21} />
        <div className="att-title">
          <DialogTitle as="b">{name}</DialogTitle>
          <span>{meta}</span>
        </div>
        {open && path && (
          <button type="button" className="ix" title={t("att.saved", { path })} aria-label={t("media.openInFiles")} onClick={async () => {
            if (await open(path)) onClose();
          }}><FolderOpen size={17} /></button>
        )}
        <AttachmentDownload agent={agent} name={name} path={path} local={src?.startsWith("blob:") ? src : undefined} className="ix" />
        <button type="button" className="ix" title={t("common.close")} aria-label={t("common.close")} onClick={onClose}><X size={18} /></button>
      </div>
      <div className="att-stage">{body()}</div>
    </>
  );
}

function Unavailable({ message, retry }: { message: string; retry?: () => void }) {
  return <div role="status" className="att-unavailable"><FileQuestion size={30} />{message}
    {retry && <button type="button" className="btn sm" onClick={(e) => {
      e.currentTarget.closest<HTMLElement>('[role="dialog"]')?.focus({ preventScroll: true });
      retry();
    }}>{t("common.retry")}</button>}
  </div>;
}

function SourcePreview({ src, agent, name, office, retry }: { name?: string; src: string; agent: string; office?: boolean; retry: () => void }) {
  const [result, setResult] = useState<{ text: string; truncated: boolean }>();
  const [raw, setRaw] = useState(false);
  const table = useMemo(() => fileTable(name, result?.text), [name, result]);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const ac = new AbortController();
    const request = office ? API.previewOffice(agent, src, ac.signal) : textPreview(src, ac.signal);
    request.then(setResult, () => { if (!ac.signal.aborted) setFailed(true); });
    return () => ac.abort();
  }, [agent, office, src]);
  if (failed) return <Unavailable message={t("att.unavailable")} retry={retry} />;
  if (!result) return <span className="spin" aria-label={t("common.loading")} />;
  return (
    <div className="att-source" tabIndex={0}>
      {office && <div className="small muted">{t("att.office")}</div>}
      <div className="att-source-bar">
        {table && <div className="att-table-options">
          <button type="button" aria-pressed={!raw} onClick={() => setRaw(false)}>{t("att.table")}</button>
          <button type="button" aria-pressed={raw} onClick={() => setRaw(true)}>{t("att.raw")}</button>
        </div>}
        <PreviewCopy key={raw ? "source" : "table"} text={result.text} table={raw ? null : table} />
      </div>
      {table && !raw ? <FileTable table={table} /> : <pre>{result.text || t("files.emptyFile")}</pre>}
      {(result.truncated || (!raw && table?.truncated)) && <div className="small muted">{t("att.truncated")}</div>}
    </div>
  );
}
