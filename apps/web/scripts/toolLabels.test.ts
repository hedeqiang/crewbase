// Every built-in tool the backend declares has a step label. The names are
// read from the Go sources: a tools.Tool literal's Name, given as a string or
// as an exported constant of the same package.
import assert from "node:assert/strict";
import test from "node:test";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { features } from "../src/i18n.catalog.ts";
import { TOOL_LABELS } from "../src/lib/toolLabels.ts";

const repo = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const roots = ["core", "features", "providers"].map((d) => join(repo, d));

/** Names the scan cannot read, each with where it comes from. */
const EXTRA: Record<string, string> = {
  image_generate: "features/media/tools.go picks the name in a variable (image_generate or image_edit)",
  image_edit: "features/media/tools.go, as above",
  computer: "features/computertools/native.go: ToolNative is llm.NativeComputer, a constant of another package",
};

/** Tool literals whose name is not a built-in one: file → the Name expression. */
const DYNAMIC: Record<string, string> = {
  "features/skills/catalog.go: sk.Name": "local skill metadata for keyword lookup, never registered as a tool",
  "features/compaction/items.go: t.Name": "looks up the group of a tool that already exists",
  "features/computertools/native.go: ToolNative": "listed in EXTRA",
  "features/media/tools.go: name": "listed in EXTRA",
  "features/im/imtest/imtest.go: name": "test helper",
  "features/mcp/conn.go: info.Name": "a tool of an MCP server the user installed",
  "features/mcp/extras.go: ToolName(c.srv.Name": "an MCP server's resources and prompts (server__tool)",
  "features/mcp/skills.go: name": "an MCP server's skills (server__tool)",
  "features/openartifact/tools.go: d.Name": "tools listed by the Open Artifact server at run time",
};

/** Built-in tools that never show as a step: name → why. */
const IGNORE: Record<string, string> = {};

function goFiles(dir: string, out: string[] = []): string[] {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name);
    if (e.isDirectory()) goFiles(p, out);
    else if (e.name.endsWith(".go") && !e.name.endsWith("_test.go")) out.push(p);
  }
  return out.sort();
}

function scan() {
  const files = roots.flatMap((d) => goFiles(d));
  const src = new Map(files.map((f) => [f, readFileSync(f, "utf8")]));
  const consts = new Map<string, Map<string, string>>(); // package folder → constant → value
  for (const [f, text] of src) {
    const m = consts.get(dirname(f)) ?? new Map<string, string>();
    for (const x of text.matchAll(/^\s*(?:const\s+)?([A-Z]\w*)\s*=\s*"(\w+)"/gm)) m.set(x[1], x[2]);
    consts.set(dirname(f), m);
  }
  const names = new Set<string>();
  const dynamic = new Set<string>();
  const add = (f: string, expr: string) => {
    const lit = /^"(\w+)"$/.exec(expr);
    const name = lit ? lit[1] : consts.get(dirname(f))?.get(expr);
    if (name) names.add(name);
    else dynamic.add(`${relative(repo, f).replaceAll("\\", "/")}: ${expr}`);
  };
  for (const [f, text] of src) {
    // &tools.Tool{Name: …} and the first element of a slice
    for (const x of text.matchAll(/\bTool\{\s*(?:\{\s*)?Name:\s*([^,}\n]+)/g)) add(f, x[1].trim());
    // every element of []*tools.Tool{ {Name: …}, {Name: …} }
    for (const s of text.matchAll(/\[\]\*?(?:tools\.)?Tool\{/g)) {
      let depth = 1;
      for (let i = s.index + s[0].length; i < text.length && depth > 0; i++) {
        if (text[i] === "{") {
          const m = depth === 1 ? /^\s*Name:\s*([^,}\n]+)/.exec(text.slice(i + 1, i + 200)) : null;
          if (m) add(f, m[1].trim());
          depth++;
        } else if (text[i] === "}") depth--;
      }
    }
  }
  return { names, dynamic };
}

test("every built-in tool has a step label", { skip: !roots.every((d) => existsSync(d)) && "no Go sources next to apps/web" }, () => {
  const { names, dynamic } = scan();
  assert.ok(names.size > 80, `only ${names.size} tools found: the scan no longer matches how tools are declared`);
  // a tool named some new way must be looked at once, then listed in EXTRA or DYNAMIC
  assert.deepEqual([...dynamic].sort(), Object.keys(DYNAMIC).sort());
  for (const n of Object.keys(EXTRA)) names.add(n);
  const missing = [...names].filter((n) => !Object.hasOwn(TOOL_LABELS, n) && !Object.hasOwn(IGNORE, n)).sort();
  assert.deepEqual(missing, [], "add these to src/lib/toolLabels.ts (or to IGNORE here, with the reason)");
  for (const n of Object.keys(IGNORE)) assert.ok(names.has(n) && !Object.hasOwn(TOOL_LABELS, n), `${n} no longer needs to be ignored`);
});

test("every step label is a real string", () => {
  const keys = new Set<string>(Object.values(features).flatMap((rows) => (rows as readonly (readonly string[])[]).map((r) => r[0])));
  assert.deepEqual(Object.values(TOOL_LABELS).filter((k) => !keys.has(k)), []);
});
