// A file link is an input to the existing workspace APIs, never a URL for
// the webview or the OS. The daemon still resolves symlinks and checks access.
export function replyFilePath(href: string, workspace: string): string | null {
  if (!workspace) return null;
  const fileURL = /^file:\/\//i.test(href);
  if (fileURL && !/^file:\/\/(?:localhost)?\/(?!\/)/i.test(href)) return null;
  const raw = href.replace(/^file:\/\/(?:localhost)?/i, "").split(/[?#]/, 1)[0];
  let path: string;
  try {
    path = decodeURIComponent(raw);
  } catch {
    return null;
  }
  if (!path || /\p{Cc}/u.test(path) || path !== path.trim()) return null;
  const windows = /^[a-z]:[\\/]/i.test(workspace);
  if (windows) {
    workspace = workspace.replaceAll("\\", "/");
    path = path.replaceAll("\\", "/");
    if (fileURL) path = path.replace(/^\/(?=[a-z]:\/)/i, "");
  }
  if (path.includes("\\") || path.startsWith("//") || path.endsWith("/") || path.split("/").includes("..")) return null;
  // macOS may report a temporary workspace under either /var or /private/var.
  const clean = (p: string) => p.replace(/^\/private\/var\//, "/var/").replace(/\/+/g, "/");
  path = clean(path);
  const root = clean(workspace).replace(/\/$/, "") + "/";
  if (path.startsWith("/") || /^[a-z]:\//i.test(path)) {
    if (!path.startsWith(root)) return null;
    path = path.slice(root.length);
  }
  path = path.split("/").filter((part) => part && part !== ".").join("/");
  return !path || path.includes(":") || /^~(?:\/|$)/.test(path) ? null : path;
}
