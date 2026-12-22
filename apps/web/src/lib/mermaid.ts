import elkLayouts from "@mermaid-js/layout-elk";
import { createMermaid } from "mermaid";

// The renderer loads with the first diagram. ELK itself is fetched only
// when the diagram requests it. Keep SVG text labels for WebKit PNG export.
const renderer = createMermaid();
renderer.registerLayoutLoaders(elkLayouts);

export function renderDiagram(id: string, text: string, dark: boolean, fontFamily: string) {
  return renderer.render(id, text, {
    config: {
      securityLevel: "strict",
      theme: dark ? "dark" : "default",
      fontFamily,
      flowchart: { useMaxWidth: true },
      sequence: { useMaxWidth: true },
    },
  });
}
