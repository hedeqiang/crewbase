// Check the same rows that supply the lazy language chunks.
import { readdirSync } from "node:fs";
import { features } from "../src/i18n.catalog.ts";

const files = readdirSync(new URL("../src/i18n/", import.meta.url)).filter((f) => f.endsWith(".ts"));
const placeholders = (s) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort().join(",");
const seen = new Set();
const errors = [];
for (const file of files) {
  const name = file.slice(0, -3);
  if (!Object.hasOwn(features, name)) errors.push(`${file} is missing from i18n.catalog.ts`);
}
for (const rows of Object.values(features)) {
  for (const row of rows) {
    const [key, zh, en] = row;
    if (row.length !== 3 || !row.every((s) => typeof s === "string" && s.length)) {
      errors.push(`invalid or missing translation for ${key}`);
      continue;
    }
    if (seen.has(key)) errors.push(`duplicate key ${key}`);
    seen.add(key);
    if (placeholders(zh) !== placeholders(en)) errors.push(`placeholders differ for ${key}`);
    if (/[一-鿿]/.test(en.replace(/简体中文|飞书/g, ""))) errors.push(`Chinese left in English for ${key}`);
  }
}
if (!seen.size) errors.push("empty catalog");
if (errors.length) {
  console.error(errors.join("\n"));
  process.exit(1);
}
console.log(`i18n: ${seen.size} strings, all translated`);
