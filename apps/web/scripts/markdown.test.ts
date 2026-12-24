import test from "node:test";
import assert from "node:assert/strict";
import { inlineText, parseInline, parseMarkdown, settleStreaming, splitCells, topLevelBlocks, type Block } from "../src/lib/markdown.ts";

const one = <T extends Block["t"]>(md: string, t: T) => {
  const bs = parseMarkdown(md);
  assert.equal(bs.length, 1, JSON.stringify(bs));
  assert.equal(bs[0].t, t);
  return bs[0] as Extract<Block, { t: T }>;
};

test("a numbered list split by blank lines stays one list and keeps counting", () => {
  const l = one("1. Download\n\n2. Install\n\n3. Verify", "list");
  assert.equal(l.ordered, true);
  assert.equal(l.items.length, 3);
  assert.equal(l.loose, true);
});

test("a numbered list keeps its own start number", () => {
  const l = one("3. third\n4. fourth", "list");
  assert.equal(l.start, 3);
  assert.equal(l.loose, false);
});

test("indented bullets nest under their step, at 2, 3 or 4 spaces", () => {
  for (const pad of ["  ", "   ", "    "]) {
    const l = one(`1. Download\n${pad}- open the page\n${pad}- pick arm64\n\n2. Install\n${pad}- run it`, "list");
    assert.equal(l.items.length, 2, pad.length + " spaces");
    const sub = l.items[0].blocks[1];
    assert.equal(sub.t, "list");
    assert.equal(sub.t === "list" && sub.items.length, 2);
    assert.equal(l.items[1].blocks[1].t, "list");
  }
});

test("a fenced block inside a list item belongs to the item", () => {
  const l = one("1. Check:\n   ```bash\n   go version\n   ```\n2. Done", "list");
  assert.equal(l.items.length, 2);
  const code = l.items[0].blocks[1];
  assert.deepEqual(code, { t: "code", lang: "bash", code: "go version", closed: true });
});

test("an unindented fence between numbered items keeps the numbering via start", () => {
  const bs = parseMarkdown("1. Run:\n```bash\nmake\n```\n2. Next");
  assert.deepEqual(bs.map((b) => b.t), ["list", "code", "list"]);
  assert.equal(bs[2].t === "list" && bs[2].start, 2);
});

test("task items", () => {
  const l = one("- [x] done\n- [ ] todo\n- plain", "list");
  assert.deepEqual(l.items.map((i) => i.task), [true, false, null]);
  assert.deepEqual(l.items[0].blocks, [{ t: "para", lines: ["done"] }]);
});

test("tables without outer pipes, with alignment", () => {
  const t = one("OS | Package | Path\n:--- | :---: | ---:\nmacOS | .pkg | /usr/local/go\nWindows | .msi | C:\\Go", "table");
  assert.deepEqual(t.head, ["OS", "Package", "Path"]);
  assert.deepEqual(t.align, ["left", "center", "right"]);
  assert.deepEqual(t.rows[1], ["Windows", ".msi", "C:\\Go"]);
});

test("table cells: escaped pipes, pipes in code, missing and extra cells", () => {
  assert.deepEqual(splitCells("| a \\| b | `x|y` | c |"), ["a | b", "`x|y`", "c"]);
  const t = one("| a | b |\n|---|---|\n| 1 |\n| 1 | 2 | 3 |", "table");
  assert.deepEqual(t.rows, [["1", ""], ["1", "2"]]);
});

test("a table row cut off mid-stream is still a row", () => {
  const t = one("| # | Way |\n|---|---|\n| 1 | Pomodoro |\n| 4 | Sle", "table");
  assert.deepEqual(t.rows[1], ["4", "Sle"]);
});

test("not a table: a pipe in prose or a rule under it", () => {
  assert.equal(parseMarkdown("a | b\n---")[0].t, "para");
  assert.deepEqual(parseMarkdown("use a | b here").map((b) => b.t), ["para"]);
});

test("block quotes hold blocks, and lazy lines carry on", () => {
  const q = one("> **Note**\n> - one\n> - two", "quote");
  assert.deepEqual(q.blocks.map((b) => b.t), ["para", "list"]);
  const lazy = one("> first\nsecond", "quote");
  assert.deepEqual(lazy.blocks, [{ t: "para", lines: ["first", "second"] }]);
});

test("headings, rules, paragraphs and an unclosed fence", () => {
  const bs = parseMarkdown("## Title ##\ntext\n\n---\n\n```py\nprint(1)");
  assert.deepEqual(bs[0], { t: "heading", level: 2, text: "Title" });
  assert.deepEqual(bs[1], { t: "para", lines: ["text"] });
  assert.equal(bs[2].t, "hr");
  assert.deepEqual(bs[3], { t: "code", lang: "py", code: "print(1)", closed: false });
});

test("a numbered line only cuts into a paragraph when it is 1.", () => {
  assert.deepEqual(parseMarkdown("Steps:\n1. a\n2. b").map((b) => b.t), ["para", "list"]);
  assert.deepEqual(parseMarkdown("In\n2024. it rained").map((b) => b.t), ["para"]);
});

test("CRLF and tab indentation", () => {
  const l = one("- a\r\n\t- b\r\n", "list");
  assert.equal(l.items[0].blocks[1].t, "list");
});

test("streaming keeps a loose list and a fenced block intact before the unfinished line", () => {
  const list = "1. a\n\n2. b";
  const code = "```\nx\n\ny\n```";
  const text = `${list}\n\n${code}\n\nnext`;
  assert.deepEqual(topLevelBlocks(text), [
    { src: list, start: 0, sealed: true },
    { src: code, start: text.indexOf(code), sealed: true },
    { src: "next", start: text.indexOf("next"), sealed: false },
  ]);
});

test("inline: nesting, escapes, underscores in words", () => {
  assert.deepEqual(parseInline("**bold `code`**"), [{ t: "b", c: [{ t: "text", s: "bold " }, { t: "code", s: "code" }] }]);
  assert.deepEqual(parseInline("***both***"), [{ t: "b", c: [{ t: "i", c: [{ t: "text", s: "both" }] }] }]);
  assert.deepEqual(parseInline("__b__ and _i_"), [{ t: "b", c: [{ t: "text", s: "b" }] }, { t: "text", s: " and " }, { t: "i", c: [{ t: "text", s: "i" }] }]);
  assert.deepEqual(parseInline("snake_case_name and 2 * 3 * 4"), [{ t: "text", s: "snake_case_name and 2 * 3 * 4" }]);
  assert.deepEqual(parseInline("\\*not italic\\*"), [{ t: "text", s: "*not italic*" }]);
  assert.deepEqual(parseInline("``a`b``"), [{ t: "code", s: "a`b" }]);
  assert.deepEqual(parseInline("a<br>b"), [{ t: "text", s: "a" }, { t: "br" }, { t: "text", s: "b" }]);
});

test("inline: links, images, autolinks and bare URLs", () => {
  assert.deepEqual(parseInline("[**Go**](https://go.dev/dl/)"), [{ t: "a", href: "https://go.dev/dl/", c: [{ t: "b", c: [{ t: "text", s: "Go" }] }] }]);
  assert.deepEqual(parseInline("[wiki](https://en.wikipedia.org/wiki/Go_(language))")[0], { t: "a", href: "https://en.wikipedia.org/wiki/Go_(language)", c: [{ t: "text", s: "wiki" }] });
  assert.deepEqual(parseInline("![diagram](https://x.io/a.png)"), [{ t: "img", href: "https://x.io/a.png", alt: "diagram" }]);
  assert.deepEqual(parseInline("<https://x.io>"), [{ t: "a", href: "https://x.io", c: [{ t: "text", s: "https://x.io" }] }]);
  assert.deepEqual(parseInline("see https://go.dev/doc. Next"), [{ t: "text", s: "see " }, { t: "a", href: "https://go.dev/doc", c: [{ t: "text", s: "https://go.dev/doc" }] }, { t: "text", s: ". Next" }]);
  assert.deepEqual(parseInline("访问https://go.dev，然后")[1], { t: "a", href: "https://go.dev", c: [{ t: "text", s: "https://go.dev" }] });
  assert.equal(parseInline("[x](javascript:alert(1))").every((n) => n.t === "text"), true);
  assert.equal(inlineText(parseInline("**a** [b](https://c.d)")), "a b");
});

test("settleStreaming holds back bare markers and shows a table as soon as its delimiter starts", () => {
  assert.equal(settleStreaming("1. a\n\n2"), "1. a\n");
  assert.equal(settleStreaming("- a\n-"), "- a");
  assert.equal(settleStreaming("Intro\n#"), "Intro");
  assert.equal(settleStreaming("Intro\n| a | b |"), "Intro");
  assert.equal(settleStreaming("| a | b |\n|-"), "| a | b |\n| --- | --- |");
  assert.equal(parseMarkdown(settleStreaming("| a | b |\n|-"))[0].t, "table");
  // under a data row, a new row starting is not a delimiter
  assert.equal(settleStreaming("| a | b |\n|---|---|\n| 1 | 2 |\n|"), "| a | b |\n|---|---|\n| 1 | 2 |");
  // inside an open fence nothing is held back
  assert.equal(settleStreaming("```\n-"), "```\n-");
  assert.equal(settleStreaming("plain words"), "plain words");
});

test("streaming skips ordinary tails and keeps unfinished markers in code", () => {
  const prefix = "~~~go\n" + "fmt.Println(42)\n".repeat(1000);
  for (const tail of ["return 42", "- -", "| item", "1.", ":::"]) {
    assert.equal(settleStreaming(prefix + tail), prefix + tail);
  }
  assert.equal(settleStreaming(prefix + "~~~\n  - -"), prefix + "~~~");
  assert.equal(settleStreaming("a | b\n   :--"), "a | b\n| --- | --- |");
});
