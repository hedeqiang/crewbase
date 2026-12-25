// Images and videos an agent generated (features/media). The pictures are
// the answer: they are shown on their own (one large, several in a grid),
// a click opens them full size (← → between them, Esc closes), and what
// made them (the prompt, the model, the files) is behind the corner ⓘ.

import { useEffect, useRef, useState } from "react";
import { AlertCircle, ChevronLeft, ChevronRight, FolderOpen, ImageOff, Info, X } from "lucide-react";
import { useRawFile } from "../api";
import { t } from "../i18n";
import type { MediaFile, MediaItem } from "../projection";
import { AttachmentDownload, fmtSize } from "./Attachments";
import { Dialog } from "./Dialog";
import { FileMedia } from "./FileMedia";
import { useOpenWorkspace } from "./useOpenWorkspace";
import "../styles/media-viewer.css";

/** "provider/model" → the model part a person recognises. */
const modelName = (m: string) => m.split("/").pop() ?? m;
const fileName = (p: string) => p.split("/").pop() ?? p;

function specLine(it: MediaItem): string {
  const s = it.spec ?? {};
  return [s.seconds ? t("media.seconds", { n: s.seconds }) : "", s.resolution ?? "", s.aspect ?? ""].filter(Boolean).join(" · ");
}

export function MediaCard({ it, inTurn }: { it: MediaItem; inTurn?: boolean }) {
  const video = it.kind === "video";
  const open = useOpenWorkspace(it.agent);
  const [view, setView] = useState<number | null>(null);
  const [info, setInfo] = useState(false);
  const n = it.files.length;
  const encoding = it.local && !it.project && it.percent === 100;
  const progressLabel = !video ? t("msg.makingImage") : it.project ? t("media.localRender") : encoding ? t("media.encoding") : it.local ? t("media.localAI") : t("media.making");
  // one line per prompt (several when the pictures came from several calls)
  const prompts = [...new Set(it.files.map((f) => f.prompt || it.prompt).filter(Boolean))];
  return (
    <div className={"mediaw" + (video ? " video" : "") + (inTurn ? " inturn" : "")}>
      {it.status === "pending" ? (
        <div className="mediapend" role="status">
          <span className="spin" />
          <span>
            <b>{progressLabel}{!encoding && it.percent != null && ` · ${it.percent}%`}</b>
            <span className="small">{[specLine(it), t("media.makingNote")].filter(Boolean).join(" · ")}</span>
          </span>
        </div>
      ) : it.status === "failed" ? (
        <div className="mediafail">
          <AlertCircle size={14} />
          <span>{video ? t("media.failed", { error: it.error ?? "" }) : [t("msg.makeImageFailed"), it.error].filter(Boolean).join(" · ")}</span>
        </div>
      ) : video ? (
        it.files.map((f) => <FileMedia key={f.path} agent={it.agent} path={f.path} kind="video" generated />)
      ) : (
        <div className="mediabox">
          <div className={"mediaimgs n" + Math.min(n, 4) + (n > 4 ? " many" : "")}>
            {it.files.map((f, i) => (
              <ImageFile key={f.path} agent={it.agent} f={f} onOpen={() => setView(i)} label={n > 1 ? t("media.imageN", { i: i + 1, n }) : t("media.image")} />
            ))}
          </div>
          {/* what made them: a corner button, not a row of its own */}
          {it.status === "done" && n > 0 && (
            <button type="button" className={"mediainfo" + (info ? " on" : "")} aria-expanded={info} onClick={() => setInfo(!info)} title={t("media.details")} aria-label={t("media.details")}>
              <Info size={14} />
            </button>
          )}
        </div>
      )}
      {open && it.project && (
        <button type="button" className="linkbtn small" onClick={() => open(it.project!)} title={it.project}>
          {t("media.project")}
        </button>
      )}
      {info && (
        <div className="mediameta">
          {prompts.map((p, i) => (
            <p className="mprompt" key={i}>
              <span className="muted">{prompts.length > 1 ? t("media.promptN", { i: i + 1 }) : t("media.prompt")}</span> {p}
            </p>
          ))}
          <div className="mfiles">
            {it.model && <span className="mm">{modelName(it.model)}</span>}
            {it.files.map((f) => (
              <button key={f.path} type="button" className="linkbtn mono" title={t("media.openInFiles")} disabled={!open} onClick={() => open?.(f.path)}>
                <FolderOpen size={12} />
                {fileName(f.path)}
                <span className="muted"> · {fmtSize(f.size)}</span>
              </button>
            ))}
          </div>
        </div>
      )}
      {view !== null && it.files[view] && !video && <Viewer agent={it.agent} files={it.files} at={view} setAt={setView} />}
    </div>
  );
}

function ImageFile({ agent, f, onOpen, label }: { agent: string; f: MediaFile; onOpen: () => void; label: string }) {
  const [attempt, retry] = useState(0);
  return <ImageTile key={attempt} agent={agent} path={f.path} onOpen={onOpen} label={label} retry={() => retry(attempt + 1)} />;
}

function ImageTile({ agent, path, onOpen, label, retry }: {
  agent: string; path: string; onOpen: () => void; label: string; retry: () => void;
}) {
  const { url, failed } = useRawFile(agent, path);
  const [state, setState] = useState<"loading" | "ok" | "gone">("loading");
  if (failed || state === "gone") return (
    <button type="button" className="mimg gone" title={path} onClick={retry}>
      <ImageOff size={18} />
      <span>{t("msg.imageFailed")}</span>
      <span className="linkbtn">{t("common.retry")}</span>
    </button>
  );
  return (
    <button type="button" className={"mimg " + state} onClick={onOpen} aria-label={t("media.open", { what: label })}>
      {url && <img src={url} alt={label} loading="lazy" decoding="async" onLoad={() => setState("ok")} onError={() => setState("gone")} />}
    </button>
  );
}

type Navigation = { at: number; setAt: (i: number | null) => void };

export function Viewer({ agent, files, at, setAt }: Navigation & { agent: string; files: { path: string }[] }) {
  const { path } = files[at];
  return (
    <Lightbox agent={agent} path={path} n={files.length} at={at} setAt={setAt}>
      <FileMedia key={path} agent={agent} path={path} kind="image" />
      {files.length > 1 && (
        <div className="mvthumbs">
          {files.map((x, i) => (
            <Thumb key={x.path} agent={agent} path={x.path} on={i === at} onClick={() => setAt(i)} />
          ))}
        </div>
      )}
    </Lightbox>
  );
}

/** Keep the dialog and focus in place when the selected file changes.
 * The keyed preview remounts useRawFile on retry, including over a relay. */
export function Lightbox({ agent, path, src, n, at, setAt, children, pdf }: Navigation & {
  agent: string; path: string; src?: string; n: number; children: React.ReactNode; pdf?: boolean;
}) {
  const open = useOpenWorkspace(agent);
  const move = (step: number) => setAt((at + n + step) % n);
  const close = () => setAt(null);
  const name = fileName(path);
  return (
    <Dialog portal className={pdf ? "mviewer pdf" : "mviewer"} scrimClassName="mvback" label={pdf ? name : t("media.viewer")}
      onClose={close} onKeyDown={(e) => {
        if (n <= 1 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey || e.nativeEvent.isComposing) return;
        if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
        if ((e.target as Element).closest(".att-zoomed")) return;
        e.preventDefault();
        e.currentTarget.focus({ preventScroll: true });
        move(e.key === "ArrowRight" ? 1 : -1);
      }}>
      <div className="mvbar">
        {n > 1 && <span className="mvn" aria-live="polite">{at + 1} / {n}</span>}
        <span className="sp" title={path}>{name}</span>
        <AttachmentDownload key={path} className="mvbtn" agent={agent} path={path} name={name} local={src?.startsWith("blob:") ? src : undefined} />
        {open && <button type="button" className="mvbtn" title={t("media.openInFiles")} aria-label={t("media.openInFiles")}
          onClick={async () => { if (await open(path)) close(); }}>
          <FolderOpen size={16} />
        </button>}
        <button type="button" className="mvbtn" title={t("common.close")} aria-label={t("common.close")} onClick={close}>
          <X size={18} />
        </button>
      </div>
      {n > 1 && (
        <button type="button" className="mvnav prev" aria-label={t("media.prev")} onClick={() => move(-1)}>
          <ChevronLeft size={22} />
        </button>
      )}
      {children}
      {n > 1 && (
        <button type="button" className="mvnav next" aria-label={t("media.next")} onClick={() => move(1)}>
          <ChevronRight size={22} />
        </button>
      )}
    </Dialog>
  );
}

function Thumb({ agent, path, on, onClick }: { agent: string; path: string; on: boolean; onClick: () => void }) {
  const { url, failed } = useRawFile(agent, path);
  const [broken, setBroken] = useState(false);
  const ref = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (on) ref.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [on]);
  return (
    <button ref={ref} type="button" className={"mvthumb" + (on ? " on" : "")} onClick={onClick} aria-pressed={on} aria-label={fileName(path)}>
      {failed || broken ? <ImageOff size={16} /> : url && <img src={url} alt="" loading="lazy" onError={() => setBroken(true)} />}
    </button>
  );
}
