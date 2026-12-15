import { ExternalLink, Layers, Play, RefreshCw, Shapes, X } from "lucide-react";
import { useRef, useState } from "react";
import { API, installedVersion, openExternal, type ArtideckStatus, type OpenArtifactStatus } from "../../api";
import { t } from "../../i18n";
import { usePolling } from "../../lib/usePolling";
import { toast, toastError, updateArtifactApp, type ArtifactApp } from "../../store";
import { Dialog } from "../Dialog";
import { Head, Row } from "../Settings";
import { Skeleton } from "../Skeleton";

const apps = {
  artideck: {
    key: "adk", name: "Artideck", icon: Layers, repo: "https://github.com/Innei/artideck",
    latest: API.artideckLatest, install: API.installArtideck, enable: API.setArtideck,
  },
  openArtifact: {
    key: "oa", name: "Open Artifact", icon: Shapes, repo: "https://github.com/openartifactsai/open-artifacts",
    latest: API.openArtifactLatest, install: API.installOpenArtifact, enable: API.setOpenArtifact,
  },
} as const;

type Status = ArtideckStatus | OpenArtifactStatus;
type App = ReturnType<typeof useArtifactApp>;

// The page or market owns the poll. Its dialog shares the same snapshot.
export function useArtifactApp(id: ArtifactApp, ms = 4000) {
  const [st, setSt] = useState<Status | null>(null);
  const revision = useRef(0);
  const changed = (status: Status) => {
    revision.current++;
    setSt(status);
    updateArtifactApp(id, status);
  };
  usePolling(async () => {
    const before = revision.current;
    const status = await API[id]();
    if (before === revision.current) changed(status);
  }, ms);
  return { ...apps[id], st, changed };
}

export function ArtifactIcon({ app, size = 36 }: { app: App; size?: number }) {
  const Icon = app.icon;
  return (
    <span className={app.key === "oa" ? "adicon oaicon" : "adicon adkicon"} style={{ width: size, height: size }}>
      <Icon size={Math.round(size * 0.5)} />
    </span>
  );
}

function running(st: Status) {
  if ("workflow" in st) {
    const version = st.serverVersion ?? st.version ?? "";
    return st.artifacts > 0 ? t("adk.runningArtifacts", { version, n: String(st.artifacts) }) : t("adk.running", { version });
  }
  const daemon = st.daemon ?? "";
  return st.sessions > 0 ? t("oa.runningSessions", { daemon, n: String(st.sessions) }) : t("oa.running", { daemon });
}

function Controls({ app, st }: { app: App; st: Status }) {
  const { key, changed } = app;
  const [pending, setPending] = useState<"install" | "check" | "toggle" | null>(null);
  const [checked, setChecked] = useState<string>();
  const installing = pending === "install" || !!st.busy;
  const busy = !!pending || !!st.busy;
  const version = installedVersion(st);
  const latest = checked ?? st.latest;
  const newer = version && latest !== version ? latest : undefined;
  const openUrl = "workflow" in st ? st.externalUrl || st.homeUrl : st.homeUrl;

  async function run(action: "install" | "check" | "toggle", request: () => Promise<Status | { version: string }>) {
    if (busy) return;
    setPending(action);
    try {
      const next = await request();
      if ("node" in next) {
        changed(next);
        if (action === "install") {
          setChecked(undefined);
          toast(t(`${key}.installed`, { version: next.version ?? "" }));
        }
      } else {
        setChecked(next.version);
      }
    } catch (e) {
      toastError(e);
    } finally {
      setPending(null);
    }
  }

  return (
    <div className="sbox">
      <Row title={t("artifact.node")} desc={st.node.ok ? t("artifact.nodeOk", { version: st.node.version ?? "", path: st.node.path ?? "" }) : (st.node.problem ?? "")}>
        {!st.node.ok && <span className="dot err" />}
      </Row>
      <Row title={t("artifact.runtime")} desc={version ? t("artifact.runtimeAt", { version }) : t(`${key}.runtimeNone`)}>
        {installing ? (
          <span className="small muted">{t("artifact.installing")}</span>
        ) : !version || newer ? (
          <button className="btn sm pri" type="button" disabled={busy || !st.node.ok} onClick={() => void run("install", () => app.install(newer))}>
            {newer ? t("artifact.update", { version: newer }) : t("artifact.install")}
          </button>
        ) : checked ? (
          <span className="small muted">{t("artifact.upToDate")}</span>
        ) : (
          <button className="btn sm" type="button" disabled={busy} onClick={() => void run("check", app.latest)}>
            <RefreshCw size={13} />
            {t("artifact.check")}
          </button>
        )}
      </Row>
      {version && (
        <Row title={t("artifact.switch")} desc={t(st.enabled ? `${key}.switchOn` : `${key}.switchOff`)}>
          <button className="tg" type="button" role="switch" disabled={busy} aria-checked={st.enabled} aria-label={t("artifact.switch")} onClick={() => void run("toggle", () => app.enable(!st.enabled))} />
        </Row>
      )}
      {version && st.enabled && "workflow" in st && (
        <Row title={t("adk.workflow")} desc={t(st.workflow ? "adk.workflowOn" : "adk.workflowOff")}>
          <button className="tg" type="button" role="switch" disabled={busy} aria-checked={st.workflow} aria-label={t("adk.workflow")} onClick={() => void run("toggle", () => API.setArtideckWorkflow(!st.workflow))} />
        </Row>
      )}
      {version && st.enabled && (
        <Row
          title={t(`${key}.status`)}
          desc={st.running ? running(st) : st.error ? t("artifact.down", { error: st.error }) : t(`${key}.starting`)}
        >
          {"workflow" in st && !st.running && !installing ? (
            <button className="btn sm" type="button" disabled={busy} onClick={() => void run("toggle", API.startArtideck)}>
              <Play size={12} />
              {t("adk.startNow")}
            </button>
          ) : (
            <span className={"dot " + (st.running ? "ok" : st.error ? "err" : "wait")} />
          )}
        </Row>
      )}
      {st.running && openUrl && (
        <Row title={t("artifact.library")} desc={t(`${key}.libraryDesc`)}>
          <button className="btn sm" type="button" onClick={() => openExternal(openUrl)}>
            <ExternalLink size={13} />
            {t("artifact.open")}
          </button>
        </Row>
      )}
      <Row title={t(`${key}.home`)} desc={st.home}>
        {null}
      </Row>
    </div>
  );
}

export function ArtifactDialog({ app, onClose }: { app: App; onClose: () => void }) {
  return (
    <Dialog portal onClose={onClose} className="mkdlg addlg oadlg" label={app.name}>
      <div className="mhd">
        <ArtifactIcon app={app} size={32} />
        <h3>{app.name}</h3>
        <button className="ix" type="button" aria-label={t("common.close")} onClick={onClose}>
          <X size={14} />
        </button>
      </div>
      <div className="mbd">
        <p className="small addesc">
          {t(`${app.key}.desc`)}{" "}
          <button className="linkbtn" type="button" onClick={() => openExternal(app.repo)}>
            GitHub
          </button>
        </p>
        {app.st ? <Controls app={app} st={app.st} /> : <Skeleton />}
      </div>
    </Dialog>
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

export function ArtifactPage({ id }: { id: ArtifactApp }) {
  const app = useArtifactApp(id);
  const { key, st, name } = app;
  const [manage, setManage] = useState(false);
  const url = st?.running ? st.homeUrl : undefined;
  const extUrl = st?.running && "workflow" in st ? st.externalUrl || url : url;
  const server = st && ("workflow" in st ? st.serverVersion : st.daemon);
  const sub = st
    ? [server && `${name} ${server}`, st.running ? t(`${key}.libraryDesc`) : st.error ? t("artifact.down", { error: st.error }) : t(`${key}.starting`)].filter(Boolean).join(" · ")
    : "";
  return (
    <>
      <Head
        title={name}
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
          <div className="docsframe loading small muted">{st.error ? t("artifact.down", { error: st.error }) : t(`${key}.starting`)}</div>
        ) : !embeddable(url) ? (
          <div className="docsout">
            <p className="small muted">{t(`${key}.notHere`)}</p>
          </div>
        ) : (
          <iframe className="docsframe" src={url} title={name} allow="clipboard-read; clipboard-write; fullscreen" />
        )}
      </div>
      {manage && <ArtifactDialog app={app} onClose={() => setManage(false)} />}
    </>
  );
}
