// Minimal Node module resolver hook so unit tests can import Vite-style
// extensionless TypeScript modules from ../src/ under `node --test --experimental-strip-types`.

import { registerHooks } from "node:module";
import { existsSync } from "node:fs";
import { fileURLToPath, pathToFileURL } from "node:url";
import { dirname, resolve } from "node:path";

let installed = false;

export function enableTsResolve() {
  if (installed) return;
  installed = true;
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if ((specifier.startsWith("./") || specifier.startsWith("../")) && !/\.[a-z0-9]+$/i.test(specifier) && context.parentURL?.startsWith("file:")) {
        const base = dirname(fileURLToPath(context.parentURL));
        for (const ext of [".ts", ".tsx", "/index.ts", "/index.tsx"]) {
          const candidate = resolve(base, specifier + ext);
          if (existsSync(candidate)) {
            return nextResolve(pathToFileURL(candidate).href, context);
          }
        }
      }
      return nextResolve(specifier, context);
    },
  });
}
