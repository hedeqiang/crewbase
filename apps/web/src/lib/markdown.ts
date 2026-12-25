// Markdown → a small AST, for replies and notes (finished or streaming).
//
// A GFM-flavoured subset that models actually write: fenced code, ATX
// headings, rules, tables (with or without outer pipes, escaped \| and
// pipes inside `code`), bullet / numbered / task lists that nest by
// indentation and stay one list across blank lines (so "1. … \n\n2. …"
// counts 1, 2 and keeps its own start number), block quotes holding any
// block, and paragraphs whose single newlines are line breaks (chat style).
// Inline: `code`, ***bold italic***, **bold** / __bold__, *italic* /
// _italic_ (never inside snake_case), ~~strike~~, [links](url), <autolinks>,
// bare URLs, ![images](url), inline and display TeX, <br> and
// backslash escapes.
//
// Pure and DOM-free: Markdown.tsx renders the tree, the tests run on it.

export type Align = "left" | "center" | "right" | undefined;

export type Inline =
  | { t: "text"; s: string }
  | { t: "code"; s: string }
  | { t: "math"; s: string }
  | { t: "b" | "i" | "s"; c: Inline[] }
  | { t: "a"; href: string; c: Inline[] }
  | { t: "img"; href: string; alt: string }
  | { t: "file"; href: string; label: string; raw: string }
  | { t: "br" };

export interface ListItem {
  /** null: not a task item; otherwise whether it is checked */
  task: boolean | null;
  blocks: Block[];
}

export type Block =
  | { t: "code"; lang: string; code: string; closed: boolean }
  | { t: "math"; tex: string; raw: string; closed: boolean }
  | { t: "hr" }
  | { t: "heading"; level: 1 | 2 | 3 | 4; text: string }
  | { t: "table"; raw: string; head: string[]; align: Align[]; rows: string[][] }
  | { t: "list"; ordered: boolean; start: number; loose: boolean; items: ListItem[] }
  | { t: "quote"; blocks: Block[] }
  | { t: "para"; lines: string[] };

const MAX_DEPTH = 16;

const FENCE_RE = /^([ \t]*)(`{3,}|~{3,})[ \t]*([^\s`]*)/;
const HR_RE = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/;
const HEADING_RE = /^ {0,3}(#{1,6})[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$/;
const LIST_RE = /^([ \t]*)([-*+]|(\d{1,9})[.)])(?:([ \t]+)(.*))?$/;
const TASK_RE = /^\[([ xX])\][ \t]+/;
const QUOTE_RE = /^ {0,3}>/;
const QUOTE_STRIP_RE = /^ {0,3}> ?/;
const SEP_CELL_RE = /^[ \t]*:?-+:?[ \t]*$/;

// Tabs count as four columns when nesting lists or removing a fence's
// indentation, but must stay literal in the source (e.g. Make recipes).
const indentOf = (l: string) => {
  let n = 0;
  for (let i = 0; i < l.length; i++) {
    if (l[i] === " ") n++;
    else if (l[i] === "\t") n += 4;
    else break;
  }
  return n;
};
const blank = (l: string | undefined) => l === undefined || l.trim() === "";

/** Lines with CRLF normalised. */
export function toLines(text: string): string[] {
  const src = text.includes("\r") ? text.replace(/\r\n?/g, "\n") : text;
  return src.split("\n");
}

// Consume formulas before Markdown escapes and emphasis. No captures here:
// the same pattern is also used to skip pipes in table cells. Dollar pairs
// next to whitespace or before a digit are usually prices, not delimiters.
const INLINE_MATH = String.raw`(?:\\\((?:\\[^)\n]|[^\\\n])+\\\)|\\\[(?:\\[^\]\n]|[^\\\n])+\\\]|\$\$(?:\\.|[^$\\\n])+\$\$|\$(?![\s$])(?:\\.|[^$\\\n])+(?<!\s)\$(?![\d$]))`;
const cellMath = new RegExp(INLINE_MATH, "y");

// ---- tables -----------------------------------------------------------

/** A table row's cells: outer pipes dropped, `\|` kept as a pipe, and a pipe
 *  inside a `code span` not taken for a cell border. */
export function splitCells(line: string): string[] {
  let s = line.trim();
  if (s.startsWith("|")) s = s.slice(1);
  if (s.endsWith("|") && !s.endsWith("\\|")) s = s.slice(0, -1);
  const out: string[] = [];
  let cur = "";
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (ch === "$" || (ch === "\\" && (s[i + 1] === "(" || s[i + 1] === "["))) {
      cellMath.lastIndex = i;
      const math = cellMath.exec(s)?.[0];
      if (math) {
        cur += math;
        i += math.length - 1;
        continue;
      }
    }
    if (ch === "\\" && s[i + 1] === "|") {
      cur += "|";
      i++;
      continue;
    }
    if (ch === "`") {
      let n = 1;
      while (s[i + n] === "`") n++;
      const run = "`".repeat(n);
      const close = s.indexOf(run, i + n);
      if (close > 0 && s[close + n] !== "`") {
        cur += s.slice(i, close + n).replace(/\\\|/g, "|");
        i = close + n - 1;
        continue;
      }
      cur += run;
      i += n - 1;
      continue;
    }
    if (ch === "|") {
      out.push(cur.trim());
      cur = "";
      continue;
    }
    cur += ch;
  }
  out.push(cur.trim());
  return out;
}

const hasPipe = (l: string) => /(^|[^\\])\|/.test(l);

function isSep(l: string, cols: number): boolean {
  if (!/-/.test(l) || !/^[ \t|:-]+$/.test(l)) return false;
  const cells = splitCells(l);
  return cells.length === cols && cells.every((c) => SEP_CELL_RE.test(c));
}

function alignOf(sep: string): Align[] {
  return splitCells(sep).map((c) => {
    const t = c.trim();
    const l = t.startsWith(":"), r = t.endsWith(":");
    return l && r ? "center" : r ? "right" : l ? "left" : undefined;
  });
}

/** The header cells when lines[i] starts a table (a header row with a pipe
 *  and a delimiter row with as many cells under it). */
function tableHead(lines: string[], i: number): string[] | null {
  const l = lines[i];
  const next = lines[i + 1];
  if (next === undefined || !hasPipe(l) || !hasPipe(next) && !/^[ \t]*:?-+:?[ \t]*$/.test(next)) return null;
  const head = splitCells(l);
  if (head.length < 1 || (head.length === 1 && !/^\s*\|/.test(l))) return null;
  return isSep(next, head.length) ? head : null;
}

// ---- blocks -----------------------------------------------------------

function fenceOf(l: string) {
  const m = FENCE_RE.exec(l);
  if (!m) return null;
  // a backtick fence's info string may not hold a backtick
  if (m[2][0] === "`" && l.slice(m[0].length).includes("`")) return null;
  return { indent: indentOf(m[1]), mark: m[2], lang: m[3] };
}

function displayMathEnd(l: string): string | null {
  const line = l.trim();
  const end = line.startsWith("$$") ? "$$" : line.startsWith("\\[") ? "\\]" : null;
  if (!end) return null;
  // A same-line pair followed by prose belongs to the inline parser.
  const pos = line.indexOf(end, 2);
  return pos < 0 || pos === line.length - 2 ? end : null;
}

/** Whether a line starts a block that ends a paragraph (or a lazy line). */
function interrupts(lines: string[], i: number): boolean {
  const l = lines[i];
  if (fenceOf(l) || displayMathEnd(l) || HR_RE.test(l) || HEADING_RE.test(l) || QUOTE_RE.test(l)) return true;
  const m = LIST_RE.exec(l);
  // a numbered list may only cut into a paragraph when it starts at 1
  if (m && m[4] !== undefined && (m[5] ?? "").trim() !== "" && (!m[3] || m[3] === "1")) return true;
  return tableHead(lines, i) !== null;
}

function dedent(l: string, n: number): string {
  let i = 0;
  while (n > 0) {
    if (l[i] === " ") n--;
    else if (l[i] === "\t") n -= 4;
    else break;
    i++;
  }
  // Only a tab straddling the content boundary needs to be split.
  return (n < 0 ? " ".repeat(-n) : "") + l.slice(i);
}

/** Parses lines into blocks. With ranges, also returns for each top-level
 *  block the [start, end) line indexes it came from. */
export function parseBlocks(lines: string[], depth = 0, ranges?: [number, number][]): Block[] {
  const out: Block[] = [];
  const n = lines.length;
  let i = 0;
  while (i < n) {
    const start = i;
    const l = lines[i];
    if (blank(l)) {
      i++;
      continue;
    }
    const push = (b: Block) => {
      out.push(b);
      ranges?.push([start, i]);
    };

    const fence = fenceOf(l);
    if (fence) {
      const close = new RegExp("^[ \\t]*" + (fence.mark[0] === "`" ? "`" : "~") + "{" + fence.mark.length + ",}[ \\t]*$");
      const body: string[] = [];
      i++;
      while (i < n && !close.test(lines[i])) body.push(dedent(lines[i++], fence.indent));
      const closed = i < n;
      if (closed) i++;
      push({ t: "code", lang: fence.lang, code: body.join("\n"), closed });
      continue;
    }
    const end = displayMathEnd(l);
    if (end) {
      i++;
      let closed = l.trim().length > 2 && l.trimEnd().endsWith(end);
      // A truncated expression must not turn the rest of the reply into
      // source code. A valid continuation can itself start with "- " or
      // "> ", so prefer a real closing delimiter over a list marker.
      let boundary = -1;
      while (!closed && i < n && !blank(lines[i]) && !fenceOf(lines[i])) {
        const line = lines[i];
        if (HEADING_RE.test(line) || tableHead(lines, i)) break;
        if (boundary < 0 && (LIST_RE.test(line) || QUOTE_RE.test(line) || HR_RE.test(line))) boundary = i;
        closed = line.trimEnd().endsWith(end);
        i++;
      }
      if (!closed && boundary >= 0) i = boundary;
      const raw = lines.slice(start, i).join("\n").trim();
      const tex = raw.slice(2, closed ? -2 : undefined).trim();
      push({ t: "math", tex, raw, closed });
      continue;
    }
    if (HR_RE.test(l)) {
      i++;
      push({ t: "hr" });
      continue;
    }
    const h = HEADING_RE.exec(l);
    if (h) {
      i++;
      push({ t: "heading", level: Math.min(h[1].length, 4) as 1 | 2 | 3 | 4, text: h[2] });
      continue;
    }
    const head = tableHead(lines, i);
    if (head) {
      const align = alignOf(lines[i + 1]);
      i += 2;
      const rows: string[][] = [];
      // Replies frequently omit a blank line before the summary. Keep
      // sparse rows with a pipe, but don't swallow prose as column one.
      while (i < n && !blank(lines[i]) && (hasPipe(lines[i]) || (head.length === 1 && !interrupts(lines, i)))) {
        const cells = splitCells(lines[i++]);
        rows.push(head.map((_, j) => cells[j] ?? ""));
      }
      push({ t: "table", raw: lines.slice(start, i).join("\n"), head, align, rows });
      continue;
    }
    if (QUOTE_RE.test(l) && depth < MAX_DEPTH) {
      const inner: string[] = [];
      while (i < n) {
        const q = lines[i];
        if (QUOTE_RE.test(q)) inner.push(q.replace(QUOTE_STRIP_RE, ""));
        // a lazy line carries on the quote's paragraph
        else if (!blank(q) && !blank(inner[inner.length - 1]) && !interrupts(lines, i)) inner.push(q);
        else break;
        i++;
      }
      push({ t: "quote", blocks: parseBlocks(inner, depth + 1) });
      continue;
    }
    const lm = LIST_RE.exec(l);
    if (lm && lm[4] !== undefined && depth < MAX_DEPTH) {
      const [list, next] = parseList(lines, i, depth);
      i = next;
      push(list);
      continue;
    }
    const para: string[] = [l];
    i++;
    while (i < n && !blank(lines[i]) && !interrupts(lines, i)) para.push(lines[i++]);
    push({ t: "para", lines: para.map((p) => p.replace(/^[ \t]+/, "")) });
  }
  return out;
}

function parseList(lines: string[], i: number, depth: number): [Block, number] {
  const n = lines.length;
  const first = LIST_RE.exec(lines[i])!;
  const ordered = first[3] !== undefined;
  const base = indentOf(first[1]);
  const items: ListItem[] = [];
  let loose = false;
  while (i < n) {
    const m = LIST_RE.exec(lines[i]);
    if (!m || m[4] === undefined || indentOf(m[1]) > base + 1 || (m[3] !== undefined) !== ordered || HR_RE.test(lines[i])) break;
    const spaces = m[4].length;
    const content = indentOf(m[1]) + m[2].length + (spaces >= 1 && spaces <= 4 ? spaces : 1);
    // children may sit at the content column or, leniently, two spaces in
    const inside = Math.min(content, base + 2);
    const body: string[] = [m[5] ?? ""];
    i++;
    let gap = false;
    while (i < n) {
      const l = lines[i];
      if (blank(l)) {
        let j = i;
        while (j < n && blank(lines[j])) j++;
        if (j < n && indentOf(lines[j]) >= inside) {
          for (; i < j; i++) body.push("");
          gap = true;
          continue;
        }
        break;
      }
      if (indentOf(l) >= inside) {
        body.push(l);
        i++;
        continue;
      }
      // a lazy line carries on the item's paragraph
      if (!LIST_RE.test(l) && !interrupts(lines, i) && !blank(body[body.length - 1]) && !openFence(body)) {
        body.push(l);
        i++;
        continue;
      }
      break;
    }
    let firstLine = body[0];
    let task: boolean | null = null;
    const tm = TASK_RE.exec(firstLine);
    if (tm) {
      task = tm[1] !== " ";
      firstLine = firstLine.slice(tm[0].length);
    }
    const inner = [firstLine, ...body.slice(1).map((b) => dedent(b, content))];
    while (inner.length > 1 && blank(inner[inner.length - 1])) inner.pop();
    const blocks = parseBlocks(inner, depth + 1);
    if (gap && blocks.length > 1) loose = true;
    items.push({ task, blocks });
    if (i < n && blank(lines[i])) {
      let j = i;
      while (j < n && blank(lines[j])) j++;
      const sib = j < n ? LIST_RE.exec(lines[j]) : null;
      if (sib && sib[4] !== undefined && indentOf(sib[1]) <= base + 1 && (sib[3] !== undefined) === ordered && !HR_RE.test(lines[j])) {
        loose = true;
        i = j;
        continue;
      }
      break;
    }
  }
  return [{ t: "list", ordered, start: ordered ? parseInt(first[3]!, 10) : 1, loose, items }, i];
}

function openFence(body: string[]): boolean {
  let open: string | null = null;
  for (const l of body) {
    const f = fenceOf(l.trimStart());
    if (!f) continue;
    if (open === null) open = f.mark;
    else if (f.mark[0] === open[0] && f.mark.length >= open.length && !f.lang) open = null;
  }
  return open !== null;
}

export interface TopBlock {
  /** the block's source, as written */
  src: string;
  /** where it starts in the text */
  start: number;
  /** whether its first line is complete: text added later can no longer
   *  change the blocks before it */
  sealed: boolean;
}

/** The top-level blocks of a text, with their source and offsets (a
 *  streaming reply renders each on its own, so finished blocks never
 *  re-render and only the text after them is parsed again). */
export function topLevelBlocks(text: string): TopBlock[] {
  const raw = text.includes("\r") ? text.replace(/\r\n?/g, "\n") : text;
  const rawLines = raw.split("\n");
  const offsets: number[] = [];
  let at = 0;
  for (const l of rawLines) {
    offsets.push(at);
    at += l.length + 1;
  }
  const ranges: [number, number][] = [];
  parseBlocks(toLines(raw), 0, ranges);
  return ranges.map(([a, b]) => ({ src: rawLines.slice(a, b).join("\n"), start: offsets[a], sealed: a < rawLines.length - 1 }));
}

export function parseMarkdown(text: string): Block[] {
  return parseBlocks(toLines(text));
}

// ---- streaming ---------------------------------------------------------

const MARKER_ONLY_RE = /^[ \t]*(?:#{1,6}|[-*+]|\d{1,9}[.)]?|>|`{1,2}|~{1,2}|\|)$/;
const PARTIAL_SEP_RE = /^[ \t:|-]*$/;

/** Text still being written, made stable to render: a last line that is so
 *  far only a block marker ("-", "1.", "#", "|", the start of a table's
 *  delimiter row) is held back until it says what it is, and a table whose
 *  delimiter row is half written shows as a table already. */
export function settleStreaming(text: string): string {
  const cut = text.lastIndexOf("\n");
  const last = text.slice(cut + 1);
  // Only incomplete list/heading markers and possible tables need
  // fence context. Ordinary text and code must not rescan the whole reply.
  if (!last.trim() && (cut <= 0 || !text.slice(text.lastIndexOf("\n", cut - 1) + 1, cut).trimStart().startsWith("|"))) return text;
  const separator = PARTIAL_SEP_RE.test(last);
  const pipe = /^\s*\|/.test(last);
  const marker = MARKER_ONLY_RE.test(last) || (separator && last.includes("-"));
  if (!marker && !separator && !pipe) return text;
  const before = cut >= 0 ? text.slice(0, cut) : "";
  const prevStart = before.lastIndexOf("\n") + 1;
  const prev = before.slice(prevStart);
  if (fenceOpenIn(before)) return text;
  const prevPrev = before.slice(0, Math.max(0, prevStart - 1));
  const above = prevPrev.slice(prevPrev.lastIndexOf("\n") + 1);
  const headerAbove = cut >= 0 && hasPipe(prev) && (prevStart === 0 || !hasPipe(above));
  if (headerAbove && !last.trim() && /^\s*\|/.test(prev)) return before.slice(0, Math.max(0, prevStart - 1));
  if (headerAbove && separator) {
    const cols = splitCells(prev).length;
    if (isSep(last, cols)) return text;
    if (cols > 1 || /^\s*\|/.test(prev)) return before + "\n|" + " --- |".repeat(cols);
  }
  // a row that may be a table's header: wait for its delimiter row
  if (pipe && !hasPipe(prev)) return before;
  if (marker) return before;
  return text;
}

function fenceOpenIn(text: string): boolean {
  if (!text.includes("```") && !text.includes("~~~")) return false;
  let open: string | null = null;
  for (const l of toLines(text)) {
    const f = fenceOf(l);
    if (!f) continue;
    if (open === null) open = f.mark;
    else if (f.mark[0] === open[0] && f.mark.length >= open.length && !f.lang) open = null;
  }
  return open !== null;
}

// ---- inline -----------------------------------------------------------

const URL_TAIL = String.raw`[^\s<>()\u3000-\u303f\uff00-\uffef]*(?:\([^\s<>()]*\)[^\s<>()\u3000-\u303f\uff00-\uffef]*)*`;
export const BARE_URL = new RegExp(String.raw`(https?:\/\/` + URL_TAIL + String.raw`(?<![.,;:!?'"*~])(?<!:\/\/))`, "giu");
const INLINE_RE = new RegExp(
  [
    INLINE_MATH,
    String.raw`\\([!-/:-@[-\x60{-~])`, // 1 escape
    String.raw`(\x60+)([^\x60\n]|[^\x60\n][^\n]*?[^\x60\n])\2(?!\x60)`, // 2 run, 3 code
    String.raw`!\[([^\]\n]*)\]\(\s*<?(https?:\/\/(?:[^\s<>()]|\([^\s<>()]*\))+)>?(?:\s+"[^"\n]*")?\s*\)`, // 4 alt, 5 src
    String.raw`\[((?:[^[\]\n]|\[[^[\]\n]*\])+)\]\(\s*<?((?:https?:\/\/|mailto:)` + URL_TAIL + String.raw`)>?(?:\s+"[^"\n]*")?\s*\)`, // 6 text, 7 href
    String.raw`<((?:https?:\/\/|mailto:)[^\s<>]+)>`, // 8 autolink
    String.raw`(<br\s*\/?>)`, // 9
    String.raw`\*\*\*(?=\S)([^\n]*?\S)\*\*\*`, // 10 bold italic
    String.raw`\*\*(?=\S)([^\n]*?\S)\*\*(?!\*)`, // 11 bold
    String.raw`(?<![\p{L}\p{N}_])__(?=\S)([^\n]*?\S)__(?![\p{L}\p{N}_])`, // 12 bold
    String.raw`\*(?=[^\s*])((?:[^*\n]|\*\*[^*\n]+\*\*)*?[^\s*])\*(?!\*)`, // 13 italic
    String.raw`(?<![\p{L}\p{N}_])_(?=[^\s_])([^_\n]*?[^\s_])_(?![\p{L}\p{N}_])`, // 14 italic
    String.raw`~~(?=\S)([^~\n]*?\S)~~`, // 15 strike
    // a bare URL: one ending in "(…)" keeps it; otherwise trailing punctuation stays outside
    BARE_URL.source, // 16 bare url
    // File destinations can contain spaces and one level of balanced parentheses.
    String.raw`!?\[([^[\]\n]*)\]\((?:[ \t]*<([^<>\n]+)>|((?:[^\n()<>"]|\([^\n()]*\))+)(?<![ \t]))(?:[ \t]+"[^"\n]*")?[ \t]*\)`, // 17 label, 18/19 path
  ].join("|"),
  "giu",
);

/** Inline Markdown as a tree (text nodes merged). */
export function parseInline(s: string, depth = 0): Inline[] {
  const out: Inline[] = [];
  const text = (v: string) => {
    if (!v) return;
    const last = out[out.length - 1];
    if (last && last.t === "text") last.s += v;
    else out.push({ t: "text", s: v });
  };
  if (depth > MAX_DEPTH) {
    text(s);
    return out;
  }
  const re = new RegExp(INLINE_RE.source, INLINE_RE.flags);
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(s))) {
    text(s.slice(last, m.index));
    last = m.index + m[0].length;
    const kids = (v: string) => parseInline(v, depth + 1);
    if (m[1] !== undefined) text(m[1]);
    else if (m[3] !== undefined) out.push({ t: "code", s: m[2].length > 1 && m[3].startsWith(" ") && m[3].endsWith(" ") ? m[3].slice(1, -1) : m[3] });
    else if (m[5] !== undefined) out.push({ t: "img", href: m[5], alt: m[4] });
    else if (m[7] !== undefined) out.push({ t: "a", href: m[7], c: kids(m[6]) });
    else if (m[8] !== undefined) out.push({ t: "a", href: m[8], c: [{ t: "text", s: m[8].replace(/^mailto:/, "") }] });
    else if (m[9] !== undefined) out.push({ t: "br" });
    else if (m[10] !== undefined) out.push({ t: "b", c: [{ t: "i", c: kids(m[10]) }] });
    else if (m[11] !== undefined || m[12] !== undefined) out.push({ t: "b", c: kids(m[11] ?? m[12]) });
    else if (m[13] !== undefined || m[14] !== undefined) out.push({ t: "i", c: kids(m[13] ?? m[14]) });
    else if (m[15] !== undefined) out.push({ t: "s", c: kids(m[15]) });
    else if (m[16] !== undefined) out.push({ t: "a", href: m[16], c: [{ t: "text", s: m[16] }] });
    else if (m[17] !== undefined) {
      const href = (m[18] ?? m[19]).trim();
      if (!href || /^(?!file:\/\/|[a-z]:[\\/])[a-z][\w+.-]*:|^[?#]/i.test(href)) text(m[0]);
      else out.push({ t: "file", href, label: inlineText(kids(m[17])), raw: m[0] });
    } else {
      const width = m[0].startsWith("$") && !m[0].startsWith("$$") ? 1 : 2;
      out.push({ t: "math", s: m[0].slice(width, -width).trim() });
    }
  }
  text(s.slice(last));
  return out;
}

/** The plain text of inline nodes (for titles and accessible names). */
export function inlineText(nodes: Inline[]): string {
  return nodes.map((x) => (x.t === "text" || x.t === "code" || x.t === "math" ? x.s : x.t === "img" ? x.alt : x.t === "file" ? x.label : x.t === "br" ? "\n" : inlineText(x.c))).join("");
}
