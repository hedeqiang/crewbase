import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ChevronLeft, ChevronRight, FileQuestion, FolderOpen, Maximize2, Minus, Plus, X } from "lucide-react";
import { API, useRawFile } from "../api";
import { t } from "../i18n";
import { setState, useStore } from "../store";
import type { PDFDocumentProxy } from "../lib/pdf";
import { attachmentKind, fileType, textPreview, type PreviewFile } from "../lib/attachmentKind";
import { previewTable } from "../lib/previewTable";
import { Dialog, DialogTitle } from "./Dialog";
import { AttachmentDownload, FileIcon, fmtSize } from "./Attachments";
import { PdfReader } from "./PdfView";
import "../styles/attachment-preview.css";

type PageTarget = { page?: number; doc?: PDFDocumentProxy };
type Props = PageTarget & { agent: string; files: PreviewFile[]; at: number; onSelect: (i: number) => void; onClose: () => void };

export default function AttachmentPreview({ agent, files, at, onSelect, onClose, page, doc }: Props) {
  const file = files[at];
  const move = (delta: number) => onSelect((at + files.length + delta) % files.length);
  return (
    <Dialog portal className="att-preview" onClose={onClose} onKeyDown={(e) => {
      if (files.length < 2 || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
      if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
      if ((e.target as Element).closest("video, audio, .pdfpages, .att-zoomed, .att-source")) return;
      e.preventDefault();
      move(e.key === "ArrowLeft" ? -1 : 1);
    }}>
      <Content key={file.preview ?? file.path ?? at} agent={agent} file={file} onClose={onClose} page={page} doc={doc} />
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

function Content({ agent, file, onClose, page, doc }: PageTarget & { agent: string; file: PreviewFile; onClose: () => void }) {
  const desktop = useStore((s) => s.tier === "desktop");
  const { name, path, preview } = file;
  const kind = attachmentKind(file);
  const needsRaw = !preview && !doc && kind !== "office" && kind !== "file";
  const { url, failed } = useRawFile(needsRaw && path ? agent : undefined, path ?? "");
  const src = preview ?? url;
  const [broken, setBroken] = useState(false);
  const [attempt, retry] = useState(0);
  const meta = [fileType(name), fmtSize(file.size), file.state === "up" && t("att.uploading"), file.state === "err" && t("att.notUploaded")].filter(Boolean).join(" · ");
  function body() {
    if (failed || broken) return <Unavailable message={t("att.unavailable")} />;
    if (file.state === "err" && (!preview || kind === "office")) return <Unavailable message={t("att.officeWait")} />;
    if (kind === "file") return <Unavailable message={t("att.noPreview")} />;
    const loading = <span className="spin" role="status" aria-label={t("common.loading")} />;
    if (kind === "office") {
      return path ? <SourcePreview key={attempt} agent={agent} src={path} office retry={() => retry(attempt + 1)} /> : loading;
    }
    if (kind === "pdf") return <PdfReader src={src} initialPage={page} opened={doc} />;
    if (!src) return loading;
    switch (kind) {
      case "image": return <ImagePreview src={src} name={name} onError={() => setBroken(true)} />;
      case "audio": return <audio controls src={src} onError={() => setBroken(true)} />;
      case "video": return <video playsInline controls src={src} onError={() => setBroken(true)} />;
      case "text": return <SourcePreview key={attempt} agent={agent} src={src} name={name} retry={() => retry(attempt + 1)} />;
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
        {desktop && path && (
          <button type="button" className="ix" title={t("att.saved", { path })} aria-label={t("media.openInFiles")} onClick={() => {
            onClose();
            setState({ fileOpen: path, panelOpen: true, panelTab: "files" });
          }}><FolderOpen size={17} /></button>
        )}
        <AttachmentDownload agent={agent} name={name} path={path} local={src?.startsWith("blob:") ? src : undefined} className="ix" />
        <button type="button" className="ix" title={t("common.close")} aria-label={t("common.close")} onClick={onClose}><X size={18} /></button>
      </div>
      <div className="att-stage">{body()}</div>
    </>
  );
}

function Unavailable({ message }: { message: string }) {
  return <div role="status" className="att-unavailable"><FileQuestion size={30} />{message}</div>;
}

function SourcePreview({ src, agent, name, office, retry }: { name?: string; src: string; agent: string; office?: boolean; retry: () => void }) {
  const [result, setResult] = useState<{ text: string; truncated: boolean }>();
  const [raw, setRaw] = useState(false);
  const table = useMemo(() => {
    if (!name || !result || !/\.[ct]sv$/i.test(name)) return null;
    return previewTable(result.text, /\.tsv$/i.test(name) ? "\t" : ",");
  }, [name, result]);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const ac = new AbortController();
    const request = office ? API.previewOffice(agent, src, ac.signal) : textPreview(src, ac.signal);
    request.then(setResult, () => { if (!ac.signal.aborted) setFailed(true); });
    return () => ac.abort();
  }, [agent, office, src]);
  if (failed) return <div className="att-unavailable"><Unavailable message={t("att.unavailable")} /><button type="button" className="btn sm" onClick={retry}>{t("common.retry")}</button></div>;
  if (!result) return <span className="spin" aria-label={t("common.loading")} />;
  return (
    <div className="att-source" tabIndex={0}>
      {office && <div className="small muted">{t("att.office")}</div>}
      {table && (
        <div className="att-table-options">
          <button type="button" aria-pressed={!raw} onClick={() => setRaw(false)}>{t("att.table")}</button>
          <button type="button" aria-pressed={raw} onClick={() => setRaw(true)}>{t("att.raw")}</button>
        </div>
      )}
      {table && !raw ? (
        <div className="mdtable" tabIndex={0}>
          <table>
            <thead><tr>{table.rows[0].map((cell, j) => <th key={j}>{cell}</th>)}</tr></thead>
            <tbody>{table.rows.slice(1).map((row, i) => <tr key={i}>{row.map((cell, j) => <td key={j}>{cell}</td>)}</tr>)}</tbody>
          </table>
        </div>
      ) : <pre>{result.text || t("files.emptyFile")}</pre>}
      {(result.truncated || (!raw && table?.truncated)) && <div className="small muted">{t("att.truncated")}</div>}
    </div>
  );
}

function ImagePreview({ src, name, onError }: { src: string; name: string; onError: () => void }) {
  const [zoom, setZoom] = useState(0);
  const [size, setSize] = useState({ w: 0, h: 0 });
  const [fit, setFit] = useState(1);
  const box = useRef<HTMLDivElement>(null);
  const center = useRef({ x: 0.5, y: 0.5 });
  const scale = zoom || fit;
  useLayoutEffect(() => {
    const el = box.current!;
    const ro = new ResizeObserver(([entry]) => {
      const { width, height } = entry.contentRect;
      if (size.w && width && height) setFit(Math.min(1, width / size.w, height / size.h));
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [size]);
  function resize(next: number, point?: { x: number; y: number }) {
    const el = box.current!;
    center.current = point ?? {
      x: (el.scrollLeft + el.clientWidth / 2) / el.scrollWidth,
      y: (el.scrollTop + el.clientHeight / 2) / el.scrollHeight,
    };
    setZoom(next);
  }
  useLayoutEffect(() => {
    const el = box.current!;
    el.scrollLeft = el.scrollWidth * center.current.x - el.clientWidth / 2;
    el.scrollTop = el.scrollHeight * center.current.y - el.clientHeight / 2;
  }, [zoom]);
  return (
    <div className="att-picture">
      <div ref={box} className={zoom ? "att-zoomed" : "att-fit"} tabIndex={0}>
        <img src={src} alt={name} draggable={false} style={zoom ? { width: size.w * zoom } : undefined}
          onLoad={(e) => setSize({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })}
          onClick={(e) => {
            const rect = e.currentTarget.getBoundingClientRect();
            resize(zoom ? 0 : fit < 1 ? 1 : 2, { x: (e.clientX - rect.left) / rect.width, y: (e.clientY - rect.top) / rect.height });
          }} onError={onError} />
      </div>
      {size.w > 0 && (
        <div className="att-scale">
          <span>{size.w} × {size.h}</span>
          <button type="button" className="ix" title={t("pdf.zoomOut")} aria-label={t("pdf.zoomOut")} disabled={scale <= fit / 2} onClick={() => resize(Math.max(fit / 2, scale / 1.5))}><Minus size={15} /></button>
          <button type="button" className="att-ratio" onClick={() => resize(zoom ? 0 : 1)}>{zoom ? Math.round(zoom * 100) + "%" : t("att.fit")}</button>
          <button type="button" className="ix" title={t("pdf.zoomIn")} aria-label={t("pdf.zoomIn")} disabled={scale >= 4} onClick={() => resize(Math.min(4, scale * 1.5))}><Plus size={15} /></button>
          <button type="button" className="ix" title={t("att.fit")} aria-label={t("att.fit")} onClick={() => resize(0)}><Maximize2 size={14} /></button>
        </div>
      )}
    </div>
  );
}
