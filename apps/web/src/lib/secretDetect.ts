/** Client-side high-confidence secret detection for the chat composer.
 *  Detects real credentials (vendor API keys, PEM private keys, Bearer tokens,
 *  and high-entropy explicit secret assignments) while filtering placeholders
 *  and existing `vault:` references so pasted secrets can be safely stored into
 *  the encrypted Vault and replaced with `vault:crewbase/<name>` references. */

export const USER_SECRET_PREFIX = "vault:crewbase/";
export const VALID_SECRET_NAME_RE = /^[A-Za-z0-9._@-]{1,64}$/;

export type SecretKind =
  | "pem_private_key"
  | "openai"
  | "anthropic"
  | "github"
  | "aws"
  | "slack"
  | "google"
  | "stripe"
  | "feishu"
  | "crewbase"
  | "bearer"
  | "api_key"
  | "env_secret";

export interface SecretRange {
  start: number;
  end: number;
}

export interface DetectedSecret {
  /** Raw detected secret value (stable key for deduplication). */
  value: string;
  /** Safe masked preview, e.g. "sk-proj-…4f9a" or "RSA PRIVATE KEY". */
  masked: string;
  /** Valid, non-reserved default Vault key name, e.g. "github_token". */
  suggestedName: string;
  /** Machine-readable category. */
  kind: SecretKind;
  /** Human-readable credential type label, e.g. "OpenAI API Key". */
  label: string;
  /** Inclusive start offset of the first occurrence in the input text. */
  start: number;
  /** Exclusive end offset of the first occurrence in the input text. */
  end: number;
  /** Exact [start, end) ranges of all occurrences in the input text. */
  ranges: SecretRange[];
}

export type SecretNameIssue = "empty" | "invalid" | "reserved";

const RESERVED_NAMES = new Set(["anthropic", "openai", "gemini", "deepseek"]);
const RESERVED_PREFIXES = ["provider-", "mcp-", "im-", "agentdocs-"];
const RESERVED_SUFFIXES = ["-bot", "-app"];

export function isValidSecretName(name: string): boolean {
  return VALID_SECRET_NAME_RE.test(name);
}

export function isReservedSecretName(name: string): boolean {
  const low = name.trim().toLowerCase();
  if (!low || RESERVED_NAMES.has(low)) return true;
  return RESERVED_PREFIXES.some((p) => low.startsWith(p)) || RESERVED_SUFFIXES.some((s) => low.endsWith(s));
}

export function validateSecretName(name: string): SecretNameIssue | null {
  const trimmed = name.trim();
  if (!trimmed) return "empty";
  if (!isValidSecretName(trimmed)) return "invalid";
  if (isReservedSecretName(trimmed)) return "reserved";
  return null;
}

export function stripVaultPrefix(raw: string): string {
  return raw
    .trim()
    .replace(/^vault:crewbase\//i, "")
    .replace(/^crewbase\//i, "")
    .replace(/^vault:/i, "");
}

export function normalizeSecretName(raw: string): string {
  let s = stripVaultPrefix(raw)
    .toLowerCase()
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

const KNOWN_MASK_PREFIX =
  /^(sk-ant-api\d+-|sk-ant-|sk-(?:proj|svcacct|admin)-|(?:sk|rk)_(?:live|test)_|github_pat_|gh[pousr]_|xox[abprs]-|xapp-\d-|AKIA|ASIA|AIza|cbd_|sk-)/;

export function maskSecret(v: string): string {
  const s = v.trim();
  const pem = /^-----BEGIN ([A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?)-----/.exec(s);
  if (pem) return pem[1].trim() || "PRIVATE KEY";
  const pre = KNOWN_MASK_PREFIX.exec(s);
  if (pre) {
    const head = pre[1];
    const rest = s.slice(head.length);
    if (rest.length >= 12) return `${head}…${rest.slice(-4)}`;
    if (rest.length >= 6) return `${head}…${rest.slice(-2)}`;
    return `${head}••••`;
  }
  if (s.length <= 8) return "••••";
  if (s.length <= 14) return `${s.slice(0, 2)}…${s.slice(-2)}`;
  return `${s.slice(0, 4)}…${s.slice(-4)}`;
}

function shannonEntropy(s: string): number {
  if (!s.length) return 0;
  const freq = new Map<string, number>();
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    freq.set(c, (freq.get(c) ?? 0) + 1);
  }
  let h = 0;
  const n = s.length;
  for (const count of freq.values()) {
    const p = count / n;
    h -= p * Math.log2(p);
  }
  return h;
}

function isInsideSecretRef(text: string, start: number): boolean {
  let i = start;
  const floor = Math.max(0, start - 128);
  while (i > floor && /[A-Za-z0-9._@:/-]/.test(text[i - 1])) i--;
  return /^(?:vault|env|mem|keychain):/i.test(text.slice(i, start));
}

const REF_VALUE_RE = /(?:vault:|env:|mem:|keychain:|\[redacted\]|<redacted>)/i;
const REPEAT_RUN_RE = /(.)\1{5,}/;
const PLACEHOLDER_RE =
  /(?:placeholder|example|changeme|redacted|replace[_-]?me|insert[_-]|your[_-]|your(?:key|token|secret|api)|api[_-]?key|secret[_-]?here|token[_-]?here|key[_-]?here|put[_-]?your|enter[_-]?your|dummy|sample[_-]|fake[_-]|test[_-]?(?:key|token|secret)|xxxx|(?:^|[-_])xxx(?:[-_]|$))/i;

function stripKnownPrefix(val: string): string {
  const m = KNOWN_MASK_PREFIX.exec(val);
  return m ? val.slice(m[1].length) : val;
}

function isLikelyPlaceholder(val: string, kind: SecretKind): boolean {
  if (REF_VALUE_RE.test(val)) return true;
  if (kind === "pem_private_key") {
    const body = val
      .replace(/-----BEGIN [^-]+-----/, "")
      .replace(/-----END [^-]+-----/, "")
      .replace(/\\[rn]/g, "")
      .replace(/\s+/g, "");
    if (body.length < 32) return true;
    if (body.includes("...") || /(?:placeholder|example|redacted|your|dummy|fake|sample)/i.test(body)) return true;
    if (/(.)\1{9,}/.test(body)) return true;
    const b64 = body.replace(/[^A-Za-z0-9+/=]/g, "");
    return b64.length < 32;
  }
  const body = stripKnownPrefix(val);
  if (!body) return true;
  if (REPEAT_RUN_RE.test(body)) return true;
  if (body.length >= 10 && new Set(body.toLowerCase()).size <= 3) return true;
  if (PLACEHOLDER_RE.test(body)) return true;
  return false;
}

const JWT_RE = /^[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}$/;
const TWO_PART_TOKEN_RE = /^[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{10,}$/;

/** Stricter check for unprefixed values (Bearer tokens and explicit assignments). */
function isHighEntropySecret(val: string): boolean {
  if (val.length < 16 || val.length > 512) return false;
  if (/^(?:https?:\/\/|\/|\.\.?\/|\$|{|<)/i.test(val)) return false;
  if (val.includes(".") && !JWT_RE.test(val)) {
    if (!TWO_PART_TOKEN_RE.test(val)) return false;
    const [, tail] = val.split(".");
    const tailHasAlpha = /[a-zA-Z]/.test(tail);
    const hasDigit = /\d/.test(val);
    if (!tailHasAlpha) return false;
    if (hasDigit) {
      if (shannonEntropy(tail) < 3.0) return false;
    } else if (tail.length < 20 || shannonEntropy(tail) < 4.2) {
      return false;
    }
  }
  const hasLower = /[a-z]/.test(val);
  const hasUpper = /[A-Z]/.test(val);
  const hasDigit = /\d/.test(val);
  const classes = Number(hasLower) + Number(hasUpper) + Number(hasDigit);
  if (classes < 2) return false;
  const entropy = shannonEntropy(val);
  if (hasDigit) return entropy >= 3.2;
  // Purely alphabetic mixed-case strings can be camelCase code identifiers;
  // require both longer length and high randomness.
  return val.length >= 24 && entropy >= 4.2;
}

interface PatternDef {
  re: RegExp;
  kind: SecretKind;
  label: string;
  defaultName: (val: string, keyHint?: string) => string;
  /** Group index holding the secret value (defaults to full match). */
  valueGroup?: number;
  /** Optional group index holding an explicit assignment key name. */
  keyGroup?: number;
  /** Extra validation applied to the candidate value. */
  validate?: (val: string, keyHint?: string) => boolean;
  /** Optional refinement of kind/label based on explicit assignment key name. */
  refine?: (keyHint: string) => { kind: SecretKind; label: string };
}

const PATTERNS: PatternDef[] = [
  {
    re: /-----BEGIN ((?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?)-----(?:[ \t]*(?:\r?\n|(?:\\r)?\\n))(?:(?!-----BEGIN |-----END )(?:[^\r\n\\]|\\(?![rn]))*(?:\r?\n|(?:\\r)?\\n))*?-----END \1-----/g,
    kind: "pem_private_key",
    label: "PEM Private Key",
    defaultName: () => "private_key",
  },
  {
    re: /\bsk-ant-[A-Za-z0-9_-]{16,}/g,
    kind: "anthropic",
    label: "Anthropic API Key",
    defaultName: () => "anthropic_api_key",
    validate: (val) => isHighEntropySecret(stripKnownPrefix(val)),
  },
  {
    re: /\bsk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{16,}/g,
    kind: "openai",
    label: "OpenAI API Key",
    defaultName: () => "openai_api_key",
    validate: (val) => isHighEntropySecret(stripKnownPrefix(val)),
  },
  {
    re: /\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}/g,
    kind: "stripe",
    label: "Stripe API Key",
    defaultName: () => "stripe_api_key",
  },
  {
    re: /\bsk-[A-Za-z0-9_-]{16,}/g,
    kind: "openai",
    label: "OpenAI API Key",
    defaultName: () => "openai_api_key",
    validate: (val) => isHighEntropySecret(stripKnownPrefix(val)),
  },
  {
    re: /\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}/g,
    kind: "github",
    label: "GitHub Token",
    defaultName: () => "github_token",
  },
  {
    re: /\bgithub_pat_[A-Za-z0-9_]{20,}/g,
    kind: "github",
    label: "GitHub Token",
    defaultName: () => "github_token",
  },
  {
    re: /\bxox[abprs]-[A-Za-z0-9-]{10,}/g,
    kind: "slack",
    label: "Slack Token",
    defaultName: () => "slack_token",
  },
  {
    re: /\bxapp-\d-[A-Za-z0-9-]{10,}/g,
    kind: "slack",
    label: "Slack Token",
    defaultName: () => "slack_token",
  },
  {
    re: /\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/g,
    kind: "aws",
    label: "AWS Access Key",
    defaultName: () => "aws_access_key",
  },
  {
    re: /\bAIza[0-9A-Za-z_-]{35}\b/g,
    kind: "google",
    label: "Google API Key",
    defaultName: () => "google_api_key",
  },
  {
    re: /\bcbd_[A-Za-z0-9_-]{32,}/g,
    kind: "crewbase",
    label: "Crewbase Token",
    defaultName: () => "crewbase_token",
  },
  {
    re: /\bBearer\s+([A-Za-z0-9\-._~+/]{16,}=*)/gi,
    kind: "bearer",
    label: "Bearer Token",
    valueGroup: 1,
    defaultName: () => "bearer_token",
    validate: (val) => isHighEntropySecret(val),
  },
  {
    re: /\b([A-Za-z0-9_-]{0,32}(?:api[_-]?key|secret(?:[_-]?access)?(?:[_-]?key)?|(?:access|auth|verification|api|bot|refresh|session|personal|bearer|oauth)[_-]?token|private[_-]?key|client[_-]?secret|app[_-]?secret|signing[_-]?secret|webhook[_-]?secret|encrypt[_-]?key|password|passwd))["']?\s*(?:=|:|：)\s*["']?([A-Za-z0-9\-._~+/=]{16,256})["']?(?=[\s,;)}\]"']|$)/gi,
    kind: "env_secret",
    label: "API Key / Secret",
    keyGroup: 1,
    valueGroup: 2,
    defaultName: (_val, keyHint) => normalizeSecretName(keyHint || "api_key"),
    validate: (val) => isHighEntropySecret(val),
    refine: (keyHint) => {
      if (/feishu|lark/i.test(keyHint)) return { kind: "feishu", label: "Feishu / Lark Secret" };
      if (/aws/i.test(keyHint)) return { kind: "aws", label: "AWS Secret Key" };
      if (/stripe/i.test(keyHint)) return { kind: "stripe", label: "Stripe Secret" };
      if (/openai/i.test(keyHint)) return { kind: "openai", label: "OpenAI API Key" };
      if (/anthropic|claude/i.test(keyHint)) return { kind: "anthropic", label: "Anthropic API Key" };
      return { kind: "env_secret", label: "API Key / Secret" };
    },
  },
];

/** Look immediately before matchIndex for an env-var style hint like `STRIPE_KEY=`. */
function contextNameHint(text: string, matchIndex: number): string | null {
  const before = text.slice(Math.max(0, matchIndex - 48), matchIndex);
  const m = /\b([A-Za-z][A-Za-z0-9_-]{1,36})["']?\s*(?:=|:|：)\s*["']?$/.exec(before);
  if (!m) return null;
  const cand = m[1];
  if (/^(authorization|bearer|header|value|secret|token|key)$/i.test(cand) || isReservedSecretName(cand)) return null;
  return normalizeSecretName(cand);
}

interface RawMatch {
  value: string;
  start: number;
  end: number;
  kind: SecretKind;
  label: string;
  baseName: string;
}

/** Detect unique high-confidence secret values inside text, sorted by first
 *  occurrence offset, with optional existing Vault names to avoid collisions. */
export function detectSecrets(text: string, existingNames?: Iterable<string>): DetectedSecret[] {
  if (!text || text.length < 16) return [];
  const spans: [number, number][] = [];
  const rawMatches: RawMatch[] = [];

  const overlaps = (s: number, e: number) => spans.some(([a, b]) => s < b && e > a);

  for (const p of PATTERNS) {
    p.re.lastIndex = 0;
    let m: RegExpExecArray | null;
    while ((m = p.re.exec(text)) !== null) {
      const full = m[0];
      const val = p.valueGroup ? m[p.valueGroup] : full;
      const keyHint = p.keyGroup ? m[p.keyGroup] : undefined;
      if (!val) continue;

      const offsetInFull = p.valueGroup ? full.lastIndexOf(val) : 0;
      const start = m.index + Math.max(0, offsetInFull);
      const end = start + val.length;
      if (overlaps(start, end)) continue;

      if (isInsideSecretRef(text, start)) continue;

      const refined = keyHint && p.refine ? p.refine(keyHint) : { kind: p.kind, label: p.label };
      if (isLikelyPlaceholder(val, refined.kind)) continue;
      if (p.validate && !p.validate(val, keyHint)) continue;

      spans.push([start, end]);

      const fallback = normalizeSecretName(p.defaultName(val, keyHint));
      const hint = keyHint ? normalizeSecretName(keyHint) : contextNameHint(text, m.index);
      const isGeneric =
        fallback === "api_key" ||
        fallback === "bearer_token" ||
        fallback === "secret";
      const useHint = !!hint && (isGeneric || /[_-]/.test(hint));
      const baseName = useHint ? hint : fallback;

      rawMatches.push({
        value: val,
        start,
        end,
        kind: refined.kind,
        label: refined.label,
        baseName,
      });
    }
  }

  rawMatches.sort((a, b) => a.start - b.start);

  const usedNames = new Set<string>();
  if (existingNames) {
    for (const raw of existingNames) {
      const clean = stripVaultPrefix(raw).toLowerCase();
      if (clean) usedNames.add(clean);
    }
  }

  const byValue = new Map<string, DetectedSecret>();
  for (const rm of rawMatches) {
    const prev = byValue.get(rm.value);
    if (prev) {
      prev.ranges.push({ start: rm.start, end: rm.end });
      continue;
    }
    const suggestedName = uniqueName(rm.baseName, usedNames);
    usedNames.add(suggestedName.toLowerCase());
    byValue.set(rm.value, {
      value: rm.value,
      masked: maskSecret(rm.value),
      suggestedName,
      kind: rm.kind,
      label: rm.label,
      start: rm.start,
      end: rm.end,
      ranges: [{ start: rm.start, end: rm.end }],
    });
  }

  return Array.from(byValue.values());
}

export function uniqueName(base: string, existing: Iterable<string>): string {
  const taken = new Set<string>();
  for (const raw of existing) {
    const clean = stripVaultPrefix(raw).toLowerCase();
    if (clean) taken.add(clean);
  }
  const clean = normalizeSecretName(base);
  if (!taken.has(clean.toLowerCase())) return clean;
  for (let i = 2; i < 1000; i++) {
    const suffix = `_${i}`;
    const stem = clean.slice(0, 64 - suffix.length).replace(/[._-]+$/, "") || "secret";
    const cand = `${stem}${suffix}`;
    if (!taken.has(cand.toLowerCase())) return cand;
  }
  const suffix = `_${Date.now().toString(36).slice(-4)}`;
  const stem = clean.slice(0, 64 - suffix.length).replace(/[._-]+$/, "") || "secret";
  return `${stem}${suffix}`;
}

export type SecretReplacement =
  | { value: string; name: string; ranges?: SecretRange[] }
  | { start: number; end: number; name: string };

/** Preserve an already-valid user Vault key name verbatim (case-sensitive);
 *  only fall back to normalizeSecretName for unvalidated inputs. */
function resolveRefName(name: string): string {
  const trimmed = name.trim();
  return validateSecretName(trimmed) === null ? trimmed : normalizeSecretName(name);
}

/** Replace detected secrets in text with `vault:crewbase/<name>` references.
 *  Uses exact character offsets when ranges/start+end are provided so multiple
 *  secrets in one message are substituted accurately without drift. */
export function replaceSecretsWithRefs(text: string, entries: SecretReplacement[]): string {
  const spanOps: { start: number; end: number; ref: string }[] = [];
  const valueOps: { value: string; ref: string }[] = [];

  for (const entry of entries) {
    const ref = `${USER_SECRET_PREFIX}${resolveRefName(entry.name)}`;
    if ("start" in entry && typeof entry.start === "number" && typeof entry.end === "number") {
      spanOps.push({ start: entry.start, end: entry.end, ref });
    } else if ("ranges" in entry && entry.ranges && entry.ranges.length > 0) {
      for (const r of entry.ranges) {
        spanOps.push({ start: r.start, end: r.end, ref });
      }
    } else if ("value" in entry && entry.value) {
      valueOps.push({ value: entry.value, ref });
    }
  }

  let out = text;
  if (spanOps.length > 0) {
    spanOps.sort((a, b) => b.start - a.start);
    let lastStart = Infinity;
    for (const op of spanOps) {
      if (op.start < 0 || op.end > out.length || op.start >= op.end || op.end > lastStart) continue;
      out = out.slice(0, op.start) + op.ref + out.slice(op.end);
      lastStart = op.start;
    }
  }

  if (valueOps.length > 0) {
    valueOps.sort((a, b) => b.value.length - a.value.length);
    for (const { value, ref } of valueOps) {
      out = out.split(value).join(ref);
    }
  }

  return out;
}
