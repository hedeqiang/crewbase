import assert from "node:assert/strict";
import test from "node:test";
import { attachmentKind, fileType, textPreview } from "../src/lib/attachmentKind.ts";

test("classify dropped files without browser MIME data, including uppercase extensions", () => {
  for (const [name, kind] of [
    ["合照.JPEG", "image"], ["报告.PDF", "pdf"], ["notes.docx", "office"], ["Q4.xlsx", "office"],
    ["演讲.pptx", "office"], ["记录.tsv", "text"], ["draft.html", "text"], ["图标.svg", "text"],
    ["旧文件.xls", "file"], ["audio.mp3", "audio"], ["movie.mp4", "video"], ["docs.zip", "file"],
  ]) assert.equal(attachmentKind({ name, mime: "" }), kind, name);
  assert.equal(attachmentKind({ name: "scan", mime: "application/pdf" }), "pdf");
  assert.equal(attachmentKind({ name: "text", mime: "text/plain" }), "text");
  assert.equal(fileType("报告.final.docx"), "DOCX");
  assert.equal(fileType("untitled"), undefined);
});

async function preview(content: string) {
  const url = URL.createObjectURL(new Blob([content]));
  try {
    return await textPreview(url, new AbortController().signal);
  } finally {
    URL.revokeObjectURL(url);
  }
}

test("text previews preserve source, reject binary data and never split a multi-byte character", async () => {
  const text = "<script>alert(1)</script>";
  assert.deepEqual(await preview(text), { text, truncated: false });
  await assert.rejects(preview("test\0test"), /binary/);
  const long = await preview("中".repeat(100_000));
  assert.equal(long.truncated, true);
  assert.equal(long.text, "中".repeat(Math.floor(256 * 1024 / 3)));
});

test("table previews preserve quoted delimiters, newlines, empty cells and escaped quotes", async () => {
  const { previewTable } = await import("../src/lib/previewTable.ts");
  assert.deepEqual(previewTable('Name,Notes,Count\r\n"A,B","line 1\n""line 2""",\r\n', ",")?.rows,
    [["Name", "Notes", "Count"], ["A,B", 'line 1\n"line 2"', ""]]);
  assert.deepEqual(previewTable("编号\t数量\n01\t0", "\t")?.rows[1], ["01", "0"]);
  assert.equal(previewTable('a,b\n"invalid,b', ","), null);
  assert.equal(previewTable("a,b\nc", ","), null);
  assert.equal(previewTable("a,b\n".repeat(202), ",")?.truncated, true);
});

test("spreadsheet copies keep literal CSV text, protect formula-like cells and respect the preview limit", async () => {
  const { previewTable } = await import("../src/lib/previewTable.ts");
  const { tableTSV } = await import("../src/lib/tableCopy.ts");
  const csv = 'Label,Amount,Note\n' + '**literal**,-22,"=AA11\nnext"\n'.repeat(201);
  const table = previewTable(csv, ",");
  assert.ok(table?.truncated);
  const copy = tableTSV(table.rows[0], table.rows.slice(1)).split("\n");
  assert.equal(copy.length, 201);
  assert.equal(copy[0], "Label\tAmount\tNote");
  assert.equal(copy[1], "**literal**\t-22\t'=AA11 next");
});
