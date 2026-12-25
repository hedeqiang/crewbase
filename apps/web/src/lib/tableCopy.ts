/** TSV for spreadsheets. Keep a cell on one line and don't let untrusted
 * text turn into a formula. Signed numbers should remain numeric. */
function tsvCell(value: unknown): string {
  if (value == null) return "";
  const raw = typeof value === "object" ? JSON.stringify(value) : String(value);
  const text = raw.replace(/[\r\n\t]+/g, " ");
  if (/^\s*[=+@-]/.test(text) && !/^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?%?$/i.test(text.trim())) return "'" + text;
  return text.startsWith('"') ? '"' + text.replaceAll('"', '""') + '"' : text;
}

export function tableTSV(columns: string[], rows: unknown[][], format?: (cell: string) => string): string {
  const row = (cells: unknown[]) => columns.map((_, i) => tsvCell(format ? format(String(cells[i] ?? "")) : cells[i])).join("\t");
  return [row(columns), ...rows.map(row)].join("\n");
}
