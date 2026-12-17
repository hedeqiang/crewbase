import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { parentDir, toggleDir, treeAt } from "../src/lib/fileTree.ts";
import { initialTabs } from "../src/lib/panelTabs.ts";
import { splitChanges, sshChangesCommand } from "../src/lib/sshChanges.ts";

test("SSH tabs keep a single remote editor reachable from terminal and other views", () => {
  for (const view of ["terminal", "files", "code", "task", "preview"] as const) {
    const { tabs, activeId } = initialTabs(view, "/local/file.md", true);
    assert.equal(activeId, view);
    assert.deepEqual(tabs.slice(0, 4).map((tab) => tab.kind), ["files", "terminal", "code", "task"]);
    assert.equal(new Set(tabs.map((tab) => tab.id)).size, tabs.length);
    assert.ok(tabs.every((tab) => !tab.file));
  }
  const local = initialTabs("files", "/local/file.md", false);
  assert.equal(local.tabs.length, 1);
  assert.equal(local.tabs[0].file, "/local/file.md");
});

test("partial SSH output keeps the truncation notice in the correct section", () => {
  assert.deepEqual(splitChanges("## main\n\0+partial\n[output truncated]"), {
    status: "## main\n", staged: "+partial\n[output truncated]", work: "",
  });
});

test("remote Git command scopes both diffs and status to the SSH folder", { skip: process.platform === "win32" }, (ctx) => {
  const root = mkdtempSync(join(tmpdir(), "crew-ssh-git-"));
  ctx.after(() => rmSync(root, { recursive: true, force: true }));
  const cwd = join(root, "project dir");
  mkdirSync(cwd);
  const env = { PATH: process.env.PATH, HOME: root, GIT_CONFIG_NOSYSTEM: "1" };
  const git = (...args: string[]) => execFileSync("git", args, { cwd: root, env, encoding: "utf8" });
  git("init", "-q");
  writeFileSync(join(root, "outside.txt"), "outside\n");
  writeFileSync(join(cwd, "inside.txt"), "first\n");
  git("add", ".");
  writeFileSync(join(cwd, "inside.txt"), "second\n");
  writeFileSync(join(cwd, "new.txt"), "not tracked\n");
  const before = git("write-tree");
  const output = execFileSync("sh", ["-c", sshChangesCommand], { cwd, env, encoding: "utf8" });
  const { status, staged, work } = splitChanges(output);
  assert.match(status, /new\.txt/);
  assert.doesNotMatch(output, /outside/);
  assert.match(staged, /\+first/);
  assert.doesNotMatch(staged, /second/);
  assert.match(work, /\+second/);
  assert.equal(git("write-tree"), before);
});

test("SSH tree restores nested folders and moves the working directory out of a collapsed branch", () => {
  const initial = treeAt(parentDir("deploy/aliyun/app.py"));
  assert.deepEqual([...initial.open].sort(), ["deploy", "deploy/aliyun"]);
  const docs = toggleDir(initial, "docs");
  assert.equal(docs.dir, "docs");
  const sibling = toggleDir(docs, "deploy");
  assert.equal(sibling.dir, "docs");
  assert.ok(sibling.open.has("docs"));
  const restored = toggleDir(sibling, "deploy");
  assert.ok(restored.open.has("deploy/aliyun"));
  assert.equal(toggleDir(initial, "deploy").dir, "");
  assert.equal(toggleDir(initial, "deploy/aliyun").dir, "deploy");
  assert.equal(parentDir("main.go"), "");
  assert.equal(toggleDir(treeAt("docs-old", new Set(["docs"])), "docs").dir, "docs-old");
});
