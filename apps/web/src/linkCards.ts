// Pure URL extraction helpers for LinkCards (kept free of React/store imports
// so Node unit tests can exercise them directly).

import { parseInline, parseMarkdown, type Block, type Inline } from "./lib/markdown.ts";

export const MAX_LINK_CARDS = 3; // cards shown
const TRY_LINK_CARDS = 8; // links fetched to find them (dead links take no slot)


export function localHost(h: string): boolean {
  h = h.toLowerCase().replace(/^\[|\]$/g, "").replace(/\.$/, "");
  if (h === "localhost" || h.endsWith(".localhost") || h.endsWith(".local") || h.endsWith(".internal")) return true;
  if (/^(127|10|0)\./.test(h) || /^192\.168\./.test(h) || /^169\.254\./.test(h) || /^172\.(1[6-9]|2\d|3[01])\./.test(h)) return true;
  return h.includes(":") && (h === "::1" || h === "::" || /^f[cde]/.test(h) || h.startsWith("::ffff:"));
}

/** The links worth a card, in order, without duplicates. */
export function extractCardLinks(text: string, skip?: (href: string) => boolean): string[] {
  if (!/https?:\/\//i.test(text)) return [];
  const out: string[] = [];
  // Match the actual link targets. In particular, skip images, code and
  // formulas, and keep balanced parentheses and query strings intact.
  function visit(nodes: Inline[]) {
    for (const node of nodes) {
      if (out.length >= TRY_LINK_CARDS) break;
      if (node.t === "a") {
        const key = cardKey(node.href, skip);
        if (key && !out.includes(key)) out.push(key);
      } else if ("c" in node) visit(node.c);
    }
  }
  function scan(blocks: Block[]) {
    for (const b of blocks) {
      if (out.length >= TRY_LINK_CARDS) break;
      switch (b.t) {
        case "heading": visit(parseInline(b.text)); break;
        case "para": b.lines.forEach(line); break;
        case "list": b.items.forEach((item) => scan(item.blocks)); break;
        case "quote": scan(b.blocks); break;
        case "table":
          b.head.forEach(line);
          b.rows.forEach((row) => row.forEach(line));
          break;
      }
    }
  }
  function line(s: string) {
    if (out.length < TRY_LINK_CARDS && /https?:\/\//i.test(s)) visit(parseInline(s));
  }
  scan(parseMarkdown(text));
  return out;
}

function cardKey(href: string, skip?: (href: string) => boolean) {
  try {
    const u = new URL(href);
    if (!/^https?:$/.test(u.protocol) || u.username || u.password || localHost(u.hostname) || skip?.(u.href)) return null;
    u.hash = "";
    return u.href;
  } catch {
    return null;
  }
}

/** When a message consists solely of 1..MAX_LINK_CARDS unfurlable bare URLs
 *  (no surrounding text, markdown labels, code blocks, or local/docs URLs),
 *  returns their normalized cache keys; otherwise returns null. */
export function extractBareCardLinks(text: string, skip?: (href: string) => boolean): string[] | null {
  const trimmed = text.trim();
  if (!trimmed) return null;
  const tokens = trimmed.split(/\s+/);
  if (tokens.length > MAX_LINK_CARDS) return null;
  const out: string[] = [];
  for (const tok of tokens) {
    if (!/^https?:\/\//i.test(tok)) return null;
    const [link] = parseInline(tok);
    if (link?.t !== "a" || link.href !== tok) return null;
    const k = cardKey(tok, skip);
    if (!k) return null;
    if (!out.includes(k)) out.push(k);
  }
  return out.length ? out : null;
}
