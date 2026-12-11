// Turning whatever a failed call threw into one line a person can read.
// API errors (ApiError: status + the backend's message) get a short friendly
// reason for the common HTTP statuses and network failures; the backend's
// own detail is kept after it, since it is usually the useful part.
import { t, type Key } from "../i18n";

type Translate = (key: Key, vars?: Record<string, string | number>) => string;

/** The HTTP status of an API error (undefined for anything else). */
export function errStatus(e: unknown): number | undefined {
  const s = (e as { status?: unknown } | null | undefined)?.status;
  return typeof s === "number" ? s : undefined;
}

/** The machine code of an API error ("workspace_missing", …), or "". */
export function errCode(e: unknown): string {
  const c = (e as { code?: unknown } | null | undefined)?.code;
  return typeof c === "string" ? c : "";
}

/** The name of an Error ("AbortError", "PasswordException", …), or "". */
export function errName(e: unknown): string {
  const n = (e as { name?: unknown } | null | undefined)?.name;
  return typeof n === "string" ? n : "";
}

/** The raw message of e, without any rewording. */
export function rawErr(e: unknown): string {
  if (e == null) return "";
  if (typeof e === "string") return e;
  const m = (e as { message?: unknown }).message;
  if (typeof m === "string" && m) return m;
  if (e instanceof Error) return e.name;
  if (typeof e === "object") {
    try {
      const s = JSON.stringify(e);
      if (s && s !== "{}") return s;
    } catch {
      /* cyclic: fall through */
    }
  }
  return String(e);
}

// fetch() and the relay tunnel reject with these when the request never got
// an answer (crewd down, wifi gone, the tunnel closed)
const NETWORK_RE = /failed to fetch|networkerror|network error|load failed|network request failed|err_connection|econnrefused|tunnel closed|socket hang up/i;

// a status text the server sent instead of a message: says nothing more
// than the friendly reason
const GENERIC_RE = /^(bad request|unauthorized|forbidden|not found|request timeout|conflict|payload too large|content too large|too many requests|internal server error|bad gateway|service unavailable|gateway timeout|http_\d+)$/i;

const STATUS_KEY: Record<number, Key> = {
  401: "err.unauthorized",
  403: "err.forbidden",
  404: "err.notFound",
  408: "err.timeout",
  409: "err.conflict",
  413: "err.tooLarge",
  429: "err.rateLimited",
  500: "err.server",
  502: "err.unavailable",
  503: "err.unavailable",
  504: "err.timeout",
};

// statuses whose backend message says it best: the friendly reason only
// stands in when the message is empty or generic
const DETAIL_FIRST = new Set([403, 404, 409]);

/** errMsg with an explicit translator (pure; tested in scripts/errors.test.ts). */
export function describeError(e: unknown, tr: Translate): string {
  const status = errStatus(e);
  // an API error's own message, even when empty (not its class name)
  const msg = (e as { message?: unknown } | null | undefined)?.message;
  const detail = (status !== undefined && typeof msg === "string" ? msg : rawErr(e)).trim();
  const name = errName(e);
  if (name === "TimeoutError") return tr("err.timeout");
  if ((status === undefined || status === 0) && NETWORK_RE.test(detail)) return tr("err.network");
  if (status === 0) return tr("err.network");
  if (status === undefined) return detail || tr("err.unknown");
  const key = STATUS_KEY[status] ?? (status >= 500 ? "err.server" : undefined);
  const generic = !detail || GENERIC_RE.test(detail);
  if (!key) return generic ? tr("err.http", { status }) : detail;
  if (generic) return tr(key);
  if (DETAIL_FIRST.has(status)) return detail;
  return tr("err.withDetail", { reason: tr(key), detail });
}

/** A readable message for anything a failed call threw: API errors get a
 *  friendly reason for common HTTP statuses / network failures (with the
 *  backend's detail kept), other errors their message. */
export function errMsg(e: unknown): string {
  return describeError(e, t);
}
