export function parentDir(path: string) {
  return path.slice(0, Math.max(0, path.lastIndexOf("/")));
}

export function treeAt(dir: string, expanded = new Set<string>()) {
  const open = new Set(expanded);
  for (let path = dir; path; path = parentDir(path)) open.add(path);
  return { dir, open };
}

export type TreeLocation = ReturnType<typeof treeAt>;

export function toggleDir(tree: TreeLocation, path: string): TreeLocation {
  if (!tree.open.has(path)) return treeAt(path, tree.open);
  const open = new Set(tree.open);
  open.delete(path);
  // Remember nested expansions, but never target a hidden directory for
  // new files, terminals or a change of workspace.
  const inside = tree.dir === path || tree.dir.startsWith(path + "/");
  return { open, dir: inside ? parentDir(path) : tree.dir };
}

/** Tree entries always use slash separators, even on a Windows host. */
export function fullFilePath(root: string, path: string) {
  if (!root) return path;
  if (/^(?:[a-z]:\\|\\\\)/i.test(root)) return root.replace(/\\+$/, "") + "\\" + path.replaceAll("/", "\\");
  return root.replace(/\/+$/, "") + "/" + path;
}

/** A workspace-relative reference, readable by the agent without a re-upload.
 * Keep unusual filenames (including newlines and backticks) inside one code span. */
export function fileDraft(draft: string, path: string, folder: boolean) {
  const name = folder ? path + "/" : path;
  const text = /[\r\n\t]|^ | $/.test(name) ? JSON.stringify(name) : name;
  const longest = Math.max(0, ...Array.from(text.matchAll(/`+/g), (m) => m[0].length));
  const ticks = "`".repeat(longest + 1);
  const ref = ticks + (longest ? " " + text + " " : text) + ticks;
  return draft + (draft && !/\s$/.test(draft) ? " " : "") + ref + " ";
}
