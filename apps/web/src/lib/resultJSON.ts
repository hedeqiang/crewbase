import type { DataSourceQueryResult } from "../api";
import type { LogProjection } from "./logEntries";
import { formatLogJSON } from "./logJSON";

/** Choose one representation for the whole selection. Pagination and copy
 * must agree even if only the last page contains a non-JSON log. */
export function jsonSelection(columns: DataSourceQueryResult["columns"], rows: unknown[][], logs: LogProjection | null, includeMetadata = false) {
  const bodies = !!logs && rows.length > 0 && rows.every((row) => logs.byRow.get(row)?.json);
  const keys = columns.map((column) => column.name);
  // SQL joins can return duplicate field names. Never overwrite a field.
  const taken = new Set(keys);
  if (taken.size !== keys.length) {
    const next = new Map<string, number>();
    keys.forEach((name, index) => {
      let suffix = next.get(name);
      if (suffix) {
        while (taken.has(name + "_" + suffix)) suffix++;
        keys[index] = name + "_" + suffix;
        taken.add(keys[index]);
      }
      next.set(name, (suffix ?? 1) + 1);
    });
  }
  function text(slice = rows) {
    if (bodies && logs && !includeMetadata) {
      const raw = "[" + slice.map((row) => logs.byRow.get(row)!.raw).join(",") + "]";
      return formatLogJSON(raw)?.pretty ?? raw;
    }
    return JSON.stringify(slice.map((row) => Object.fromEntries(keys.map((key, i) => [key, row[i]]))), null, 2);
  }
  return { bodies, text };
}
