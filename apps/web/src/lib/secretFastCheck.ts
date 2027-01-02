/** Lightweight pre-filter kept in the boot chunk so the full secret detector
 *  (`secretDetect.ts`) is only loaded on demand when a draft or edit actually
 *  resembles a credential, PEM block, Bearer token, or secret assignment. */

const FAST_SECRET_RE =
  /-----BEGIN |\b(?:sk-(?:ant-|proj-|svcacct-|admin-|[A-Za-z0-9_-]{16})|(?:sk|rk)_(?:live|test)_|github_pat_|gh[pousr]_|xox[abprs]-|xapp-\d-|AKIA|ASIA|AIza|cbd_)|\bBearer\s+[A-Za-z0-9\-._~+/]{16}|(?:api[_-]?key|secret(?:[_-]?access)?(?:[_-]?key)?|token|private[_-]?key|encrypt[_-]?key|password|passwd)["']?\s*(?:=|:|：)/i;

export function mayContainSecret(text: string): boolean {
  return text.length >= 16 && FAST_SECRET_RE.test(text);
}
