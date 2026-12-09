// Lark / Feishu CLI (features/lark): official larksuite/cli managed on the
// host so sandboxed agents can operate Calendar, Messenger, Docs, Drive,
// Base, Sheets, Slides, Tasks, Wiki, Mail, Meetings, Approval, and OKR via
// `lark_cli` + `lark_skill` with Crewbase's native approvals and proxy.
// Configured exclusively inside 插件与技能 › 发现 › 应用 (no extra Settings sidebar item).

import { Skeleton } from "../Skeleton";
import { Check, ExternalLink, Info, KeyRound, LogIn, LogOut, RefreshCw, ShieldCheck, Sparkles, X } from "lucide-react";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import feishuSvg from "../../assets/im/feishu.svg?raw";
import { API, openExternal, type LarkStatus } from "../../api";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { toast } from "../../store";
import { Row } from "../Settings";

const fail = (e: any) => toast(e?.message ?? String(e));
const REPO = "https://github.com/larksuite/cli";

/** Live Lark CLI status, polled while shown. */
export function useLark() {
  const [st, setSt] = useState<LarkStatus | null>(null);
  useEffect(() => {
    void API.lark().then(setSt, () => setSt(null));
    const id = setInterval(() => void API.lark().then(setSt, () => {}), 4000);
    return () => clearInterval(id);
  }, []);
  return { st, setSt };
}

export function LarkIcon({ size = 36 }: { size?: number }) {
  const pad = Math.round(size * 0.14);
  return (
    <span
      className="adicon larkicon"
      aria-hidden
      style={{ width: size, height: size, padding: pad }}
      dangerouslySetInnerHTML={{ __html: feishuSvg }}
    />
  );
}

function Body({ st, setSt }: { st: LarkStatus; setSt: (s: LarkStatus) => void }) {
  const [busy, setBusy] = useState(false);
  const [checked, setChecked] = useState(false);
  const [manualOpen, setManualOpen] = useState(false);
  const [brand, setBrand] = useState<"feishu" | "lark">(st.auth.brand === "lark" ? "lark" : "feishu");
  const [appId, setAppId] = useState(st.auth.appId ?? "");
  const [appSecret, setAppSecret] = useState("");

  const install = async (version?: string) => {
    setBusy(true);
    try {
      const s = await API.installLark(version);
      setSt(s);
      toast(t("lark.installed", { version: s.version ?? "" }));
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const check = async () => {
    setBusy(true);
    try {
      const { version } = await API.larkLatest();
      setSt({ ...st, latest: version });
      setChecked(true);
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const reuseIM = async (gatewayId: string) => {
    setBusy(true);
    try {
      const s = await API.configLarkFromIM(gatewayId);
      setSt(s);
      toast(t("lark.configured"));
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const startNewApp = async () => {
    setBusy(true);
    try {
      const s = await API.configLarkNew(brand);
      setSt(s);
      if (s.pendingFlow?.verificationUrl) {
        openExternal(s.pendingFlow.verificationUrl);
      }
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const saveManual = async () => {
    if (!appId.trim() || !appSecret.trim()) return;
    setBusy(true);
    try {
      const s = await API.configLark(brand, appId.trim(), appSecret.trim());
      setAppSecret("");
      setManualOpen(false);
      setSt(s);
      toast(t("lark.configured"));
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const startLogin = async () => {
    setBusy(true);
    try {
      const s = await API.loginLark();
      setSt(s);
      if (s.pendingFlow?.verificationUrl) {
        openExternal(s.pendingFlow.verificationUrl);
      }
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const logout = async () => {
    setBusy(true);
    try {
      const s = await API.logoutLark();
      setSt(s);
      toast(t("lark.loggedOut"));
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const verify = async () => {
    setBusy(true);
    try {
      const s = await API.refreshLark();
      setSt(s);
    } catch (e) {
      fail(e);
    } finally {
      setBusy(false);
    }
  };

  const installing = busy || !!st.busy;
  const has = st.installed;
  const newer = has && st.latest && st.version && st.latest !== st.version ? st.latest : "";
  const imGateways = st.imGateways ?? [];
  const flow = st.pendingFlow && !st.pendingFlow.done ? st.pendingFlow : null;
  const brandLabel = st.auth.brand === "lark" ? "Lark" : t("imx.feishu");

  const authSummary = () => {
    if (!st.auth.configured) return t("lark.authNone");
    const parts = [brandLabel, st.auth.appId].filter(Boolean);
    if (st.auth.loggedIn) {
      parts.push(st.auth.userName ? t("lark.authUserNamed", { name: st.auth.userName }) : t("lark.authUser"));
      if (st.auth.scopesCount) parts.push(t("lark.scopes", { n: String(st.auth.scopesCount) }));
    } else {
      parts.push(t("lark.authBotOnly"));
    }
    return parts.join(" · ");
  };

  return (
    <>
      <div className="sbox">
        <Row
          title={t("lark.runtime")}
          desc={
            has
              ? st.skillsCount > 0
                ? t("lark.runtimeAtSkills", { version: st.version || "installed", n: String(st.skillsCount) })
                : t("lark.runtimeAt", { version: st.version || "installed" })
              : t("lark.runtimeNone")
          }
        >
          {installing ? (
            <span className="small muted">{t("lark.installing")}</span>
          ) : !has ? (
            <button className="btn sm pri" type="button" onClick={() => void install()}>
              {t("lark.install")}
            </button>
          ) : newer ? (
            <button className="btn sm pri" type="button" onClick={() => void install(newer)}>
              {t("lark.update", { version: newer })}
            </button>
          ) : checked ? (
            <span className="small muted">{t("lark.upToDate")}</span>
          ) : (
            <button className="btn sm" type="button" onClick={() => void check()}>
              <RefreshCw size={13} />
              {t("lark.check")}
            </button>
          )}
        </Row>

        {has && (
          <Row title={t("lark.switch")} desc={t(st.enabled ? "lark.switchOn" : "lark.switchOff")}>
            <button
              className="tg"
              type="button"
              role="switch"
              aria-checked={st.enabled}
              aria-label={t("lark.switch")}
              onClick={() => void API.setLark(!st.enabled).then(setSt, fail)}
            />
          </Row>
        )}

        {has && (
          <Row title={t("lark.auth")} desc={authSummary()}>
            {st.auth.configured && !st.auth.loggedIn && (
              <button className="btn sm pri" type="button" disabled={installing} onClick={() => void startLogin()}>
                <LogIn size={13} />
                {t("lark.login")}
              </button>
            )}
            {st.auth.loggedIn && (
              <>
                <button className="btn sm" type="button" disabled={installing} onClick={() => void verify()}>
                  <Check size={13} />
                  {t("lark.verify")}
                </button>
                <button className="btn sm" type="button" disabled={installing} onClick={() => void logout()}>
                  <LogOut size={13} />
                  {t("lark.logout")}
                </button>
              </>
            )}
          </Row>
        )}

        {has && (
          <div className="larkrow">
            <div className="g">
              <b>{t("lark.appSetup")}</b>
              <span>{st.auth.configured ? t("lark.appSetupDone") : t("lark.appSetupDesc")}</span>
            </div>
            <div className="larkacts">
              {imGateways.map((gw) => (
                <button
                  key={gw.id}
                  className="btn sm pri"
                  type="button"
                  disabled={installing}
                  onClick={() => void reuseIM(gw.id)}
                >
                  <Sparkles size={13} />
                  {t("lark.reuseIM", { id: gw.appId })}
                </button>
              ))}
              <button className="btn sm" type="button" disabled={installing} onClick={() => void startNewApp()}>
                <ExternalLink size={13} />
                {t("lark.createNewApp")}
              </button>
              <button
                className="btn sm"
                type="button"
                aria-expanded={manualOpen}
                disabled={installing}
                onClick={() => setManualOpen((v) => !v)}
              >
                <KeyRound size={13} />
                {t("lark.manual")}
              </button>
            </div>

            {manualOpen && (
              <div className="larkform">
                <span className="ssel sm">
                  <select
                    value={brand}
                    aria-label="Brand"
                    onChange={(e) => setBrand(e.target.value === "lark" ? "lark" : "feishu")}
                  >
                    <option value="feishu">{t("imx.feishu")} (feishu.cn)</option>
                    <option value="lark">Lark (larksuite.com)</option>
                  </select>
                </span>
                <div className="larkgrid">
                  <input
                    className="fi sm"
                    value={appId}
                    onChange={(e) => setAppId(e.target.value)}
                    placeholder="App ID (cli_...)"
                  />
                  <input
                    className="fi sm"
                    type="password"
                    value={appSecret}
                    onChange={(e) => setAppSecret(e.target.value)}
                    placeholder="App Secret"
                  />
                </div>
                <div className="larkacts">
                  <button
                    className="btn sm pri"
                    type="button"
                    disabled={installing || !appId.trim() || !appSecret.trim()}
                    onClick={() => void saveManual()}
                  >
                    {t("lark.saveConfig")}
                  </button>
                  <button className="btn sm" type="button" onClick={() => setManualOpen(false)}>
                    {t("common.cancel")}
                  </button>
                </div>
              </div>
            )}
          </div>
        )}

        {flow && (
          <div className="larkflow">
            <div className="small">{flow.kind === "login" ? t("lark.flowLogin") : t("lark.flowInit")}</div>
            {flow.userCode && (
              <div className="mkcode">
                <code>{flow.userCode}</code>
              </div>
            )}
            {flow.verificationUrl && (
              <div className="larkacts">
                <button className="btn sm pri" type="button" onClick={() => openExternal(flow.verificationUrl!)}>
                  <ExternalLink size={13} />
                  {t("lark.openAuth")}
                </button>
                <span className="small muted larkflow-url">{flow.verificationUrl}</span>
              </div>
            )}
            {flow.error && <div className="small errt">{flow.error}</div>}
          </div>
        )}

        {st.error && (
          <div className="larkflow">
            <div className="small errt">{st.error}</div>
          </div>
        )}

        {st.binaryPath && (
          <div className="larkrow larkpathrow">
            <div className="g">
              <b>{t("lark.binPath")}</b>
              <span className="larkpath">{st.binaryPath}</span>
            </div>
          </div>
        )}
      </div>

      <div className="vsec">{t("lark.how")}</div>
      <div className="box cusafe">
        <Info size={16} className="muted" />
        <ul>
          <li>{t("lark.how1")}</li>
          <li>{t("lark.how2")}</li>
          <li>{t("lark.how3")}</li>
          <li>{t("lark.how4")}</li>
        </ul>
      </div>
      <p className="small muted cufoot">
        <ShieldCheck size={13} style={{ verticalAlign: "-2px", marginRight: 4 }} />
        {t("lark.safe")}
      </p>
    </>
  );
}

/** 插件与技能 › 发现 › 应用 › 飞书 / Lark CLI. */
export function LarkDialog({ onClose, onChanged }: { onClose: () => void; onChanged?: (s: LarkStatus) => void }) {
  const { st, setSt } = useLark();
  const update = (s: LarkStatus) => {
    setSt(s);
    onChanged?.(s);
  };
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
      <div className="modal mkdlg addlg larkdlg" role="dialog" aria-modal="true" aria-labelledby="larkTitle">
        <div className="mhd">
          <LarkIcon size={32} />
          <h3 id="larkTitle">{t("lark.title")}</h3>
          <button className="ix" type="button" aria-label={t("common.close")} onClick={onClose}>
            <X size={14} />
          </button>
        </div>
        <div className="mbd">
          <p className="small addesc">
            {t("lark.desc")}{" "}
            <button className="linkbtn" type="button" onClick={() => openExternal(REPO)}>
              GitHub
            </button>
          </p>
          {st ? <Body st={st} setSt={update} /> : <Skeleton />}
        </div>
      </div>
    </>,
    document.body,
  );
}
