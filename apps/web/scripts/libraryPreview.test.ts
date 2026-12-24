import assert from "node:assert/strict";
import test from "node:test";
import { previewTable } from "../src/lib/libraryPreview.ts";

test("library CSV preview respects quoted lines, empty columns and escaped quotes", () => {
  const text = '\ufeffName,Note,Price\r\n"Green, LLC","First\n""second""",\r\n';
  assert.deepEqual(previewTable(text, ","), {
    rows: [["Name", "Note", "Price"], ["Green, LLC", 'First\n"second"', ""]], clipped: false,
  });
});

test("library previews limit rows and columns and handle TSV", () => {
  assert.deepEqual(previewTable("a\tb\tc\n1\t2\t3", "\t", 5, 2), { rows: [["a", "b"], ["1", "2"]], clipped: true });
  assert.deepEqual(previewTable("a\nb\nc\n", ",", 2), { rows: [["a"], ["b"]], clipped: true });
  assert.deepEqual(previewTable("a\nb\n", ",", 2), { rows: [["a"], ["b"]], clipped: false });
});
