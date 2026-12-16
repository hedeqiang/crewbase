// Conversation attachments: the composer's pending files (picked, pasted
// or dropped; uploaded into the agent workspace right away) and the files
// shown in a sent message.

import { Fragment, Suspense } from "react";
import { lazyRetry } from "../lib/chunks";
import { IMAGE } from "../lib/stepImages";
import { AlertCircle, File, FileImage, FileSpreadsheet, FileText, Presentation, X } from "lucide-react";
import { API, uploadFile, useRawURL, type Attachment } from "../api";
import { t } from "../i18n";
import { getState, setState, toast, useStore, type PendingFile } from "../store";
import { errMsg } from "../lib/errors";

export const MAX_FILES = 10;
const MAX_BYTES = 30 << 20;

export function fmtSize(n: number): string {
  if (n >= 1 << 20) return (n / (1 << 20)).toFixed(1) + " MB";
  if (n >= 1 << 10) return Math.round(n / (1 << 10)) + " KB";
  return n + " B";
}

const ImageStrip = lazyRetry(() => import("./ImageStrip"));

export function ChatPreview(props: React.ComponentProps<typeof ImageStrip>) {
  return <Suspense fallback={null}><ImageStrip {...props} /></Suspense>;
}

function FileIcon({ mime, name, size = 16 }: { mime: string; name: string; size?: number }) {
  const ext = name.toLowerCase().split(".").pop() ?? "";
  if (mime.startsWith("image/")) return <FileImage size={size} />;
  if (/^(xlsx?|csv|tsv)$/.test(ext)) return <FileSpreadsheet size={size} />;
  if (/^pptx?$/.test(ext)) return <Presentation size={size} />;
  if (mime === "application/pdf" || /^(docx?|md|txt)$/.test(ext) || mime.startsWith("text/")) return <FileText size={size} />;
  return <File size={size} />;
}

let seq = 0;

function update(session: string, id: number, patch: Partial<PendingFile>) {
  setState((s) => ({ attach: { ...s.attach, [session]: (s.attach[session] ?? []).map((f) => (f.id === id ? { ...f, ...patch } : f)) } }));
}

/** Adds files to a session's next message and uploads them now. */
export function addFiles(session: string, agent: string, files: File[]) {
  const have = getState().attach[session] ?? [];
  if (have.length + files.length > MAX_FILES) {
    toast(t("att.tooMany", { n: MAX_FILES }));
    files = files.slice(0, Math.max(0, MAX_FILES - have.length));
  }
  for (const f of files) {
    if (f.size > MAX_BYTES) {
      toast(t("att.tooBig", { name: f.name }));
      continue;
    }
    const id = ++seq;
    // pasted screenshots arrive as "image.png"; give them a dated name
    const name = f.name && f.name !== "image.png" ? f.name : `${t("att.screenshot")} ${new Date().toLocaleString("sv").replace(/[: ]/g, (c) => (c === ":" ? "." : " "))}.png`;
    const p: PendingFile = { id, name, size: f.size, mime: f.type, state: "up", preview: IMAGE.test(f.type) ? URL.createObjectURL(f) : undefined };
    setState((s) => ({ attach: { ...s.attach, [session]: [...(s.attach[session] ?? []), p] } }));
    uploadFile(agent, f, name).then(
      (att) => update(session, id, { state: "ok", att, mime: att.mime }),
      (e) => update(session, id, { state: "err", error: errMsg(e) }),
    );
  }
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
  const id = ++seq;
  const p: PendingFile = { id, name: d.name, size: d.size, mime: d.mime, state: "up" };
  setState((s) => ({ attach: { ...s.attach, [session]: [...(s.attach[session] ?? []), p] } }));
  API.attachLibrary(d.team, d.id, agent).then(
    (att) => update(session, id, { state: "ok", att, mime: att.mime }),
    (e) => update(session, id, { state: "err", error: errMsg(e) }),
  );
}

/** The library document being dragged, if any. */
export function libraryFrom(dt: DataTransfer | null): LibDrag | null {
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
      if (removed.has(file.id) && file.preview) URL.revokeObjectURL(file.preview);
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

/** Chips above the composer's text box. */
export function PendingChips({ session, files }: { session: string; files: PendingFile[] }) {
  if (!files.length) return null;
  return (
    <div className="attrow" aria-label={t("chat.attach")}>
      {files.map((f) => (
        <div key={f.id} className={"attchip" + (f.state === "err" ? " err" : "")} title={f.state === "err" ? t("att.failed", { error: f.error ?? "" }) : f.att ? t("att.saved", { path: f.att.path }) : f.name}>
          {f.preview ? <img src={f.preview} alt="" /> : <span className="ai">{f.state === "err" ? <AlertCircle size={16} /> : <FileIcon mime={f.mime} name={f.name} />}</span>}
          <span className="an">
            <b>{f.name}</b>
            <span>{f.state === "up" ? t("att.uploading") : f.state === "err" ? t("att.failed", { error: f.error ?? "" }) : fmtSize(f.size)}</span>
          </span>
          {f.state === "up" && <span className="spin sm" />}
          <button type="button" className="ax" aria-label={t("att.remove", { name: f.name })} onClick={() => removeFiles(session, [f.id])}>
            <X size={12} />
          </button>
        </div>
      ))}
    </div>
  );
}

/** Attachments in a sent message: image thumbnails and file chips. */
export function MsgAttachments({ agent, items }: { agent?: string; items: Attachment[] }) {
  const desktopTier = useStore((s) => s.tier === "desktop");
  if (!items.length || !agent) return null;
  const images = items.filter((a) => IMAGE.test(a.mime));
  const files = items.filter((a) => !IMAGE.test(a.mime));
  return (
    <div className="msgatt">
      {images.length === 1 && <div className="attimgs"><Thumb agent={agent} a={images[0]} /></div>}
      {images.length > 1 && <ChatPreview agent={agent} images={images} />}
      {files.map((a) => (
        <Fragment key={a.path}>
          {desktopTier ? (
            <button
              type="button"
              className="attchip sent"
              title={t("att.saved", { path: a.path })}
              onClick={() => setState({ fileOpen: a.path, panelOpen: true, panelTab: "files" })}
            >
              <span className="ai">
                <FileIcon mime={a.mime} name={a.name} />
              </span>
              <span className="an">
                <b>{a.name}</b>
                <span>{fmtSize(a.size)}</span>
              </span>
            </button>
          ) : (
            <FileChipLink agent={agent} a={a} />
          )}
          {(a.mime === "application/pdf" || /\.pdf$/i.test(a.name)) && <ChatPreview agent={agent} pdf={a.path} />}
        </Fragment>
      ))}
    </div>
  );
}

function FileChipLink({ agent, a }: { agent: string; a: Attachment }) {
  const href = useRawURL(agent, a.path);
  return (
    <a
      className="attchip sent"
      href={href}
      download={a.name}
      target="_blank"
      rel="noreferrer"
      style={{ textDecoration: "none" }}
      title={t("att.open", { name: a.name })}
      aria-disabled={!href || undefined}
      onClick={(e) => {
        if (!href) e.preventDefault();
      }}
    >
      <span className="ai">
        <FileIcon mime={a.mime} name={a.name} />
      </span>
      <span className="an">
        <b>{a.name}</b>
        <span>{fmtSize(a.size)}</span>
      </span>
    </a>
  );
}

function Thumb({ agent, a }: { agent: string; a: Attachment }) {
  const src = useRawURL(agent, a.path);
  return (
    <a href={src} target="_blank" rel="noreferrer" title={t("att.open", { name: a.name })}>
      {src ? <img src={src} alt={a.name} loading="lazy" /> : <span className="thumbph" />}
    </a>
  );
}
