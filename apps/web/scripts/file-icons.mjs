// Resolve the two VS Code themes at build time. Ship only referenced file
// icons, never the folder themes or the extension runtimes.
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, resolve } from "node:path";

const require = createRequire(import.meta.url);
const prefix = "assets/file-icons/";

export function buildFileIcons() {
  const assets = new Map();
  const notices = [];
  const icons = [];
  const names = Object.create(null);
  const extensions = Object.create(null);

  function theme(manifest, license) {
    const root = dirname(require.resolve(manifest));
    const data = JSON.parse(readFileSync(require.resolve(manifest), "utf8"));
    const ids = new Map();
    notices.push(license + "\n" + readFileSync(require.resolve(license), "utf8"));
    function svg(id) {
      const path = resolve(root, data.iconDefinitions[id].iconPath);
      const source = readFileSync(path);
      const hash = createHash("sha256").update(source).digest("hex").slice(0, 16);
      assets.set(prefix + hash + ".svg", source);
      return hash;
    }
    function pair(dark, light = dark) {
      const key = dark + "/" + light;
      if (!ids.has(key)) {
        const hashes = dark === light ? [svg(dark)] : [svg(dark), svg(light)];
        ids.set(key, icons.push(hashes) - 1);
      }
      return ids.get(key);
    }
    for (const [group, index] of [["fileNames", names], ["fileExtensions", extensions]]) {
      for (const [key, id] of Object.entries(data[group])) {
        // Use Material's distinct Markdown and MDX icons. Keep README.md,
        // AGENTS.md and compound suffixes like .prompt.md on the Markdown icon.
        if (id === "lang-markdown" || /\.(md|markdown)$/i.test(key)) continue;
        index[key.toLowerCase()] ??= pair(id, data.light?.[group]?.[key]);
      }
    }
    return () => pair(data.file, data.light?.file);
  }

  const fallback = theme("@pierre/vscode-icons/icons/theme-complete.json", "@pierre/vscode-icons/LICENSE.md");
  theme("material-icon-theme/dist/material-icons.json", "material-icon-theme/LICENSE");
  // Closely related formats not currently covered by either manifest.
  // A dedicated upstream icon takes precedence if one is added later.
  for (const [ext, family] of Object.entries({
    docm: "docx", dotx: "docx", dotm: "docx", xlsb: "xlsx", xltx: "xlsx", xltm: "xlsx",
    numbers: "xlsx", aab: "apk", pfx: "pem", pkcs12: "pem", jks: "pem",
  })) extensions[ext] ??= extensions[family];
  assets.set(prefix + "LICENSES.txt", notices.join("\n\n"));
  return { assets, catalog: { names, extensions, icons, fallback: fallback() } };
}

export function fileIcons() {
  const { assets, catalog } = buildFileIcons();
  const moduleId = "virtual:crewbase-file-icons";
  return {
    name: "crewbase-file-icons",
    resolveId(id) { if (id === moduleId) return "\0" + id; },
    load(id) {
      if (id === "\0" + moduleId) return "export default " + JSON.stringify(catalog);
    },
    configureServer(server) {
      server.middlewares.use("/" + prefix, (req, res, next) => {
        const name = req.url.slice(1).split("?")[0];
        const source = assets.get(prefix + name);
        if (!source) return next();
        res.setHeader("Content-Type", name.endsWith(".svg") ? "image/svg+xml" : "text/plain");
        res.end(source);
      });
    },
    generateBundle() {
      for (const [fileName, source] of assets) this.emitFile({ type: "asset", fileName, source });
    },
  };
}
