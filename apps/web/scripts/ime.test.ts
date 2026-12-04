import test from "node:test";
import assert from "node:assert/strict";
import { isComposing } from "../src/ime.ts";

test("isComposing detects standard isComposing flag", () => {
  assert.equal(isComposing({ isComposing: true, key: "Enter", keyCode: 13 }), true);
  assert.equal(isComposing({ isComposing: false, key: "Enter", keyCode: 13 }), false);
});

test("isComposing detects Safari keyCode === 229 after composition commit", () => {
  assert.equal(isComposing({ isComposing: false, key: "Enter", keyCode: 229 }), true);
});

test("isComposing detects Process key", () => {
  assert.equal(isComposing({ isComposing: false, key: "Process", keyCode: 0 }), true);
});

test("isComposing unwraps React SyntheticEvent nativeEvent", () => {
  assert.equal(
    isComposing({
      isComposing: false,
      key: "Enter",
      keyCode: 13,
      nativeEvent: { isComposing: true, key: "Enter", keyCode: 13 },
    }),
    true,
  );
  assert.equal(
    isComposing({
      isComposing: false,
      key: "Enter",
      keyCode: 13,
      nativeEvent: { isComposing: false, key: "Enter", keyCode: 229 },
    }),
    true,
  );
  assert.equal(
    isComposing({
      isComposing: false,
      key: "Enter",
      keyCode: 13,
      nativeEvent: { isComposing: false, key: "Enter", keyCode: 13 },
    }),
    false,
  );
});
