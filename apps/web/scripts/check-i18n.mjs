// Fails when a UI string has no English, or English and Chinese disagree on
// placeholders ({name}), or a key is defined twice. Run by `pnpm build` (and
// so by CI). The strings live by feature in src/i18n/zh/*.ts and
// src/i18n/en/*.ts.
import { readdirSync, readFileSync } from "node:fs";
const dir = (lang) => new URL(`../src/i18n/${lang}/`, import.meta.url);
const entries = (src) => [...src.matchAll(/\n {2}"([^"]+)": "((?:[^"\\]|\\.)*)"/g)].map((m) => [m[1], m[2]]);
const dup = [];
const load = (lang) => {
  const out = new Map();
  const files = readdirSync(dir(lang)).filter((x) => x.endsWith(".ts")).sort();
  for (const f of files)
    for (const [k, v] of entries(readFileSync(new URL(f, dir(lang)), "utf8"))) {
      if (out.has(k)) dup.push(`${lang}:${k}`);
      out.set(k, v);
    }
  return { map: out, files };
};
const Z = load("zh");
const E = load("en");
const zh = Z.map;
const en = E.map;
const ph = (s) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort().join(",");
const missing = [...zh.keys()].filter((k) => !en.has(k));
const extra = [...en.keys()].filter((k) => !zh.has(k));
const mismatch = [...zh.keys()].filter((k) => en.has(k) && ph(zh.get(k)) !== ph(en.get(k)));
const cjk = [...en.entries()].filter(([, v]) => /[一-鿿]/.test(v.replace(/简体中文|飞书/g, ""))).map(([k]) => k);
let bad = false;
const report = (title, xs) => {
  if (!xs.length) return;
  bad = true;
  console.error(`${title} (${xs.length}): ${xs.slice(0, 30).join(", ")}${xs.length > 30 ? ", …" : ""}`);
};
// an empty catalog would pass every check above: it is an error itself
if (zh.size === 0) report("i18n: no Chinese strings found in", ["src/i18n/zh/"]);
report("i18n: the two languages have different files", Z.files.join() === E.files.join() ? [] : [Z.files.join(" "), E.files.join(" ")]);
report("i18n: no English for", missing);
report("i18n: English for unknown keys", extra);
report("i18n: placeholders differ", mismatch);
report("i18n: Chinese left in English", cjk);
report("i18n: a key in two places", dup);
if (bad) process.exit(1);
console.log(`i18n: ${zh.size} strings, all translated`);
