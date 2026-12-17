import { test } from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
Object.assign(globalThis, { document: { documentElement: {} }, window: {} });
const { setLang, uiLocale } = await import("../src/i18n.ts");
const { hhmm, numLocale } = await import("../src/format.ts");

test("dates and numbers follow the interface language, and kept formatters are rebuilt", () => {
  const at = new Date(2026, 11, 17, 18, 21).toISOString();
  setLang("zh");
  assert.equal(uiLocale(), "zh-CN");
  assert.equal(new Date(at).toLocaleDateString(uiLocale(), { month: "short", day: "numeric" }), "12月17日");
  assert.equal(hhmm(at), "18:21");
  assert.equal(numLocale(1234567), "1,234,567");
  setLang("en");
  assert.equal(uiLocale(), "en-US");
  assert.equal(new Date(at).toLocaleDateString(uiLocale(), { month: "short", day: "numeric" }), "Dec 17");
  assert.equal(hhmm(at), "18:21");
  assert.equal(numLocale(1234567.5), "1,234,567.5");
});
