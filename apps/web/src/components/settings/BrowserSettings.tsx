import { Segments } from "../Segments";
import { useCallback, useEffect, useState } from "react";
import { Globe, Plus, ShieldCheck, Trash2 } from "lucide-react";
import { API, desktop, type BrowserDomainRule, type BrowserRulesConfig, type BrowserSettings } from "../../api";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { toast, toastError } from "../../store";
import { confirmDialog } from "../Confirm";
import { Head } from "../Settings";
import { Skeleton } from "../Skeleton";
import { errMsg } from "../../lib/errors";

/** Settings › 浏览器: dual-engine selector (MyGo 1.0 native Built-in Browser
 *  vs Chrome CDP), profile isolation, link handling, and Browser Actuation
 *  Rules (domain allowlist/denylist with localhost port isolation). */
export function BrowserSettingsPage() {
  const [cfg, setCfg] = useState<BrowserSettings | null>(null);
  const [openLinksIn, setOpenLinksIn] = useState<"builtin" | "external">("builtin");
  const [pattern, setPattern] = useState("");
  const [action, setAction] = useState<"allow" | "ask" | "deny">("allow");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const dt = desktop();

  const load = useCallback(async () => {
    try {
      const r = await API.browserSettings();
      setCfg(r);
      setErr("");
    } catch (e) {
      setErr(errMsg(e));
    }
    if (dt?.openLinksIn) {
      dt.openLinksIn().then((v) => setOpenLinksIn(v === "external" ? "external" : "builtin")).catch(() => {});
    }
  }, [dt]);

  useEffect(() => {
    void load();
  }, [load]);

  const save = async (patch: { engine?: string; profileMode?: string; rules?: BrowserRulesConfig }, msg?: string) => {
    setBusy(true);
    try {
      await API.saveBrowserSettings(patch);
      await load();
      if (msg) toast(msg);
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  const changeOpenLinks = async (v: "builtin" | "external") => {
    setOpenLinksIn(v);
    if (dt?.setOpenLinksIn) {
      try {
        const res = await dt.setOpenLinksIn(v);
        setOpenLinksIn(res);
      } catch (e) {
        toastError(e);
      }
    }
  };

  const execRules = cfg?.rules?.executeRules ?? [];

  const addRule = () => {
    if (!cfg) return;
    const p = pattern.trim().toLowerCase();
    if (!p) return;
    const next: BrowserDomainRule[] = [...execRules.filter((r) => r.pattern !== p), { pattern: p, action }];
    setPattern("");
    void save({ rules: { ...cfg.rules, executeRules: next, downloadRules: cfg.rules?.downloadRules ?? [] } }, t("brs.ruleAdded"));
  };

  const updateRule = (pat: string, nextAction: "allow" | "ask" | "deny") => {
    if (!cfg) return;
    const next = execRules.map((r) => (r.pattern === pat ? { ...r, action: nextAction } : r));
    void save({ rules: { ...cfg.rules, executeRules: next, downloadRules: cfg.rules?.downloadRules ?? [] } });
  };

  const removeRule = (pat: string) => {
    if (!cfg) return;
    const next = execRules.filter((r) => r.pattern !== pat);
    void save({ rules: { ...cfg.rules, executeRules: next, downloadRules: cfg.rules?.downloadRules ?? [] } });
  };

  const clearHistory = async () => {
    if (!(await confirmDialog({ text: t("brs.clearConfirm"), danger: true, ok: t("brs.clearBtn") }))) return;
    setBusy(true);
    try {
      await API.clearBrowserHistory();
      toast(t("brs.cleared"));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  const openPanel = async () => {
    try {
      if (dt?.openInBuiltInBrowser) await dt.openInBuiltInBrowser("");
      else await API.openBuiltInBrowser("");
    } catch (e) {
      toastError(e);
    }
  };

  return (
    <>
      <Head
        title={t("set.browser")}
        sub={t("brs.sub")}
        right={
          cfg?.availableEngines.includes("builtin") && (
            <button className="btn sm" type="button" onClick={() => void openPanel()}>
              <Globe size={13} />
              {t("brs.openSide")}
            </button>
          )
        }
      />
      <div className="vb">
        {err && <p className="small errt">{err}</p>}
        {!cfg && !err && <Skeleton />}
        {cfg && (
          <>
            <div className="vsec">{t("brs.g.engine")}</div>
            <div className="sbox">
              <div className="srow">
                <div className="srow-t">
                  <b>{t("brs.engine")}</b>
                  <span className="small muted">
                    {cfg.engine === "builtin" ? t("brs.engineBuiltinDesc") : t("brs.engineChromeDesc")}
                  </span>
                </div>
                <Segments role="radiogroup" aria-label={t("brs.engine")}>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={cfg.engine === "builtin"}
                    disabled={busy || !cfg.availableEngines.includes("builtin")}
                    onClick={() => void save({ engine: "builtin" }, t("brs.engineSwitched", { name: t("brs.engineBuiltin") }))}
                  >
                    {t("brs.engineBuiltin")}
                  </button>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={cfg.engine === "chrome"}
                    disabled={busy || !cfg.availableEngines.includes("chrome")}
                    onClick={() => void save({ engine: "chrome" }, t("brs.engineSwitched", { name: t("brs.engineChrome") }))}
                  >
                    {t("brs.engineChrome")}
                  </button>
                </Segments>
              </div>

              <div className="srow">
                <div className="srow-t">
                  <b>{t("brs.profile")}</b>
                  <span className="small muted">{t("brs.profileDesc")}</span>
                </div>
                <Segments role="radiogroup" aria-label={t("brs.profile")}>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={cfg.profileMode !== "shared"}
                    disabled={busy}
                    onClick={() => void save({ profileMode: "per-agent" })}
                  >
                    {t("brs.profilePerAgent")}
                  </button>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={cfg.profileMode === "shared"}
                    disabled={busy}
                    onClick={() => void save({ profileMode: "shared" })}
                  >
                    {t("brs.profileShared")}
                  </button>
                </Segments>
              </div>

              {dt?.openLinksIn && (
                <div className="srow">
                  <div className="srow-t">
                    <b>{t("brs.openLinks")}</b>
                    <span className="small muted">{t("brs.openLinksDesc")}</span>
                  </div>
                  <Segments role="radiogroup" aria-label={t("brs.openLinks")}>
                    <button type="button" role="radio" aria-checked={openLinksIn === "builtin"} onClick={() => void changeOpenLinks("builtin")}>
                      {t("brs.openLinksBuiltin")}
                    </button>
                    <button type="button" role="radio" aria-checked={openLinksIn === "external"} onClick={() => void changeOpenLinks("external")}>
                      {t("brs.openLinksExternal")}
                    </button>
                  </Segments>
                </div>
              )}

              {cfg.availableEngines.includes("builtin") && (
                <div className="srow">
                  <div className="srow-t">
                    <b>{t("brs.clearTitle")}</b>
                    <span className="small muted">{t("brs.clearDesc")}</span>
                  </div>
                  <button className="btn sm" type="button" disabled={busy} onClick={() => void clearHistory()}>
                    {t("brs.clearBtn")}
                  </button>
                </div>
              )}
            </div>

            <div className="vsec">{t("brs.g.rules")}</div>
            <div className="sbox">
              <div className="srow">
                <div className="srow-t">
                  <b>{t("brs.rulesMode")}</b>
                  <span className="small muted">{t("brs.rulesModeDesc")}</span>
                </div>
                <Segments role="radiogroup" aria-label={t("brs.rulesMode")}>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={cfg.rules.mode !== "allowlist"}
                    disabled={busy}
                    onClick={() => void save({ rules: { ...cfg.rules, mode: "open" } })}
                  >
                    {t("brs.modeOpen")}
                  </button>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={cfg.rules.mode === "allowlist"}
                    disabled={busy}
                    onClick={() => void save({ rules: { ...cfg.rules, mode: "allowlist" } })}
                  >
                    {t("brs.modeAllowlist")}
                  </button>
                </Segments>
              </div>

              <div className="brs-add">
                <input
                  className="fi mono"
                  value={pattern}
                  aria-label={t("brs.patternPh")}
                  placeholder={t("brs.patternPh")}
                  onChange={(e) => setPattern(e.target.value)}
                  onKeyDown={(e) => {
                    if (isComposing(e) || busy) return;
                    if (e.key === "Enter") {
                      e.preventDefault();
                      addRule();
                    }
                  }}
                />
                <span className="ssel">
                  <select aria-label={t("brs.ruleAction")} value={action} onChange={(e) => setAction(e.target.value as "allow" | "ask" | "deny")}>
                    <option value="allow">{t("brs.actAllow")}</option>
                    <option value="ask">{t("brs.actAsk")}</option>
                    <option value="deny">{t("brs.actDeny")}</option>
                  </select>
                </span>
                <button className="btn pri sm" type="button" disabled={busy || !pattern.trim()} onClick={addRule}>
                  <Plus size={13} />
                  {t("brs.addRule")}
                </button>
              </div>

              {execRules.length === 0 ? (
                <div className="brs-empty small muted">
                  <ShieldCheck size={14} />
                  <span>{t("brs.rulesEmpty")}</span>
                </div>
              ) : (
                execRules.map((r) => (
                  <div key={r.pattern} className="srow">
                    <code className="brs-pat">{r.pattern}</code>
                    <div className="brs-row-acts">
                      <span className="ssel">
                        <select aria-label={t("brs.ruleAction") + " · " + r.pattern} value={r.action} disabled={busy} onChange={(e) => updateRule(r.pattern, e.target.value as "allow" | "ask" | "deny")}>
                          <option value="allow">{t("brs.actAllow")}</option>
                          <option value="ask">{t("brs.actAsk")}</option>
                          <option value="deny">{t("brs.actDeny")}</option>
                        </select>
                      </span>
                      <button className="ix" type="button" aria-label={t("vlt.delete") + " · " + r.pattern} disabled={busy} onClick={() => removeRule(r.pattern)}>
                        <Trash2 size={14} />
                      </button>
                    </div>
                  </div>
                ))
              )}
            </div>
            <p className="small muted vltnote">{t("brs.downloadNote")}</p>
          </>
        )}
      </div>
    </>
  );
}
