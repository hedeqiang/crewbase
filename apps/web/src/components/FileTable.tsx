import { Check, Copy } from "lucide-react";
import { useCopy } from "../clipboard";
import { t } from "../i18n";
import { previewTable } from "../lib/previewTable";
import { tableTSV } from "../lib/tableCopy";
import { toast } from "../store";
import "../styles/attachment-preview.css";

type Table = ReturnType<typeof previewTable>;

export function fileTable(name?: string, text?: string) {
  if (!name || !text || !/\.[ct]sv$/i.test(name)) return null;
  return previewTable(text.replace(/^\uFEFF/, ""), /\.tsv$/i.test(name) ? "\t" : ",");
}

/** CSV cells are literal text. Only spreadsheet copies normalize line breaks
 * and guard against formula injection. Source copies preserve the input. */
export function PreviewCopy({ text, table, compact }: { text: string; table?: Table; compact?: boolean }) {
  const { copied, copy } = useCopy();
  const label = t(copied ? "msg.copied" : table ? "msg.copyTable" : "msg.copy");
  return (
    <button type="button" className={compact ? "ix" : "btn sm"} aria-label={label}
      title={table && !copied ? t("msg.copyRows", { n: table.rows.length - 1 }) : label} onClick={() => {
      const value = table ? tableTSV(table.rows[0], table.rows.slice(1)) : text;
      void copy(value).then((ok) => ok || toast(t("msg.copyFailed")));
    }}>
      {copied ? <Check size={14} /> : <Copy size={14} />}
      <span className={compact ? "sr-only" : undefined} aria-live="polite">{label}</span>
    </button>
  );
}

export function FileTable({ table }: { table: NonNullable<Table> }) {
  const [head, ...rows] = table.rows;
  const size = t("msg.tableSize", { rows: rows.length, cols: head.length });
  return (
    <div className="mdtable" tabIndex={0} role="region" aria-label={size}>
      <table className={head.length >= 4 ? "att-wide" : undefined}>
        <thead><tr>{head.map((cell, j) => <th key={j} scope="col">{cell}</th>)}</tr></thead>
        <tbody>{rows.map((row, i) => <tr key={i}>{row.map((cell, j) => <td key={j}>{cell}</td>)}</tr>)}</tbody>
      </table>
    </div>
  );
}
