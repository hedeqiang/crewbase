// A failed turn's error, said in plain words. The daemon passes on what the
// model provider answered ("magpie: bad_request: HTTP 400: DeepSeek: The
// `reasoning_content` in the thinking mode must be passed back …"): useful
// to whoever runs Crewbase, noise to everyone else in a channel. The feed
// shows the reason and keeps the provider's words one click away.
import type { Key } from "../i18n";

const RULES: [RegExp, Key][] = [
  [/context(_| )length|maximum context|context window|too many tokens|prompt is too long|max_tokens/i, "turnErr.context"],
  [/quota|insufficient_balance|billing|credit balance|usage limit/i, "turnErr.quota"],
  [/rate.?limit|too many requests|\b429\b/i, "turnErr.rateLimited"],
  [/unauthori[sz]ed|invalid.{0,12}(api )?key|authentication|permission denied|forbidden|\b40[13]\b/i, "turnErr.auth"],
  [/deadline exceeded|timed? ?out|timeout/i, "turnErr.timeout"],
  [/connection refused|no such host|connection reset|unexpected eof|\beof\b|network is unreachable|dial tcp/i, "turnErr.network"],
  [/overloaded|unavailable|bad gateway|internal server error|\b50[0-4]\b|\b529\b/i, "turnErr.down"],
  [/bad_request|invalid_request|\b400\b|\b422\b/i, "turnErr.rejected"],
];

/** The plain reason for a failed turn's error, or undefined when it does
 *  not look like a model provider's answer (shown as it is). */
export function turnErrorKey(raw: string): Key | undefined {
  if (!raw) return undefined;
  for (const [re, key] of RULES) if (re.test(raw)) return key;
  return undefined;
}
