// CSS split check, run after every `vite build` (vite.config.ts) next to the
// bundle budget.
//
// Feature sheets load with the lazy component that imports them, which keeps
// the boot CSS small. The catch: a class a component uses must be styled by
// the boot CSS or by a sheet loaded with that component's own chunk (or a
// chunk it statically imports). A rule left in another feature's sheet only
// applies once that feature has been opened, so the screen looks different
// before and after (Markdown tables in chat were unstyled until Settings had
// been visited once). This finds every such class.
//
// Classes are read from the source lines that set className; a class no sheet
// defines at all is not this check's business (check-css-unused covers the
// other direction).

import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";

// Findings from before the check existed (Settings-internal primitives used
// by pages also reachable outside Settings). The build fails on any finding
// not listed; fix one and delete its line. Regenerate: CSS_SPLIT_BASELINE=write pnpm build
const BASELINE = fileURLToPath(new URL("./css-split-baseline.txt", import.meta.url));

/** Exceptions by selector, each with the reason it is fine. */
const ALLOW = new Map([
  // ["selector", "why it never matches outside the feature that loads it"],
]);

const stripComments = (css) => css.replace(/\/\*[\s\S]*?\*\//g, "");
const classList = (sel) => [...sel.replace(/url\([^)]*\)/g, "").replace(/"[^"]*"|'[^']*'/g, "").replace(/:(?:not|has)\([^)]*\)/g, "").matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)].map((m) => m[1]);

/** Splits a selector list at its top-level commas (not those inside :is(…)). */
function splitList(sel) {
  const out = [];
  let depth = 0, cur = "";
  for (const ch of sel) {
    if (ch === "(") depth++;
    else if (ch === ")") depth--;
    if (ch === "," && depth === 0) {
      out.push(cur);
      cur = "";
    } else cur += ch;
  }
  out.push(cur);
  return out.map((x) => x.trim()).filter(Boolean);
}

/** A sheet's rules as [selector, classes of the element it styles, classes of its ancestors]. */
function rulesOf(css) {
  const out = [];
  for (const m of stripComments(css).matchAll(/([^{}]+)\{/g)) {
    if (m[1].trim().startsWith("@")) continue;
    for (const sel of splitList(m[1])) {
      // the last compound selector is the element styled; drop pseudo-elements
      const parts = sel.replace(/::?(?:before|after|placeholder|marker|selection|-webkit-[\w-]+)\b/g, "").split(/\s*[\s>+~]\s*(?![^(]*\))/);
      const subject = classList(parts[parts.length - 1] ?? "");
      if (!subject.length) continue;
      out.push([sel, subject, classList(parts.slice(0, -1).join(" "))]);
    }
  }
  return out;
}

const UNITS = new Set(["px", "em", "rem", "vh", "vw", "ms", "s", "deg", "fr"]);

/** Class names a source file sets: string literals on lines that set className. */
export function classTokens(src) {
  const out = new Set();
  for (const line of src.split("\n")) {
    if (!line.includes("className")) continue;
    const cleaned = line.replace(/\$\{[^}]*\}/g, " ");
    for (const m of cleaned.matchAll(/"([^"\n]*)"|'([^'\n]*)'|`([^`\n]*)`/g)) {
      // ("px" and the like are units of an inline style on the same line)
      for (const tok of (m[1] ?? m[2] ?? m[3]).split(/\s+/)) if (/^[a-zA-Z][\w-]*$/.test(tok) && !UNITS.has(tok)) out.add(tok);
    }
  }
  return out;
}

/**
 * @param {string} dist absolute path of the build output
 * @param {Map<string, { modules: string[], css: string[], imports: string[], dynamicImports?: string[], isEntry: boolean }>} chunks
 * @returns {string[]} one line per rule a chunk's components match that only a sheet it does not load holds
 */
export function checkCssSplit(dist, chunks) {
  const ruleCache = new Map();
  const rules = (f) => {
    if (!ruleCache.has(f)) ruleCache.set(f, rulesOf(readFileSync(join(dist, f), "utf8")));
    return ruleCache.get(f);
  };
  // The sheets surely on the page when a chunk's code runs: its own (and its
  // static imports'), plus those every chunk that loads it has (a fixpoint
  // over static and dynamic importers; the entry starts from its own).
  const own = new Map();
  const ownOf = (name, seen = new Set()) => {
    if (seen.has(name)) return [];
    seen.add(name);
    const c = chunks.get(name);
    return c ? [...c.css, ...c.imports.flatMap((d) => ownOf(d, seen))] : [];
  };
  for (const name of chunks.keys()) own.set(name, new Set(ownOf(name)));
  const parents = new Map([...chunks.keys()].map((n) => [n, []]));
  for (const [name, c] of chunks) for (const d of [...c.imports, ...(c.dynamicImports ?? [])]) parents.get(d)?.push(name);
  const all = new Set([...chunks.values()].flatMap((c) => c.css));
  const sure = new Map([...chunks].map(([n, c]) => [n, c.isEntry ? new Set(own.get(n)) : new Set(all)]));
  for (let changed = true; changed; ) {
    changed = false;
    for (const [name, c] of chunks) {
      if (c.isEntry) continue;
      const ps = parents.get(name);
      let next = new Set(own.get(name));
      if (ps.length) {
        const [first, ...rest] = ps.map((p) => sure.get(p));
        for (const f of first) if (rest.every((r) => r.has(f))) next.add(f);
      }
      if (next.size !== sure.get(name).size) {
        sure.set(name, next);
        changed = true;
      }
    }
  }
  const sheetsOf = (name) => sure.get(name);
  // Use the web app as the baseline root. The checkout itself can be named
  // "src" (Docker builds in /src/apps/web), and Vite uses POSIX module IDs.
  const webRoot = dirname(dist);
  const fileTokens = new Map();
  const filesOf = (name) => {
    const out = [];
    for (const id of chunks.get(name).modules) {
      const file = id.split("?")[0];
      const rel = relative(webRoot, file).split(sep).join("/");
      if (!/^src\/.*\.tsx?$/.test(rel) || rel.includes("node_modules")) continue;
      if (!fileTokens.has(rel)) {
        try {
          fileTokens.set(rel, classTokens(readFileSync(file, "utf8")));
        } catch {
          fileTokens.set(rel, new Set());
        }
      }
      out.push(rel);
    }
    return out;
  };

  const entries = [...chunks].filter(([, c]) => c.isEntry).map(([n]) => n);
  const bootSheets = new Set(entries.flatMap((n) => [...sheetsOf(n)]));
  // a selector some loaded sheet already has is styled, whatever else adds to it
  const selectorsIn = (sheets) => new Set([...sheets].flatMap((f) => rules(f).map(([sel]) => sel)));

  const problems = new Set();
  for (const [name, c] of chunks) {
    const files = filesOf(name);
    // ancestors may be set by any component of the chunk (a parent renders them)
    const chunkTokens = new Set(files.flatMap((f) => [...fileTokens.get(f)]));
    const loaded = new Set([...bootSheets, ...sheetsOf(name)]);
    const styled = selectorsIn(loaded);
    for (const sheetFile of all) {
      if (loaded.has(sheetFile)) continue;
      for (const [sel, subject, ancestors] of rules(sheetFile)) {
        if (styled.has(sel) || ALLOW.has(sel) || !ancestors.every((k) => chunkTokens.has(k))) continue;
        // the styled element carries every class of the subject, all set in one file
        for (const rel of files) {
          const mine = fileTokens.get(rel);
          if (!subject.every((k) => mine.has(k))) continue;
          problems.add(`${rel}: "${sel}" is only in ${sheetFile.replace(/^assets\//, "").replace(/-[\w-]{8}\.css$/, ".css")}, which ${c.isEntry ? "the boot bundle" : name.replace(/^assets\//, "").replace(/-[\w-]{8}\.js$/, ".js")} does not load`);
        }
      }
    }
  }
  return [...problems].sort();
}

/** checkCssSplit, minus the baseline: { added, report }. */
export function checkCssSplitAgainstBaseline(dist, chunks) {
  const found = checkCssSplit(dist, chunks);
  if (process.env.CSS_SPLIT_BASELINE === "write") {
    writeFileSync(BASELINE, found.join("\n") + "\n");
    return { added: [], report: [`baseline written: ${found.length} finding(s)`] };
  }
  const base = new Set(existsSync(BASELINE) ? readFileSync(BASELINE, "utf8").split("\n").filter(Boolean) : []);
  const added = found.filter((f) => !base.has(f));
  const fixed = [...base].filter((b) => !found.includes(b));
  const report = [`${found.length - added.length} known finding(s) in scripts/css-split-baseline.txt, ${added.length} new`];
  if (fixed.length) report.push(`${fixed.length} baseline line(s) no longer found; delete them: ${fixed.join(" ; ")}`);
  return { added, report };
}
