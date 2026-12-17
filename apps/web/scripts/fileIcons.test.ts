import assert from "node:assert/strict";
import test from "node:test";
import { buildFileIcons } from "./file-icons.mjs";
import { fileIconId } from "../src/lib/fileTypes.ts";

const { catalog, assets } = buildFileIcons();
const resolve = (name: string) => fileIconId(catalog, name);

test("every published filename and extension resolves in nested workspaces", () => {
  for (const [name, id] of Object.entries(catalog.names)) {
    assert.equal(resolve("project/" + name), id, name);
  }
  for (const [ext, id] of Object.entries(catalog.extensions)) {
    assert.ok(catalog.icons[id], ext);
    assert.equal(resolve("project/sample." + ext), id, ext);
  }
});

test("specific names, compound extensions and dotfiles take precedence", () => {
  assert.equal(resolve("DEPLOY/Docker-Compose.yml"), catalog.names["docker-compose.yml"]);
  assert.notEqual(resolve("docker-compose.yml"), resolve("crewbase.patch.yml"));
  assert.equal(resolve("C:\\project\\.config\\graphqlrc.json"), catalog.names[".config/graphqlrc.json"]);
  assert.equal(resolve("client.api.d.ts"), catalog.extensions["d.ts"]);
  assert.equal(resolve("src/.env.example"), catalog.names[".env.example"]);
  assert.equal(resolve("Dockerfile"), catalog.names.dockerfile);
  for (const path of ["constructor", "src/__proto__", "dir.py/unknown", "a.unknown-ext", "a.toString"]) {
    assert.equal(resolve(path), catalog.fallback, path);
  }
});

test("Markdown keeps its icon across special filenames and compound suffixes", () => {
  const md = resolve("notes.md");
  assert.notEqual(md, catalog.fallback);
  for (const path of ["README.md", "docs/CHANGELOG.MD", "AGENTS.md", "CLAUDE.md", "a.prompt.md", "guide.markdown", "intro.mdown"]) {
    assert.equal(resolve(path), md, path);
  }
  assert.notEqual(resolve("post.mdx"), catalog.fallback);
  assert.notEqual(resolve("post.mdx"), md);
});

test("language, image, document, archive, media and configuration files have artwork", () => {
  for (const file of ["main.py", "run.sh", "data.json", "app.tsx", "main.go", "main.rs", "Main.java",
    "index.php", "config.yml", "README.md", "Dockerfile", "Makefile", ".gitignore", "go.mod",
    "test.pdf", "a.docx", "macro.docm", "b.xlsx", "sheet.xlsb", "c.pptx", "d.csv", "x.svg", "x.heic", "f.zip", "archive.tar.gz",
    "video.mp4", "test.mp3", "font.woff2", "db.sqlite", "tls.pem", "example.ipynb"]) {
    assert.notEqual(resolve(file), catalog.fallback, file);
  }
});

test("all light and dark icon references including the fallback have local SVG data", () => {
  for (const ids of catalog.icons) {
    for (const hash of ids) {
      assert.match(hash, /^[a-f0-9]{16}$/);
      const asset = assets.get("assets/file-icons/" + hash + ".svg");
      assert.match(asset.toString(), /<svg\b/);
    }
  }
});
