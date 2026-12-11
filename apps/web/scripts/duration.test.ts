import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

const { validTimeout } = await import("../src/lib/duration.ts");

test("validTimeout: empty means the default", () => {
  assert.equal(validTimeout(undefined), true);
  assert.equal(validTimeout(""), true);
  assert.equal(validTimeout("  "), true);
});

test("validTimeout: Go durations", () => {
  for (const ok of ["45m", "2h", "1h30m", "1.5h", "90s", "500ms", " 30m "]) assert.equal(validTimeout(ok), true, ok);
});

test("validTimeout: rejects what time.ParseDuration would", () => {
  for (const bad of ["30", "m", "30 m", "1d", "-5m", "1h-", "abc", "1.h"]) assert.equal(validTimeout(bad), false, bad);
});
