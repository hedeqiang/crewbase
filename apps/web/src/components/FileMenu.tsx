import { createContext, useContext, useEffect, useRef, useState, type ComponentPropsWithoutRef, type MouseEvent } from "react";
import { AppWindow, ChevronRight, Download, FileDiff, FileText, Folder, FolderOpen, FolderSearch, MessageSquarePlus, PanelsTopLeft, type LucideIcon } from "lucide-react";
import { CopyPages } from "../lib/icons";
import { API, desktop, rawURL, type AgentView } from "../api";
import { attachmentBlobURL } from "../api/client";
import type { WorkspaceEditor } from "../api/types";
import { copyText } from "../clipboard";
import { t } from "../i18n";
import { fileDraft, fullFilePath } from "../lib/fileTree";
import type { Remote } from "../lib/ssh";
import { getState, setDraftState, toast, toastError, topicKey, useStore } from "../store";
import { viaRelay } from "../tunnel";
import { Flyout } from "./Flyout";
import { Popover } from "./Popover";

type Target = {
  row: HTMLButtonElement;
  point: { x: number; y: number };
  path: string;
  change?: string;
};
const RowMenu = createContext<{ target: Target | null; show: (t: Target) => void } | null>(null);

export function FolderGlyph({ open }: { open: boolean }) {
  const Glyph = open ? FolderOpen : Folder;
  return <><ChevronRight size={14} className="tree-chevron" /><Glyph size={16} /></>;
}

export function FileRow({ path, change, ...props }: ComponentPropsWithoutRef<"button"> & { path: string; change?: string }) {
  const menu = useContext(RowMenu);
  function show(row: HTMLButtonElement, event?: MouseEvent) {
    if (row.disabled) return;
    row.focus({ preventScroll: true });
    const r = row.getBoundingClientRect();
    const point = event && (event.clientX || event.clientY)
      ? { x: event.clientX, y: event.clientY }
      : { x: r.left + 16, y: r.bottom };
    menu?.show({ row, point, path, change });
  }
  return <button {...props} aria-haspopup="menu" data-menu-open={menu?.target?.path === path || undefined}
    onContextMenu={(e) => { e.preventDefault(); e.stopPropagation(); show(e.currentTarget, e); }}
    onKeyDown={(e) => {
      if (e.key === "ContextMenu" || (e.shiftKey && e.key === "F10")) {
        e.preventDefault();
        e.stopPropagation();
        show(e.currentTarget);
      }
    }} />;
}

type Source = { agent: AgentView; remote?: never; session?: never } | { remote: Remote; agent?: never; session: string };
type ListProps = ComponentPropsWithoutRef<"div"> & Source & { inactive?: boolean };

/** One menu per visible tree. Right-click never triggers the row's normal
 * open action; choosing preview still goes through its unsaved-changes check. */
export function FileList({ agent, remote, inactive, session, children, ...props }: ListProps) {
  const [target, show] = useState<Target | null>(null);
  const [editors, setEditors] = useState<WorkspaceEditor[]>([]);
  const current = useStore((s) => s.current);
  const native = !remote && !viaRelay() ? desktop() : undefined;
  useEffect(() => {
    if (native?.workspaceEditors) void native.workspaceEditors().then(setEditors).catch(() => setEditors([]));
  }, [native]);
  if (target && (props.hidden || inactive || !target.row.isConnected)) show(null);
  return <div {...props}>
    <RowMenu.Provider value={{ target, show }}>{children}</RowMenu.Provider>
    {target && <FileMenu target={target} close={() => show(null)} agent={remote ? remote.agent : agent.id}
      root={remote ? remote.dir : agent.workspace} remote={remote} session={session ?? current} editors={editors} />}
  </div>;
}

type MenuProps = {
  target: Target;
  close: () => void;
  agent: string;
  root: string;
  session: string | null;
  remote?: Remote;
  editors: WorkspaceEditor[];
};

function FileMenu({ target, close, agent, root, session, remote, editors }: MenuProps) {
  const { row, point, path, change } = target;
  const folder = row.hasAttribute("aria-expanded");
  const removed = change === "deleted";
  const native = !remote && !removed && !viaRelay() ? desktop()?.workspaceFileAction : undefined;
  const apps = native ? editors.filter((app) => !folder || app.folders) : [];
  const [first] = apps;
  const [sub, setSub] = useState(false);
  const more = useRef<HTMLButtonElement>(null);
  const canChat = useStore((s) => !!session && s.tier !== "viewer" && s.me?.role !== "viewer" && s.channels[session]?.state !== "archived");

  async function run(action: () => void | Promise<void>) {
    close();
    try { await action(); } catch (e) { toastError(e); }
  }
  function add() {
    const s = getState();
    if (!session || s.current !== session) return;
    const thread = s.openTopic[session];
    const key = thread == null ? session : topicKey(session, thread);
    setDraftState(key, fileDraft(s.drafts[key] ?? "", path, folder));
    window.dispatchEvent(new CustomEvent("crewbase:draft-inserted", { detail: key }));
    toast(t("fx.addedChat"));
  }
  async function copy() {
    if (await copyText(fullFilePath(root, path))) toast(t("comp.copied"));
    else toast(t("msg.copyFailed"), "error");
  }
  async function save() {
    if (native) return native({ action: "save", agent, path });
    const link = document.createElement("a");
    link.download = path.split("/").pop()!;
    if (remote) {
      if (!session) return;
      const { content } = await API.ssh(remote, session, "read", { path });
      const saveText = desktop()?.saveRemoteText;
      if (saveText) return saveText(link.download, content);
      link.href = URL.createObjectURL(new Blob([content]));
    } else {
      link.href = viaRelay() ? await attachmentBlobURL(agent, path) : rawURL(agent, path);
    }
    link.click();
    if (link.protocol === "blob:") setTimeout(() => URL.revokeObjectURL(link.href), 30000);
  }
  const open = (editor: WorkspaceEditor) => native?.({ action: "open", agent, path, editor: editor.id });
  const expanded = row.getAttribute("aria-expanded") === "true";
  const previewIcon = folder ? (expanded ? Folder : FolderOpen) : change ? FileDiff : FileText;
  const preview = folder ? t(expanded ? "fx.collapseDir" : "fx.expandDir")
    : change ? t("fx.seeDiff") : t("fx.openFile");
  const item = (Icon: LucideIcon, label: string, action: () => void | Promise<void>) =>
    <button type="button" role="menuitem" className="mi" onMouseEnter={() => setSub(false)} onFocus={() => setSub(false)} onClick={() => void run(action)}>
      <Icon size={16} />{label}
    </button>;
  return <Popover open anchor={row} point={point} width={220} onClose={close} className="file-menu">
    {first && item(AppWindow, t("fx.openIn", { app: first.name }), () => open(first))}
    {first && (!folder || apps.length > 1) && <button type="button" role="menuitem" ref={more} className={"mi subrow" + (sub ? " on" : "")}
      aria-haspopup="menu" aria-expanded={sub} onMouseEnter={() => setSub(true)} onClick={() => setSub(true)}
      onKeyDown={(e) => {
        if (e.key === "ArrowRight" || e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          setSub(true);
          requestAnimationFrame(() => more.current?.closest(".menu")?.querySelector<HTMLElement>(".flyout .mi:not(.flback)")?.focus());
        }
      }}>
      <PanelsTopLeft size={16} />{t("fx.openWith")}<span className="val" /><ChevronRight size={14} aria-hidden="true" />
    </button>}
    {(!first || change) && item(previewIcon, preview, () => row.click())}
    {native && item(FolderSearch, folder ? t("dir.open") : t("fx.reveal"), () => native({ action: "reveal", agent, path }))}
    <hr />
    {!folder && !removed && item(Download, t("fx.saveAs"), save)}
    {item(CopyPages, t("comp.copyPath"), copy)}
    {canChat && item(MessageSquarePlus, t("fx.addChat"), add)}
    {sub && <Flyout anchor={more.current} width={168} onBack={() => setSub(false)}>
      {!folder && <button type="button" role="menuitem" className="mi" onClick={() => void run(() => row.click())}><FileText size={16} />Crewbase</button>}
      {apps.map((app) => <button type="button" role="menuitem" className="mi" key={app.id} onClick={() => void run(() => open(app))}><AppWindow size={16} />{app.name}</button>)}
    </Flyout>}
  </Popover>;
}
