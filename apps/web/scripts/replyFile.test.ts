import test from "node:test";
import assert from "node:assert/strict";
import { inlineText, parseInline } from "../src/lib/markdown.ts";
import { replyFilePath } from "../src/lib/replyFile.ts";

test("assistant file references stay distinct from links handed to a browser", () => {
  const raw = "[weekly.html](/var/folders/demo/workspaces/weekly/weekly.html)";
  assert.deepEqual(parseInline(raw), [{ t: "file", href: "/var/folders/demo/workspaces/weekly/weekly.html", label: "weekly.html", raw }]);
  const items = parseInline('查看 [**报告**](<报告 (1).pdf>) 和 ![图](./figures/图%201.png "详情")');
  assert.equal(inlineText(items), "查看 报告 和 图");
  assert.deepEqual(items.filter((x) => x.t === "file").map((x) => x.href), ["报告 (1).pdf", "./figures/图%201.png"]);
  assert.equal(parseInline("`[a](notes.md)`")[0].t, "code");
  for (const href of ["https://example.org/a(b)?q=1#part", "HTTP://example.org", "mailto:hello@example.org"]) {
    assert.equal(parseInline(`[label](${href})`)[0].t, "a");
  }
  for (const href of ["javascript:alert(1)", "data:text/html;base64,YQ==", "#heading", "app:settings"]) {
    assert.equal(parseInline(`[label](${href})`)[0].t, "text");
  }
});

test("workspace references resolve to a relative path, including encoded names and local file URLs", () => {
  const root = "/var/folders/demo/workspaces/weekly";
  for (const href of [root + "/weekly.html", "/private" + root + "/weekly.html", "./weekly.html", "file://" + root + "/weekly.html", "file://localhost" + root + "/weekly.html#chart"]) {
    assert.equal(replyFilePath(href, root), "weekly.html");
  }
  assert.equal(replyFilePath("资料/%E5%91%A8%E6%8A%A5%20(1).pdf", root), "资料/周报 (1).pdf");
  assert.equal(replyFilePath("C:\\work\\notes.md", "C:\\work"), "notes.md");
  assert.equal(replyFilePath("file:///C:/work/notes.md", "C:\\work"), "notes.md");
});

test("file targets outside the workspace or containing traversal are never opened", () => {
  for (const href of ["/tmp/out.pdf", "/work2/test.md", "file:///tmp/a", "file://server/work/a", "//server/share", "https://example.org", "../other", "x/../file", "x/%2e%2e/a", "/work/../work/a", "x%5c..%5ca", "x%00.md", "a%ZZ.md", "%2Fother%2Fa", "C:\\work\\a", "~/a", ".", "./", "#fragment"]) {
    assert.equal(replyFilePath(href, "/work"), null, href);
  }
  assert.equal(replyFilePath("report.md", ""), null);
  assert.equal(replyFilePath("C:\\work\\..\\secret", "C:\\work"), null);
});
