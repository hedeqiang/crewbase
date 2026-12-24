import { useEffect, useRef, useState } from "react";
import { Copy, Download, Film, HardDrive, Play, RefreshCw, Square } from "lucide-react";
import { api, ApiError, mobile, type ModelInfo, type ProviderView } from "../../api";
import { copyText } from "../../clipboard";
import { getLang, t, type Key } from "../../i18n";
import { connected, installing, type ComfyStatus } from "../../lib/comfyUI";
import { errMsg } from "../../lib/errors";
import { usePolling } from "../../lib/usePolling";
import { refreshModels, toast, toastError } from "../../store";
import { viaRelay } from "../../tunnel";
import { ProviderMark } from "../ProviderMark";
import { Switch } from "./Switch";

const labels = {
  engine: "ltx.engine", deps: "ltx.deps", weights: "ltx.weights", starting: "ltx.starting",
  running: "ltx.running", stopping: "ltx.stopping", external: "ltx.external", busy: "ltx.busy",
} satisfies Record<Exclude<ComfyStatus["phase"], "idle">, Key>;

type Action = "install" | "start" | "stop";
const path = "/api/video/local";
const percent = (s: ComfyStatus) => Math.min(100, Math.floor(s.downloaded / s.totalBytes * 100));

export function comfyLabel(s: ComfyStatus) {
  if (s.phase === "idle") return t(s.installed ? "ltx.stopped" : s.downloaded ? "ltx.paused" : "ltx.absent");
  if (s.phase === "weights") return percent(s) === 100 ? t("ltx.verify") : t("ltx.weights") + " " + percent(s) + "%";
  return t(labels[s.phase]);
}

export function useComfyUI(owner: boolean, visible: boolean, selected: boolean) {
  const [status, setStatus] = useState<ComfyStatus>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [unsupported, setUnsupported] = useState(false);
  const local = owner && !viaRelay() && !mobile();
  const phase = status?.phase;
  const active = phase && (installing(phase) || phase === "starting" || phase === "stopping");
  const seq = useRef(0);
  const refresh = usePolling(async () => {
    const request = ++seq.current;
    try {
      const next = await api<ComfyStatus>("GET", path);
      if (request !== seq.current) return;
      setStatus(next);
      setError("");
    } catch (e) {
      if (request !== seq.current) return;
      if (e instanceof ApiError && (e.status === 403 || e.status === 404)) {
        setUnsupported(true);
        setStatus(undefined);
        return;
      }
      setError(errMsg(e));
      throw e;
    }
  }, active ? 1500 : selected ? 10_000 : 60_000, { enabled: local && visible && !busy && !unsupported });

  const previous = useRef(phase);
  useEffect(() => {
    if (previous.current && phase && connected(previous.current) !== connected(phase)) void refreshModels();
    previous.current = phase;
  }, [phase]);

  async function act(action: Action, source?: string) {
    ++seq.current;
    setBusy(true);
    try {
      setStatus(await api<ComfyStatus>("POST", path, { action, source }));
      setError("");
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  }
  return { status: local ? status : undefined, act, busy, error, refresh };
}

function size(bytes: number) {
  return bytes >= 1e9 ? (bytes / 1e9).toFixed(1) + " GB" : Math.ceil(bytes / 1e6) + " MB";
}

export function ComfyUIDetail({ provider, manager, status: s, swBusy, onFlip }: {
  provider: ProviderView;
  manager: ReturnType<typeof useComfyUI>;
  status: ComfyStatus;
  swBusy: string | null;
  onFlip: (model: ModelInfo) => Promise<void>;
}) {
  const [source, setSource] = useState(getLang() === "zh" ? "modelscope" : "huggingface");
  const { busy, error, act, refresh } = manager;
  const online = connected(s.phase);
  const model = online ? provider.models.find((m) => m.id === s.model) : undefined;
  const managedFiles = s.installed && s.phase !== "external";
  const setup = s.phase === "idle" && !s.installed;
  const inProgress = installing(s.phase);
  const partial = !s.installed && s.downloaded > 0 && (setup || inProgress);
  const showProgress = partial || s.phase === "weights";
  const working = inProgress || s.phase === "starting" || s.phase === "stopping";
  const failed = s.phase === "idle" && s.failed && s.failed !== "idle" ? s.failed : undefined;
  const label = comfyLabel(s);

  return (
    <div className="pvd">
      <div className="pvd-shell">
        <section className="pvd-hero">
          <div className="pvd-hero-top">
            <ProviderMark provider={provider.id} size={44} />
            <div className="pvd-hero-id">
              <div className="pvd-hero-title">
                <h3>ComfyUI</h3>
                <span role="status" className={"pill sm" + (online ? " ok" : s.phase === "busy" ? " amber" : "")}>{label}</span>
              </div>
              <div className="pvd-hero-sub">
                <button type="button" className="comfy-address" title={s.endpoint}
                  onClick={() => void copyText(s.endpoint).then((ok) => toast(ok ? t("pvd.endpointCopied") : t("msg.copyFailed")))}>
                  <span className="mono">{s.endpoint}</span><Copy size={12} />
                </button>
              </div>
            </div>
            <div className="pvd-hero-acts">
              {s.phase === "idle" && s.installed && (
                <button type="button" className="btn sm pri" disabled={busy} onClick={() => void act("start")}>
                  <Play size={13} />{t("ltx.start")}
                </button>
              )}
              {(s.phase === "running" || working) && (
                <button type="button" className="btn sm" disabled={busy || s.phase === "stopping"} onClick={() => void act("stop")}>
                  <Square size={12} />{t(s.phase === "running" ? "ltx.stop" : "common.cancel")}
                </button>
              )}
              {!working && (
                <button type="button" className="btn sm" disabled={busy} onClick={() => { refresh(); void refreshModels(); }}>
                  <RefreshCw size={13} />{t("pvd.refresh")}
                </button>
              )}
            </div>
          </div>
          {error && <div className="confirmbar errbar" role="alert">{error}</div>}
          {failed && <div className="confirmbar errbar" role="alert">{t("ltx.failed", { stage: t(labels[failed]) })}</div>}
          {s.phase === "busy" && <div className="confirmbar" role="alert">{t("ltx.port")}</div>}
          <div className="pvd-conn comfy-model">
            <Film size={18} />
            <div className="comfy-description">
              <b>{s.modelName}</b>
              <span>{t("ltx.desc")} · 360p / 720p</span>
            </div>
            {!showProgress && (
              <span className="comfy-size" title={t(managedFiles ? "ltx.used" : "ltx.sizeLabel")}>
                <HardDrive size={14} />{size(managedFiles ? s.downloaded : s.totalBytes)}
              </span>
            )}
            {model && (
              <Switch checked={model.enabled !== false} disabled={busy || swBusy === model.id} aria-label={s.modelName}
                title={t(model.enabled === false ? "set.modelOffTitle" : "set.modelOnTitle")} onToggle={() => onFlip(model)} />
            )}
          </div>
          {showProgress && (
            <div className="comfy-progress">
              <div className="meter" role="progressbar" aria-label={t("ltx.weights")} aria-valuenow={percent(s)}>
                <i style={{ width: percent(s) + "%" }} />
              </div>
              <span>{size(s.downloaded)} / {size(s.totalBytes)}</span>
            </div>
          )}
          {setup && (
            <>
              <div className="small muted comfy-license">{t("ltx.size")} <a href="https://huggingface.co/Lightricks/LTX-Video" target="_blank" rel="noreferrer">{t("ltx.license")}</a></div>
              {s.uv ? (
                <div className="comfy-setup">
                  <label>{t("ltx.source")}
                    <select className="fi sm" value={source} onChange={(e) => setSource(e.target.value)}>
                      <option value="modelscope">ModelScope</option>
                      <option value="huggingface">Hugging Face</option>
                    </select>
                  </label>
                  <button className="btn sm pri" type="button" disabled={busy} onClick={() => void act("install", source)}>
                    <Download size={14} />{t(partial ? "ltx.resume" : "ltx.install")}
                  </button>
                </div>
              ) : <a className="small" href="https://docs.astral.sh/uv/getting-started/installation/" target="_blank" rel="noreferrer">{t("ltx.uv")}</a>}
            </>
          )}
          {inProgress && <div className="small muted">{t("ltx.background")}</div>}
          {s.phase === "running" && <div className="small muted">{t("ltx.interrupt")}</div>}
          {s.phase === "external" && <div className="small muted">{t("ltx.externalNote")}</div>}
        </section>
        {online && model && model.enabled !== false && <span className="small muted">{t("ltx.example")}</span>}
      </div>
    </div>
  );
}
