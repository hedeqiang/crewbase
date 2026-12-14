import type { Key } from "../i18n";

const lists: Record<string, Key> = {
  databases: "ds.tool.databases", schemas: "ds.tool.schemas", tables: "ds.tool.tables",
  projects: "ds.tool.projects", logstores: "ds.tool.logs", indices: "ds.tool.indices", aliases: "ds.tool.aliases",
};

// The argument may omit the default scope. Use the returned metadata when
// available, without guessing the driver from an opaque connection ID.
export function catalogStep(name: string, args: Record<string, unknown>, result?: string): { key: Key; preview: string } | undefined {
  if (!["ds_list_targets", "ds_search_schema", "ds_describe"].includes(name)) return;
  const targets = Array.isArray(args.targets) ? args.targets.filter((n) => typeof n === "string").join(", ") : "";
  const preview = String(targets || args.query || args.schema || args.database || args.project || "");
  let kind = String(args.kind || "");
  let driver = "";
  if (result) {
    try {
      const data = JSON.parse(result);
      kind ||= Array.isArray(data) ? data[0]?.kind : data?.kind;
      driver = data?.driver;
    } catch { /* An interrupted step may not have complete metadata. */ }
  }
  if (name === "ds_list_targets") {
    return { key: Object.hasOwn(lists, kind) ? lists[kind] : "ds.tool.catalog", preview };
  }
  if (name === "ds_describe") {
    return { key: kind === "logstore" || args.project ? "ds.tool.logFields" :
      kind === "index" ? "ds.tool.indexFields" : "ds.tool.describe", preview };
  }
  return { key: driver === "aliyun_sls" || args.project ? "ds.tool.logs" :
    driver === "elasticsearch" ? "ds.tool.indices" : "ds.tool.search", preview };
}
