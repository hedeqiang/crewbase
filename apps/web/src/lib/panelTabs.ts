import type { PanelTab } from "../store";

export interface WorkbenchTab {
  id: string;
  kind: PanelTab;
  file?: string;
  title?: string;
}

export interface SessionTabState {
  tabs: WorkbenchTab[];
  activeId: string;
}

let tabSeq = 1;

export function baseName(p: string) {
  const i = p.lastIndexOf("/");
  return i >= 0 ? p.slice(i + 1) : p;
}

export function makeTab(kind: PanelTab, opts?: { file?: string; title?: string }): WorkbenchTab {
  if (kind === "files" && opts?.file) return { id: `files:${opts.file}`, kind: "files", file: opts.file, title: baseName(opts.file) };
  if (kind === "new") return { id: `new:${tabSeq++}`, kind: "new" };
  return { id: kind, kind, title: opts?.title };
}

// SSH has one draft-aware editor and a persistent terminal dock. Keep both
// reachable even when the terminal is maximized or another tab is open.
export const sshTabs: readonly PanelTab[] = ["files", "terminal", "code", "task"];

export function initialTabs(view: PanelTab, file: string | null, ssh: boolean): SessionTabState {
  const initial = makeTab(view, !ssh && view === "files" && file ? { file } : undefined);
  const tabs = ssh ? sshTabs.map((kind) => makeTab(kind)) : [];
  if (!tabs.some((item) => item.id === initial.id)) tabs.push(initial);
  return { tabs, activeId: initial.id };
}
