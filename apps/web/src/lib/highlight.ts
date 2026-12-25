// Syntax highlighting for the 文件 panel (code view and diffs) and finished
// code blocks in chat (Markdown.tsx). Core and
// language grammars are loaded dynamically on demand so highlight.js does not
// bloat the initial boot bundle; until a grammar finishes loading, lines fall
// back to escaped plain text.
import type { HLJSApi, LanguageFn } from "highlight.js";

let hljsCore: HLJSApi | null = null;
let coreLoading: Promise<HLJSApi> | null = null;
const loadedLangs = new Set<string>();
const pendingLangs = new Map<string, Promise<boolean>>();

const LANG_LOADERS: Record<string, () => Promise<{ default: LanguageFn }>> = {
  bash: () => import("highlight.js/lib/languages/bash"),
  css: () => import("highlight.js/lib/languages/css"),
  diff: () => import("highlight.js/lib/languages/diff"),
  go: () => import("highlight.js/lib/languages/go"),
  ini: () => import("highlight.js/lib/languages/ini"),
  java: () => import("highlight.js/lib/languages/java"),
  javascript: () => import("highlight.js/lib/languages/javascript"),
  json: () => import("highlight.js/lib/languages/json"),
  kotlin: () => import("highlight.js/lib/languages/kotlin"),
  markdown: () => import("highlight.js/lib/languages/markdown"),
  php: () => import("highlight.js/lib/languages/php"),
  python: () => import("highlight.js/lib/languages/python"),
  ruby: () => import("highlight.js/lib/languages/ruby"),
  rust: () => import("highlight.js/lib/languages/rust"),
  sql: () => import("highlight.js/lib/languages/sql"),
  swift: () => import("highlight.js/lib/languages/swift"),
  typescript: () => import("highlight.js/lib/languages/typescript"),
  xml: () => import("highlight.js/lib/languages/xml"),
  yaml: () => import("highlight.js/lib/languages/yaml"),
  c: () => import("highlight.js/lib/languages/c"),
  cpp: () => import("highlight.js/lib/languages/cpp"),
  csharp: () => import("highlight.js/lib/languages/csharp"),
  dockerfile: () => import("highlight.js/lib/languages/dockerfile"),
};

function loadCore(): Promise<HLJSApi> {
  if (hljsCore) return Promise.resolve(hljsCore);
  coreLoading ??= import("highlight.js/lib/core").then((m) => {
    hljsCore = m.default;
    return hljsCore;
  });
  return coreLoading;
}

export function isLangLoaded(lang: string): boolean {
  return !Object.hasOwn(LANG_LOADERS, lang) || loadedLangs.has(lang);
}

export function ensureHighlight(lang: string): Promise<boolean> {
  if (!Object.hasOwn(LANG_LOADERS, lang)) return Promise.resolve(false);
  if (loadedLangs.has(lang)) return Promise.resolve(true);
  const existing = pendingLangs.get(lang);
  if (existing) return existing;
  const p = Promise.all([loadCore(), LANG_LOADERS[lang]()])
    .then(([core, mod]) => {
      if (!core.getLanguage(lang)) core.registerLanguage(lang, mod.default);
      loadedLangs.add(lang);
      return true;
    })
    .catch(() => false)
    .finally(() => {
      pendingLangs.delete(lang);
    });
  pendingLangs.set(lang, p);
  return p;
}

const BY_EXT: Record<string, string> = {
  js: "javascript", mjs: "javascript", cjs: "javascript", jsx: "javascript",
  ts: "typescript", tsx: "typescript", mts: "typescript",
  go: "go", py: "python", rb: "ruby", rs: "rust", java: "java", kt: "kotlin", kts: "kotlin", swift: "swift",
  php: "php", c: "c", h: "c", cc: "cpp", cpp: "cpp", hpp: "cpp", cs: "csharp",
  sh: "bash", bash: "bash", zsh: "bash",
  json: "json", jsonc: "json", yaml: "yaml", yml: "yaml", toml: "ini", ini: "ini", conf: "ini", env: "ini",
  html: "xml", htm: "xml", xml: "xml", svg: "xml", vue: "xml",
  css: "css", scss: "css", less: "css",
  md: "markdown", markdown: "markdown", sql: "sql", diff: "diff", patch: "diff",
};

/** The language of a file by its name ("" when not known). */
export function langOf(path: string): string {
  const base = path.split("/").pop() ?? path;
  if (/^dockerfile$/i.test(base)) return "dockerfile";
  if (/^\.(env|gitignore|npmrc|editorconfig)/.test(base)) return "ini";
  const ext = base.includes(".") ? base.split(".").pop()!.toLowerCase() : "";
  return Object.hasOwn(BY_EXT, ext) ? BY_EXT[ext] : "";
}

const FENCE_ALIAS: Record<string, string> = {
  shell: "bash", console: "bash", sh: "bash", zsh: "bash", shellscript: "bash",
  golang: "go", py: "python", python3: "python", js: "javascript", node: "javascript",
  ts: "typescript", html: "xml", svg: "xml", vue: "xml", "c++": "cpp", "c#": "csharp", cs: "csharp",
  docker: "dockerfile", toml: "ini", yml: "yaml", md: "markdown", patch: "diff", rs: "rust", rb: "ruby", kt: "kotlin",
};

/** The grammar for a fenced code block's language tag ("" when none or not supported). */
export function fenceLang(tag: string | undefined): string {
  const k = (tag ?? "").trim().toLowerCase().replace(/^language-/, "");
  if (!k) return "";
  if (Object.hasOwn(LANG_LOADERS, k)) return k;
  if (Object.hasOwn(FENCE_ALIAS, k)) return FENCE_ALIAS[k];
  return Object.hasOwn(BY_EXT, k) ? BY_EXT[k] : "";
}

const escapeHTML = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

/** Highlights code as HTML, one string per line (spans never cross lines,
 *  so lines can be laid out and numbered one by one). Falls back synchronously
 *  to escaped plain text while the grammar chunk is still loading. */
export function highlightLines(code: string, lang: string): string[] {
  if (!lang || !hljsCore || !loadedLangs.has(lang) || code.length > 400_000) return code.split("\n").map(escapeHTML);
  let html: string;
  try {
    html = hljsCore.highlight(code, { language: lang, ignoreIllegals: true }).value;
  } catch {
    return code.split("\n").map(escapeHTML);
  }
  // reopen the spans still open at each line break
  const out: string[] = [];
  const open: string[] = [];
  let cur = "";
  const re = /(<span[^>]*>)|(<\/span>)|(\n)|([^<\n]+|<)/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(html))) {
    if (m[1]) {
      open.push(m[1]);
      cur += m[1];
    } else if (m[2]) {
      open.pop();
      cur += m[2];
    } else if (m[3]) {
      out.push(cur + "</span>".repeat(open.length));
      cur = open.join("");
    } else cur += m[4];
  }
  out.push(cur + "</span>".repeat(open.length));
  return out;
}
