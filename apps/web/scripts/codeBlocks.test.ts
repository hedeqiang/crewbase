import assert from "node:assert/strict";
import test from "node:test";
import { ensureHighlight, fenceLang, highlightLines, langOf } from "../src/lib/highlight.ts";
import { parseMarkdown } from "../src/lib/markdown.ts";

test("only explicit code grammars can load, even for object property names", async () => {
  for (const name of ["__proto__", "constructor", "toString", "language-__proto__"]) {
    assert.equal(fenceLang(name), "");
    assert.equal(langOf("example." + name), "");
    assert.equal(await ensureHighlight(name), false);
  }
  assert.equal(fenceLang("language-tsx"), "typescript");
  assert.equal(fenceLang("HTM"), "xml");
});

test("source for copy survives HTML escaping, tabs, blank lines and multiline highlights", async () => {
  const code = "  /* begin\n\tcomment */\n\nconst s = '<em>原文</em>&';\n";
  const [block] = parseMarkdown("```javascript\n" + code + "\n```");
  assert.ok(block.t === "code" && block.closed);
  assert.equal(block.code, code);
  const language = fenceLang(block.lang);
  assert.equal(await ensureHighlight(language), true);
  const lines = highlightLines(block.code, language);
  assert.match(lines[0], /hljs-comment/);
  assert.match(lines[1], /hljs-comment/);
  assert.match(lines[3], /hljs-keyword/);
  assert.match(lines[3], /&lt;em&gt;原文&lt;\/em&gt;&amp;/);
  assert.equal(lines.length, code.split("\n").length);
  for (const line of lines) {
    assert.equal(line.match(/<span /g)?.length, line.match(/<\/span>/g)?.length);
  }
});
