// What each shortcut does (shortcuts.ts holds the bindings).

import { leaveEditor } from "./lib/editorGuard";
import { openApproval } from "./components/conversation/topicCard";
import { t } from "./i18n";
import { leaveTo } from "./router";
import type { ActionId } from "./shortcuts";
import { getState, goHistory, newChat, openNewAgent, openNewChannel, openSession, openSettings, sessionAgent, setState, setTheme, stopAgent, toast } from "./store";

/** Sessions in the order the sidebar lists them (data-session on rows). */
function listedSessions(): string[] {
  return Array.from(document.querySelectorAll<HTMLElement>(".list .ci[data-session]")).map((el) => el.dataset.session!);
}

function focusSel(sel: string) {
  const el = document.querySelector<HTMLElement>(sel);
  if (el) {
    el.focus();
    if (el instanceof HTMLInputElement) el.select?.();
  }
  return !!el;
}

export function runShortcut(id: ActionId) {
  const s = getState();
  switch (id) {
    case "palette":
      setState({ palette: !s.palette });
      break;
    case "newChat":
      leaveEditor(() => void newChat());
      break;
    case "newAgent":
      leaveEditor(() => openNewAgent());
      break;
    case "newChannel":
      openNewChannel();
      break;
    case "settings":
      leaveEditor(() => openSettings());
      break;
    case "shortcuts":
      leaveEditor(() => openSettings("keys"));
      break;
    case "approvals": {
      const pending = s.approvals.find((r) => r.session === s.current) ?? s.approvals[0];
      if (!pending) toast(t("appr.none"));
      else leaveEditor(() => void openApproval(pending));
      break;
    }
    case "theme": {
      const dark = document.documentElement.dataset.theme === "dark" || (!document.documentElement.dataset.theme && matchMedia("(prefers-color-scheme: dark)").matches);
      setTheme(dark ? "light" : "dark");
      break;
    }
    case "toggleList":
      setState({ listOpen: !s.listOpen });
      break;
    case "togglePanel":
      setState({ panelOpen: !s.panelOpen });
      break;
    case "search":
      if (s.view === "settings" || s.view === "desk") leaveTo("chat");
      setState({ listOpen: true });
      setTimeout(() => focusSel(".list .search input"), 0);
      break;
    case "focusComposer":
      focusSel(".composer textarea, form textarea");
      break;
    case "back":
      goHistory(-1);
      break;
    case "forward":
      goHistory(1);
      break;
    case "prevChat":
    case "nextChat": {
      const list = listedSessions();
      if (!list.length) break;
      const current = s.current && s.sessions[s.current]?.kind === "im" ? sessionAgent(s.current)?.session : s.current;
      const i = current ? list.indexOf(current) : -1;
      const j = id === "nextChat" ? Math.min(list.length - 1, i + 1) : i < 0 ? 0 : Math.max(0, i - 1);
      leaveEditor(() => openSession(list[j]));
      break;
    }
    case "stop": {
      const a = sessionAgent(s.current);
      if (a && (a.status === "running" || a.status === "waiting")) void stopAgent(a);
      break;
    }
    case "tabTask":
    case "tabFiles":
    case "tabAgent":
      setState({ panelOpen: true, panelTab: id === "tabTask" ? "task" : id === "tabFiles" ? "files" : "agent" });
      break;
  }
}
