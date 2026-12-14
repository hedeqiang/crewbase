import { useId, useMemo, useRef, useState } from "react";
import { Check, FileSpreadsheet, ShieldAlert, ShieldCheck, Upload, X } from "lucide-react";
import { DataSourcesAPI, type DataSourceDriver, type DataSourceSaveReq, type DataSourceTestResult, type DataSourceView } from "../../../api";
import { t, type Key } from "../../../i18n";
import { isComposing } from "../../../ime";
import { toast, toastError } from "../../../store";
import { confirmDialog } from "../../Confirm";
import { DriverBadge } from "../../DriverBadge";
import { Dialog, DialogTitle } from "../../Dialog";
import { DEFAULT_PORT, DRIVERS, ENVS } from "./util";
import { TargetField } from "./TargetField";
import { errMsg } from "../../../lib/errors";

/** The connection fields that belong to one engine. */
interface DriverDraft {
  host: string;
  port: number;
  database: string;
  defaultLogstore: string;
  schema: string;
  username: string;
  password: string;
  tlsMode: string;
  url: string;
  csvPath: string;
  authType: string;
}

interface ConnForm extends DriverDraft {
  driver: DataSourceDriver;
  uri: string;
  name: string;
  env: string;
  description: string;
}

function emptyDriverDraft(d: DataSourceDriver): DriverDraft {
  return {
    host: d === "mysql" || d === "postgres" || d === "clickhouse" ? "127.0.0.1" : "",
    port: DEFAULT_PORT[d],
    database: "",
    defaultLogstore: "",
    schema: "",
    username: "",
    password: "",
    tlsMode: d === "postgres" ? "prefer" : "disable",
    url: "",
    csvPath: "",
    authType: "basic",
  };
}

const driverPart = (f: ConnForm): DriverDraft => ({
  host: f.host,
  port: f.port,
  database: f.database,
  defaultLogstore: f.defaultLogstore,
  schema: f.schema,
  username: f.username,
  password: f.password,
  tlsMode: f.tlsMode,
  url: f.url,
  csvPath: f.csvPath,
  authType: f.authType,
});

function initialForm(initial: DataSourceView | null, presetDriver: DataSourceDriver): ConnForm {
  const driver = initial?.driver ?? presetDriver;
  const base = emptyDriverDraft(driver);
  return {
    driver,
    uri: "",
    name: initial?.name ?? "",
    env: initial?.env ?? (driver === "sqlite" ? "local" : "prod"),
    description: initial?.description ?? "",
    host: initial?.host ?? base.host,
    port: initial?.port ?? base.port,
    database: initial?.database ?? "",
    defaultLogstore: initial?.defaultLogstore ?? "",
    schema: initial?.schema ?? "",
    username: driver === "aliyun_sls" ? "" : initial?.username ?? "",
    password: "",
    tlsMode: initial?.tlsMode ?? base.tlsMode,
    url: initial?.url ?? "",
    csvPath: initial?.csvPath ?? "",
    authType: initial?.authType ?? "basic",
  };
}

export function ConnectionModal({
  initial,
  presetDriver,
  onClose,
  onSaved,
}: {
  initial: DataSourceView | null;
  presetDriver: DataSourceDriver;
  onClose: () => void;
  onSaved: (ds: DataSourceView) => void;
}) {
  const [f, setF] = useState<ConnForm>(() => initialForm(initial, presetDriver));
  const [pristine] = useState(() => JSON.stringify(initialForm(initial, presetDriver)));
  const [testing, setTesting] = useState(false);
  const [testRes, setTestRes] = useState<DataSourceTestResult | null>(null);
  const [saving, setSaving] = useState(false);
  const [uploading, setUploading] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);
  const firstFieldRef = useRef<HTMLInputElement>(null);
  const draftsRef = useRef<Partial<Record<DataSourceDriver, DriverDraft>>>({});
  const uid = useId();
  const testSequence = useRef(0);
  const set = (patch: Partial<ConnForm>) => {
    testSequence.current++;
    setTesting(false);
    setTestRes(null);
    setF((prev) => ({ ...prev, ...patch }));
  };
  const { driver } = f;

  const dirty = JSON.stringify(f) !== pristine;

  /** Esc and the scrim close the form, after asking if something was typed
   *  (Dialog ignores further presses while the question is up). */
  const canClose = () => (dirty ? confirmDialog({ text: t("ds.form.discardConfirm"), danger: true }) : true);

  const pickDriver = (d: DataSourceDriver) => {
    if (d === driver) return;
    // Switching engines must never send another engine's credentials to discovery.
    draftsRef.current[driver] = driverPart(f);
    const env = d === "sqlite" ? "local" : f.env === "local" ? "prod" : f.env;
    set({ ...(draftsRef.current[d] ?? emptyDriverDraft(d)), driver: d, env });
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
    return Boolean(f.host.trim());
  }, [driver, f.url, f.csvPath, f.host, slsProject]);

  const buildPayload = (): DataSourceSaveReq => ({
    ...(initial ?? {}),
    name: f.name.trim() || `${t(`ds.driver.${driver}` as Key)} ${f.database || f.host || "DB"}`.trim(),
    driver,
    env: f.env,
    description: f.description.trim(),
    enabled: initial ? initial.enabled : true,
    autoMaskPii: initial ? initial.autoMaskPii : true,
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
    if (!f.uri.trim()) return;
    try {
      const p = await DataSourcesAPI.parseUri(f.uri.trim());
      const nextDriver = (p.driver as DataSourceDriver | undefined) ?? driver;
      const base = emptyDriverDraft(nextDriver);
      setF((prev) => ({
        ...prev,
        driver: nextDriver,
        host: p.host ? String(p.host) : base.host,
        port: p.port ? Number(p.port) : base.port,
        database: p.database ? String(p.database) : "",
        schema: p.schema ? String(p.schema) : "",
        username: p.username ? String(p.username) : "",
        password: p.password ? String(p.password) : "",
        tlsMode: p.tlsMode ? String(p.tlsMode) : base.tlsMode,
        url: p.url ? String(p.url) : "",
        csvPath: "",
        authType: p.authType ? String(p.authType) : base.authType,
        name: !prev.name && (p.database || p.host) ? String(p.database || p.host) : prev.name,
        uri: "",
      }));
      setTestRes(null);
    } catch (e) {
      toastError(e);
    }
  };

  const handleUpload = async (file: File) => {
    setUploading(true);
    try {
      const r = await DataSourcesAPI.uploadFile(file);
      const ext = file.name.toLowerCase();
      const isCsv = ext.endsWith(".csv") || ext.endsWith(".tsv");
      setF((prev) => ({
        ...prev,
        csvPath: isCsv ? r.path : "",
        url: isCsv ? "" : r.path,
        name: prev.name.trim() ? prev.name : file.name.replace(/\.[^.]+$/, ""),
      }));
      toast(t("ds.form.uploaded", { name: r.name }));
    } catch (e) {
      toastError(e);
    } finally {
      setUploading(false);
    }
  };

  const doTest = async () => {
    const seq = ++testSequence.current;
    setTesting(true);
    setTestRes(null);
    try {
      const result = await DataSourcesAPI.test(buildPayload());
      if (seq === testSequence.current) setTestRes(result);
    } catch (e) {
      if (seq === testSequence.current) setTestRes({ ok: false, latencyMs: 0, error: errMsg(e) });
    } finally {
      if (seq === testSequence.current) setTesting(false);
    }
  };

  const doSave = async () => {
    setSaving(true);
    try {
      const payload = buildPayload();
      const r = initial ? await DataSourcesAPI.update(initial.id, payload) : await DataSourcesAPI.create(payload);
      onSaved(r.datasource);
    } catch (e) {
      toastError(e);
    } finally {
      setSaving(false);
    }
  };

  const pwPh = initial?.driver === driver && initial.hasPassword ? t("ds.form.passwordKeep") : "••••••••";
  const passwordField = (cls = "ds-field") => (
    <label className={cls}>
      <span className="ds-flabel">{driver === "aliyun_sls" ? t("ds.form.slsSk") : t("ds.form.password")}</span>
      <input className="fi mono" type="password" autoComplete="new-password" value={f.password} placeholder={pwPh} onChange={(e) => set({ password: e.target.value })} />
    </label>
  );

  return (
    <Dialog className={driver === "aliyun_sls" ? "ds-modal ds-sls-modal" : "ds-modal"} onClose={onClose} canClose={canClose} initialFocus={firstFieldRef}>
      <div className="ds-mhead">
        <DialogTitle as="b">{initial ? t("ds.edit") : t("ds.add")}</DialogTitle>
        <button type="button" className="ix" aria-label={t("common.close")} title={t("common.close")} onClick={onClose}>
          <X size={14} />
        </button>
      </div>

      <div className="ds-mbody ds-connection">
        <div className="ds-engpick" role="radiogroup" aria-label={t("ds.form.engine")}>
          {DRIVERS.map((d) => (
            <button key={d} type="button" role="radio" aria-checked={driver === d} className={"ds-engopt" + (driver === d ? " on" : "")} onClick={() => pickDriver(d)}>
              <DriverBadge driver={d} size="sm" />
              <span>{t(`ds.driver.${d}` as Key)}</span>
            </button>
          ))}
        </div>

        {!initial && driver !== "sqlite" && driver !== "aliyun_sls" && (
          <div className="ds-field">
            <label className="ds-flabel" htmlFor={uid + "uri"}>
              {t("ds.form.uriLabel")}
            </label>
            <div className="ds-uribar">
              <input
                id={uid + "uri"}
                className="fi"
                value={f.uri}
                placeholder={t("ds.form.uriPh")}
                onChange={(e) => set({ uri: e.target.value })}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !isComposing(e)) void parseUri();
                }}
              />
              <button type="button" className="btn sm" onClick={() => void parseUri()}>
                {t("ds.form.uriParse")}
              </button>
            </div>
          </div>
        )}

        <div className="ds-fgrid">
          <label className="ds-field">
            <span className="ds-flabel">{t("ds.form.name")}</span>
            <input ref={firstFieldRef} className="fi" value={f.name} placeholder={t("ds.form.namePh")} onChange={(e) => set({ name: e.target.value })} />
          </label>
          {driver === "aliyun_sls" && (
            <>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.slsEndpoint")}</span>
                <input className="fi" value={f.url || f.host} placeholder="cn-hongkong.log.aliyuncs.com"
                  onChange={(e) => set({ url: e.target.value, host: e.target.value, database: "", defaultLogstore: "" })} />
              </label>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.slsAk")}</span>
                <input className="fi" autoComplete="off" value={f.username}
                  placeholder={savedSLS?.username ? t("ds.sls.keepId") : "LTAI5t..."} onChange={(e) => set({ username: e.target.value })} />
              </label>
              {passwordField()}
              <TargetField kind="project" request={slsAuth} value={f.database}
                onChange={(database) => set({ database, defaultLogstore: database.trim() === f.database.trim() ? f.defaultLogstore : "" })} />
              <TargetField kind="logstore" request={slsProject} value={f.defaultLogstore}
                onChange={(defaultLogstore) => set({ defaultLogstore })} />
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.slsSts")}</span>
                <input type="password" autoComplete="new-password" className="fi" value={f.schema}
                  placeholder={t("ds.form.slsStsPh")} onChange={(e) => set({ schema: e.target.value })} />
              </label>
            </>
          )}
          <label className="ds-field">
            <span className="ds-flabel">{t("ds.form.env")}</span>
            <select className="fi" value={f.env} onChange={(e) => set({ env: e.target.value })}>
              {ENVS.map((ev) => (
                <option key={ev} value={ev}>
                  {t(`ds.env.${ev}` as Key)}
                </option>
              ))}
            </select>
          </label>
          <label className="ds-field span2">
            <span className="ds-flabel">{t("ds.form.desc")}</span>
            <input className="fi" value={f.description} placeholder={t("ds.form.descPh")} onChange={(e) => set({ description: e.target.value })} />
          </label>

          {(driver === "mysql" || driver === "postgres" || driver === "clickhouse") && (
            <>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.host")}</span>
                <input className="fi mono" value={f.host} onChange={(e) => set({ host: e.target.value })} />
              </label>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.port")}</span>
                <input className="fi mono" type="number" value={f.port} onChange={(e) => set({ port: Number(e.target.value) })} />
              </label>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.database")}</span>
                <input
                  className="fi mono"
                  value={f.database}
                  placeholder={driver === "postgres" ? "postgres" : driver === "clickhouse" ? "default" : "shop"}
                  onChange={(e) => set({ database: e.target.value })}
                />
              </label>
              {driver === "postgres" && (
                <label className="ds-field">
                  <span className="ds-flabel">{t("ds.form.schema")}</span>
                  <input className="fi mono" value={f.schema} placeholder="public" onChange={(e) => set({ schema: e.target.value })} />
                </label>
              )}
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.tls")}</span>
                <select className="fi" value={f.tlsMode} onChange={(e) => set({ tlsMode: e.target.value })}>
                  <option value="disable">disable</option>
                  <option value="prefer">prefer</option>
                  <option value="require">require</option>
                  <option value="skip-verify">skip-verify</option>
                </select>
              </label>
              <label className="ds-field">
                <span className="ds-flabel">{t("ds.form.username")}</span>
                <input className="fi mono" value={f.username} onChange={(e) => set({ username: e.target.value })} />
              </label>
              {passwordField()}
            </>
          )}

          {driver === "elasticsearch" && (
            <>
              <label className="ds-field span2">
                <span className="ds-flabel">{t("ds.form.url")}</span>
                <input className="fi mono" value={f.url} placeholder="http://127.0.0.1:9200" onChange={(e) => set({ url: e.target.value })} />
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
                  <input className="fi mono" value={f.username} placeholder="elastic" onChange={(e) => set({ username: e.target.value })} />
                </label>
              )}
              {f.authType !== "none" && passwordField("ds-field" + (f.authType !== "basic" ? " span2" : ""))}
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
                  className="fi mono"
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
        <button type="button" className="btn sm" disabled={testing || !hasRequiredConn} onClick={() => void doTest()}>
          <Check size={13} />
          {testing ? t("ds.testing") : t("ds.test")}
        </button>
        <div className="ds-mfoot-r">
          <button type="button" className="btn sm ghost" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button type="button" className="btn sm pri" disabled={saving || !f.name.trim() || !hasRequiredConn} onClick={() => void doSave()}>
            {t("common.save")}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
