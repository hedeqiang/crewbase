import type { RelayHost } from "../tunnel";

/** Parses #/pair?host=…&key=…&code=… (relay) or #/pair?code=… (same network). */
export function pairParams(hash = location.hash): { code: string; relay: RelayHost | null } | null {
  const m = /^#\/pair\?(.*)$/.exec(hash);
  if (!m) return null;
  const q = new URLSearchParams(m[1]);
  const host = q.get("host") ?? "";
  const key = q.get("key") ?? "";
  return { code: q.get("code") ?? "", relay: host && key ? { host, key } : null };
}
