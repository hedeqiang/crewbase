import test from "node:test";
import assert from "node:assert/strict";
import { extractBareCardLinks, extractCardLinks } from "../src/linkCards.ts";

test("extractBareCardLinks matches single bare URL with optional whitespace and hash", () => {
  assert.deepEqual(extractBareCardLinks("https://github.com/vercel/streamdown"), [
    "https://github.com/vercel/streamdown",
  ]);
  assert.deepEqual(extractBareCardLinks("  https://github.com/vercel/streamdown#readme \n"), [
    "https://github.com/vercel/streamdown",
  ]);
  assert.deepEqual(extractBareCardLinks("https://example.com/a?x=1&y=2"), [
    "https://example.com/a?x=1&y=2",
  ]);
});

test("extractBareCardLinks matches up to 3 whitespace-separated bare URLs and deduplicates", () => {
  assert.deepEqual(
    extractBareCardLinks("https://a.example/1\nhttps://b.example/2 https://a.example/1#dup"),
    ["https://a.example/1", "https://b.example/2"],
  );
  assert.equal(
    extractBareCardLinks("https://a.example/1 https://b.example/2 https://c.example/3 https://d.example/4"),
    null,
  );
});

test("extractBareCardLinks rejects prose, markdown links, code, punctuation, local and skipped URLs", () => {
  assert.equal(extractBareCardLinks(""), null);
  assert.equal(extractBareCardLinks("看看 https://github.com/vercel/streamdown"), null);
  assert.equal(extractBareCardLinks("https://github.com/vercel/streamdown 看看这个"), null);
  assert.equal(extractBareCardLinks("[streamdown](https://github.com/vercel/streamdown)"), null);
  assert.equal(extractBareCardLinks("`https://github.com/vercel/streamdown`"), null);
  assert.equal(extractBareCardLinks("https://github.com/vercel/streamdown."), null);
  assert.equal(extractBareCardLinks("http://localhost:3000/foo"), null);
  assert.equal(extractBareCardLinks("http://127.0.0.1:7788/chat"), null);
  assert.equal(extractBareCardLinks("http://192.168.1.10/status"), null);
  assert.equal(
    extractBareCardLinks("https://docs.example/p/abc", (u) => u.startsWith("https://docs.example/")),
    null,
  );
});

test("extractCardLinks keeps existing extraction behavior", () => {
  const txt = "看 [repo](https://github.com/vercel/streamdown) 和 `https://ignored.example`\n```\nhttps://fenced.example\n```\nhttps://example.com/path.";
  assert.deepEqual(extractCardLinks(txt), [
    "https://github.com/vercel/streamdown",
    "https://example.com/path",
  ]);
});
