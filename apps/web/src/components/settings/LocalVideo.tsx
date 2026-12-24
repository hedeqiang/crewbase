import { Film, X } from "lucide-react";
import { useEffect, useState } from "react";
import { api } from "../../api";
import { getLang, t, type Key } from "../../i18n";
import { errMsg } from "../../lib/errors";
import { usePolling } from "../../lib/usePolling";
import { refreshModels, toastError } from "../../store";
import { Dialog } from "../Dialog";
import { Row } from "./Head";

const labels = {
  engine: "ltx.engine", deps: "ltx.deps", weights: "ltx.weights", starting: "ltx.starting",
  running: "ltx.running", stopping: "ltx.stopping", external: "ltx.external", busy: "ltx.busy",
} satisfies Record<string, Key>;

type Status = { phase: "idle" | keyof typeof labels; failed?: keyof typeof labels; installed: boolean; uv: boolean; downloaded: number };
const path = "/api/video/local";
const total = 16_128_585_516;

export function LocalVideo() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" className="btn" onClick={() => setOpen(true)}>
        <Film size={14} />{t("ltx.title")}
      </button>
      {open && <VideoDialog onClose={() => setOpen(false)} />}
    </>
  );
}

function VideoDialog({ onClose }: { onClose: () => void }) {
  const [source, setSource] = useState(getLang() === "zh" ? "modelscope" : "huggingface");
  const [s, set] = useState<Status>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  usePolling(async () => {
    try {
      set(await api<Status>("GET", path));
      setError("");
    } catch (e) {
      setError(errMsg(e));
    }
  }, 2000, { enabled: !busy });
  const phase = s?.phase;
  useEffect(() => {
    if (phase === "running" || phase === "idle" || phase === "external") void refreshModels();
  }, [phase]);
  async function act(action: "install" | "start" | "stop") {
    setBusy(true);
    try {
      set(await api<Status>("POST", path, { action, source }));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  }
  const idle = phase === "idle";
  const install = idle && !s?.installed;
  const managed = phase && !idle && phase !== "external" && phase !== "busy";
  const percent = Math.min(100, Math.floor((s?.downloaded ?? 0) / total * 100));
  return (
    <Dialog onClose={onClose} labelledBy="local-video-title" portal>
      <div className="mhd">
        <h3 id="local-video-title">{t("ltx.title")}</h3>
        <button className="ix" type="button" aria-label={t("common.close")} onClick={onClose}><X size={15} /></button>
      </div>
      <div className="mbd">
        <Row title="LTX-Video 2B Distilled" desc={t("ltx.desc")}>
          <span role="status" className="small">{!phase ? t("common.loading") : phase === "idle" ? t(s?.installed ? "ltx.stopped" : "ltx.absent") : t(labels[phase])}</span>
        </Row>
        {error && <p role="alert">{error}</p>}
        {idle && s?.failed && <p role="alert">{t("ltx.failed", { stage: t(labels[s.failed]) })}</p>}
        {install && (
          <>
            <p className="small">{t("ltx.size")} <a href="https://huggingface.co/Lightricks/LTX-Video" target="_blank" rel="noreferrer">{t("ltx.license")}</a></p>
            {s?.uv ? (
              <Row title={t("ltx.source")}>
                <select className="inp" aria-label={t("ltx.source")} value={source} onChange={(e) => setSource(e.target.value)}>
                  <option value="modelscope">ModelScope</option>
                  <option value="huggingface">Hugging Face</option>
                </select>
              </Row>
            ) : <p className="small"><a href="https://docs.astral.sh/uv/getting-started/installation/" target="_blank" rel="noreferrer">{t("ltx.uv")}</a></p>}
          </>
        )}
        {phase === "weights" && <Row title={percent === 100 ? t("ltx.verify") : percent + "%"}><progress aria-label={t("ltx.weights")} value={percent} max={100} /></Row>}
        {(phase === "running" || phase === "external") && <p className="small">{t("ltx.example")}</p>}
        {phase === "running" && <p className="small">{t("ltx.interrupt")}</p>}
        {phase === "busy" && <p className="small">{t("ltx.port")}</p>}
        {managed && phase !== "running" && <p className="small">{t("ltx.background")}</p>}
        <div className="mft">
          <button className="btn" type="button" onClick={onClose}>{t("common.close")}</button>
          {idle && <button className="btn pri" type="button" disabled={busy || (install && !s?.uv)} onClick={() => void act(install ? "install" : "start")}>
            {t(install ? (s?.downloaded ? "ltx.resume" : "ltx.install") : "ltx.start")}
          </button>}
          {managed && <button className="btn" type="button" disabled={busy || phase === "stopping"} onClick={() => void act("stop")}>
            {t(phase === "running" ? "ltx.stop" : "common.cancel")}
          </button>}
        </div>
      </div>
    </Dialog>
  );
}
