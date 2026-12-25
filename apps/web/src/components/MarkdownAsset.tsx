import { useContext, useState } from "react";
import { ExternalLink, Image as ImageIcon, ImageOff, X } from "lucide-react";
import { useRawFile } from "../api";
import { t } from "../i18n";
import { localHost } from "../linkCards";
import { replyFilePath } from "../lib/replyFile";
import type { Inline } from "../lib/markdown";
import { AttachmentDownload } from "./Attachments";
import { ImagePreview } from "./ImagePreview";
import { useOpenWorkspace } from "./useOpenWorkspace";
import { Dialog } from "./Dialog";
import { ReplyAgentCtx, SessionCtx } from "./conversation/context";
import { previewPath } from "./Preview";
import "../styles/markdown-asset.css";

function ReplyFile({ node }: { node: Extract<Inline, { t: "file" }> }) {
  const agent = useContext(ReplyAgentCtx);
  const session = useContext(SessionCtx);
  const openFile = useOpenWorkspace(agent?.id, session);
  const [attempt, retry] = useState(0);
  if (!agent) return node.raw;
  const path = replyFilePath(node.href, agent.workspace);
  const html = path && /\.html?$/i.test(path);
  const label = node.label || path || node.href;
  if (!openFile || !path || (!html && agent.kind === "chat" && !agent.localAgent)) {
    return <span>{label}</span>;
  }
  const open = () => openFile(path, html ? () => previewPath(agent.id, path) : undefined);
  // Match gateway.inlineTypes. In particular, SVG is a download on the
  // app origin and belongs in the source viewer, never an inline document.
  if (node.raw.startsWith("!") && /\.(png|jpe?g|gif|webp)$/i.test(path)) {
    return <WorkspaceImage key={agent.id + ":" + path + ":" + attempt} retry={() => retry(attempt + 1)} agent={agent.id} path={path} label={label} open={open} />;
  }
  return (
    <button type="button" className="linkbtn mdfile" title={path} onClick={open}>{label}</button>
  );
}

function WorkspaceImage({ agent, path, label, open, retry }: {
  agent: string; path: string; label: string; open: () => void; retry: () => void;
}) {
  const { url, failed } = useRawFile(agent, path);
  const file = <button type="button" className="linkbtn mdfile" title={path} onClick={open}>{label}</button>;
  if (!url && !failed) return file;
  const name = path.split("/").pop() || label;
  return <Photo src={url} label={label} action={file} retry={retry}
    download={<AttachmentDownload agent={agent} name={name} path={path} local={url?.startsWith("blob:") ? url : undefined} className="ix" />} />;
}

function Photo({ src, label, action, retry, download }: {
  src?: string; label: string; action: React.ReactNode; retry: () => void; download?: React.ReactNode;
}) {
  const [large, setLarge] = useState(false);
  const [failed, setFailed] = useState(false);
  // Constrain both axes without painting side bars around tall images.
  const [width, setWidth] = useState("160px");
  const error = <span className="mdimg"><ImageOff size={14} />{t("msg.imageFailed")}
    <button type="button" className="linkbtn" onClick={retry}>{t("common.retry")}</button>
  </span>;
  return (
    <span className="mdphoto">
      {!src || failed ? error : (
        <button type="button" className="mdzoom" style={{ width }} aria-label={t("media.open", { what: label })} onClick={() => setLarge(true)}>
          <img src={src} alt={label} referrerPolicy="no-referrer" decoding="async" loading="lazy"
            onLoad={({ currentTarget: image }) => {
              const ratio = image.naturalWidth / image.naturalHeight;
              setWidth(ratio && Number.isFinite(ratio) ? `min(${image.naturalWidth}px, ${52 * ratio}vh, ${440 * ratio}px)` : "300px");
            }} onError={() => setFailed(true)} />
        </button>
      )}
      {action}
      {large && src && <Dialog portal className="att-preview" label={label} onClose={() => setLarge(false)}>
        <div className="att-toolbar">
          <div className="att-title"><b>{label}</b></div>
          {download}
          <button type="button" className="ix" aria-label={t("common.close")} onClick={() => setLarge(false)}><X size={18} /></button>
        </div>
        <div className="att-stage">
          {failed ? <div className="att-unavailable">{error}</div> : <ImagePreview src={src} name={label} onError={() => setFailed(true)} />}
        </div>
      </Dialog>}
    </span>
  );
}

function RemoteImage({ node }: { node: Extract<Inline, { t: "img" }> }) {
  const [attempt, retry] = useState(0);
  let url: URL;
  try {
    url = new URL(node.href);
  } catch {
    return node.alt || t("msg.image");
  }
  if (!/^https?:$/.test(url.protocol) || url.username || url.password) return node.alt || t("msg.image");
  const label = node.alt || t("msg.image");
  const link = <a className="mdimg" href={url.href} title={url.href} target="_blank" rel="noreferrer noopener">
    {label}<ExternalLink size={13} aria-label={t("msg.openImage")} />
  </a>;
  if (localHost(url.hostname)) return link;
  if (!attempt) return (
    <span className="mdremote">
      <button type="button" className="mdimg" onClick={() => retry(1)}><ImageIcon size={15} />{t("msg.loadImage", { host: url.host })}</button>
      {link}
    </span>
  );
  return <Photo key={attempt} src={url.href} label={label} action={link} retry={() => retry(attempt + 1)} />;
}

export default function MarkdownAsset({ node }: { node: Extract<Inline, { t: "file" | "img" }> }) {
  return node.t === "file" ? <ReplyFile node={node} /> : <RemoteImage key={node.href} node={node} />;
}
