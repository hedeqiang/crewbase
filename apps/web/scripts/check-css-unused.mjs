// Reports class selectors in src/styles/*.css that nothing in the app can put
// on an element: a class counts as used when its name appears as a word in any
// src/**/*.{ts,tsx} file or index.html, when it starts with a prefix the code
// builds class names from (`"st-" + kind`, `k-${kind}`, found automatically),
// or when it belongs to third-party markup we style (THIRD_PARTY below).
// Run by check-css-tokens.mjs (so `pnpm check-css` and `pnpm build` cover it).

import { readdirSync, readFileSync, statSync } from "node:fs";
import { fileURLToPath } from "node:url";

const root = new URL("../", import.meta.url);

// Markup we don't render ourselves: highlight.js tokens (incl. its scope
// sub-classes like "hljs-title function_"), xterm, KaTeX, the pdf.js text
// layer, and the "lucide" class lucide-react puts on every icon.
const THIRD_PARTY_PREFIXES = ["hljs", "xterm", "katex"];
const THIRD_PARTY = new Set([
  "lucide",
  "function_", "class_", "language_",
  // pdf.js text layer
  "textLayer", "endOfContent", "markedContent",
]);

function walk(dirUrl, exts, out = []) {
  const dir = fileURLToPath(dirUrl);
  for (const name of readdirSync(dir)) {
    const p = dir + (dir.endsWith("/") ? "" : "/") + name;
    if (statSync(p).isDirectory()) walk(new URL(`file://${p}/`), exts, out);
    else if (exts.some((e) => name.endsWith(e))) out.push(p);
  }
  return out;
}

/** Class names used in selectors, with the first file:line of each. */
export function cssClasses(stylesDir = new URL("src/styles/", root)) {
  const classes = new Map();
  const files = readdirSync(stylesDir).filter((f) => f.endsWith(".css")).sort();
  for (const f of files) {
    const src = readFileSync(new URL(f, stylesDir), "utf8")
      .replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, " "))
      .replace(/url\([^)]*\)/g, (m) => m.replace(/[^\n]/g, " "))
      .replace(/"[^"\n]*"|'[^'\n]*'/g, (m) => m.replace(/[^\n]/g, " "));
    // A selector is the text before a "{" back to the previous "{", "}" or ";".
    let start = 0;
    for (let i = 0; i < src.length; i++) {
      const ch = src[i];
      if (ch === "}" || ch === ";") start = i + 1;
      else if (ch === "{") {
        const sel = src.slice(start, i);
        start = i + 1;
        if (sel.trim().startsWith("@")) continue;
        const line = src.slice(0, i).split("\n").length;
        for (const m of sel.matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)) {
          if (!classes.has(m[1])) classes.set(m[1], `${f}:${line}`);
        }
      }
    }
  }
  return classes;
}

/** Words and dynamic class-name prefixes found in the app's source. */
export function sourceRefs() {
  const files = [...walk(new URL("src/", root), [".ts", ".tsx"]), fileURLToPath(new URL("index.html", root))];
  const words = new Set();
  const prefixes = new Set(); // "st-": any class starting with it
  const numbered = new Set(); // "n": n1, n2, ... (`mdh${level}`, "mediaimgs n" + count)
  for (const p of files) {
    const src = readFileSync(p, "utf8");
    for (const m of src.matchAll(/[\w-]+/g)) words.add(m[0]);
    // `foo-${x}` and "btn foo-" + x build class names from a prefix. Without
    // the dash it only counts on a className line (a bare `h${x}` is a key).
    for (const line of src.split("\n")) {
      const cls = /className|classList|class=/.test(line);
      const add = (pre) => (pre.endsWith("-") ? prefixes.add(pre) : cls && numbered.add(pre));
      for (const m of line.matchAll(/(?<=[`"'\s])([a-zA-Z][\w-]*)\$\{/g)) add(m[1]);
      for (const m of line.matchAll(/(?<=["'`\s])([a-zA-Z][\w-]*)["'`]\s*\+/g)) add(m[1]);
    }
  }
  return { words, prefixes, numbered };
}

export function unusedClasses() {
  const classes = cssClasses();
  const { words, prefixes, numbered } = sourceRefs();
  const unused = [];
  for (const [cls, loc] of classes) {
    if (words.has(cls) || THIRD_PARTY.has(cls)) continue;
    if (THIRD_PARTY_PREFIXES.some((p) => cls.startsWith(p))) continue;
    if ([...prefixes].some((p) => cls.startsWith(p))) continue;
    const num = /^(.*?)\d+$/.exec(cls);
    if (num && numbered.has(num[1])) continue;
    unused.push({ cls, loc });
  }
  return { unused, total: classes.size };
}

/** Prints the report; returns false when unused classes were found. */
export function checkUnused() {
  const { unused, total } = unusedClasses();
  if (unused.length > 0) {
    console.error(`css-unused: ${unused.length} class selector${unused.length === 1 ? "" : "s"} never referenced by src/**/*.{ts,tsx} (delete them, or allowlist third-party markup in scripts/check-css-unused.mjs):`);
    for (const { cls, loc } of unused) console.error(`  .${cls} -> ${loc}`);
    return false;
  }
  console.log(`css-unused: ${total} class selectors, all referenced`);
  return true;
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  if (!checkUnused()) process.exit(1);
}
