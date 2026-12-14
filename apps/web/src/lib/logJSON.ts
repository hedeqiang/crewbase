/** Log numbers can be 64-bit IDs, precise amounts or scientific notation.
 * Format the validated tokens, not the rounded numbers from JSON.parse.
 * Also retain the source slice of each top-level field for the inspector. */
export interface JSONField {
  key: string;
  source: string;
}

const tokens = /"(?:[^"\\]|\\.)*"|[{}[\]:,]|[^\s{}[\]:,"]+/g;

export function formatLogJSON(raw: string) {
  const fields: JSONField[] = [];
  const text = raw.trim();
  if (!text.startsWith("{") && !text.startsWith("[")) return null;
  try {
    JSON.parse(text);
  } catch {
    return null;
  }
  const parts: string[] = [];
  let depth = 0;
  let previous = "";
  let key = "";
  let start = -1;
  for (const match of text.matchAll(tokens)) {
    const token = match[0];
    if (depth === 1 && token === ":") {
      key = JSON.parse(previous);
      start = match.index + 1;
    } else if (depth === 1 && start >= 0 && (token === "," || token === "}")) {
      fields.push({ key, source: text.slice(start, match.index).trim() });
      start = -1;
    }
    const closing = token === "}" || token === "]";
    const opened = previous === "{" || previous === "[";
    if (closing) depth--;
    if (previous === ":") parts.push(" ");
    else if (previous === "," || opened !== closing) parts.push("\n", "  ".repeat(depth));
    parts.push(token);
    if (token === "{" || token === "[") depth++;
    // Bound the work for pathological input. Original text stays available.
    if (depth > 64 || parts.length > 100_000) return null;
    previous = token;
  }
  return { pretty: parts.join(""), fields };
}
