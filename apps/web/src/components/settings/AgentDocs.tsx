import "../../styles/11-library.css";
// Open Agent Docs (features/agentdocs): a self-hosted document server where
// people and agents write pages together. Connected once with its address
// and an admin agent token; every agent then gets its own identity there,
// and comments that @mention one become its tasks.

import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { Check, ExternalLink, FileText, Home, Maximize2, RefreshCw, X } from "lucide-react";
import { API, openExternal, type AgentDocsStatus } from "../../api";
import { getLang, t } from "../../i18n";
import { isComposing } from "../../ime";
import { docsEmbeddable, openSettings, refreshAgentDocs, setState, toast, useStore } from "../../store";
import { Head } from "../Settings";
import { confirmDialog } from "../Confirm";

const REPO = "https://github.com/kadaliao/open-agent-artifacts";

export function useAgentDocs() {
  const [st, setSt] = useState<AgentDocsStatus | null>(null);
  const load = () => API.agentDocs().then(setSt, () => setSt(null));
  useEffect(() => {
    void load();
  }, []);
  return { st, setSt, load };
}

export function AgentDocsIcon({ size = 36 }: { size?: number }) {
  return (
    <span className="adicon" style={{ width: size, height: size }}>
      <FileText size={Math.round(size * 0.5)} />
    </span>
  );
}

/** The card's dialog: connect, or the connection's state. */
export function AgentDocsDialog({ st, onClose, onChanged }: { st: AgentDocsStatus | null; onClose: () => void; onChanged: (s: AgentDocsStatus) => void }) {
  const agents = useStore((s) => s.agents);
  const [url, setUrl] = useState(st?.settings.url || "http://127.0.0.1:8848");
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [mode, setMode] = useState<"local" | "remote">(st?.local?.supported === false ? "remote" : "local");
  const [email, setEmail] = useState(st?.local?.email || "");
  const [password, setPassword] = useState("");
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isComposing(e)) return;
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", k);
    return () => window.removeEventListener("keydown", k);
  }, [onClose]);
  const connected = !!st?.connected;
  const run = async (fn: () => Promise<AgentDocsStatus>, ok?: string) => {
    setBusy(true);
    setErr(null);
    try {
      const s = await fn();
      onChanged(s);
      if (ok) toast(ok);
    } catch (e: any) {
      setErr(e?.message ?? String(e));
    } finally {
      setBusy(false);
    }
  };
  const nameOf = (id: string) => agents[id]?.name ?? id;
  const docsURL = st?.settings.url;

  return createPortal(
    <>
      <div className="scrim" onClick={onClose} />
      <div className="modal mkdlg addlg" role="dialog" aria-modal="true" aria-labelledby="adTitle">
        <div className="mhd">
          <AgentDocsIcon size={32} />
          <h3 id="adTitle">Open Agent Artifacts</h3>
          <button className="ix" type="button" aria-label={t("common.close")} onClick={onClose}>
            <X size={14} />
          </button>
        </div>
        <div className="mbd">
          <p className="small addesc">{t("ad.desc")}</p>
          {!connected ? (
            <>
              <div className="seg admode">
                <button type="button" aria-pressed={mode === "local"} disabled={st?.local?.supported === false} onClick={() => setMode("local")}>
                  {t("ad.modeLocal")}
                </button>
                <button type="button" aria-pressed={mode === "remote"} onClick={() => setMode("remote")}>
                  {t("ad.modeRemote")}
                </button>
              </div>
              {mode === "local" ? (
                <>
                  <p className="small muted">{t("ad.localDesc", { v: st?.local?.release ?? "" })}</p>
                  <label className="fl">{t("ad.email")}</label>
                  <input className="fi sm" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" autoComplete="username" />
                  <label className="fl">{t("ad.password")}</label>
                  <input className="fi sm" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={t("ad.passwordPh")} autoComplete="new-password" />
                  <p className="small muted">{t("ad.localNote")}</p>
                  {busy && <p className="small adstep"><span className="spin sm" /> {t("ad.starting")}</p>}
                  {err && <div className="ferr">{err}</div>}
                  <div className="acts">
                    <button className="btn pri" type="button" disabled={busy || !email.includes("@") || password.length < 8} onClick={() => run(() => API.startAgentDocs({ email, password }), t("ad.started"))}>
                      {busy ? t("ad.connecting") : t("ad.start")}
                    </button>
                    <button className="btn ghost" type="button" onClick={onClose}>
                      {t("common.cancel")}
                    </button>
                  </div>
                </>
              ) : (
                <>
                  <ol className="adsteps small">
                    <li>
                      {t("ad.step1")}{" "}
                      <button className="linkbtn" type="button" onClick={() => openExternal(REPO + "#run-it")}>
                        {t("ad.howToRun")}
                      </button>
                    </li>
                    <li>{t("ad.step2")}</li>
                    <li>{t("ad.step3")}</li>
                  </ol>
                  <label className="fl">{t("ad.url")}</label>
                  <input className="fi sm mono" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="http://127.0.0.1:8848" />
                  <label className="fl">{t("ad.token")}</label>
                  <input className="fi sm mono" type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder="oad_…" autoComplete="off" />
                  <p className="small muted">{t("ad.tokenNote")}</p>
                  {err && <div className="ferr">{err}</div>}
                  <div className="acts">
                    <button className="btn pri" type="button" disabled={busy || !url.trim() || !token.trim()} onClick={() => run(() => API.connectAgentDocs({ url, token }), t("ad.connected"))}>
                      {busy ? t("ad.connecting") : t("mk2.connect")}
                    </button>
                    <button className="btn ghost" type="button" onClick={onClose}>
                      {t("common.cancel")}
                    </button>
                  </div>
                </>
              )}
            </>
          ) : (
            <>
              <div className="adconn">
                <span className="pill ok">
                  <Check size={11} />
                  {t("ad.connectedTo", { ws: st!.settings.workspaceName || st!.settings.workspace })}
                </span>
                <span className="adurl">
                  <span className="mono small muted">{docsURL}</span>
                  {docsURL && (
                    <button className="ix" type="button" title={t("ad.open")} aria-label={t("ad.open")} onClick={() => openExternal(docsURL)}>
                      <ExternalLink size={13} />
                    </button>
                  )}
                </span>
                {st!.local?.running && <span className="pill sm">{t("ad.runByCrewbase")}</span>}
                {st!.local?.version && <span className="mkver">{st!.local.version}</span>}
              </div>
              {st!.local?.email && <p className="small muted" style={{ margin: "4px 0 0" }}>{t("ad.signInAs", { email: st!.local.email })}</p>}
              {st!.local?.running && <p className="small muted" style={{ margin: "2px 0 0" }}>{t("ad.autoUpdate")}</p>}
              {st!.needsAdmin ? (
                <Repair managed={!!st!.local?.running || !!st!.local?.email} email={st!.local?.email} busy={busy} onRepair={(b) => run(() => API.repairAgentDocs(b), t("ad.repaired"))} />
              ) : (
                (st!.error || st!.local?.error) && <div className="ferr">{st!.error || st!.local?.error}</div>
              )}
              <div className="psec2 psec2r">
                <span>{t("ad.identities", { n: st!.identities.length })}</span>
                <button className="ix" type="button" title={t("ad.sync")} aria-label={t("ad.sync")} disabled={busy} onClick={() => run(() => API.syncAgentDocs())}>
                  <RefreshCw size={13} />
                </button>
              </div>
              <p className="small muted" style={{ marginTop: 0 }}>
                {t("ad.identitiesDesc")}
              </p>
              <div className="adids">
                {st!.identities.map((x) => (
                  <div key={x.agent} className="adid">
                    <b>{nameOf(x.agent)}</b>
                    <span className="small muted">
                      {t("ad.signsAs")} <code>@{x.name}</code>
                    </span>
                  </div>
                ))}
                {st!.identities.length === 0 && <p className="small muted">{t("ad.noIdentities")}</p>}
              </div>
              <label className="adwake">
                <input type="checkbox" checked={st!.settings.wake} disabled={busy} onChange={(e) => run(() => API.patchAgentDocs({ wake: e.target.checked }))} />
                <span>
                  <b>{t("ad.wake")}</b>
                  <span className="small muted">{t("ad.wakeDesc")}</span>
                </span>
              </label>
              {st!.woken > 0 && <p className="small muted">{t("ad.woken", { n: st!.woken })}</p>}
              {err && <div className="ferr">{err}</div>}
              <div className="acts">
                <button
                  className="btn dng sm"
                  type="button"
                  disabled={busy}
                  onClick={async () => {
                    if (!(await confirmDialog({ text: t("ad.disconnectConfirm"), danger: true, ok: t("mk2.disconnect") }))) return;
                    void run(() => API.disconnectAgentDocs(), t("ad.disconnected"));
                  }}
                >
                  {t("mk2.disconnect")}
                </button>
              </div>
            </>
          )}
        </div>
      </div>
    </>,
    document.body,
  );
}

// ---------------------------------------------------------------- inside Crewbase

/** The docs URL with the theme and language of the app (and embed=1: the
 *  page alone, for a page shown in the panel). Returns "" for unsafe/same-origin URLs. */
function docsSrc(raw: string, page: boolean): string {
  try {
    const u = new URL(raw);
    if (u.protocol !== "http:" && u.protocol !== "https:") return "";
    if (typeof location !== "undefined" && u.origin === location.origin) return "";
    const dark = document.documentElement.dataset.theme ? document.documentElement.dataset.theme === "dark" : window.matchMedia("(prefers-color-scheme: dark)").matches;
    u.searchParams.set("theme", dark ? "dark" : "light");
    u.searchParams.set("lang", getLang() === "en" ? "en" : "zh");
    if (page && /^\/p\//.test(u.pathname)) u.searchParams.set("embed", "1");
    return u.toString();
  } catch {
    return "";
  }
}

/** The docs in an iframe: first signs this browser in (when Crewbase holds
 *  the session), then loads. Elsewhere (another host): a link out. */
export function DocsFrame({ src, page = false }: { src: string; page?: boolean }) {
  const [ready, setReady] = useState(false);
  const frameSrc = docsSrc(src, page);
  const embeddable = docsEmbeddable() && !!frameSrc;
  useEffect(() => {
    if (!embeddable) return;
    let live = true;
    API.embedAgentDocs().then(
      () => live && setReady(true),
      () => live && setReady(true), // the page asks to sign in itself
    );
    return () => {
      live = false;
    };
  }, [embeddable]);
  if (!embeddable)
    return (
      <div className="docsout">
        <p className="small muted">{t("adx.notHere")}</p>
        <button className="btn sm" type="button" onClick={() => openExternal(src)}>
          <ExternalLink size={12} />
          {t("ad.open")}
        </button>
      </div>
    );
  if (!ready) return <div className="docsframe loading small muted">{t("common.loading")}</div>;
  return <iframe className="docsframe" src={frameSrc} title="Open Agent Artifacts" allow="clipboard-read; clipboard-write" />;
}

/** 设置 › Open Agent Docs: the whole docs workspace, with its connection. */
export function DocsPage() {
  const docs = useStore((s) => s.agentDocs);
  const ad = useAgentDocs();
  const [manage, setManage] = useState(false);
  // the credential is gone: open the way to fix it straight away
  const broken = !!ad.st?.needsAdmin;
  useEffect(() => {
    if (broken) setManage(true);
  }, [broken]);
  if (!docs)
    return (
      <>
        <Head title="Open Agent Artifacts" />
        <div className="vb">
          <p className="small muted">{t("adx.notConnected")}</p>
        </div>
      </>
    );
  return (
    <>
      <Head
        title="Open Agent Artifacts"
        sub={[docs.workspace, docs.local ? t("ad.runByCrewbase") : docs.url].filter(Boolean).join(" · ")}
        right={
          <span className="docshr">
            <button className="btn sm" type="button" onClick={() => openExternal(docs.url)}>
              <ExternalLink size={12} />
              {t("ad.open")}
            </button>
            <button className="btn sm" type="button" onClick={() => setManage(true)}>
              {t("mk2.manage")}
            </button>
          </span>
        }
      />
      <div className="docswrap">
        <DocsFrame src={docs.url} />
      </div>
      {manage && (
        <AgentDocsDialog
          st={ad.st}
          onClose={() => setManage(false)}
          onChanged={(x) => {
            ad.setSt(x);
            void refreshAgentDocs();
          }}
        />
      )}
    </>
  );
}

/** The right panel's 文档 tab: a docs page an agent linked (or the docs home). */
export function DocsTab() {
  const docs = useStore((s) => s.agentDocs);
  const open = useStore((s) => s.docsOpen);
  if (!docs) return null;
  const src = open ?? docs.url;
  let label = t("adx.home");
  try {
    const u = new URL(src);
    if (u.pathname !== "/" && u.pathname) label = u.pathname;
  } catch {
    /* as is */
  }
  return (
    <div className="docstab">
      <div className="docsbar">
        <span className="mono small muted" title={src}>
          {label}
        </span>
        <span className="sp" />
        {open && (
          <button className="ix" type="button" title={t("adx.home")} aria-label={t("adx.home")} onClick={() => setState({ docsOpen: null })}>
            <Home size={13} />
          </button>
        )}
        <button className="ix" type="button" title={t("adx.full")} aria-label={t("adx.full")} onClick={() => openSettings("docs")}>
          <Maximize2 size={13} />
        </button>
        <button className="ix" type="button" title={t("ad.open")} aria-label={t("ad.open")} onClick={() => openExternal(src)}>
          <ExternalLink size={13} />
        </button>
      </div>
      <DocsFrame key={src} src={src} page />
    </div>
  );
}

/** The vault lost the docs admin token: sign in again (a server Crewbase
 *  runs) or paste a new admin token. Settings and identities stay. */
function Repair({ managed, email, busy, onRepair }: { managed: boolean; email?: string; busy: boolean; onRepair: (b: { password?: string; token?: string }) => void }) {
  const [v, setV] = useState("");
  return (
    <form
      className="adrepair"
      onKeyDown={(e) => {
        if (isComposing(e) && e.key === "Enter") e.preventDefault();
      }}
      onSubmit={(e) => {
        e.preventDefault();
        if (!busy && v.trim()) onRepair(managed ? { password: v } : { token: v.trim() });
      }}
    >
      <b>{t("ad.needsAdmin")}</b>
      <p className="small">{managed ? t("ad.repairPw", { email: email ?? "" }) : t("ad.repairToken")}</p>
      <div className="adrrow">
        <input className="fi" type={managed ? "password" : "text"} autoComplete={managed ? "current-password" : "off"} value={v} placeholder={managed ? t("ad.password") : "oad_…"} onChange={(e) => setV(e.target.value)} />
        <button className="btn pri" type="submit" disabled={busy || !v.trim()}>
          {busy ? <span className="spin sm" /> : null}
          {t("ad.repair")}
        </button>
      </div>
    </form>
  );
}
