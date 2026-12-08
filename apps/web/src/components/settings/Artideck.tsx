// Artideck (features/artideck), handled alongside Open Agent Docs and
// Open Artifact: a row under 插件与技能 › 发现 › 应用 opens a dialog to
// install, update, toggle artifacts and Full Workflow; once enabled,
// Settings › Artideck embeds the local Artideck Library in a full pane via
// Crewbase's CSP-rewriting loopback proxy.

import { Skeleton } from "../Skeleton";
import { ExternalLink, Info, Layers, Play, RefreshCw, ShieldCheck, X } from "lucide-react";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { API, openExternal, type ArtideckStatus } from "../../api";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { refreshArtideck, toast } from "../../store";
import { Head, Row } from "../Settings";

const fail = (e: any) => toast(e?.message ?? String(e));
const REPO = "https://github.com/Innei/artideck";

/** Live Artideck status, polled while shown. */
export function useArtideck() {
  const [st, setSt] = useState<ArtideckStatus | null>(null);
  useEffect(() => {
    void API.artideck().then(setSt, () => setSt(null));
    const id = setInterval(() => void API.artideck().then(setSt, () => {}), 4000);
    return () => clearInterval(id);
  }, []);
  return { st, setSt };
}

export function ArtideckIcon({ size = 36 }: { size?: number }) {
  return (
    <span className="adicon adkicon" style={{ width: size, height: size }}>
      <Layers size={Math.round(size * 0.5)} />
    </span>
  );
}

/** Whether the configured Artideck version is installed on disk. */
export const adkInstalled = (st: ArtideckStatus | null) => !!st?.version && st.installed.includes(st.version);

function Body({ st, setSt }: { st: ArtideckStatus; setSt: (s: ArtideckStatus) => void }) {
  const [busy, setBusy] = useState(false);
  const [checked, setChecked] = useState(false);
  const changed = (s: ArtideckStatus) => {
    setSt(s);
    void refreshArtideck();
  };
  const install = async (version?: string) => {
    setBusy(true);
    try {
      const s = await API.installArtideck(version);
      changed(s);
      toast(t("adk.installed", { version: s.version ?? "" }));
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };
  const check = async () => {
    setBusy(true);
    try {
      const { version } = await API.artideckLatest();
      setSt({ ...st, latest: version });
      setChecked(true);
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };
  const startServer = async () => {
    setBusy(true);
    try {
      const s = await API.startArtideck();
      changed(s);
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };
  const installing = busy || !!st.busy;
  const has = adkInstalled(st);
  const newer = has && st.latest && st.latest !== st.version ? st.latest : "";
  const openUrl = st.externalUrl || st.homeUrl;

  return (
    <>
      <div className="sbox">
        <Row title={t("adk.node")} desc={st.node.ok ? t("adk.nodeOk", { version: st.node.version ?? "", path: st.node.path ?? "" }) : (st.node.problem ?? "")}>
          {!st.node.ok && <span className="dot err" />}
        </Row>
        <Row title={t("adk.runtime")} desc={has ? t("adk.runtimeAt", { version: st.version! }) : t("adk.runtimeNone")}>
          {installing ? (
            <span className="small muted">{t("adk.installing")}</span>
          ) : !has ? (
            <button className="btn sm pri" type="button" disabled={!st.node.ok} onClick={() => void install()}>
              {t("adk.install")}
            </button>
          ) : newer ? (
            <button className="btn sm pri" type="button" onClick={() => void install(newer)}>
              {t("adk.update", { version: newer })}
            </button>
          ) : checked ? (
            <span className="small muted">{t("adk.upToDate")}</span>
          ) : (
            <button className="btn sm" type="button" onClick={() => void check()}>
              <RefreshCw size={13} />
              {t("adk.check")}
            </button>
          )}
        </Row>
        {has && (
          <Row title={t("adk.switch")} desc={t(st.enabled ? "adk.switchOn" : "adk.switchOff")}>
            <button className="tg" type="button" role="switch" aria-checked={st.enabled} aria-label={t("adk.switch")} onClick={() => void API.setArtideck(!st.enabled).then(changed, fail)} />
          </Row>
        )}
        {has && st.enabled && (
          <Row title={t("adk.workflow")} desc={t(st.workflow ? "adk.workflowOn" : "adk.workflowOff")}>
            <button className="tg" type="button" role="switch" aria-checked={st.workflow} aria-label={t("adk.workflow")} onClick={() => void API.setArtideckWorkflow(!st.workflow).then(changed, fail)} />
          </Row>
        )}
        {has && st.enabled && (
          <Row
            title={t("adk.status")}
            desc={
              st.running
                ? st.artifacts > 0
                  ? t("adk.runningArtifacts", { version: st.serverVersion ?? st.version ?? "", n: String(st.artifacts) })
                  : t("adk.running", { version: st.serverVersion ?? st.version ?? "" })
                : st.error
                  ? t("adk.down", { error: st.error })
                  : t("adk.starting")
            }
          >
            {!st.running && !installing ? (
              <button className="btn sm" type="button" onClick={() => void startServer()}>
                <Play size={12} />
                {t("adk.startNow")}
              </button>
            ) : (
              <span className={"dot " + (st.running ? "ok" : st.error ? "err" : "wait")} />
            )}
          </Row>
        )}
        {st.running && openUrl && (
          <Row title={t("adk.library")} desc={t("adk.libraryDesc")}>
            <button className="btn sm" type="button" onClick={() => openExternal(openUrl)}>
              <ExternalLink size={13} />
              {t("adk.open")}
            </button>
          </Row>
        )}
        <Row title={t("adk.home")} desc={st.home}>
          {null}
        </Row>
      </div>

      <div className="vsec">{t("adk.how")}</div>
      <div className="box cusafe">
        <Info size={16} className="muted" />
        <ul>
          <li>{t("adk.how1")}</li>
          <li>{t("adk.how2")}</li>
          <li>{t("adk.how3")}</li>
          <li>{t("adk.how4")}</li>
        </ul>
      </div>
      <p className="small muted cufoot">
        <ShieldCheck size={13} style={{ verticalAlign: "-2px", marginRight: 4 }} />
        {t("adk.safe")}
      </p>
    </>
  );
}

/** 插件与技能 › 发现 › 应用 › Artideck. */
export function ArtideckDialog({ onClose }: { onClose: () => void }) {
  const { st, setSt } = useArtideck();
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", k);
    return () => window.removeEventListener("keydown", k);
  }, [onClose]);
  return createPortal(
    <>
      <div className="scrim" onClick={onClose} />
      <div className="modal mkdlg addlg oadlg" role="dialog" aria-modal="true" aria-labelledby="adkTitle">
        <div className="mhd">
          <ArtideckIcon size={32} />
          <h3 id="adkTitle">Artideck</h3>
          <button className="ix" type="button" aria-label={t("common.close")} onClick={onClose}>
            <X size={14} />
          </button>
        </div>
        <div className="mbd">
          <p className="small addesc">
            {t("adk.desc")}{" "}
            <button className="linkbtn" type="button" onClick={() => openExternal(REPO)}>
              GitHub
            </button>
          </p>
          {st ? <Body st={st} setSt={setSt} /> : <Skeleton />}
        </div>
      </div>
    </>,
    document.body,
  );
}

function embeddable(u?: string) {
  if (typeof location === "undefined" || !["127.0.0.1", "localhost", "[::1]", "::1"].includes(location.hostname)) return false;
  if (!u) return false;
  try {
    const parsed = new URL(u);
    return (parsed.protocol === "http:" || parsed.protocol === "https:") && parsed.origin !== location.origin;
  } catch {
    return false;
  }
}

/** 设置 › Artideck: embedded local Artideck Library via Crewbase's loopback proxy. */
export function ArtideckPage() {
  const { st } = useArtideck();
  const [manage, setManage] = useState(false);
  const url = st?.running ? st.homeUrl : undefined;
  const extUrl = st?.running ? st.externalUrl || st.homeUrl : undefined;
  const sub = st
    ? [st.serverVersion && `Artideck ${st.serverVersion}`, st.running ? t("adk.libraryDesc") : st.error ? t("adk.down", { error: st.error }) : t("adk.starting")].filter(Boolean).join(" · ")
    : "";
  return (
    <>
      <Head
        title="Artideck"
        sub={sub}
        right={
          <span className="docshr">
            {extUrl && (
              <button className="btn sm" type="button" onClick={() => openExternal(extUrl)}>
                <ExternalLink size={12} />
                {t("oa.cardBrowser")}
              </button>
            )}
            <button className="btn sm" type="button" onClick={() => setManage(true)}>
              {t("mk2.manage")}
            </button>
          </span>
        }
      />
      <div className="docswrap">
        {!st ? (
          <Skeleton />
        ) : !url ? (
          <div className="docsframe loading small muted">{st.error ? t("adk.down", { error: st.error }) : t("adk.starting")}</div>
        ) : !embeddable(url) ? (
          <div className="docsout">
            <p className="small muted">{t("adk.notHere")}</p>
          </div>
        ) : (
          <iframe className="docsframe" src={url} title="Artideck" allow="clipboard-read; clipboard-write; fullscreen" />
        )}
      </div>
      {manage && <ArtideckDialog onClose={() => setManage(false)} />}
    </>
  );
}
