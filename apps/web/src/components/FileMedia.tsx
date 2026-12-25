import { useState } from "react";
import { AlertCircle, ImageOff } from "lucide-react";
import { useRawFile } from "../api";
import { t } from "../i18n";
import { AttachmentDownload } from "./Attachments";
import { ImagePreview } from "./ImagePreview";
import "../styles/attachment-preview.css";

type FileProps = { agent: string; path: string; kind: "image" | "video"; generated?: boolean };

export function FileMedia(props: FileProps) {
  const [attempt, retry] = useState(0);
  return <MediaContent key={attempt} {...props} retry={() => retry(attempt + 1)} />;
}

function MediaContent({ agent, path, kind, generated, retry }: FileProps & { retry: () => void }) {
  const { url, failed } = useRawFile(agent, path);
  const [broken, setBroken] = useState(false);
  const name = path.split("/").pop() || path;
  const onError = () => setBroken(true);
  if (failed || broken) return (
    <div className="att-unavailable" role="status">
      {kind === "image" ? <ImageOff size={24} /> : <AlertCircle size={24} />}
      {t(kind === "image" ? "msg.imageFailed" : "att.unavailable")}
      <button type="button" className="btn sm" onClick={(e) => {
        e.currentTarget.closest<HTMLElement>('[role="dialog"]')?.focus({ preventScroll: true });
        retry();
      }}>{t("common.retry")}</button>
    </div>
  );
  if (!url) return <span className="spin" role="status" aria-label={t("common.loading")} />;
  if (kind === "image") return <ImagePreview src={url} name={name} onError={onError} />;
  const video = <video className={generated ? "mediavid" : undefined} src={url} controls preload="metadata" playsInline
    aria-label={generated ? t("media.video") : name} onError={onError} />;
  if (!generated) return video;
  return (
    <div className="mvideo">
      {video}
      <AttachmentDownload agent={agent} path={path} local={url.startsWith("blob:") ? url : undefined} name={name} className="mvbtn" />
    </div>
  );
}
