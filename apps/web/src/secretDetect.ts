/** Client-side high-confidence secret detection for the chat composer.
 *  Matches the same token shapes scrubbed by features/redact/redact.go so
 *  pasted API keys can be stored directly into the encrypted vault and
 *  replaced with `vault:crewbase/<name>` references before sending. */

export interface DetectedSecret {
  /** Stable key for React lists and deduplication (equals the raw value). */
  value: string;
  /** Masked preview, e.g. "sk-l…9a2f". */
  masked: string;
  /** Suggested non-reserved vault secret name, e.g. "github_token". */
  suggestedName: string;
  /** Human-readable kind label key. */
  kind: "api_key" | "github" | "slack" | "aws" | "google" | "bearer" | "private_key" | "token";
}

const RESERVED_NAMES = new Set(["anthropic", "openai", "gemini", "deepseek"]);
const RESERVED_PREFIXES = ["provider-", "mcp-", "im-", "agentdocs-"];
const RESERVED_SUFFIXES = ["-bot", "-app"];

export function isReservedSecretName(name: string): boolean {
  const low = name.trim().toLowerCase();
  if (!low || RESERVED_NAMES.has(low)) return true;
  return RESERVED_PREFIXES.some((p) => low.startsWith(p)) || RESERVED_SUFFIXES.some((s) => low.endsWith(s));
}

export function normalizeSecretName(raw: string): string {
  let s = raw
    .trim()
    .toLowerCase()
    .replace(/^vault:crewbase\//, "")
    .replace(/^crewbase\//, "")
    .replace(/[^a-z0-9._@-]+/g, "_")
    .replace(/^[._-]+|[._-]+$/g, "");
  if (s.length > 56) s = s.slice(0, 56).replace(/[._-]+$/g, "");
  if (!s) s = "secret";
  if (isReservedSecretName(s)) {
    for (const p of RESERVED_PREFIXES) {
      if (s.startsWith(p)) {
        s = "user_" + s;
        break;
      }
    }
    if (isReservedSecretName(s)) s += "_secret";
    if (s.length > 64) s = s.slice(0, 64);
  }
  return s;
}

export function maskSecret(v: string): string {
  const s = v.trim();
  if (s.startsWith("-----BEGIN")) return "PRIVATE KEY";
  if (s.length <= 8) return "••••";
  return `${s.slice(0, 4)}…${s.slice(-4)}`;
}

interface PatternDef {
  re: RegExp;
  kind: DetectedSecret["kind"];
  defaultName: (val: string) => string;
  /** If set, extract group index as the secret value instead of full match. */
  group?: number;
}

const PATTERNS: PatternDef[] = [
  {
    re: /-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----[\s\S]*?-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----/g,
    kind: "private_key",
    defaultName: () => "private_key",
  },
  {
    re: /\bsk-ant-[A-Za-z0-9_-]{16,}/g,
    kind: "api_key",
    defaultName: () => "anthropic_api_key",
  },
  {
    re: /\bsk_(?:live|test)_[A-Za-z0-9]{16,}/g,
    kind: "api_key",
    defaultName: () => "stripe_api_key",
  },
  {
    re: /\bsk-[A-Za-z0-9_-]{16,}/g,
    kind: "api_key",
    defaultName: () => "api_key",
  },
  {
    re: /\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}/g,
    kind: "github",
    defaultName: () => "github_token",
  },
  {
    re: /\bgithub_pat_[A-Za-z0-9_]{20,}/g,
    kind: "github",
    defaultName: () => "github_token",
  },
  {
    re: /\bxox[abprs]-[A-Za-z0-9-]{10,}/g,
    kind: "slack",
    defaultName: () => "slack_token",
  },
  {
    re: /\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/g,
    kind: "aws",
    defaultName: () => "aws_access_key",
  },
  {
    re: /\bAIza[0-9A-Za-z_-]{35}\b/g,
    kind: "google",
    defaultName: () => "google_api_key",
  },
  {
    re: /\bcbd_[A-Za-z0-9_-]{32,}/g,
    kind: "token",
    defaultName: () => "crewbase_token",
  },
  {
    re: /\bBearer\s+([A-Za-z0-9\-._~+/]{16,}=*)/gi,
    kind: "bearer",
    group: 1,
    defaultName: () => "bearer_token",
  },
];

/** Look immediately before matchIndex for an env-var style hint like `STRIPE_KEY=`. */
function contextNameHint(text: string, matchIndex: number): string | null {
  const before = text.slice(Math.max(0, matchIndex - 48), matchIndex);
  const m = /\b([A-Za-z][A-Za-z0-9_-]{1,36})\s*(?:=|:|：)\s*["']?$/.exec(before);
  if (!m) return null;
  const cand = m[1];
  // Ignore generic words like "authorization", "header", "key", "token" alone when pattern already knows better
  if (/^(authorization|bearer|header|value|secret)$/i.test(cand)) return null;
  return normalizeSecretName(cand);
}

/** Detect unique high-confidence secret values inside text. */
export function detectSecrets(text: string): DetectedSecret[] {
  if (!text || text.length < 16) return [];
  // Track matched spans so overlapping patterns (e.g. Bearer sk-...) don't double-count.
  const spans: [number, number][] = [];
  const seen = new Map<string, DetectedSecret>();
  const usedNames = new Set<string>();

  const overlaps = (s: number, e: number) => spans.some(([a, b]) => s < b && e > a);

  for (const p of PATTERNS) {
    p.re.lastIndex = 0;
    let m: RegExpExecArray | null;
    while ((m = p.re.exec(text)) !== null) {
      const full = m[0];
      const val = p.group ? m[p.group] : full;
      if (!val || val.includes("vault:crewbase/")) continue;
      const start = p.group ? m.index + full.indexOf(val) : m.index;
      const end = start + val.length;
      if (overlaps(start, end)) continue;
      spans.push([start, end]);
      if (seen.has(val)) continue;

      const fallback = normalizeSecretName(p.defaultName(val));
      const hint = contextNameHint(text, m.index);
      const isGeneric = fallback === "api_key" || fallback === "bearer_token" || fallback === "token";
      const useHint = hint && (isGeneric || /[_-]/.test(hint));
      const base = useHint ? hint : fallback;
      const suggestedName = uniqueName(base, usedNames);
      usedNames.add(suggestedName);
      seen.set(val, {
        value: val,
        masked: maskSecret(val),
        suggestedName,
        kind: p.kind,
      });
    }
  }
  return Array.from(seen.values());
}

export function uniqueName(base: string, existing: Set<string>): string {
  const clean = normalizeSecretName(base);
  if (!existing.has(clean)) return clean;
  for (let i = 2; i < 100; i++) {
    const cand = `${clean}_${i}`;
    if (!existing.has(cand)) return cand;
  }
  return `${clean}_${Date.now().toString(36).slice(-4)}`;
}

/** Replace each secret value in text with its `vault:crewbase/<name>` reference. */
export function replaceSecretsWithRefs(text: string, entries: { value: string; name: string }[]): string {
  // Replace longest values first so a secret containing another is replaced whole.
  const sorted = [...entries].sort((a, b) => b.value.length - a.value.length);
  let out = text;
  for (const { value, name } of sorted) {
    if (!value) continue;
    const ref = `vault:crewbase/${normalizeSecretName(name)}`;
    out = out.split(value).join(ref);
  }
  return out;
}
