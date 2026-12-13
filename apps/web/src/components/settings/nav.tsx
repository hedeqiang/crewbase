import { Bell, Boxes, Brain, Database, FileText, GitBranch, Globe, Layers, Library, Cpu, Keyboard, KeyRound, LayoutDashboard, ListChecks, MessagesSquare, MousePointerClick, Puzzle, Server, Settings as Gear, Shapes, Trophy, User, Webhook, Workflow, Users, Zap } from "lucide-react";
import type { ReactNode } from "react";
import type { Key } from "../../i18n";
import type { DeskPage, SettingsSection } from "../../store";

// The settings sections, apart from the pages so the palette can list them
// without loading every page.
export const NAV: { group: Key; items: { id: SettingsSection; icon: ReactNode }[] }[] = [
  {
    group: "set.group.you",
    items: [
      { id: "general", icon: <Gear size={16} /> },
      { id: "profile", icon: <User size={16} /> },
      { id: "vault", icon: <KeyRound size={16} /> },
      { id: "notify", icon: <Bell size={16} /> },
      { id: "keys", icon: <Keyboard size={16} /> },
    ],
  },
  {
    group: "set.group.ability",
    items: [
      { id: "models", icon: <Cpu size={16} /> },
      { id: "market", icon: <Puzzle size={16} /> },
      { id: "browser", icon: <Globe size={16} /> },
      { id: "computer", icon: <MousePointerClick size={16} /> },
      { id: "approvals", icon: <ListChecks size={16} /> },
      { id: "hooks", icon: <Zap size={16} /> },
    ],
  },
  {
    group: "set.group.connect",
    items: [
      { id: "datasources", icon: <Database size={16} /> },
      { id: "im", icon: <MessagesSquare size={16} /> },
      { id: "webhooks", icon: <Webhook size={16} /> },
      { id: "proxy", icon: <Globe size={16} /> },
      { id: "git", icon: <GitBranch size={16} /> },
      // shown once Open Agent Docs / Open Artifact / Artideck is set up (Settings.tsx)
      { id: "docs", icon: <FileText size={16} /> },
      { id: "artifacts", icon: <Shapes size={16} /> },
      { id: "artideck", icon: <Layers size={16} /> },
    ],
  },
  {
    group: "set.group.device",
    items: [
      { id: "teams", icon: <Boxes size={16} /> },
      { id: "team", icon: <Users size={16} /> },
      { id: "hosts", icon: <Server size={16} /> },
    ],
  },
];

/** The 工作台 at the foot of the conversation list: what is used every day
 *  (approvals stay in settings; the 需要你 pill brings what waits). */
export const DESK: { id: DeskPage; icon: ReactNode; title: Key }[] = [
  { id: "work", icon: <LayoutDashboard size={16} />, title: "jobs.title" },
  { id: "library", icon: <Library size={16} />, title: "lib.title" },
  { id: "auto", icon: <Workflow size={16} />, title: "set.auto" },
  { id: "memory", icon: <Brain size={16} />, title: "memp.title" },
  { id: "achievements", icon: <Trophy size={16} />, title: "ach.title" },
];

export const SECTION_ICONS: Record<SettingsSection, ReactNode> = Object.fromEntries(NAV.flatMap((g) => g.items.map((i) => [i.id, i.icon]))) as Record<SettingsSection, ReactNode>;
export const SECTIONS: SettingsSection[] = NAV.flatMap((g) => g.items.map((i) => i.id));
