// Fails when any src/styles/*.css file references a custom property via var(--foo)
// that is not defined anywhere in src/styles/*.css (or in the explicit runtime
// inline-style allowlist). Run by `pnpm check-css` and `pnpm build`.

import { readdirSync, readFileSync } from "node:fs";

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

const defined = new Set();
const refs = [];

for (const f of files) {
  const src = readFileSync(new URL(f, dir), "utf8");
  // Strip block comments before scanning so commented-out examples don't trigger false positives.
  const stripped = src.replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, " "));
  for (const m of stripped.matchAll(/(?:^|[;{\s])(--[a-zA-Z0-9_-]+)\s*:/gm)) {
    defined.add(m[1]);
  }
  const lines = stripped.split("\n");
  lines.forEach((line, idx) => {
    for (const m of line.matchAll(/var\(\s*(--[a-zA-Z0-9_-]+)/g)) {
      refs.push({ file: f, line: idx + 1, name: m[1] });
    }
  });
}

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
  process.exit(1);
}

console.log(`css-tokens: ${defined.size} tokens defined, ${refs.length} references checked across ${files.length} files`);
