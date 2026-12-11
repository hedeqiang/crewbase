// Pure URL extraction helpers for LinkCards (kept free of React/store imports
// so Node unit tests can exercise them directly).

export const MAX_LINK_CARDS = 3; // cards shown
const TRY_LINK_CARDS = 8; // links fetched to find them (dead links take no slot)
const LINK = /\[[^\]\n]+\]\((https?:\/\/[^)\s]+)\)|(https?:\/\/[^\s<>()\u3000-\u303f\uff00-\uffef]+[^\s<>().,;:!?'"\u3000-\u303f\uff00-\uffef])/g;
const BARE_URL = /^https?:\/\/[^\s<>()\u3000-\u303f\uff00-\uffef]+[^\s<>().,;:!?'"\u3000-\u303f\uff00-\uffef]$/i;

export function localHost(h: string): boolean {
  h = h.toLowerCase().replace(/^\[|\]$/g, "").replace(/\.$/, "");
  if (h === "localhost" || h.endsWith(".localhost") || h.endsWith(".local") || h.endsWith(".internal")) return true;
  if (/^(127|10|0)\./.test(h) || /^192\.168\./.test(h) || /^169\.254\./.test(h) || /^172\.(1[6-9]|2\d|3[01])\./.test(h)) return true;
  return h.includes(":") && (h === "::1" || h === "::" || /^f[cde]/.test(h) || h.startsWith("::ffff:"));
}

/** The links worth a card, in order, without duplicates. */
export function extractCardLinks(text: string, skip?: (href: string) => boolean): string[] {
  let fence = "";
  const kept: string[] = [];
  for (const line of text.split("\n")) {
    const f = /^\s*(`{3,}|~{3,})/.exec(line)?.[1];
    if (fence) {
      if (f && f[0] === fence[0] && f.length >= fence.length) fence = "";
    } else if (f) fence = f;
    else kept.push(line);
  }
  const prose = kept.join("\n").replace(/`[^`\n]+`/g, " "); // inline code
  const out: string[] = [];
  for (const m of prose.matchAll(LINK)) {
    const raw = m[1] ?? m[2];
    let u: URL;
    try {
      u = new URL(raw);
    } catch {
      continue;
    }
    if (localHost(u.hostname) || skip?.(u.href)) continue;
    u.hash = "";
    const k = u.toString();
    if (!out.includes(k)) out.push(k);
    if (out.length >= TRY_LINK_CARDS) break;
  }
  return out;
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
    if (!BARE_URL.test(tok)) return null;
    let u: URL;
    try {
      u = new URL(tok);
    } catch {
      return null;
    }
    if ((u.protocol !== "http:" && u.protocol !== "https:") || localHost(u.hostname) || skip?.(u.href)) return null;
    u.hash = "";
    const k = u.toString();
    if (!out.includes(k)) out.push(k);
  }
  return out.length ? out : null;
}
