import type { TailscaleStatus } from "../api/admin";

export function localHost(host: string) {
  return host === "localhost" || host === "127.0.0.1" || host === "[::1]";
}

export type PairRoute = { via: "tailscale" | "lan"; origin: string } | { via: "relay" };

// Local pages cannot be reached by scanning their own address. For remote
// pages use the origin already in the browser, including a Docker sidecar.
export function pairingRoutes(origin: string, relay: boolean, tail?: TailscaleStatus | null): PairRoute[] {
  const page = new URL(origin);
  const out: PairRoute[] = [];
  if (relay) out.push({ via: "relay" });
  if (localHost(page.hostname)) {
    if (tail?.state === "ready" && tail.url && /^https:\/\/[a-z0-9.-]+\.ts\.net(:\d+)?$/.test(tail.url)) {
      out.push({ via: "tailscale", origin: tail.url });
    }
  } else if (page.protocol === "https:" && page.hostname.endsWith(".ts.net")) {
    out.push({ via: "tailscale", origin: page.origin });
  } else if (!relay) {
    out.push({ via: "lan", origin: page.origin });
  }
  return out;
}

export function directPairLink(origin: string, code: string): string {
  return `${origin}/#/pair?code=${encodeURIComponent(code)}`;
}
