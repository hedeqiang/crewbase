import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, sep } from "node:path";
import test from "node:test";
import { checkCssSplit } from "./check-css-split.mjs";

test("CSS findings stay relative to the web app even under Docker's /src checkout", (t) => {
  const checkout = mkdtempSync(join(tmpdir(), "css-split-"));
  t.after(() => rmSync(checkout, { recursive: true, force: true }));
  for (const parent of ["crewbase", "src"]) {
    const root = join(checkout, parent, "apps", "web");
    const dist = join(root, "dist");
    const component = join(root, "src", "components", "Example.tsx");
    mkdirSync(dist, { recursive: true });
    mkdirSync(join(root, "src", "components"), { recursive: true });
    writeFileSync(component, '<div className="notice" />');
    writeFileSync(join(dist, "lazy.css"), ".notice { color: red }");
    const chunks = new Map([
      ["main.js", { modules: [component.split(sep).join("/")], css: [], imports: [], dynamicImports: ["lazy.js"], isEntry: true }],
      ["lazy.js", { modules: [], css: ["lazy.css"], imports: [], isEntry: false }],
    ]);
    assert.deepEqual(checkCssSplit(dist, chunks), [
      'src/components/Example.tsx: ".notice" is only in lazy.css, which the boot bundle does not load',
    ]);
  }
});
