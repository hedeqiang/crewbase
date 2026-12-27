// Pure URL safety and localhost link helpers for the Preview panel.

/** Ensures a preview URL uses http(s) and is NOT same-origin with this app
 *  (framing our own origin with allow-scripts + allow-same-origin would escape the sandbox). */
export function isSafeFrameURL(u: string): boolean {
  try {
    const parsed = new URL(u);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return false;
    if (typeof location !== "undefined" && location?.origin && parsed.origin === location.origin) return false;
    return true;
  } catch {
    return false;
  }
}

/** host:port/path of a URL, for the address line. */
export function addrOf(u: string): string {
  try {
    const x = new URL(u);
    return x.host + (x.pathname === "/" ? "" : x.pathname) + x.search;
  } catch {
    return u;
  }
}

const LOCAL_RE = /https?:\/\/(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(?::\d{1,5})?(?:\/[^\s<>()`'"\u3000-\u303f\uff00-\uffef]*)?/g;

/** localhost addresses in an answer (outside code), at most three. */
export function localLinks(text: string): string[] {
  const prose = text.replace(/(```|~~~)[\s\S]*?(\1|$)/g, " ").replace(/`[^`\n]*`/g, " ");
  const out: string[] = [];
  for (const m of prose.matchAll(LOCAL_RE)) {
    const u = m[0].replace(/[.,;:!?)\]]+$/, "").replace("//0.0.0.0", "//127.0.0.1");
    if (!isSafeFrameURL(u)) continue;
    if (!out.includes(u)) out.push(u);
    if (out.length === 3) break;
  }
  return out;
}

/** Replay a saved local artifact path on the current runtime. The port
 * from an old session may now belong to another program. */
export function artifactURLAt(saved: string, home: string): string | null {
  try {
    const u = new URL(saved);
    const base = new URL(home);
    for (const url of [u, base]) {
      if (url.protocol !== "http:" || !["127.0.0.1", "localhost", "[::1]"].includes(url.hostname) || url.username || url.password) return null;
    }
    // Assign components individually so even a path starting with // cannot change the host.
    base.pathname = u.pathname;
    base.search = u.search;
    base.hash = u.hash;
    return isSafeFrameURL(base.href) ? base.href : null;
  } catch {
    return null;
  }
}
