// Pure helpers for silky streaming Markdown:
//  1. healStreamingMarkdown: temporarily closes unterminated inline syntax
//     (**bold, *italic, `code, ~~strike, [label](url) on the active last line
//     so raw punctuation never flashes and jumps mid-stream.
//  2. tokenizeStreamText: splits plain text into prefix-invariant display
//     tokens (intact Latin words + per-grapheme CJK/emoji) so only newly
//     revealed tokens trigger the blur-in reveal without ever re-animating
//     already visible text.

const FENCE_START_RE = /^\s*(`{3,}|~{3,})/;
const FENCE_END_RE = /^\s*(`{3,}|~{3,})\s*$/;
const LINE_PREFIX_RE = /^(\s*(?:>\s?)*(?:#{1,6}\s+|(?:[-*+]|\d+[.)])\s+(?:\[[ xX]\]\s+)?)?)(.*)$/;
const WORD_OR_SPACE_RE = /[A-Za-z0-9][A-Za-z0-9'’-]*[ \t]*|[ \t]+/g;
const UNCLOSED_LINK_RE = /\[([^\]\n]+)\]\(([^)\s]*)$/;

const MAX_ANIM_TOKENS = 600;

const graphemeSegmenter: Intl.Segmenter | null =
  typeof Intl !== "undefined" && typeof Intl.Segmenter === "function"
    ? new Intl.Segmenter(undefined, { granularity: "grapheme" })
    : null;

// Plain punctuation and common Han characters each form one grapheme.
// Leave combining marks, CRLF, emoji and other scripts to the segmenter.
const SIMPLE_RUN = /^[\x20-\x7e\u4e00-\u9fff，。！？、：；]+$/;

function pushGraphemes(s: string, out: string[], limit: number): number {
  if (graphemeSegmenter && s.length > 1 && !SIMPLE_RUN.test(s)) {
    for (const seg of graphemeSegmenter.segment(s)) {
      if (out.length >= limit) return seg.index;
      out.push(seg.segment);
    }
    return s.length;
  }
  let consumed = 0;
  for (const ch of s) {
    if (out.length >= limit) return consumed;
    out.push(ch);
    consumed += ch.length;
  }
  return s.length;
}

/** Splits a plain-text slice into prefix-invariant animation tokens.
 *  ASCII/alphanumeric words stay whole (with trailing spaces attached) so
 *  kerning and line breaks stay natural; CJK characters and emoji become
 *  individual graphemes so streaming produces a continuous blur-in wave. */
export function tokenizeStreamText(text: string): string[] {
  // For plain words, adjacent tokens need a separator. Even with a
  // leading space the shortest input producing 601 tokens is 1200 chars.
  if (text.length < 2 * MAX_ANIM_TOKENS && /^[a-zA-Z0-9 \t]+$/.test(text)) return text.match(WORD_OR_SPACE_RE) ?? [];
  const out: string[] = [];
  WORD_OR_SPACE_RE.lastIndex = 0;
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = WORD_OR_SPACE_RE.exec(text))) {
    if (m.index > last) {
      const gap = text.slice(last, m.index);
      const consumed = pushGraphemes(gap, out, MAX_ANIM_TOKENS);
      if (consumed < gap.length) {
        out.push(text.slice(last + consumed));
        return out;
      }
    }
    if (out.length >= MAX_ANIM_TOKENS) {
      out.push(text.slice(m.index));
      return out;
    }
    out.push(m[0]);
    last = m.index + m[0].length;
  }
  if (last < text.length) {
    const tail = text.slice(last);
    const consumed = pushGraphemes(tail, out, MAX_ANIM_TOKENS);
    if (consumed < tail.length) {
      out.push(tail.slice(consumed));
    }
  }
  return out;
}

function insideOpenFence(lines: string[]): boolean {
  let fence: string | null = null;
  for (const line of lines) {
    const f = FENCE_START_RE.exec(line);
    if (f) {
      if (fence === null) fence = f[1];
      else if (f[1][0] === fence[0] && f[1].length >= fence.length && FENCE_END_RE.test(line)) fence = null;
    }
  }
  return fence !== null;
}

interface OpenMark {
  delim: "**" | "~~" | "*";
  at: number;
}

/** Temporarily repairs unterminated inline Markdown on the actively streaming
 *  last line of a block. Leaves fenced code blocks, tables, and completed
 *  lines completely untouched. */
export function healStreamingMarkdown(block: string): string {
  if (!block) return block;
  const normalized = block.includes("\r") ? block.replace(/\r\n/g, "\n") : block;
  const start = normalized.lastIndexOf("\n") + 1;
  const lastLine = normalized.slice(start);
  if (/^\s*(?:\$\$|\\\[)/.test(normalized) || !/[`*~[]/.test(lastLine) || /^\s*\|/.test(lastLine)) return block;
  if (/`{3}|~{3}/.test(normalized)) {
    if (FENCE_START_RE.test(lastLine) || insideOpenFence(normalized.split("\n"))) return block;
  }

  const pm = LINE_PREFIX_RE.exec(lastLine);
  const prefix = pm ? pm[1] : "";
  let body = pm ? pm[2] : lastLine;
  if (!body) return block;

  // Walk the line to find unclosed inline code or emphasis markers.
  let codeStart = -1;
  const stack: OpenMark[] = [];
  const marks = /`|\*\*?|~~/g;
  let match: RegExpExecArray | null;
  while ((match = marks.exec(body))) {
    const i = match.index;
    if (match[0] === "`") {
      codeStart = codeStart < 0 ? i : -1;
      continue;
    }
    if (codeStart >= 0) continue;
    const delim = match[0] as OpenMark["delim"];
    const idx = stack.findIndex((mark) => mark.delim === delim);
    if (idx >= 0) {
      if (delim !== "*" || !/\s/.test(body[i - 1])) stack.splice(idx, 1);
    } else if (delim !== "*" || i + 1 === body.length || !/\s/.test(body[i + 1])) {
      // A lone trailing star may become bold. Leave "2 * 3" untouched.
      stack.push({ delim, at: i });
    }
  }

  // Handle unclosed inline code first: strip dangling bare `, otherwise close it.
  if (codeStart >= 0) {
    if (codeStart === body.length - 1) {
      body = body.slice(0, codeStart);
    } else {
      body += "`";
    }
  } else {
    // Handle an unclosed markdown link `[label](url` at the end of the line.
    const lm = UNCLOSED_LINK_RE.exec(body);
    if (lm) {
      // A partially streamed destination can already look like a valid
      // host or file. Keep the label inert until the closing parenthesis.
      const start = body[lm.index - 1] === "!" ? lm.index - 1 : lm.index;
      body = body.slice(0, start) + lm[1];
    }
  }

  // Strip trailing empty open markers (e.g. a bare `**` or `*` at EOL with no
  // text after it yet), then close remaining open markers in LIFO order.
  while (stack.length > 0) {
    const top = stack[stack.length - 1];
    if (top.at + top.delim.length === body.length) {
      body = body.slice(0, top.at);
      stack.pop();
    } else {
      break;
    }
  }

  if (stack.length > 0) {
    let suffix = "";
    for (let i = stack.length - 1; i >= 0; i--) {
      suffix += stack[i].delim;
    }
    body += suffix;
  }

  const healedLine = prefix + body;
  if (healedLine === lastLine) return block;
  return normalized.slice(0, start) + healedLine;
}
