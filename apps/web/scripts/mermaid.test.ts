import assert from "node:assert/strict";
import test from "node:test";
import { renderDiagram } from "../src/lib/mermaid.ts";

const flow = "flowchart LR\n  A[开始] --> B[完成]";

test("concurrent diagrams keep their own theme and exportable SVG text", async () => {
  const render = (dark: boolean) => renderDiagram("flow", flow, dark, "sans-serif");
  const [light, dark] = await Promise.all([render(false), render(true)]);
  for (const { svg } of [light, dark]) {
    assert.match(svg, /<text\b[^>]*>开始<\/text>/);
    assert.doesNotMatch(svg, /<foreignObject/i);
  }
  assert.notEqual(light.svg, dark.svg);
  assert.equal((await render(false)).svg, light.svg);
});

test("ELK layouts render without a fallback and a partial stream can recover", async () => {
  const elk = await renderDiagram("elk", `---\nconfig:\n  layout: elk\n---\n${flow}`, false, "sans-serif");
  assert.deepEqual(elk.warnings, []);
  assert.match(elk.svg, /完成/);
  await assert.rejects(renderDiagram("msg", "flowchart LR\nA-->", false, "sans-serif"));
  const sequence = await renderDiagram("msg", "sequenceDiagram\nA->>B: 确认", true, "sans-serif");
  assert.match(sequence.svg, /确认/);
});
