import { AppWindow, CalendarClock, Eye, FileText, Folder, GitBranch, LayoutGrid, Library, ListChecks, Settings2, type LucideIcon } from "lucide-react";
import type { PanelTab } from "../store";
import { TerminalWindow } from "../lib/icons";

type Tool = Exclude<PanelTab, `ui:${string}`> | "browser";

// Tabs, launcher cards and search hits should identify the same tool.
const tools: Record<Tool, LucideIcon> = {
  new: LayoutGrid,
  terminal: TerminalWindow,
  preview: Eye,
  files: Folder,
  code: GitBranch,
  task: ListChecks,
  schedule: CalendarClock,
  library: Library,
  docs: FileText,
  agent: Settings2,
  browser: AppWindow,
};

export function PanelIcon({ tool }: { tool: Tool }) {
  const Glyph = tools[tool];
  return <Glyph size={16} />;
}
