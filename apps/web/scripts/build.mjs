// Concurrent production build: runs CSS token check, i18n check, TypeScript
// typecheck, ESLint, and Vite production bundle in parallel, failing fast with clear
// diagnostics if any step fails.

import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const bin = (name) => join(root, "node_modules", ".bin", process.platform === "win32" ? `${name}.cmd` : name);

const steps = [
  { name: "check-css", cmd: process.execPath, args: ["scripts/check-css-tokens.mjs"] },
  { name: "check-i18n", cmd: process.execPath, args: ["--experimental-strip-types", "scripts/check-i18n.mjs"] },
  { name: "typecheck", cmd: bin("tsc"), args: ["-p", "."] },
  { name: "lint", cmd: bin("eslint"), args: ["--max-warnings=0", "src"] },
  { name: "vite-build", cmd: bin("vite"), args: ["build"] },
];

const children = new Set();
let failed = false;

function runStep(step) {
  return new Promise((resolve, reject) => {
    const child = spawn(step.cmd, step.args, {
      cwd: root,
      stdio: ["ignore", "pipe", "pipe"],
      shell: process.platform === "win32" && step.cmd.endsWith(".cmd"),
    });
    children.add(child);
    let out = "";
    let err = "";
    child.stdout.on("data", (d) => {
      out += d.toString();
    });
    child.stderr.on("data", (d) => {
      err += d.toString();
    });
    child.on("error", (e) => {
      children.delete(child);
      reject({ step, code: 1, out, err: err || String(e) });
    });
    child.on("close", (code) => {
      children.delete(child);
      if (code === 0) {
        resolve({ step, out, err });
      } else {
        reject({ step, code: code ?? 1, out, err });
      }
    });
  });
}

function killRest() {
  for (const c of children) {
    try {
      c.kill("SIGTERM");
    } catch {
      /* already exited */
    }
  }
}

try {
  const results = await Promise.all(
    steps.map((s) =>
      runStep(s).catch((failure) => {
        if (!failed) {
          failed = true;
          killRest();
        }
        throw failure;
      }),
    ),
  );
  for (const r of results) {
    if (r.out) process.stdout.write(r.out);
    if (r.err) process.stderr.write(r.err);
  }
} catch (failure) {
  if (failure && failure.step) {
    console.error(`\n[${failure.step.name}] failed with exit code ${failure.code}`);
    if (failure.out) process.stdout.write(failure.out);
    if (failure.err) process.stderr.write(failure.err);
    process.exit(failure.code || 1);
  }
  console.error(failure);
  process.exit(1);
}
