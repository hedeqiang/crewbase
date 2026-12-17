import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import {
  CalendarClock,
  GitBranch,
  ExternalLink,
  Eye,
  FileText,
  Files,
  Globe,
  Library as LibraryIcon,
  ListChecks,
  MoreHorizontal,
  Puzzle,
  Search,
  Settings2,
  TerminalSquare,
  X,
} from "lucide-react";
import { API, desktop, type AgentView, type LibItem, type UIContribution } from "../api";
import { t } from "../i18n";
import { FileGlyph, FileName } from "../lib/fileicons";
import { isComposing } from "../ime";
import { addrOf } from "../lib/previewUrl";
import { openLibrary, openPreview, useStore, type PanelTab } from "../store";
import { Popover, useMenu } from "./Popover";
import { SlotIcon } from "./UISlots";

export interface PanelNewTabProps {
  agent: AgentView;
  session: string;
  chat: boolean;
  ssh: boolean;
  desktopTier: boolean;
  docsOn: boolean;
  nSched: number;
  pluginTabs: UIContribution[];
  onOpenTab: (tab: Exclude<PanelTab, "new">, opts?: { file?: string }) => void;
}

interface ToolEntry {
  key: string;
  label: string;
  keywords: string;
  icon: ReactNode;
  badge?: number;
  primary?: boolean;
  run: () => void;
}

interface OmniHit {
  id: string;
  group: "url" | "files" | "library" | "tools";
  icon: ReactNode;
  title: string;
  sub?: string;
  run: () => void;
}

/** Detect an explicit URL, localhost:port, or domain-like string and normalize it. */
function parseOmniboxURL(raw: string): string | null {
  const s = raw.trim();
  if (!s || /\s/.test(s)) return null;
  if (/^https?:\/\/\S+/i.test(s)) {
    try {
      const u = new URL(s);
      return u.protocol === "http:" || u.protocol === "https:" ? u.toString() : null;
    } catch {
      return null;
    }
  }
  if (/^(localhost|127\.0\.0\.1|0\.0\.0\.0)(:\d+)?(\/\S*)?$/i.test(s)) {
    const normalized = s.replace(/^0\.0\.0\.0/, "127.0.0.1");
    return "http://" + normalized;
  }
  // Domain with TLD (exclude common source file extensions so "App.tsx" or "main.go" stays a file search)
  if (/^[a-z0-9-]+(\.[a-z0-9-]+)+(:\d+)?(\/\S*)?$/i.test(s)) {
    const host = s.split(/[/:]/, 1)[0];
    const tld = host.split(".").pop()?.toLowerCase() ?? "";
    const fileExts = new Set([
      "ts", "tsx", "js", "jsx", "mjs", "cjs", "go", "py", "rs", "rb", "java", "kt", "swift", "c", "cc", "cpp", "h", "hpp",
      "css", "scss", "less", "html", "htm", "md", "mdx", "txt", "json", "yaml", "yml", "toml", "xml", "svg", "png", "jpg",
      "jpeg", "webp", "gif", "pdf", "sql", "sh", "zsh", "bash", "env", "lock", "log", "csv",
    ]);
    if (!fileExts.has(tld) && tld.length >= 2) {
      return "https://" + s;
    }
  }
  return null;
}

/** Minimalist "New tab" workbench start page: centered omnibox + 4 quick-open cards + overflow menu. */
export function PanelNewTab({ agent, session, chat, ssh, desktopTier, docsOn, nSched, pluginTabs, onOpenTab }: PanelNewTabProps) {
  const team = useStore((s) => s.team);
  const [q, setQ] = useState("");
  const [files, setFiles] = useState<{ path: string; name: string }[]>([]);
  const [docs, setDocs] = useState<LibItem[]>([]);
  const [sel, setSel] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const more = useMenu();

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  const hasBuiltInBrowser = !!desktop()?.toggleBuiltInBrowser;
  const agentLabel = agent.kind === "chat" ? t("chat.settingsTab") : t("panel.agentOf", { name: agent.name || t("panel.agent") });

  const allTools = useMemo<ToolEntry[]>(() => {
    const list: ToolEntry[] = [];
    if (!chat && desktopTier) {
      list.push({
        key: "terminal",
        label: t("panel.terminal"),
        keywords: "terminal term shell bash zsh 终端 命令行",
        icon: <TerminalSquare size={17} />,
        primary: true,
        run: () => onOpenTab("terminal"),
      });
    }
    list.push({
      key: "preview",
      label: t("panel.preview"),
      keywords: "preview page web url 预览 网页 页面",
      icon: <Eye size={17} />,
      primary: true,
      run: () => onOpenTab("preview"),
    });
    if (!chat && desktopTier) {
      list.push({
        key: "files",
        label: t(ssh ? "run.files" : "panel.files"),
        keywords: "files file workspace explorer 文件 工作区 目录",
        icon: <Files size={17} />,
        primary: true,
        run: () => onOpenTab("files"),
      });
    }
    if (!chat) {
      list.push({
        key: "code",
        label: t("panel.code"),
        keywords: "code git diff review branch 代码 审查 提交",
        icon: <GitBranch size={17} />,
        primary: true,
        run: () => onOpenTab("code"),
      });
    }
    list.push({
      key: "task",
      label: t("panel.task"),
      keywords: "task status queue board subrun 任务 状态 队列 看板",
      icon: <ListChecks size={16} />,
      primary: chat,
      run: () => onOpenTab("task"),
    });
    if (!chat) {
      list.push({
        key: "schedule",
        label: t("sched.tab"),
        keywords: "schedule cron timer routine 定时 计划 巡检",
        icon: <CalendarClock size={16} />,
        badge: nSched > 0 ? nSched : undefined,
        run: () => onOpenTab("schedule"),
      });
      list.push({
        key: "library",
        label: t("lib.title"),
        keywords: "library docs documents 文档库 文件库",
        icon: <LibraryIcon size={16} />,
        run: () => onOpenTab("library"),
      });
    }
    if (!chat && docsOn) {
      list.push({
        key: "docs",
        label: t("adx.tab"),
        keywords: "agent docs wiki 文档 协作",
        icon: <FileText size={16} />,
        run: () => onOpenTab("docs"),
      });
    }
    list.push({
      key: "agent",
      label: agentLabel,
      keywords: `agent settings config model memory profile 设置 配置 模型 记忆 档案 ${agent.name}`,
      icon: <Settings2 size={16} />,
      primary: chat,
      run: () => onOpenTab("agent"),
    });
    if (hasBuiltInBrowser) {
      list.push({
        key: "browser",
        label: t("panel.builtInBrowser"),
        keywords: "browser chrome web 内置浏览器 浏览器 网页",
        icon: <Globe size={16} />,
        primary: chat,
        run: () => void desktop()?.toggleBuiltInBrowser?.(),
      });
    }
    for (const c of pluginTabs) {
      list.push({
        key: `ui:${c.key}`,
        label: c.title || c.key,
        keywords: `${c.title || ""} ${c.key} ${c.owner || ""} plugin 插件`,
        icon: c.icon ? <SlotIcon name={c.icon} size={16} /> : <Puzzle size={16} />,
        run: () => onOpenTab(`ui:${c.key}`),
      });
    }
    return list;
  }, [chat, ssh, desktopTier, docsOn, nSched, agentLabel, agent.name, hasBuiltInBrowser, pluginTabs, onOpenTab]);

  const primaryCards = useMemo(() => allTools.filter((x) => x.primary).slice(0, 4), [allTools]);
  const overflowTools = useMemo(() => {
    const shown = new Set(primaryCards.map((x) => x.key));
    return allTools.filter((x) => !shown.has(x.key));
  }, [allTools, primaryCards]);

  // Debounced workspace file + library search when user types
  useEffect(() => {
    const term = q.trim();
    if (!term || chat) {
      setFiles([]);
      setDocs([]);
      return;
    }
    let live = true;
    const timer = window.setTimeout(() => {
      if (desktopTier && !ssh) {
        API.searchFiles(agent.id, term, 8)
          .then((r) => live && setFiles(r.files ?? []))
          .catch(() => live && setFiles([]));
      }
      API.library(team, { q: term, limit: 5 })
        .then((r) => live && setDocs(r.items ?? []))
        .catch(() => live && setDocs([]));
    }, 140);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [q, chat, ssh, desktopTier, agent.id, team]);

  const hits = useMemo<OmniHit[]>(() => {
    const term = q.trim();
    if (!term) return [];
    const out: OmniHit[] = [];

    const url = parseOmniboxURL(term);
    if (url) {
      out.push({
        id: "url:preview",
        group: "url",
        icon: <Globe size={14} />,
        title: t("panel.openUrlPreview"),
        sub: url,
        run: () => {
          openPreview(session, { kind: "url", url, title: addrOf(url), agent: agent.id, source: "link", time: new Date().toISOString() });
        },
      });
      if (desktop()?.openInBuiltInBrowser) {
        out.push({
          id: "url:browser",
          group: "url",
          icon: <ExternalLink size={14} />,
          title: t("panel.openUrlBrowser"),
          sub: url,
          run: () => void desktop()?.openInBuiltInBrowser?.(url),
        });
      }
    }

    for (const f of files) {
      const idx = f.path.lastIndexOf("/");
      const dir = idx > 0 ? f.path.slice(0, idx) : "";
      out.push({
        id: "file:" + f.path,
        group: "files",
        icon: <FileGlyph path={f.path} />,
        title: f.name,
        sub: dir || undefined,
        run: () => onOpenTab("files", { file: f.path }),
      });
    }

    for (const d of docs) {
      out.push({
        id: "doc:" + d.id,
        group: "library",
        icon: <LibraryIcon size={14} />,
        title: d.title || d.name,
        sub: d.name !== (d.title || d.name) ? d.name : undefined,
        run: () => openLibrary(d.id),
      });
    }

    const low = term.toLowerCase();
    for (const tool of allTools) {
      if (tool.label.toLowerCase().includes(low) || tool.keywords.toLowerCase().includes(low)) {
        out.push({
          id: "tool:" + tool.key,
          group: "tools",
          icon: tool.icon,
          title: tool.label,
          run: tool.run,
        });
      }
    }

    return out;
  }, [q, files, docs, allTools, session, agent.id, onOpenTab]);

  useEffect(() => {
    setSel(0);
  }, [q, hits.length]);

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (isComposing(e)) return;
    if (e.key === "Escape") {
      if (q) {
        e.preventDefault();
        setQ("");
      }
      return;
    }
    if (!hits.length) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setSel((i) => (i + 1) % hits.length);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setSel((i) => (i - 1 + hits.length) % hits.length);
    } else if (e.key === "Enter") {
      e.preventDefault();
      hits[Math.min(sel, hits.length - 1)]?.run();
    }
  };

  const hasQuery = q.trim().length > 0;
  const groupLabels: Record<OmniHit["group"], string> = {
    url: t("panel.preview"),
    files: t("panel.secFiles"),
    library: t("panel.secLibrary"),
    tools: t("panel.secTools"),
  };

  return (
    <div className="pnew">
      <div className="pnew-in">
        <div className={"pnew-omniwrap" + (hasQuery ? " open" : "")}>
          <label className="pnew-omni">
            <Search size={15} aria-hidden />
            <input
              ref={inputRef}
              type="search"
              value={q}
              placeholder={t(ssh ? "run.omniPh" : "panel.omniPh")}
              aria-label={t(ssh ? "run.omniPh" : "panel.omniPh")}
              onChange={(e) => setQ(e.target.value)}
              onKeyDown={onKeyDown}
            />
            {q && (
              <button type="button" className="ix" aria-label={t("memp.clear")} onClick={() => setQ("")}>
                <X size={13} />
              </button>
            )}
          </label>

          {hasQuery && (
            <div className="pnew-drop" role="listbox" aria-label={t(ssh ? "run.omniPh" : "panel.omniPh")}>
              {hits.length === 0 ? (
                <div className="pnew-drop-empty small muted">{t("panel.noOmniHits")}</div>
              ) : (
                hits.map((h, i) => {
                  const prevGroup = i > 0 ? hits[i - 1].group : null;
                  const showGroup = h.group !== prevGroup && h.group !== "url";
                  return (
                    <div key={h.id}>
                      {showGroup && <div className="pnew-dsec">{groupLabels[h.group]}</div>}
                      <button
                        type="button"
                        role="option"
                        aria-selected={sel === i}
                        className={"pnew-drow" + (sel === i ? " on" : "")}
                        onMouseEnter={() => setSel(i)}
                        onClick={h.run}
                      >
                        <span className="pnew-dico" aria-hidden>
                          {h.icon}
                        </span>
                        <span className="pnew-dtxt">
                          <b>{h.group === "files" ? <FileName name={h.title} /> : h.title}</b>
                          {h.sub && <span className="small muted">{h.sub}</span>}
                        </span>
                      </button>
                    </div>
                  );
                })
              )}
            </div>
          )}
        </div>

        <div className="pnew-sec">
          <span>{t("panel.openSection")}</span>
          {overflowTools.length > 0 && (
            <>
              <button
                ref={more.ref}
                type="button"
                className="ix pnew-more"
                aria-label={t("panel.moreOpen")}
                title={t("panel.moreOpen")}
                aria-expanded={more.open}
                aria-haspopup="menu"
                onClick={more.toggle}
              >
                <MoreHorizontal size={15} />
              </button>
              <Popover anchor={more.anchor} open={more.open} onClose={more.close} align="end" width={220}>
                <div className="mlbl">{t("panel.moreOpen")}</div>
                {overflowTools.map((tool) => (
                  <button
                    key={tool.key}
                    type="button"
                    className="mi"
                    onClick={() => {
                      more.close();
                      tool.run();
                    }}
                  >
                    {tool.icon}
                    <span className="pnew-mtxt">{tool.label}</span>
                    {tool.badge ? <span className="pnew-mbadge">{tool.badge > 9 ? "9+" : tool.badge}</span> : null}
                  </button>
                ))}
              </Popover>
            </>
          )}
        </div>

        <div className="pnew-grid">
          {primaryCards.map((c) => (
            <button key={c.key} type="button" className="pnew-card" onClick={c.run}>
              <span className="pnew-cico" aria-hidden>
                {c.icon}
              </span>
              <span className="pnew-clbl">{c.label}</span>
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}
