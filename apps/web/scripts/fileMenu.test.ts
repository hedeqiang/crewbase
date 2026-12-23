import assert from "node:assert/strict";
import test from "node:test";
import { fileDraft, fullFilePath } from "../src/lib/fileTree.ts";

test("copy paths use the workspace host's separator", () => {
  assert.equal(fullFilePath("/work/", "docs/新 手.md"), "/work/docs/新 手.md");
  assert.equal(fullFilePath("/", "src/index.js"), "/src/index.js");
  assert.equal(fullFilePath("C:\\work\\", "src/index.js"), "C:\\work\\src\\index.js");
  assert.equal(fullFilePath("\\\\server\\share", "a/b"), "\\\\server\\share\\a\\b");
});

test("file references preserve drafts, folders and literal names", () => {
  assert.equal(fileDraft("请看", "docs/新 手.md", false), "请看 `docs/新 手.md` ");
  assert.equal(fileDraft("请看\n", "docs", true), "请看\n`docs/` ");
  assert.equal(fileDraft("", "@alex.md", false), "`@alex.md` ");
  assert.equal(fileDraft("", "a`b.md", false), "`` a`b.md `` ");
  assert.equal(fileDraft("", "one\ntwo", false), "`\"one\\ntwo\"` ");
});
