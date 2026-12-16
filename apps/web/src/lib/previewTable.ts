/** A bounded, read-only CSV/TSV preview. Leave ambiguous files in source view
 * rather than silently losing fields or guessing how to realign a row. */
export function previewTable(text: string, separator: "," | "\t") {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  let closed = false;
  let truncated = false;
  for (let i = 0; i <= text.length; i++) {
    const c = text[i];
    if (quoted) {
      if (c === undefined) return null;
      if (c !== '"') field += c;
      else if (text[i + 1] === '"') { field += '"'; i++; }
      else { quoted = false; closed = true; }
    } else if (c === separator || c === "\r" || c === "\n" || c === undefined) {
      if (!row.length && !field && !closed && c !== separator) continue;
      if (row.length >= 50) return null;
      row.push(field);
      field = "";
      closed = false;
      if (c === separator) continue;
      if (rows.length && row.length !== rows[0].length) return null;
      if (rows.length >= 201) { truncated = true; break; }
      rows.push(row);
      row = [];
    } else if (closed) return null;
    else if (c === '"' && !field) quoted = true;
    else field += c;
  }
  return rows.length && rows[0].length > 1 ? { rows, truncated } : null;
}
