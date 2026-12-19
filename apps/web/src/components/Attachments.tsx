// Conversation attachments: the composer's pending files (picked, pasted
// or dropped; uploaded into the agent workspace right away) and the files
// shown in a sent message.

import { Suspense, useEffect, useRef, useState } from "react";
import { lazyRetry } from "../lib/chunks";
import type { PDFDocumentProxy } from "../lib/pdf";
import { attachmentKind, fileType } from "../lib/attachmentKind";
import { Download, Paperclip, Eye, File, FileImage, FileSpreadsheet, FileText, Presentation, RotateCw, X } from "lucide-react";
import { attachmentBlobURL } from "../api/client";
import { API, uploadFile, useRawURL, type Attachment } from "../api";
import { t } from "../i18n";
import { getState, setState, toast, type PendingFile } from "../store";
import { errMsg } from "../lib/errors";

export const MAX_FILES = 10;
const MAX_BYTES = 30 << 20;

export function fmtSize(n: number): string {
  if (n >= 1 << 20) return (n / (1 << 20)).toFixed(1) + " MB";
  if (n >= 1 << 10) return Math.round(n / (1 << 10)) + " KB";
  return n + " B";
}

const AttachmentPreview = lazyRetry(() => import("./AttachmentPreview"));
const ImageStrip = lazyRetry(() => import("./ImageStrip"));

export function ChatPreview(props: React.ComponentProps<typeof ImageStrip>) {
  return <Suspense fallback={null}><ImageStrip {...props} /></Suspense>;
}

/** Keep the model's actual visual inputs separate from the user's upload list. */
type ViewedMedia = { files: Attachment[] } | { images: { path: string }[]; pdfs: string[] };

export function ViewedFiles({ agent, ...media }: { agent: string } & ViewedMedia) {
  const images = "files" in media ? media.files.filter((f) => attachmentKind(f) === "image") : media.images;
  const pdfs = "files" in media ? media.files.filter((f) => attachmentKind(f) === "pdf").map((f) => f.path) : media.pdfs;
  return (
    <>
      {(images.length > 0 || pdfs.length > 0) && <ChatPreview agent={agent} images={images} pdf={pdfs[0]} viewed />}
      {pdfs.slice(1).map((path) => <ChatPreview key={path} agent={agent} pdf={path} viewed />)}
    </>
  );
}

export function FileIcon({ mime, name, size = 16 }: { mime: string; name: string; size?: number }) {
  const ext = name.toLowerCase().split(".").pop() ?? "";
  if (mime.startsWith("image/")) return <FileImage size={size} />;
  if (/^(xlsx?|csv|tsv)$/.test(ext)) return <FileSpreadsheet size={size} />;
  if (/^pptx?$/.test(ext)) return <Presentation size={size} />;
  if (mime === "application/pdf" || /^(docx?|md|txt)$/.test(ext) || mime.startsWith("text/")) return <FileText size={size} />;
  return <File size={size} />;
}

let seq = 0;

function startUpload(session: string, file: PendingFile) {
  const controller = new AbortController();
  const next: PendingFile = { ...file, state: "up", error: undefined, controller };
  setState((s) => {
    const files = s.attach[session] ?? [];
    const list = files.some((f) => f.id === file.id) ? files.map((f) => f.id === file.id ? next : f) : [...files, next];
    return { attach: { ...s.attach, [session]: list } };
  });
  function finish(patch: Partial<PendingFile>) {
    if (controller.signal.aborted) return;
    setState((s) => {
      const files = s.attach[session];
      if (!files?.some((f) => f.controller === controller)) return {};
      const list = files.map((f) => f.controller === controller ? { ...f, ...patch, controller: undefined } : f);
      return { attach: { ...s.attach, [session]: list } };
    });
  }
  file.upload(controller.signal).then(
    (att) => finish({ state: "ok", att, mime: att.mime }),
    (e) => finish({ state: "err", error: errMsg(e) }),
  );
}

/** Adds files to a session's next message and uploads them now. */
export function addFiles(session: string, agent: string, files: File[]) {
  let added = 0;
  for (const f of files) {
    if (!f.size || f.size > MAX_BYTES) {
      toast(t(f.size ? "att.tooBig" : "att.empty", { name: f.name }));
      continue;
    }
    if ((getState().attach[session]?.length ?? 0) >= MAX_FILES) {
      toast(t("att.tooMany", { n: MAX_FILES }));
      break;
    }
    const name = f.name && f.name !== "image.png" ? f.name : `${t("att.screenshot")} ${new Date().toLocaleString("sv").replace(/:/g, ".")}.png`;
    startUpload(session, {
      id: ++seq, agent, name, size: f.size, mime: f.type, state: "up",
      preview: URL.createObjectURL(f),
      upload: (signal) => uploadFile(agent, f, name, signal),
    });
    added++;
  }
  return added;
}

/** Drag type of a 文档库 document ({team, id, name, mime, size}). */
export const LIB_DRAG = "application/x-crewbase-library";

export interface LibDrag {
  team: string;
  id: number;
  name: string;
  mime: string;
  size: number;
}

/** Adds a 文档库 document to a session's next message (a copy goes into
 *  the agent's workspace). */
export function addLibraryFile(session: string, agent: string, d: LibDrag) {
  const have = getState().attach[session] ?? [];
  if (have.length >= MAX_FILES) {
    toast(t("att.tooMany", { n: MAX_FILES }));
    return;
  }
  startUpload(session, {
    id: ++seq, agent, name: d.name, size: d.size, mime: d.mime, state: "up",
    upload: (signal) => API.attachLibrary(d.team, d.id, agent, signal),
  });
}

/** Accept files across the conversation, including its empty space and composer. */
export function ConversationDropZone({ session, agent, channel, className, children }: {
  session: string; agent: string; channel: boolean; className?: string; children: React.ReactNode;
}) {
  const [dragging, setDragging] = useState(false);
  const hasFiles = (dt: DataTransfer) => dt.types.includes("Files") || dt.types.includes(LIB_DRAG);
  return (
    <section className={"main" + (className ? " " + className : "")}
      onDragOver={(e) => {
        if (!hasFiles(e.dataTransfer)) return;
        e.preventDefault();
        if (!e.currentTarget.contains(e.target as Node)) return;
        e.dataTransfer.dropEffect = channel ? "none" : "copy";
        setDragging(true);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDragging(false);
      }}
      onDrop={(e) => {
        setDragging(false);
        if (!hasFiles(e.dataTransfer)) return;
        e.preventDefault();
        if (!e.currentTarget.contains(e.target as Node)) return;
        if (channel) return toast(t("att.channel"));
        const lib = libraryFrom(e.dataTransfer);
        if (lib) addLibraryFile(session, agent, lib);
        else addFiles(session, agent, filesFrom(e.dataTransfer));
      }}
    >
      {children}
      {dragging && <div className="dropmask"><Paperclip size={28} />{t(channel ? "att.channel" : "att.drop")}</div>}
    </section>
  );
}

/** The library document being dragged, if any. */
function libraryFrom(dt: DataTransfer | null): LibDrag | null {
  const raw = dt?.getData(LIB_DRAG);
  if (!raw) return null;
  try {
    return JSON.parse(raw) as LibDrag;
  } catch {
    return null;
  }
}

/** Remove only the files explicitly dismissed or acknowledged by the server. */
export function removeFiles(session: string, ids: number[]) {
  if (!ids.length) return;
  const removed = new Set(ids);
  setState((s) => {
    const { [session]: list, ...attach } = s.attach;
    if (!list) return {};
    const keep = list.filter((file) => !removed.has(file.id));
    for (const file of list) {
      if (!removed.has(file.id)) continue;
      file.controller?.abort();
      if (file.preview) URL.revokeObjectURL(file.preview);
    }
    if (keep.length) attach[session] = keep;
    return { attach };
  });
}

/** Files pasted or dropped: real files only (not text or links). */
export function filesFrom(dt: DataTransfer | null): File[] {
  if (!dt) return [];
  const out: File[] = [];
  for (const it of Array.from(dt.items ?? [])) {
    if (it.kind === "file") {
      const f = it.getAsFile();
      if (f) out.push(f);
    }
  }
  return out.length ? out : Array.from(dt.files ?? []);
}

function FileBadge({ file }: { file: Pick<Attachment, "name" | "mime"> }) {
  const type = fileType(file.name);
  return (
    <span className="ai" data-format={attachmentKind(file)} aria-hidden>
      {type && type.length <= 4 ? type : <FileIcon {...file} size={18} />}
    </span>
  );
}

function AttachmentPhoto({ agent, file, local }: { agent?: string; file: Pick<Attachment, "name" | "mime"> & { path?: string }; local?: string }) {
  const src = useRawURL(local || !file.path ? undefined : agent, file.path ?? "");
  const [failed, setFailed] = useState(false);
  if (failed || !(local || src)) return <FileBadge file={file} />;
  return <img src={local || src} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />;
}

/** Chips above the composer's text box. */
export function PendingChips({ session, files }: { session: string; files: PendingFile[] }) {
  const [selected, select] = useState<number | null>(null);
  const row = useRef<HTMLDivElement>(null);
  const last = files.at(-1)?.id;
  useEffect(() => {
    if (row.current) row.current.scrollTop = row.current.scrollHeight;
  }, [last]);
  if (!files.length) return null;
  const at = files.findIndex((f) => f.id === selected);
  return (
    <>
      <div className="attrow" ref={row} aria-label={t("chat.attach")}>
        {files.map((f) => (
          <div key={f.id} className={"attchip" + (f.state === "err" ? " err" : "")}>
            <button type="button" className="att-open" disabled={!f.preview && !f.att} aria-label={t("att.open", { name: f.name })} title={f.name} onClick={() => select(f.id)}>
              {attachmentKind(f) === "image" ? <AttachmentPhoto agent={f.agent} file={f.att ?? f} local={f.preview} /> : <FileBadge file={f} />}
              <span className="an">
                <b>{f.name}</b>
                <span aria-live="polite" title={f.error}>
                  {f.state === "up" ? <><i className="spin sm" />{t("att.uploading")}</> : f.state === "err" ? t("att.failed", { error: f.error ?? "" }) : fmtSize(f.size)}
                </span>
              </span>
              <Eye size={14} className="att-eye" />
            </button>
            {f.state === "err" && (
              <button type="button" className="ax retry" aria-label={t("att.retry", { name: f.name })} title={t("common.retry")} onClick={() => startUpload(session, f)}>
                <RotateCw size={15} />
              </button>
            )}
            <button type="button" className="ax" aria-label={t("att.remove", { name: f.name })} title={t("att.remove", { name: f.name })} onClick={() => removeFiles(session, [f.id])}>
              <X size={15} />
            </button>
          </div>
        ))}
      </div>
      {files.some((f) => f.state === "err") && <div role="alert" className="att-warning">{t("att.resolve")}</div>}
      {at >= 0 && (
        <Suspense fallback={null}>
          <AttachmentPreview agent={files[at].agent} files={files.map((f) => ({ ...f, path: f.att?.path }))} at={at} onSelect={(i) => select(files[i].id)} onClose={() => select(null)} />
        </Suspense>
      )}
    </>
  );
}

export function MsgAttachments({ agent, items }: { agent?: string; items: Attachment[] }) {
  const [view, select] = useState<{ at: number; page?: number; doc?: PDFDocumentProxy } | null>(null);
  if (!items.length || !agent) return null;
  const images = items.filter((a) => attachmentKind(a) === "image");
  const grouped = items.length > 1 && images.length < items.length;
  const files = grouped && images.length <= 1 ? items : items.filter((a) => attachmentKind(a) !== "image");
  const open = (a: Attachment, page?: number, doc?: PDFDocumentProxy) => select({ at: items.indexOf(a), page, doc });
  return (
    <div className={grouped ? "msgatt grouped" : "msgatt"}>
      {!grouped && images.length === 1 && (
        <button type="button" className="attimgs" onClick={() => open(images[0])} aria-label={t("att.open", { name: images[0].name })} title={images[0].name}>
          <AttachmentPhoto agent={agent} file={images[0]} />
        </button>
      )}
      {images.length > 1 && <ChatPreview agent={agent} images={images} collapsed={grouped || images.length > 3} onOpen={(i) => open(images[i])} />}
      {files.map((a, i) => attachmentKind(a) === "pdf" ? (
        <div className="att-document" key={a.path + i}>
          <SentFile agent={agent} file={a} onOpen={() => open(a)} />
          <ChatPreview agent={agent} pdf={a.path} collapsed={grouped} onOpen={(index, doc) => open(a, index + 1, doc)} />
        </div>
      ) : (
        <SentFile key={a.path + i} agent={agent} file={a} onOpen={() => open(a)} />
      ))}
      {view && items[view.at] && (
        <Suspense fallback={null}>
          <AttachmentPreview agent={agent} files={items} {...view} onSelect={(at) => select({ at })} onClose={() => select(null)} />
        </Suspense>
      )}
    </div>
  );
}

function SentFile({ agent, file, onOpen }: { agent: string; file: Attachment; onOpen: () => void }) {
  return (
    <div className="attchip sent">
      <button className="att-open" type="button" onClick={onOpen} title={file.name} aria-label={t("att.open", { name: file.name })}>
        {attachmentKind(file) === "image" ? <AttachmentPhoto agent={agent} file={file} /> : <FileBadge file={file} />}
        <span className="an"><b>{file.name}</b><span>{fmtSize(file.size)}</span></span>
        <Eye size={14} className="att-eye" />
      </button>
      <AttachmentDownload agent={agent} name={file.name} path={file.path} className="ax" />
    </div>
  );
}

export function AttachmentDownload({ agent, path, name, local, className }: {
  agent: string; path?: string; name: string; local?: string; className: string;
}) {
  const [busy, setBusy] = useState(false);
  const label = t("att.download", { name });
  if (local) return <a className={className} href={local} download={name} title={label} aria-label={label}><Download size={16} /></a>;
  if (!path) return null;
  async function download() {
    if (!path || busy) return;
    setBusy(true);
    try {
      const url = await attachmentBlobURL(agent, path);
      const link = document.createElement("a");
      link.href = url;
      link.download = name;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 30000);
    } catch {
      toast(t("att.downloadFailed", { name }), "error");
    } finally {
      setBusy(false);
    }
  }
  return (
    <button type="button" className={className} disabled={busy} onClick={() => void download()} title={label} aria-label={label}>
      {busy ? <span className="spin sm" /> : <Download size={16} />}
    </button>
  );
}
