// Lints src/styles/*.css. Run by `pnpm check-css` and `pnpm build`; fails on:
//  1. var(--foo) where --foo is defined nowhere in src/styles/*.css (nor in the
//     runtime inline-style allowlist below);
//  2. a hard-coded chromatic colour (hex / rgb() / hsl()) in a declaration
//     outside 00-tokens.css: name it as a token instead (a custom property, in
//     00-tokens.css or at the top of the feature's sheet). Pure greys, black and
//     white (shadows, scrims, text on a coloured fill) are allowed, as are the
//     brand / third-party palettes in COLOR_ALLOWLIST;
//  3. a raw px font size (font-size: 13px, font: 600 13px/1 ...): use --fs-*;
//  4. @media (prefers-color-scheme): <html data-theme> is always resolved to
//     "light" | "dark" (index.html + applyTheme), so dark rules go under
//     :root[data-theme="dark"] only;
//  5. class selectors nothing in src/ references (scripts/check-css-unused.mjs).

import { readdirSync, readFileSync } from "node:fs";
import { checkUnused } from "./check-css-unused.mjs";

const dir = new URL("../src/styles/", import.meta.url);
const files = readdirSync(dir).filter((f) => f.endsWith(".css")).sort();

// Custom properties set dynamically via inline styles in TSX, desktop shell, or pdf.js.
const RUNTIME_ALLOWLIST = new Set([
  // Desktop shell titlebar insets
  "--mygo-titlebar-height",
  "--mygo-titlebar-inset-left",
  "--mygo-titlebar-inset-right",
  // Inline TSX dynamic style variables
  "--s",
  "--p",
  "--ac",
  "--ac-ink",
  "--c",
  "--n",
  "--h",
  "--w",
  "--x",
  "--y",
  "--d",
  "--panel-w",
  "--px",
  "--py",
  "--blink",
  "--blinkd",
  // pdf.js textLayer runtime scale factor
  "--total-scale-factor",
]);

// Where literal colours are the point: third-party themes and brand marks.
const TOKENS_FILE = "00-tokens.css";
const COLOR_ALLOWLIST = [
  { file: "07k-code-highlight.css" }, // highlight.js theme
  { file: "08c-provider-marks.css" }, // model provider brand marks
  { file: "21-avatar-vendor.css" }, // vendor avatar tiles
  { file: "16-webhooks.css", selector: /\.whtile\.p-/ }, // GitHub / GitLab / Sentry / Linear / Stripe tiles
  { file: "29-datasources.css", selector: /\.ds-badge/ }, // database engine logos
  { file: "29a-ds-results.css", selector: /\.ds-badge/ }, // database engine logos (result cards)
];

const COLOR_RE = /#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?)\((?![^)]*var\()[^)]*\)/g;

/** True for black, white and greys (equal channels / zero saturation), any alpha. */
function achromatic(c) {
  const hex = /^#([0-9a-f]{3,8})$/i.exec(c);
  if (hex) {
    let x = hex[1];
    if (x.length <= 4) x = [...x].map((d) => d + d).join("");
    const [r, g, b] = [0, 2, 4].map((i) => x.slice(i, i + 2).toLowerCase());
    return r === g && g === b;
  }
  const n = c.match(/-?[\d.]+%?/g) || [];
  if (/^hsl/i.test(c)) return parseFloat(n[1]) === 0;
  return parseFloat(n[0]) === parseFloat(n[1]) && parseFloat(n[1]) === parseFloat(n[2]);
}

const blank = (m) => m.replace(/[^\n]/g, " ");
const lineAt = (src, i) => src.slice(0, i).split("\n").length;

const defined = new Set();
const refs = [];
const problems = [];

for (const f of files) {
  const src = readFileSync(new URL(f, dir), "utf8");
  // Strip block comments before scanning so commented-out examples don't trigger false positives.
  const stripped = src.replace(/\/\*[\s\S]*?\*\//g, blank);
  for (const m of stripped.matchAll(/(?:^|[;{\s])(--[a-zA-Z0-9_-]+)\s*:/gm)) {
    defined.add(m[1]);
  }
  const lines = stripped.split("\n");
  lines.forEach((line, idx) => {
    for (const m of line.matchAll(/var\(\s*(--[a-zA-Z0-9_-]+)/g)) {
      refs.push({ file: f, line: idx + 1, name: m[1] });
    }
  });

  // Declarations with the selector they sit under (url(...) and strings blanked).
  const text = stripped.replace(/url\([^)]*\)/g, blank).replace(/"[^"\n]*"|'[^'\n]*'/g, blank);
  const stack = [];
  let start = 0;
  for (let i = 0; i <= text.length; i++) {
    const ch = text[i];
    if (ch !== "{" && ch !== "}" && ch !== ";" && i !== text.length) continue;
    const chunk = text.slice(start, i);
    if (ch === "{") {
      const prelude = chunk.trim();
      stack.push(prelude);
      if (/^@media\b[^{]*prefers-color-scheme/.test(prelude))
        problems.push(`${f}:${lineAt(text, i)} @media (prefers-color-scheme) — put dark rules under :root[data-theme="dark"]`);
    } else {
      const decl = /^\s*([-\w]+)\s*:\s*([\s\S]*)$/.exec(chunk);
      if (decl && stack.length) checkDecl(f, lineAt(text, start + chunk.search(/\S/)), stack, decl[1], decl[2]);
      if (ch === "}") stack.pop();
    }
    start = i + 1;
  }
}

function checkDecl(file, line, stack, prop, value) {
  const selector = [...stack].reverse().find((s) => !s.startsWith("@")) ?? "";
  if (/^@keyframes/.test(stack[0] ?? "") && file === TOKENS_FILE) return;
  if (!prop.startsWith("--") && file !== TOKENS_FILE) {
    const allowed = COLOR_ALLOWLIST.some((a) => a.file === file && (!a.selector || a.selector.test(selector)));
    if (!allowed)
      for (const m of value.matchAll(COLOR_RE))
        if (!achromatic(m[0])) problems.push(`${file}:${line} ${selector} { ${prop}: ${m[0]} } — hard-coded colour; use a token`);
  }
  if (file !== TOKENS_FILE) {
    if (prop === "font-size" && /\b\d+(\.\d+)?px\b/.test(value)) problems.push(`${file}:${line} ${selector} { font-size: ${value.trim()} } — use a --fs-* token`);
    // font shorthand: the size is the px length not preceded by "/" (that one is the line-height)
    if (prop === "font" && /(^|[^/\d.])\d+(\.\d+)?px/.test(value)) problems.push(`${file}:${line} ${selector} { font: ${value.trim()} } — use a --fs-* token for the size`);
  }
}

let failed = false;
const missing = refs.filter((r) => !defined.has(r.name) && !RUNTIME_ALLOWLIST.has(r.name));
if (missing.length > 0) {
  const grouped = new Map();
  for (const r of missing) {
    if (!grouped.has(r.name)) grouped.set(r.name, []);
    grouped.get(r.name).push(`${r.file}:${r.line}`);
  }
  console.error(`css-tokens: ${grouped.size} undefined CSS custom propert${grouped.size === 1 ? "y" : "ies"} (${missing.length} references):`);
  for (const [name, locs] of grouped) {
    console.error(`  ${name} -> ${locs.join(", ")}`);
  }
  failed = true;
}
if (problems.length > 0) {
  console.error(`css-tokens: ${problems.length} problem${problems.length === 1 ? "" : "s"}:`);
  for (const p of problems) console.error(`  ${p}`);
  failed = true;
}
if (!failed) console.log(`css-tokens: ${defined.size} tokens defined, ${refs.length} references checked across ${files.length} files; no hard-coded colours or px font sizes`);
if (!checkUnused()) failed = true;
if (failed) process.exit(1);
