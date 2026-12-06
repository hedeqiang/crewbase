import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import { createHash } from "node:crypto";
import { cpSync, createReadStream, existsSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";

// dist/.keep must survive builds: apps/web/embed.go embeds dist and needs
// at least one file to compile before the first build.
// Also stamp dist/sw.js with a content-based build hash so old shell caches
// are pruned automatically on service worker activation.
const keepAndSwHash = (): Plugin => ({
  name: "crewbase-keep",
  closeBundle() {
    writeFileSync(new URL("./dist/.keep", import.meta.url), "");
    const swPath = new URL("./dist/sw.js", import.meta.url);
    const htmlPath = new URL("./dist/index.html", import.meta.url);
    if (existsSync(swPath)) {
      const seed = existsSync(htmlPath) ? readFileSync(htmlPath, "utf8") : String(Date.now());
      const hash = createHash("sha256").update(seed).digest("hex").slice(0, 12);
      const sw = readFileSync(swPath, "utf8").replace(/__BUILD_HASH__/g, hash);
      writeFileSync(swPath, sw);
    }
  },
});

// pdf.js's fonts, CJK character maps and image decoders: served from
// /pdfjs/ (copied into dist; read from node_modules by the dev server).
// QuickJS (PDF scripts) is left out: scripts never run here.
const pdfjsDir = resolve(new URL("./node_modules/pdfjs-dist/", import.meta.url).pathname);
const pdfjsRoot = pdfjsDir.endsWith("/") ? pdfjsDir : pdfjsDir + "/";
const pdfjsParts = ["cmaps", "standard_fonts", "wasm"];
const keepPdfPart = (p: string) => !/quickjs/i.test(p);
const pdfjsAssets = (): Plugin => ({
  name: "crewbase-pdfjs-assets",
  configureServer(server) {
    server.middlewares.use("/pdfjs/", (req, res, next) => {
      let decoded: string;
      try {
        decoded = decodeURIComponent((req.url ?? "").split("?")[0]);
      } catch {
        res.statusCode = 400;
        res.end("Bad Request");
        return;
      }
      const rel = decoded.replace(/^\/+/, "");
      const [part] = rel.split("/");
      const file = resolve(pdfjsDir, rel);
      if (!pdfjsParts.includes(part) || !file.startsWith(pdfjsRoot) || !keepPdfPart(rel) || !existsSync(file) || !statSync(file).isFile()) return next();
      if (file.endsWith(".wasm")) res.setHeader("Content-Type", "application/wasm");
      createReadStream(file).pipe(res);
    });
  },
  closeBundle() {
    for (const part of pdfjsParts)
      cpSync(join(pdfjsDir, part), new URL(`./dist/pdfjs/${part}`, import.meta.url).pathname, { recursive: true, filter: (src) => keepPdfPart(src) && !/LICENSE_QUICKJS/.test(src) });
  },
});

const lucideDir = resolve(new URL("./node_modules/lucide-react/dist/esm/", import.meta.url).pathname);

// Builds an exact exportName -> iconFile map from lucide-react's ESM entry
// files so `import { A, B as C } from "lucide-react"` rewrites directly to
// `lucide-react/icons/<file>` without pulling the 2,000-icon barrel module.
function loadLucideMap(): Map<string, string> {
  const map = new Map<string, string>();
  const addFrom = (file: string, prefixRe: RegExp) => {
    if (!existsSync(file)) return;
    const src = readFileSync(file, "utf8");
    for (const m of src.matchAll(/export\s*\{([^}]+)\}\s*from\s*['"]([^'"]+)['"]/g)) {
      const target = m[2].match(prefixRe)?.[1];
      if (!target) continue;
      for (const spec of m[1].split(",")) {
        const parts = spec.trim().split(/\s+as\s+/);
        const name = (parts[1] ?? parts[0]).trim();
        if (name && name !== "default") map.set(name, target);
      }
    }
  };
  addFrom(join(lucideDir, "icons/index.mjs"), /^\.\/([^/]+)\.mjs$/);
  addFrom(join(lucideDir, "lucide-react.mjs"), /^\.\/icons\/([^/]+)\.mjs$/);
  return map;
}

const lucideDirectImports = (): Plugin => {
  let iconMap: Map<string, string> | null = null;
  const IMPORT_RE = /import\s*\{([^{}]+)\}\s*from\s*["']lucide-react["']\s*;?/g;
  return {
    name: "crewbase-lucide-direct",
    enforce: "pre",
    transform(code, id) {
      if (!code.includes("lucide-react") || id.includes("node_modules")) return null;
      iconMap ??= loadLucideMap();
      if (iconMap.size === 0) return null;
      let changed = false;
      const out = code.replace(IMPORT_RE, (full, body: string) => {
        const direct: string[] = [];
        const rest: string[] = [];
        for (const raw of body.split(",")) {
          const item = raw.trim();
          if (!item) continue;
          if (/^type\s+/.test(item)) {
            rest.push(item);
            continue;
          }
          const m = /^(\w+)(?:\s+as\s+(\w+))?$/.exec(item);
          const iconFile = m ? iconMap!.get(m[1]) : undefined;
          if (m && iconFile) {
            direct.push(`import ${m[2] ?? m[1]} from "lucide-react/icons/${iconFile}";`);
          } else {
            rest.push(item);
          }
        }
        if (direct.length === 0) return full;
        changed = true;
        if (rest.length > 0) direct.push(`import { ${rest.join(", ")} } from "lucide-react";`);
        return direct.join("\n");
      });
      return changed ? { code: out, map: null } : null;
    },
  };
};

const daemon = process.env.CREWD_ADDR ?? "http://127.0.0.1:7788";

export default defineConfig({
  plugins: [lucideDirectImports(), react(), keepAndSwHash(), pdfjsAssets()],
  build: { outDir: "dist", emptyOutDir: true, chunkSizeWarningLimit: 1200 },
  server: { proxy: { "/api": { target: daemon, changeOrigin: false } } },
});
