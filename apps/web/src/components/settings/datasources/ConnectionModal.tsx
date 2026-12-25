import { useId, useMemo, useRef, useState } from "react";
import { Check, ChevronDown, Eye, EyeOff, FileSpreadsheet, Link2, Plus, ShieldAlert, ShieldCheck, Upload, X } from "lucide-react";
import { DataSourcesAPI, type DataSourceDriver, type DataSourceSaveReq, type DataSourceTestResult, type DataSourceView } from "../../../api";
import { t, type Key } from "../../../i18n";
import { isComposing } from "../../../ime";
import { toast, toastError } from "../../../store";
import { confirmDialog } from "../../Confirm";
import { DriverBadge } from "../../DriverBadge";
import { Dialog, DialogTitle } from "../../Dialog";
import { DEFAULT_PORT, DRIVERS, ENVS } from "./util";
import { updateSource } from "./updateSource";
import { TargetField } from "./TargetField";
import { errCode, errMsg, errStatus } from "../../../lib/errors";
import { changedConnection, driverPart, emptyDriverDraft, initialForm, parsedDraft, type ConnForm, type DriverDraft } from "./connectionDraft";

function PasswordField({ label, placeholder, value, onChange, wide }: {
  label: string; placeholder: string; value: string; onChange: (value: string) => void; wide: boolean;
}) {
  const id = useId();
  const [shown, setShown] = useState(false);
  return (
    <div className={wide ? "ds-field span2" : "ds-field"}>
      <label htmlFor={id} className="ds-flabel">{label}</label>
      <div className="ds-uri-input">
        <input id={id} className="fi" type={shown ? "text" : "password"} autoComplete="new-password"
          autoCapitalize="none" spellCheck={false} placeholder={placeholder} value={value}
          onChange={(e) => { if (!e.target.value) setShown(false); onChange(e.target.value); }} />
        {value && <button type="button" className="ix" aria-label={t(shown ? "ds.form.hideSecret" : "ds.form.showSecret")}
          onClick={() => setShown(!shown)}>{shown ? <EyeOff size={15} /> : <Eye size={15} />}</button>}
      </div>
    </div>
  );
}

export function ConnectionModal({
  initial,
  presetDriver,
  onClose,
  onSaved,
}: {
  initial: DataSourceView | null;
  presetDriver?: DataSourceDriver;
  onClose: () => void;
  onSaved: (ds: DataSourceView) => void;
}) {
  const [f, setF] = useState<ConnForm>(() => initialForm(initial, presetDriver ?? "mysql"));
  const [uriState, setUriState] = useState<"idle" | "parsing" | "parsed" | Key>("idle");
  const parsing = uriState === "parsing";
  const uriError = uriState === "idle" || uriState === "parsed" || uriState === "parsing" ? "" : t(uriState);
  const customName = useRef(false);
  const [showUri, setShowUri] = useState(false);
  const [uriOpen, setUriOpen] = useState(false);
  const [tokenOpen, setTokenOpen] = useState(!!(initial?.driver === "aliyun_sls" && initial.schema));
  const [descriptionExpanded, setDescriptionExpanded] = useState<boolean>();
  const descriptionOpen = descriptionExpanded ?? !!initial?.description;
  const [testing, setTesting] = useState(false);
  const [testRes, setTestRes] = useState<(DataSourceTestResult & { testedAt?: string }) | null>(null);
  const [saving, setSaving] = useState(false);
  const [uploading, setUploading] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);
  const firstFieldRef = useRef<HTMLInputElement>(null);
  const draftsRef = useRef<Partial<Record<DataSourceDriver, DriverDraft>>>({});
  const uid = useId();
  const requestSequence = useRef(0);
  const set = (patch: Partial<ConnForm>) => {
    requestSequence.current++;
    setUriState("idle");
    setUploading(false);
    if (patch.uri === "") setShowUri(false);
    setTesting(false);
    setTestRes(null);
    setF((prev) => ({ ...prev, ...patch }));
  };
  const { driver } = f;

  const pendingURI = !!f.uri.trim();
  const validPort = Number.isInteger(f.port) && f.port > 0 && f.port <= 65535;
  const canClose = () => saving ? false : changedConnection(f, initial, draftsRef.current)
    ? confirmDialog({ text: t("ds.form.discardConfirm"), danger: true }) : true;

  const requestClose = async () => {
    if (await canClose()) onClose();
  };

  const pickDriver = (d: DataSourceDriver) => {
    if (d === driver) return;
    // Switching engines must never send another engine's credentials to discovery.
    draftsRef.current[driver] = driverPart(f);
    setUriOpen(false);
    setTokenOpen(!!(d === "aliyun_sls" && draftsRef.current[d]?.schema));
    const env = d === "sqlite" ? "local" : f.env === "local" ? "prod" : f.env;
    set({ ...(draftsRef.current[d] ?? emptyDriverDraft(d)), driver: d, env, uri: "" });
  };

  const savedSLS = initial?.driver === "aliyun_sls" ? initial : null;
  const endpoint = (f.url || f.host).trim();
  const slsAuth = useMemo(() => {
    if (driver !== "aliyun_sls" || !endpoint || !(f.username.trim() || savedSLS?.username)
      || !(f.password.trim() || savedSLS?.hasPassword)) return null;
    return { id: savedSLS?.id, endpoint, username: f.username.trim() || undefined,
      password: f.password || undefined, securityToken: f.schema.trim() || undefined };
  }, [driver, endpoint, f.username, f.password, f.schema, savedSLS]);
  const slsProject = useMemo(() => slsAuth && f.database.trim()
    ? { ...slsAuth, project: f.database.trim() } : null, [slsAuth, f.database]);

  const hasRequiredConn = useMemo(() => {
    if (driver === "sqlite") return Boolean(f.url.trim() || f.csvPath.trim());
    if (driver === "elasticsearch") return Boolean(f.url.trim());
    if (driver === "aliyun_sls") return !!slsProject;
    return Boolean(f.host.trim()) && validPort;
  }, [driver, f.url, f.csvPath, f.host, validPort, slsProject]);

  const buildPayload = (): DataSourceSaveReq => ({
    name: f.name.trim() || `${t(`ds.driver.${driver}` as Key)} ${f.database || f.host || "DB"}`.trim(),
    driver,
    env: f.env,
    description: f.description.trim(),
    enabled: initial ? initial.enabled : true,
    host: f.host.trim(),
    port: Number(f.port) || DEFAULT_PORT[driver],
    database: f.database.trim(),
    schema: f.schema.trim(),
    username: f.username.trim() || (driver === "aliyun_sls" ? savedSLS?.username : ""),
    defaultLogstore: driver === "aliyun_sls" ? f.defaultLogstore.trim() : undefined,
    password: f.password || undefined,
    tlsMode: driver === "aliyun_sls" ? "require" : f.tlsMode,
    url: f.url.trim(),
    csvPath: f.csvPath.trim(),
    authType: f.authType,
  });

  const parseUri = async () => {
    if (!pendingURI || parsing || saving) return;
    const seq = ++requestSequence.current;
    setUriState("parsing");
    setTesting(false);
    setTestRes(null);
    try {
      const result = await DataSourcesAPI.parseUri(f.uri.trim());
      if (seq !== requestSequence.current) return;
      if (driver !== result.driver) draftsRef.current[driver] = driverPart(f);
      set(parsedDraft(result, customName.current ? f.name : "", f.env));
      setUriOpen(false);
      setUriState("parsed");
    } catch (e) {
      if (seq !== requestSequence.current) return;
      // Older daemons may include the raw URI in a parser error.
      if (errStatus(e) === 400) {
        const hints: Record<string, Key> = {
          uri_host: "ds.form.uriHost", uri_port: "ds.form.uriPort",
          uri_scheme: "ds.form.uriScheme", uri_tls: "ds.form.uriTls",
        };
        setUriState(hints[errCode(e)] ?? "ds.form.uriInvalid");
      } else {
        setUriState("ds.form.uriFailed");
      }
    }
  };

  const handleUpload = async (file: File) => {
    const seq = ++requestSequence.current;
    setTesting(false);
    setTestRes(null);
    setUploading(true);
    try {
      const r = await DataSourcesAPI.uploadFile(file);
      if (seq !== requestSequence.current) return;
      const ext = file.name.toLowerCase();
      const isCsv = ext.endsWith(".csv") || ext.endsWith(".tsv");
      set({
        csvPath: isCsv ? r.path : "",
        url: isCsv ? "" : r.path,
        name: f.name.trim() ? f.name : file.name.replace(/\.[^.]+$/, ""),
      });
      toast(t("ds.form.uploaded", { name: r.name }));
    } catch (e) {
      if (seq === requestSequence.current) toastError(e);
    } finally {
      if (seq === requestSequence.current) setUploading(false);
    }
  };

  const doTest = async () => {
    const seq = ++requestSequence.current;
    setTesting(true);
    setTestRes(null);
    try {
      const result = await DataSourcesAPI.test({ ...initial, ...buildPayload() });
      if (seq === requestSequence.current) setTestRes({ ...result, testedAt: new Date().toISOString() });
    } catch (e) {
      if (seq === requestSequence.current) setTestRes({ ok: false, latencyMs: 0, error: errMsg(e) });
    } finally {
      if (seq === requestSequence.current) setTesting(false);
    }
  };

  const doSave = async () => {
    if (saving) return;
    setSaving(true);
    try {
      const payload = buildPayload();
      // A test on a new connection has no source ID to persist against. Carry
      // the returned status only while the exact tested form is still current.
      if (!initial && testRes?.testedAt) {
        payload.lastTestedAt = testRes.testedAt;
        payload.lastStatus = testRes.ok ? "ok" : "error";
        payload.lastError = testRes.error;
        payload.version = testRes.version;
        payload.privilegeNote = testRes.privilegeNote;
      }
      const r = initial ? await updateSource(initial, payload) : await DataSourcesAPI.create(payload);
      onSaved(r.datasource);
    } catch (e) {
      toastError(e);
    } finally {
      setSaving(false);
    }
  };

  const sls = driver === "aliyun_sls";
  const token = driver === "elasticsearch" && f.authType !== "basic";
  const secretLabel = sls ? t("ds.form.slsSk") : token
    ? t(f.authType === "apikey" ? "ds.form.authApikey" : "ds.form.authBearer") : t("ds.form.password");
  const password = <PasswordField key={driver + f.authType + uriOpen} label={secretLabel} wide={token}
    placeholder={initial?.driver === driver && initial.hasPassword ? t("ds.form.passwordKeep") : sls || token ? t("ds.form.enter", { name: secretLabel }) : t("ds.form.pwPh")}
    value={f.password} onChange={(value) => set({ password: value })} />;
  const canPaste = !initial && driver !== "sqlite" && !sls;

  return (
    <Dialog className="ds-modal ds-connect-modal" onClose={onClose} canClose={canClose} initialFocus={firstFieldRef}>
      <div className="ds-mhead">
        <DialogTitle as="b">{initial ? t("ds.edit") : t("ds.add")}</DialogTitle>
        <button type="button" className="ix" aria-label={t("common.close")} title={t("common.close")} onClick={requestClose}>
          <X size={14} />
        </button>
      </div>

      <div className="ds-mbody ds-connection">
        <div className="ds-fgrid ds-identity">
          <label className="ds-field">
            <span className="ds-flabel">{t("ds.form.engine")}</span>
            <span className="dx-driver">
              <DriverBadge driver={driver} size="sm" />
              <select className="fi" value={driver} disabled={saving || testing || uploading || parsing}
                onChange={(e) => pickDriver(e.target.value as DataSourceDriver)}>
                {DRIVERS.map((d) => <option key={d} value={d}>{t(`ds.driver.${d}`)}</option>)}
              </select>
            </span>
          </label>
          <label className="ds-field">
            <span className="ds-flabel">{t("ds.form.name")}</span>
            <input ref={firstFieldRef} className="fi" value={f.name}
              placeholder={t(sls ? "ds.form.logNamePh" : driver === "sqlite" ? "ds.form.fileNamePh" : "ds.form.namePh")} onChange={(e) => {
              customName.current = !!e.target.value.trim();
              set({ name: e.target.value });
            }} />
          </label>
          <label className="ds-field">
            <span className="ds-flabel">{t("ds.form.env")}</span>
            <select className="fi" value={f.env} onChange={(e) => set({ env: e.target.value })}>
              {ENVS.map((ev) => <option key={ev} value={ev}>{t(`ds.env.${ev}` as Key)}</option>)}
            </select>
          </label>
        </div>
        <div className="ds-connection-title">
          <b>{t(driver === "sqlite" ? "ds.form.localFile" : "ds.form.details")}</b>
          {canPaste && <button type="button" className="ds-optional" aria-expanded={uriOpen} disabled={parsing}
            onClick={() => {
              if (uriOpen) set({ uri: "" });
              setUriOpen(!uriOpen);
            }}>
            <Link2 size={14} />{t(uriOpen ? "ds.form.manual" : "ds.form.uriLabel")}
          </button>}
          {sls && <button type="button" className="ds-optional" aria-expanded={tokenOpen}
            onClick={() => setTokenOpen(!tokenOpen)}>
            {f.schema && <Check size={14} />}{t("ds.form.temporary")}<ChevronDown className="ds-expand-chevron" size={14} />
          </button>}
        </div>
        {canPaste && uriOpen && (
          <div className="ds-field">
            <div className="ds-uribar">
              <div className="ds-uri-input">
                <input
                  id={uid + "uri"} autoFocus
                  aria-label={t("ds.form.uriLabel")}
                  className="fi"
                  type={showUri ? "text" : "password"}
                  autoComplete="new-password"
                  spellCheck={false}
                  value={f.uri}
                  placeholder={t("ds.form.uriPh")}
                  aria-invalid={!!uriError}
                  aria-describedby={pendingURI ? uid + "hint" : undefined}
                  onChange={(e) => set({ uri: e.target.value })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && !isComposing(e)) {
                      e.preventDefault();
                      void parseUri();
                    }
                  }}
                />
                {pendingURI && (
                  <button type="button" className="ix" aria-label={t(showUri ? "ds.form.uriHide" : "ds.form.uriShow")}
                    onClick={() => setShowUri(!showUri)}>
                    {showUri ? <EyeOff size={15} /> : <Eye size={15} />}
                  </button>
                )}
              </div>
              <button type="button" className="btn sm" disabled={!pendingURI || parsing || saving} onClick={() => void parseUri()}>
                {parsing ? t("ds.form.uriParsing") : t("ds.form.uriParse")}
              </button>
            </div>
            {pendingURI && <span id={uid + "hint"} className="ds-uri-note" role={uriError ? "alert" : "status"}>
              {uriError || t("ds.form.uriHint")}
            </span>}
          </div>
        )}
        {uriState === "parsed" && <span className="ds-uri-note" role="status">{t("ds.form.uriParsed", { driver: t(`ds.driver.${driver}` as Key) })}</span>}

        <div className="ds-fgrid">
          {driver === "aliyun_sls" && (
            <>
              <label className="ds-field span2">
                <span className="ds-flabel">{t("ds.form.slsEndpoint")}</span>
                <input className="fi" autoCapitalize="none" spellCheck={false} value={f.url || f.host} placeholder="cn-hangzhou.log.aliyuncs.com"
                  onChange={(e) => set({ url: e.target.value, host: e.target.value, database: "", defaultLogstore: "" })} />
              </label>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.slsAk")}</span>
                <input className="fi" autoComplete="off" spellCheck={false} autoCapitalize="none" value={f.username}
                  placeholder={savedSLS?.username ? t("ds.sls.keepId") : t("ds.form.enter", { name: t("ds.form.slsAk") })} onChange={(e) => set({ username: e.target.value })} />
              </label>
              {password}
              {tokenOpen && <label className="ds-field span2">
                <span className="ds-flabel">{t("ds.form.slsSts")}</span>
                <input type="password" autoFocus={!f.schema} autoComplete="new-password" className="fi" value={f.schema}
                  placeholder={t("ds.form.slsStsPh")} onChange={(e) => set({ schema: e.target.value })} />
              </label>}
              <TargetField kind="project" request={slsAuth} value={f.database}
                onChange={(database) => set({ database, defaultLogstore: database.trim() === f.database.trim() ? f.defaultLogstore : "" })} />
              <TargetField kind="logstore" request={slsProject} value={f.defaultLogstore}
                onChange={(defaultLogstore) => set({ defaultLogstore })} />
            </>
          )}
          {(driver === "mysql" || driver === "postgres" || driver === "clickhouse") && (
            <>
              <div className="ds-server span2">
                <label className="ds-field">
                  <span className="ds-flabel">{t("ds.form.host")}</span>
                  <input className="fi" spellCheck={false} autoCapitalize="none" value={f.host} onChange={(e) => set({ host: e.target.value })} />
                </label>
                <label className="ds-field">
                  <span className="ds-flabel">{t("ds.form.port")}</span>
                  <input className="fi" type="number" inputMode="numeric" min={1} max={65535} value={f.port || ""} aria-invalid={!validPort} onChange={(e) => set({ port: Number(e.target.value) })} />
                </label>
                {!validPort && <span className="ds-uri-note span2" role="alert">{t("ds.form.uriPort")}</span>}
              </div>
              <div className={driver === "postgres" ? "ds-fgrid ds-pg-fields span2" : "ds-fgrid span2"}>
                <label className="ds-field">
                  <span className="ds-flabel">{t("ds.form.database")}</span>
                  <input
                    className="fi"
                    value={f.database}
                    placeholder={driver === "postgres" ? "postgres" : driver === "clickhouse" ? "default" : "shop"}
                    onChange={(e) => set({ database: e.target.value })}
                  />
                </label>
                {driver === "postgres" && (
                  <label className="ds-field">
                    <span className="ds-flabel">{t("ds.form.schema")}</span>
                    <input className="fi" value={f.schema} placeholder="public" onChange={(e) => set({ schema: e.target.value })} />
                  </label>
                )}
                <label className="ds-field">
                  <span className="ds-flabel">{t("ds.form.tls")}</span>
                  <select className="fi" value={f.tlsMode} onChange={(e) => set({ tlsMode: e.target.value })}>
                    <option value="disable">disable</option>
                    {driver !== "clickhouse" && <option value="prefer">prefer</option>}
                    {driver === "postgres" && <>
                      <option value="verify-ca">verify-ca</option>
                      <option value="verify-full">verify-full</option>
                    </>}
                    <option value="require">require</option>
                    <option value="skip-verify">skip-verify</option>
                  </select>
                </label>
              </div>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.username")}</span>
                <input className="fi" autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder={t("ds.form.userPh")} value={f.username} onChange={(e) => set({ username: e.target.value })} />
              </label>
              {password}
            </>
          )}

          {driver === "elasticsearch" && (
            <>
              <label className="ds-field span2">
                <span className="ds-flabel">{t("ds.form.url")}</span>
                <input className="fi" spellCheck={false} autoCapitalize="none" value={f.url} placeholder="http://127.0.0.1:9200" onChange={(e) => set({ url: e.target.value })} />
              </label>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.authType")}</span>
                <select className="fi" value={f.authType} onChange={(e) => set({ authType: e.target.value })}>
                  <option value="none">{t("ds.form.authNone")}</option>
                  <option value="basic">{t("ds.form.authBasic")}</option>
                  <option value="apikey">{t("ds.form.authApikey")}</option>
                  <option value="bearer">{t("ds.form.authBearer")}</option>
                </select>
              </label>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.tls")}</span>
                <select className="fi" value={f.tlsMode} onChange={(e) => set({ tlsMode: e.target.value })}>
                  <option value="disable">disable</option>
                  <option value="require">require</option>
                  <option value="skip-verify">skip-verify</option>
                </select>
              </label>
              {f.authType === "basic" && (
                <label className="ds-field">
                  <span className="ds-flabel">{t("ds.form.username")}</span>
                  <input className="fi" autoComplete="off" autoCapitalize="none" spellCheck={false} value={f.username} placeholder="elastic" onChange={(e) => set({ username: e.target.value })} />
                </label>
              )}
              {f.authType !== "none" && password}
            </>
          )}

          {driver === "sqlite" && (
            <div className="ds-field span2">
              <label className="ds-flabel" htmlFor={uid + "file"}>
                {t("ds.form.filePath")}
              </label>
              <div className="ds-uribar">
                <input
                  id={uid + "file"}
                  className="fi"
                  title={f.csvPath || f.url}
                  value={f.csvPath || f.url}
                  placeholder={t("ds.form.filePathPh")}
                  onChange={(e) => {
                    const v = e.target.value;
                    const lc = v.toLowerCase();
                    set(lc.endsWith(".csv") || lc.endsWith(".tsv") ? { csvPath: v, url: "" } : { url: v, csvPath: "" });
                  }}
                />
                <input
                  ref={fileRef}
                  type="file"
                  hidden
                  accept=".csv,.tsv,.sqlite,.sqlite3,.db"
                  onChange={(e) => {
                    const file = e.target.files?.[0];
                    if (file) void handleUpload(file);
                    e.target.value = "";
                  }}
                />
                <button type="button" className="btn sm" disabled={uploading} onClick={() => fileRef.current?.click()}>
                  {uploading ? <FileSpreadsheet size={12} /> : <Upload size={12} />}
                  {uploading ? t("ds.form.uploading") : t("ds.form.uploadBtn")}
                </button>
              </div>
            </div>
          )}
        </div>
        <div className="ds-field">
          <button type="button" className="ds-optional ds-description" aria-expanded={descriptionOpen}
            onClick={() => setDescriptionExpanded(!descriptionOpen)}>
            {descriptionOpen || f.description ? <ChevronDown className="ds-expand-chevron" size={14} /> : <Plus size={14} />}
            {t(descriptionOpen || f.description ? "ds.form.desc" : "ds.form.addDesc")}
          </button>
          {descriptionOpen && <textarea className="fi" rows={2} aria-label={t("ds.form.desc")} value={f.description}
            autoFocus={descriptionExpanded} onFocus={(e) => e.currentTarget.scrollIntoView({ block: "nearest" })}
            placeholder={t("ds.form.descPh")} onChange={(e) => set({ description: e.target.value })} />}
        </div>
        {!initial && <span className="small muted">{t("ds.form.defaultAccess")}</span>}

        {testRes && (
          <div className={"ds-testbanner " + (testRes.ok ? "ok" : "err")} role="status">
            {testRes.ok ? (
              <>
                <ShieldCheck size={14} />
                <span>
                  {t("ds.testOk", { ms: testRes.latencyMs, ver: testRes.version || driver })}
                  {testRes.tableCount ? ` · ${t("ds.tablesCount", { n: testRes.tableCount })}` : ""}
                  {testRes.privilegeNote === "writable_guarded" ? ` · ${t("ds.writableWarn")}` : ""}
                </span>
              </>
            ) : (
              <>
                <ShieldAlert size={14} />
                <span>{t("ds.testFail", { err: testRes.error || t("ds.unknownErr") })}</span>
              </>
            )}
          </div>
        )}
      </div>

      <div className="ds-mfoot">
        <button type="button" className="btn sm" disabled={pendingURI || uploading || saving || testing || !hasRequiredConn} onClick={() => void doTest()}>
          <Check size={13} />
          {testing ? t("ds.testing") : t("ds.test")}
        </button>
        <div className="ds-mfoot-r">
          <button type="button" className="btn sm ghost" onClick={requestClose}>
            {t("common.cancel")}
          </button>
          <button type="button" className="btn sm pri" disabled={pendingURI || uploading || saving || testing || !f.name.trim() || !hasRequiredConn} onClick={() => void doSave()}>
            {t(initial ? "common.save" : "ds.add")}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
