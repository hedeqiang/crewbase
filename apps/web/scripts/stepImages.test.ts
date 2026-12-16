import assert from "node:assert/strict";
import test from "node:test";
import { stepImages } from "../src/lib/stepImages.ts";
import type { Step } from "../src/projection.ts";

function step(name: string, args: unknown = {}): Step {
  return { time: "", call: { id: "s", name, args }, result: { callId: "s", content: "" } };
}

test("the same screenshot in a computer action and a tool result appears once, in order", () => {
  const s = step("computer_screenshot");
  const path = ".crewbase/shots/screen.png";
  s.computer = [{ action: "screenshot", app: "demo", ok: true, screenshot: path }];
  s.result!.attachments = [
    { path, name: "screen.png", mime: "image/png", size: 42 },
    { path: "detail", name: "detail", mime: "image/webp", size: 42 },
    { path: "notes.txt", name: "notes.txt", mime: "text/plain", size: 4 },
  ];
  assert.deepEqual(stepImages([s, s]), { images: [{ path }, { path: "detail" }], pdfs: [] });
});

test("OCR image and document sources stay separate, regardless of argument encoding", () => {
  const steps = [
    step("ocr_file", { path: "scan.PDF" }),
    step("ocr_file", '{"path":"scan.PDF"}'),
    step("ocr_file", { path: "image.JpEg" }),
    step("ocr_file", '{"path":"next.png"}'),
  ];
  assert.deepEqual(stepImages(steps), { images: [{ path: "image.JpEg" }, { path: "next.png" }], pdfs: ["scan.PDF"] });
});

test("unconfirmed reads, failed OCR and paths outside the workspace are not shown as viewed", () => {
  const failed = step("ocr_file", { path: "failed.pdf" });
  failed.result!.isError = true;
  const pending = step("ocr_file", { path: "waiting.png" });
  delete pending.result;
  const steps = [
    failed, pending, step("read_file", { path: "binary.png" }), step("ocr_file", "{"),
    ...["", "https://example.org/image.png", "../outside.png", "/tmp/scan.pdf", "D:\\scan.pdf"].map((path) => step("ocr_file", { path })),
  ];
  assert.deepEqual(stepImages(steps), { images: [], pdfs: [] });
});
