import type { DataSourceDriver, DataSourceView, ParsedConnectionURI } from "../../../api";
import { DEFAULT_PORT } from "./util";

/** The connection fields that belong to one engine. */
export interface DriverDraft {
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

export interface ConnForm extends DriverDraft {
  driver: DataSourceDriver;
  uri: string;
  name: string;
  env: string;
  description: string;
}

export function emptyDriverDraft(d: DataSourceDriver): DriverDraft {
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

export const driverPart = (f: ConnForm): DriverDraft => ({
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

export function initialForm(initial: DataSourceView | null, presetDriver: DataSourceDriver): ConnForm {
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

/** Picking an engine for a new connection alone is reversible. Include
 * edits on the other engine tabs in the discard decision. */
export function changedConnection(f: ConnForm, initial: DataSourceView | null, cached: Partial<Record<DataSourceDriver, DriverDraft>>) {
  const original = initialForm(initial, f.driver);
  if ((Object.keys(original) as (keyof ConnForm)[]).some((k) => f[k] !== original[k])) return true;
  return (Object.keys(cached) as DataSourceDriver[]).some((driver) => {
    const draft = cached[driver];
    if (!draft || driver === f.driver) return false;
    const blank = emptyDriverDraft(driver);
    return (Object.keys(blank) as (keyof DriverDraft)[]).some((k) => draft[k] !== blank[k]);
  });
}

/** Never inherit fields or credentials from a previously selected engine.
 *  Only a name supplied by the user takes priority over a fresh suggestion. */
export function parsedDraft(result: ParsedConnectionURI, customName: string, env: string): Omit<ConnForm, "description"> {
  const { driver } = result;
  let suggestion = result.database || result.host;
  if (!suggestion && result.url) {
    if (driver === "sqlite") suggestion = result.url.split("/").pop()?.replace(/\.[^.]+$/, "");
    if (driver === "elasticsearch") suggestion = new URL(result.url).hostname;
  }
  return {
    ...emptyDriverDraft(driver),
    ...result,
    name: customName.trim() ? customName : suggestion || "",
    env: driver === "sqlite" ? "local" : env,
    uri: "",
  };
}
