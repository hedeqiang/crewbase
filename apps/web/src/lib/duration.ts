// Go duration strings as the daemon takes them for workflow step timeouts
// ("45m", "2h", "1h30m", "1.5h"; see features/workflows parseTimeout).

const DURATION_RE = /^\d+(\.\d+)?(ms|s|m|h)(\d+(\.\d+)?(ms|s|m|h))*$/;

/** True for "" or "0" (the default) or a well-formed Go duration. */
export function validTimeout(v: string | undefined | null): boolean {
  const s = (v ?? "").trim();
  return !s || s === "0" || DURATION_RE.test(s);
}
