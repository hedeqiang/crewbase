export type IconCatalog = {
  names: Record<string, number>;
  extensions: Record<string, number>;
  icons: [string, string?][];
  fallback: number;
};

// Exact names (including dotfiles) win, then the longest matching suffix.
// Only the icon's build-time hash can become a URL, never the file name.
export function fileIconId(catalog: IconCatalog, path: string): number {
  const normalized = path.replaceAll("\\", "/").toLowerCase();
  const slash = normalized.lastIndexOf("/");
  if (slash !== -1) {
    // Some theme entries include a parent, e.g. .config/graphqlrc.json.
    const scoped = normalized.slice(normalized.lastIndexOf("/", slash - 1) + 1);
    if (Object.hasOwn(catalog.names, scoped)) return catalog.names[scoped];
  }
  const name = normalized.slice(slash + 1);
  if (Object.hasOwn(catalog.names, name)) return catalog.names[name];
  for (let dot = name.indexOf("."); dot !== -1; dot = name.indexOf(".", dot + 1)) {
    const suffix = name.slice(dot + 1);
    if (Object.hasOwn(catalog.extensions, suffix)) return catalog.extensions[suffix];
  }
  return catalog.fallback;
}
