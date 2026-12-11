// Bundle budget, checked after every `vite build` (the crewbase-budget plugin
// in vite.config.ts) or by hand: `node scripts/check-bundle.mjs`.
//
//  - boot JS (the index-*.js that index.html loads plus every chunk it
//    modulepreloads): fails above BOOT_JS_GZIP_KB gzip, summed per file as the
//    browser fetches them. Counting only the entry file would let the budget
//    swing with the bundler's chunking: Rolldown >= 1.4 merges shared chunks
//    into the entry (chunkOptimization.mergeCommonChunks), older versions
//    preloaded them as separate files.
//  - boot CSS (every stylesheet index.html links): fails above BOOT_CSS_GZIP_KB gzip
//  - a lazy chunk above CHUNK_WARN_KB minified (Vite's chunkSizeWarningLimit)
//    warns, unless it is a known lazily loaded vendor (KNOWN_LAZY_VENDORS);
//    one above LAZY_GZIP_WARN_KB gzip always warns.
// Vite's own blanket "Some chunks are larger than ..." warning is silenced in
// vite.config.ts in favour of this per-chunk report.

import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

// The boot JS was 256.7 KB gzip (entry 153 KB + 52 preloaded chunks) under
// Vite 8.3 / Rolldown 1.2, and 236.7 KB in one entry file under Vite 8.4.
export const BOOT_JS_GZIP_KB = 260;
export const BOOT_CSS_GZIP_KB = 45;
export const CHUNK_WARN_KB = 600;
export const LAZY_GZIP_WARN_KB = 600;

// Packages whose big chunks only load on demand: Mermaid and its parser
// (a ```mermaid block on screen), elkjs (Mermaid's ELK layout; any diagram can
// ask for it in its own config, so it stays), the pdf.js worker (PDF preview).
// Mermaid's own dependencies (none imported by the app) share its lazy chunk
// once Rolldown merges common chunks.
const MERMAID_DEPS = ["dayjs", "khroma", "d3-selection", "d3-path", "d3-shape", "@iconify/utils", "@braintree/sanitize-url", "es-toolkit", "marked", "ts-dedent", "roughjs", "stylis"];
export const KNOWN_LAZY_VENDORS = ["mermaid", "@mermaid-js/parser", "elkjs", "pdfjs-dist", ...MERMAID_DEPS];
// Without module info (run by hand, or a worker emitted as an asset), by file name.
const KNOWN_LAZY_FILES = [/^elk-/, /^pdf\.worker/, /^mermaid(-parser)?\.core-/];

const kb = (n) => n / 1000; // kB as Vite prints them
const fmt = (n) => `${kb(n).toFixed(1)} KB`;
const gz = (buf) => gzipSync(buf).length;

function vendorOf(moduleIds) {
  const pkgs = new Set();
  for (const id of moduleIds) {
    const m = /node_modules\/(?:\.pnpm\/[^/]+\/node_modules\/)?((?:@[^/]+\/)?[^/]+)/.exec(id.replace(/\\/g, "/"));
    if (!m) return null; // app code in the chunk
    pkgs.add(m[1]);
  }
  return pkgs.size ? [...pkgs] : null;
}

/**
 * @param {string} dist absolute path of the build output
 * @param {Map<string, string[]>} [modules] chunk file name -> module ids (from the Vite plugin)
 * @returns {{ errors: string[], warnings: string[], report: string[] }}
 */
export function checkBundle(dist, modules) {
  const errors = [];
  const warnings = [];
  const report = [];
  const html = readFileSync(join(dist, "index.html"), "utf8");
  const entry = /<script type="module"[^>]*src="\/([^"]+)"/.exec(html)?.[1];
  if (!entry) return { errors: ["index.html has no module entry script"], warnings, report };
  const preloaded = new Set([entry, ...[...html.matchAll(/rel="modulepreload"[^>]*href="\/([^"]+)"/g)].map((m) => m[1])]);
  const bootCss = [...html.matchAll(/rel="stylesheet"[^>]*href="\/([^"]+)"/g)].map((m) => m[1]);

  const bootJs = [...preloaded].filter((f) => /\.m?js$/.test(f)).map((f) => readFileSync(join(dist, f)));
  const bootRaw = bootJs.reduce((n, b) => n + b.length, 0);
  const bootGz = bootJs.reduce((n, b) => n + gz(b), 0);
  const files = preloaded.size > 1 ? ` + ${preloaded.size - 1} preloaded` : "";
  report.push(`boot JS (${entry}${files}): ${fmt(bootRaw)}, gzip ${fmt(bootGz)} (budget ${BOOT_JS_GZIP_KB} KB)`);
  if (kb(bootGz) > BOOT_JS_GZIP_KB) errors.push(`boot JS (${entry}${files}) is ${fmt(bootGz)} gzip, over the ${BOOT_JS_GZIP_KB} KB budget`);

  // gzip the boot sheets together: what the browser fetches before first paint
  const css = Buffer.concat(bootCss.map((f) => readFileSync(join(dist, f))));
  const cssGz = gz(css);
  report.push(`boot CSS (${bootCss.join(", ")}): ${fmt(css.length)}, gzip ${fmt(cssGz)} (budget ${BOOT_CSS_GZIP_KB} KB)`);
  if (kb(cssGz) > BOOT_CSS_GZIP_KB) errors.push(`boot CSS is ${fmt(cssGz)} gzip, over the ${BOOT_CSS_GZIP_KB} KB budget`);

  const assets = join(dist, "assets");
  for (const f of existsSync(assets) ? readdirSync(assets) : []) {
    if (!/\.m?js$/.test(f)) continue;
    const rel = `assets/${f}`;
    if (preloaded.has(rel)) continue;
    const buf = readFileSync(join(assets, f));
    const g = gz(buf);
    if (kb(g) > LAZY_GZIP_WARN_KB) warnings.push(`lazy chunk ${rel} is ${fmt(g)} gzip (over ${LAZY_GZIP_WARN_KB} KB)`);
    else if (kb(buf.length) > CHUNK_WARN_KB) {
      const ids = modules?.get(rel);
      const pkgs = ids ? vendorOf(ids) : null;
      const known = ids ? !!pkgs && pkgs.every((p) => KNOWN_LAZY_VENDORS.includes(p)) : KNOWN_LAZY_FILES.some((re) => re.test(f));
      if (known) report.push(`lazy vendor chunk ${rel}: ${fmt(buf.length)}, gzip ${fmt(g)}${pkgs ? ` (${pkgs.join(", ")})` : ""}`);
      else warnings.push(`lazy chunk ${rel} is ${fmt(buf.length)} minified (over ${CHUNK_WARN_KB} KB)${pkgs ? ` from ${pkgs.join(", ")}` : ""}: split it, or add its package to KNOWN_LAZY_VENDORS in scripts/check-bundle.mjs if it only loads on demand`);
    }
  }
  return { errors, warnings, report };
}

/** Prints the result; returns false when the budget is blown. */
export function printBundleCheck(dist, modules) {
  const { errors, warnings, report } = checkBundle(dist, modules);
  for (const r of report) console.log(`bundle: ${r}`);
  for (const w of warnings) console.warn(`bundle: warning: ${w}`);
  for (const e of errors) console.error(`bundle: ERROR: ${e}`);
  return errors.length === 0;
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  const dist = fileURLToPath(new URL("../dist/", import.meta.url));
  if (!printBundleCheck(dist)) process.exit(1);
}
