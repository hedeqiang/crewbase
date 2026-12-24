// Read only enough of a comma- or tab-separated file for a preview. Quoted
// fields can span lines and contain delimiters or doubled quotes.
export function previewTable(text: string, delimiter: "," | "\t", maxRows = 100, maxColumns = 30) {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  let clipped = false;
  for (let i = text.charCodeAt(0) === 0xfeff ? 1 : 0; i <= text.length; i++) {
    const c = text[i];
    if (c === '"' && (quoted || !field)) {
      if (quoted && text[i + 1] === '"') {
        field += '"';
        i++;
      } else quoted = !quoted;
    } else if (c === undefined || (!quoted && (c === delimiter || c === "\n" || c === "\r"))) {
      if (row.length < maxColumns) row.push(field);
      else clipped = true;
      field = "";
      if (c === delimiter) continue;
      if (c === "\r" && text[i + 1] === "\n") i++;
      if (row.length > 1 || row[0]) rows.push(row);
      row = [];
      if (rows.length === maxRows) {
        if (i + 1 < text.length) clipped = true;
        break;
      }
    } else field += c;
  }
  return { rows, clipped };
}
