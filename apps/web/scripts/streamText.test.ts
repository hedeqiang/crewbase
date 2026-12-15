import test from "node:test";
import assert from "node:assert/strict";
import { healStreamingMarkdown, tokenizeStreamText } from "../src/streamText.ts";

test("tokenizeStreamText preserves Latin words and splits CJK/emoji graphemes", () => {
  assert.deepEqual(tokenizeStreamText("Hello world! 人工智能 🚀"), [
    "Hello ",
    "world",
    "!",
    " ",
    "人",
    "工",
    "智",
    "能",
    " ",
    "🚀",
  ]);
  assert.deepEqual(tokenizeStreamText("don't break-words 123"), ["don't ", "break-words ", "123"]);
});

test("tokenizeStreamText is prefix-invariant as text streams character by character", () => {
  const full = "Streaming 流畅的 blur-in 动画效果!";
  let prev: string[] = [];
  for (let i = 1; i <= full.length; i++) {
    const cur = tokenizeStreamText(full.slice(0, i));
    assert.equal(cur.join(""), full.slice(0, i));
    // Every settled token before the trailing growing token stays identical
    for (let j = 0; j < prev.length - 1; j++) {
      assert.equal(cur[j], prev[j], `token ${j} shifted at len ${i}`);
    }
    prev = cur;
  }
});

test("tokenizeStreamText caps DOM span count on huge unbroken runs without losing text", () => {
  const huge = "字".repeat(900);
  const toks = tokenizeStreamText(huge);
  assert.equal(toks.join(""), huge);
  assert.ok(toks.length <= 601);
});

test("healStreamingMarkdown closes unterminated inline bold, italic, code, and strike", () => {
  assert.equal(healStreamingMarkdown("这是一个 **非常重"), "这是一个 **非常重**");
  assert.equal(healStreamingMarkdown("这是一个 **"), "这是一个 ");
  assert.equal(healStreamingMarkdown("斜体 *测试中"), "斜体 *测试中*");
  assert.equal(healStreamingMarkdown("删除 ~~旧方案"), "删除 ~~旧方案~~");
  assert.equal(healStreamingMarkdown("运行 `pnpm bui"), "运行 `pnpm bui`");
  assert.equal(healStreamingMarkdown("运行 `"), "运行 ");
  assert.equal(healStreamingMarkdown("**粗体里套 `代"), "**粗体里套 `代`**");
});

test("healStreamingMarkdown heals incomplete markdown links mid-stream", () => {
  assert.equal(
    healStreamingMarkdown("看看 [Streamdown](https://github.com/vercel/st"),
    "看看 [Streamdown](https://github.com/vercel/st)",
  );
  assert.equal(healStreamingMarkdown("看看 [Streamdown]("), "看看 Streamdown");
  assert.equal(healStreamingMarkdown("看看 [Streamdown](ht"), "看看 Streamdown");
});

test("healStreamingMarkdown leaves math multiplication, lists, tables, and open code fences intact", () => {
  assert.equal(healStreamingMarkdown("计算 2 * 3 = 6"), "计算 2 * 3 = 6");
  assert.equal(healStreamingMarkdown("* 列表项 **加粗中"), "* 列表项 **加粗中**");
  assert.equal(healStreamingMarkdown("- [x] 任务 `代码"), "- [x] 任务 `代码`");
  assert.equal(healStreamingMarkdown("| col1 | **unclosed"), "| col1 | **unclosed");
  assert.equal(healStreamingMarkdown("```ts\nconst x = **not bold"), "```ts\nconst x = **not bold");
});

test("stream token limits preserve the complete tail and grapheme boundaries", () => {
  assert.deepEqual(tokenizeStreamText(" 汉字，👩🏾‍💻🇨🇳\r\n漢\u{e0101}"), [" ", "汉", "字", "，", "👩🏾‍💻", "🇨🇳", "\r\n", "漢\u{e0101}"]);
  const prefix = " " + "a ".repeat(599);
  assert.deepEqual(tokenizeStreamText(prefix), [" ", ...Array(599).fill("a ")]);
  for (const suffix of ["b c", "文字", "👩🏾‍💻🇨🇳"]) {
    const tokens = tokenizeStreamText(prefix + suffix);
    assert.equal(tokens.length, 601);
    assert.equal(tokens.at(-1), suffix);
    assert.equal(tokens.join(""), prefix + suffix);
  }
});

test("streaming markdown preserves untouched CRLF and honors nested fences", () => {
  for (const text of ["line\r\nplain", "~~~~txt\r\n~~~\r\n**inside", "~~~\n```\n**inside"]) {
    assert.equal(healStreamingMarkdown(text), text);
  }
  assert.equal(healStreamingMarkdown("~~~\r\nx\r\n~~~\r\n**after"), "~~~\nx\n~~~\n**after**");
  assert.equal(healStreamingMarkdown("~~text **more `*code"), "~~text **more `*code`**~~");
});
