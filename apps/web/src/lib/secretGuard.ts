import {
  detectSecrets,
  replaceSecretsWithRefs,
  stripVaultPrefix,
  validateSecretName,
  type DetectedSecret,
  type SecretNameIssue,
} from "./secretDetect";

export interface SecretGuardItem {
  secret: DetectedSecret;
  /** User-editable Vault secret name (without `vault:crewbase/` prefix). */
  name: string;
  /** Whether the user selected this item to store in Vault and replace. */
  checked: boolean;
  /** True once successfully stored into Vault (prevents duplicate writes on retry). */
  saved?: boolean;
  /** Exact stored name once saved. */
  savedName?: string;
  /** Per-item storage error from the last attempt. */
  error?: string;
}

export type SecretRowIssue = SecretNameIssue | "duplicate";

export interface SecretVaultWriter {
  addSecret: (name: string, value: string) => Promise<unknown>;
  replaceSecret: (id: string, value: string) => Promise<unknown>;
}

export interface StoreSecretsOptions {
  /** Exact (case-sensitive) Vault names that the user was warned about and
   *  authorized to overwrite if POST /api/vault returns 409 Conflict. */
  overwriteAllowed?: ReadonlySet<string>;
  formatError?: (e: unknown) => string;
}

/** Build editable guard rows from text and existing Vault item IDs.
 *  `existingNames` preserves exact case to match backend `vaultapi.go`. */
export function prepareSecretGuardItems(
  text: string,
  existingVaultIds: Iterable<string> = [],
  canStore = true,
): { items: SecretGuardItem[]; existingNames: Set<string> } {
  const existingNames = new Set<string>();
  for (const id of existingVaultIds) {
    const clean = stripVaultPrefix(id);
    if (clean) existingNames.add(clean);
  }
  const detected = detectSecrets(text, existingNames);
  const items: SecretGuardItem[] = detected.map((secret) => ({
    secret,
    name: secret.suggestedName,
    checked: canStore,
  }));
  return { items, existingNames };
}

/** Validate all checked rows using the exact final key name (case-sensitive,
 *  no secondary normalization), returning per-index validation issues. */
export function validateGuardItems(items: SecretGuardItem[]): Record<number, SecretRowIssue> {
  const issues: Record<number, SecretRowIssue> = {};
  const seen = new Map<string, number>();

  for (let i = 0; i < items.length; i++) {
    const it = items[i];
    if (!it.checked) continue;
    const finalName = (it.saved ? it.savedName ?? it.name : it.name).trim();
    const issue = validateSecretName(finalName);
    if (issue) {
      issues[i] = issue;
      continue;
    }
    const prev = seen.get(finalName);
    if (prev !== undefined) {
      issues[prev] = "duplicate";
      issues[i] = "duplicate";
    } else {
      seen.set(finalName, i);
    }
  }
  return issues;
}

function defaultErrText(e: unknown): string {
  if (e instanceof Error && e.message) return e.message;
  return String(e || "unknown error");
}

function isAlreadyExistsError(e: unknown): boolean {
  const msg = defaultErrText(e).toLowerCase();
  if (msg.includes("already exists")) return true;
  if (typeof e === "object" && e !== null && "status" in e && (e as { status?: unknown }).status === 409) return true;
  return false;
}

export interface StoreSecretsResult {
  ok: boolean;
  /** Resulting text with every stored secret replaced by `vault:crewbase/<name>`. */
  text: string;
  /** Number of secrets newly stored in this call. */
  storedCount: number;
  /** Updated row states (with `saved` / `error` populated). */
  items: SecretGuardItem[];
  /** First failure message, if any checked secret failed to store. */
  error?: string;
}

/** Store all checked, not-yet-saved secrets into Vault using their exact
 *  validated names and replace their spans with `vault:crewbase/<name>`.
 *  A 409 conflict only falls back to `replaceSecret` when that exact name is in
 *  `options.overwriteAllowed`; unexpected 409s fail the row and block sending. */
export async function storeAndReplaceSecrets(
  text: string,
  items: SecretGuardItem[],
  writer: SecretVaultWriter,
  options: StoreSecretsOptions = {},
): Promise<StoreSecretsResult> {
  const formatError = options.formatError ?? defaultErrText;
  const overwriteAllowed = options.overwriteAllowed;
  const next = items.map((it) => ({ ...it, error: undefined as string | undefined }));
  const rowIssues = validateGuardItems(next);
  let storedCount = 0;
  let firstError: string | undefined;

  for (let i = 0; i < next.length; i++) {
    const it = next[i];
    if (!it.checked || it.saved) continue;
    const finalName = it.name.trim();
    const issue = rowIssues[i] ?? validateSecretName(finalName);
    if (issue) {
      const msg = `invalid secret name: ${issue}`;
      next[i] = { ...it, error: msg };
      if (!firstError) firstError = msg;
      continue;
    }
    try {
      try {
        await writer.addSecret(finalName, it.secret.value);
      } catch (e) {
        if (isAlreadyExistsError(e) && overwriteAllowed?.has(finalName)) {
          await writer.replaceSecret("crewbase/" + finalName, it.secret.value);
        } else {
          throw e;
        }
      }
      next[i] = { ...it, name: finalName, saved: true, savedName: finalName, error: undefined };
      storedCount++;
    } catch (e) {
      const msg = formatError(e);
      next[i] = { ...it, error: msg };
      if (!firstError) firstError = msg;
    }
  }

  const replacements = next
    .filter((it) => it.checked && it.saved)
    .map((it) => ({
      value: it.secret.value,
      name: it.savedName ?? it.name.trim(),
      ranges: it.secret.ranges,
    }));

  const replaced = replacements.length > 0 ? replaceSecretsWithRefs(text, replacements) : text;
  if (firstError) {
    return { ok: false, text: replaced, storedCount, items: next, error: firstError };
  }
  return { ok: true, text: replaced, storedCount, items: next };
}
