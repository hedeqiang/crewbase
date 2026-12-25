import test from "node:test";
import assert from "node:assert/strict";
import { inlineText, parseInline, parseMarkdown, settleStreaming, splitCells, topLevelBlocks } from "../src/lib/markdown.ts";
import { tableTSV } from "../src/lib/tableCopy.ts";
import { extractCardLinks } from "../src/linkCards.ts";
import { healStreamingMarkdown } from "../src/streamText.ts";

test("copy the displayed table as a rectangular spreadsheet or preserve its Markdown", () => {
  const source = "| **服务** | 状态 | 备注 |\n| :--- | ---: | --- |\n| [网关](https://example.org) | `a|b` | A<br>B |\n| $|x|$ | ![错误](./error.png) |";
  const [, table] = parseMarkdown("> summary\n\n" + source + "\n\nother");
  assert.ok(table.t === "table");
  assert.equal(table.raw, source);
  assert.equal(tableTSV(table.head, table.rows, (v) => inlineText(parseInline(v))), "服务\t状态\t备注\n网关\ta|b\tA B\n|x|\t错误\t");
});

test("spreadsheet paste keeps numbers, neutralizes formula-like strings and handles missing or nested data", () => {
  assert.equal(tableTSV(["A", "B", "C"], [[-1, "+2.5", null], [false, "x\ty\nz"], ["  =1+1", {x: 4}, "@echo"]]),
    "A\tB\tC\n-1\t+2.5\t\nfalse\tx y z\t\n'  =1+1\t{\"x\":4}\t'@echo");
  assert.equal(tableTSV(["A"], [["-12%"], ["-1+2"], ['"quoted"']]), "A\n-12%\n'-1+2\n\"\"\"quoted\"\"\"");
});

test("TeX delimiters survive Markdown escapes, emphasis and inline table separators", () => {
  const line = String.raw`中文 $x_i * y_i$，\(a + \frac{b}{2}\)，$|x|$`;
  const nodes = parseInline(line).filter((v) => v.t === "math");
  assert.deepEqual(nodes.map((n) => n.s), ["x_i * y_i", "a + \\frac{b}{2}", "|x|"]);
  assert.deepEqual(splitCells("| $|a|$ | `x|y` | \\(x|y\\) |"), ["$|a|$", "`x|y`", "\\(x|y\\)"]);
  for (const text of ["$5 和 $10", "$3.50 – $7.50", "cost \\$2 and \\$4", "`$x$`", "$ x $", "$unfinished"]) {
    assert.ok(!parseInline(text).some((node) => node.t === "math"), text);
  }
});

test("display math survives streaming, list nesting and code fences", () => {
  const eq = "$$\n\\sum_{i=1}^n i = \\frac{n(n+1)}{2}\n$$";
  const src = "Intro\n" + eq + "\nNext\n\\[ a+b \\]";
  const blocks = parseMarkdown(src);
  assert.deepEqual(blocks.map(b=>b.t), ["para","math","para","math"]);
  assert.deepEqual(topLevelBlocks(src).map(b=>b.src), ["Intro",eq,"Next","\\[ a+b \\]"]);
  const [unfinished] = parseMarkdown("$$\nx + y");
  assert.ok(unfinished.t === "math" && !unfinished.closed);
  const [code] = parseMarkdown("```text\n"+eq+"\n```");
  assert.ok(code.t === "code" && code.code === eq);
  const [list] = parseMarkdown("- test\n  \\[ x^2 \\]");
  assert.ok(list.t === "list" && list.items[0].blocks[1].t === "math");
});

test("table header does not flash as text or lose completed alignment during streaming", () => {
  const t = "| A | B |\n";
  assert.equal(settleStreaming(t), "");
  const aligned = t + "|:--:|--:|";
  assert.equal(settleStreaming(aligned), aligned);
  assert.equal(settleStreaming(aligned + "\n| 0 | 1 |\n"), aligned + "\n| 0 | 1 |\n");
  assert.equal(settleStreaming("```\n" + t), "```\n" + t);
});

test("an image with parentheses is not a card or a partial workspace request", () => {
  const img = '![图](https://example.org/a(b).png "说明")';
  assert.deepEqual(parseInline(img), [{ t:"img", alt:"图", href:"https://example.org/a(b).png" }]);
  assert.deepEqual(extractCardLinks(img+" [文档](https://example.org/docs)"), ["https://example.org/docs"]);
  assert.deepEqual(extractCardLinks("![](https://example.org/pixel.png)"), []);
  assert.equal(healStreamingMarkdown("前文 ![预览](https://example.org/pa"), "前文 预览");
  assert.equal(healStreamingMarkdown("![预览](./pic.png"), "预览");
  assert.ok(!parseInline("![bad](javascript:alert(1))").some(v=>v.t==="img"));
});

test("a summary after a data row is prose, even without an empty line", () => {
  const table = "| 项目 | 数值 |\n|:---|---:|\n| **成功** | 2,988 |\n| 异常 | 12 |";
  const blocks = parseMarkdown(table + "\n本次排查完成。\n\n---");
  assert.deepEqual(blocks.map((b) => b.t), ["table", "para", "hr"]);
  assert.ok(blocks[0].t === "table" && blocks[0].rows.length === 2 && blocks[0].raw === table);
  assert.deepEqual(topLevelBlocks(table + "\n本次排查完成。").map((b) => b.src), [table, "本次排查完成。"]);
});

test("unfinished TeX stops at the next section, but valid multiline subtraction still typesets", () => {
  const unfinished = "$$\nx + y\n### 下一步\n1. 检查\n2. 记录";
  assert.deepEqual(parseMarkdown(unfinished).map((b) => b.t), ["math", "heading", "list"]);
  assert.deepEqual(parseMarkdown("\\[\nx\n- 检查").map((b) => b.t), ["math", "list"]);
  const [eq] = parseMarkdown("$$\nx\n- y\n$$");
  assert.ok(eq.t === "math" && eq.closed && eq.tex === "x\n- y");
  assert.deepEqual(parseInline("测试 \\[E=mc^2\\]。")[1], { t: "math", s: "E=mc^2" });
  assert.deepEqual(splitCells("| \\[|x|\\] | 2 |"), ["\\[|x|\\]", "2"]);
});

test("links and card targets agree on path parentheses, formatting, nested lists and code", () => {
  const url = "https://example.org/test(v1)/api?q=1";
  const text = "查 " + url + "，详情见 **[文档](https://example.org/docs_(api))**。";
  const link = parseInline(text)[1];
  assert.ok(link.t === "a" && link.href === url);
  assert.deepEqual(extractCardLinks("> - " + text + "\n\n`https://example.org/ignored`"), [url, "https://example.org/docs_(api)"]);
  assert.deepEqual(extractCardLinks("$$\nhttps://example.org/math\n$$\n\nhttps://x:y@example.org/"), []);
  assert.equal(inlineText(parseInline("**粗体含 *斜体***")), "粗体含 斜体");
  assert.equal(healStreamingMarkdown("[说明](https://example.org/part"), "说明");
  assert.equal(healStreamingMarkdown("[说明](https://example.org/done)"), "[说明](https://example.org/done)");
});
