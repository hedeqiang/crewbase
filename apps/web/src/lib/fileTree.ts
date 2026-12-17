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
