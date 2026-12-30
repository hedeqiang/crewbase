import { ListChecks, Settings2, Archive, ArrowUpToLine, Workflow, Bot, Check, Eraser, Folder, FolderInput, FolderMinus, FolderPlus, Hash, MessageSquare, MoreHorizontal, Pencil, Trash2 } from "lucide-react";
import { Suspense, useCallback, useEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { API, type AgentView, type SessionMeta } from "../api";
import { getLang, t } from "../i18n";
import { api } from "../api/client";
import { isComposing } from "../ime";
import { chatTitle, getState, isChat, newChat, openNewAgent, openNewChannel, openSession, forgetAgent, forgetSession, resync, toast, useFolders, useStore } from "../store";
import { requestAutoDraft } from "./conversation/autoDraft";
import { teamOf } from "../api";
import { Avatar } from "./Avatar";
import { IMSessionActions, type IMRow } from "./AgentSessions";
import { confirmDialog } from "./Confirm";
import { Dialog } from "./Dialog";
import { menuArrowKey } from "./Popover";
import { errCode, errMsg } from "../lib/errors";

import { lazyRetry } from "../lib/chunks";

const PrimaryPanel = lazyRetry(() => import("./PrimaryPanel"));

type Target = { kind: "agent"; agent: AgentView } | { kind: "channel"; meta: SessionMeta } | { kind: "folder"; name: string };
type MenuTarget = Target | { kind: "im"; row: IMRow };

interface Open {
  x: number;
  y: number;
  target: MenuTarget;
}

let opener: ((o: Open) => void) | null = null;
let creator: (() => void) | null = null;

/** Opens the 新建文件夹 dialog (list ＋ menu). */
export function openNewFolder() {
  creator?.();
}

/** Opens the row menu for a target at the pointer (right click) or below an
 *  element (the ⋯ button, keyboard). */
export function openRowMenu(e: MouseEvent, target: MenuTarget) {
  e.preventDefault();
  e.stopPropagation();
  const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
  const fromButton = e.type === "click";
  opener?.({ x: fromButton ? r.right - 4 : e.clientX, y: fromButton ? r.bottom + 4 : e.clientY, target });
}

/** The ⋯ button shown on hover at the end of a list row. */
export function RowMenuButton({ target }: { target: MenuTarget }) {
  return (
    <button
      type="button"
      className="rowmore"
      aria-label={t("rm.more")}
      title={t("rm.more")}
      onClick={(e) => openRowMenu(e, target)}
    >
      <MoreHorizontal size={15} />
    </button>
  );
}

/** Mounted once (in the session list): the menu and its small dialogs. */
export function RowMenuHost() {
  const [panel, setPanel] = useState<"overview" | "settings" | null>(null);
  const primary = useStore((s) => panel ? Object.values(s.agents).find((a) => a.primary) : undefined);
  const desktopTier = useStore((s) => s.tier === "desktop");
  const [open, setOpen] = useState<Open | null>(null);
  const [dialog, setDialog] = useState<{ kind: DialogKind; target: Target } | null>(null);
  const ref = useRef<HTMLDivElement>(null);
  // what had focus when the menu opened (the ⋯ button, from the keyboard)
  const from = useRef<HTMLElement | null>(null);
  const folders = useFolders();
  // closes the menu; focus that was in it goes back to where it came from
  const shut = useCallback(() => {
    const had = !!ref.current?.contains(document.activeElement);
    setOpen(null);
    const el = from.current;
    if (!had || !el?.isConnected) return;
    el.focus();
    // the ⋯ button is hidden once focus has left its row: the row itself then
    if (document.activeElement !== el) el.parentElement?.querySelector<HTMLElement>("button")?.focus();
  }, []);

  useEffect(() => {
    opener = (o) => {
      from.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      setOpen(o);
    };
    creator = () => setDialog({ kind: "create", target: { kind: "folder", name: "" } });
    adder = (folder) => setDialog({ kind: "add", target: { kind: "folder", name: folder } });
    return () => {
      opener = null;
      creator = null;
      adder = null;
    };
  }, []);
  useEffect(() => {
    if (!open) return;
    // the menu takes the focus: ↑↓ walk it, and typing does not go to the
    // field that had it (the composer, on a right click)
    ref.current?.focus({ preventScroll: true });
    const close = (e: Event) => {
      if (ref.current && e.target instanceof Node && ref.current.contains(e.target)) return;
      setOpen(null);
    };
    const esc = (e: KeyboardEvent) => {
      if (isComposing(e)) return;
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        shut();
      } else if (e.key === "Tab") {
        // the menu is a portal: Tab goes on from the row, not out of the page
        shut();
      } else if (menuArrowKey(e, ref.current, from.current)) e.preventDefault();
    };
    window.addEventListener("mousedown", close);
    window.addEventListener("keydown", esc, true);
    window.addEventListener("blur", close);
    return () => {
      window.removeEventListener("mousedown", close);
      window.removeEventListener("keydown", esc, true);
      window.removeEventListener("blur", close);
    };
  }, [open, shut]);

  const item = (icon: ReactNode, label: string, run: () => void, danger = false) => (
    <button
      type="button"
      className={"mi" + (danger ? " dng" : "")}
      onClick={() => {
        shut();
        run();
      }}
    >
      {icon}
      <span className="g">{label}</span>
    </button>
  );

  const menu = () => {
    if (!open) return null;
    const tg = open.target;
    const left = Math.max(8, Math.min(open.x, window.innerWidth - 220));
    const top = Math.max(8, Math.min(open.y, window.innerHeight - (tg.kind === "im" ? 92 : 280)));
    return (
      <div ref={ref} className="pop menu rowmenu" style={{ left, top, width: 210 }} role="menu" tabIndex={-1}>
        {tg.kind === "im" ? (
          <IMSessionActions row={tg.row} close={shut} />
        ) : tg.kind === "folder" ? (
          <>
            {item(<MessageSquare size={15} />, t("rm.folderNewChat"), () => void newChat(tg.name))}
            {item(<Bot size={15} />, t("rm.folderNewAgent"), () => openNewAgent(tg.name))}
            {item(<Hash size={15} />, t("rm.folderNewChannel"), () => openNewChannel(tg.name))}
            {item(<FolderInput size={15} />, t("rm.folderAddExisting"), () => setDialog({ kind: "add", target: tg }))}
            <div className="msep" />
            {item(<Pencil size={15} />, t("rm.renameFolder"), () => setDialog({ kind: "rename", target: tg }))}
            {item(<FolderMinus size={15} />, t("rm.dissolve"), () => setDialog({ kind: "delete", target: tg }), true)}
          </>
        ) : (
          <>
            {tg.kind === "agent" && tg.agent.primary && <>
              {desktopTier && !tg.agent.introducing && item(<MessageSquare size={15} />, t("primary.meet"), () => {
                const session = tg.agent.session;
                openSession(session);
                void api("POST", "/api/primary", { action: "meet", session, language: getLang() })
                  .catch((e) => toast(t("rm.failed", { error: errMsg(e) }), "error"));
              })}
              {item(<ListChecks size={15} />, t("pilot.home"), () => setPanel("overview"))}
              {desktopTier && item(<Settings2 size={15} />, t("pilot.manage"), () => setPanel("settings"))}
              <div className="msep" />
            </>}
            {item(<Pencil size={15} />, t("rm.rename"), () => setDialog({ kind: "rename", target: tg }))}
            {!(tg.kind === "agent" && tg.agent.primary) && item(<FolderInput size={15} />, t("rm.move"), () => setDialog({ kind: "move", target: tg }))}
            {item(<Workflow size={15} />, t("c2r.menu"), () => {
              const sid = tg.kind === "agent" ? tg.agent.session : tg.meta.id;
              if (!sid) return;
              openSession(sid);
              requestAutoDraft(sid);
            })}
            {tg.kind === "channel" &&
              item(<Archive size={15} />, t("rm.archive"), () => {
                void confirmDialog({ text: t("ch.archiveConfirm", { name: tg.meta.title || tg.meta.id }), danger: false }).then((ok) => {
                  if (!ok) return;
                  void act(async () => {
                    await API.channelAction(tg.meta.id, "archive");
                    return t("rm.archived", { name: tg.meta.title || tg.meta.id });
                  });
                });
              })}
            {(desktopTier || tg.kind !== "agent" || !tg.agent.primary) && <div className="msep" />}
            {desktopTier && tg.kind === "agent" && item(<Eraser size={15} />, t("rm.clearSession"), () => void clearSession(tg.agent))}
            {!(tg.kind === "agent" && tg.agent.primary) && item(<Trash2 size={15} />, tg.kind === "agent" ? (isChat(tg.agent) ? t("rm.deleteChat") : t("rm.deleteAgent")) : t("rm.deleteChannel"), () => setDialog({ kind: "delete", target: tg }), true)}
          </>
        )}
      </div>
    );
  };

  if (panel && primary) return (
    <Suspense fallback={null}>
      <PrimaryPanel agent={primary} initial={panel} onClose={() => setPanel(null)} />
    </Suspense>
  );
  if (!open && !dialog) return null;
  return createPortal(
    <>
      {menu()}
      {dialog && dialog.kind === "add" && dialog.target.kind === "folder" && <AddToFolder folder={dialog.target.name} onClose={() => setDialog(null)} />}
      {dialog && dialog.kind !== "add" && <RowDialog d={dialog} folders={folders} onClose={() => setDialog(null)} />}
    </>,
    document.body,
  );
}

async function clearSession(a: AgentView) {
  const name = isChat(a) ? chatTitle(a, getState().summaries[a.session]?.topic) : a.name;
  if (!await confirmDialog({
    text: t("rm.clearSessionQ", { name }) + "\n" + t("rm.clearSessionNote"),
    ok: t("rm.clearSession"),
    danger: true,
  })) return;
  const wasCurrent = getState().current === a.session;
  try {
    const fresh = await API.clearSession(a.id, a.session);
    forgetSession(a.session, undefined, fresh.id);
    // A concurrent session list refresh can already have removed the old ID.
    if (wasCurrent && !getState().current) openSession(fresh.id);
    toast(t("rm.sessionCleared", { name }));
    await resync();
  } catch (e) {
    toast(errCode(e) === "conversation_busy" ? t("rm.clearSessionBusy") : t("rm.failed", { error: errMsg(e) }), "error");
  }
}

async function act(fn: () => Promise<string>): Promise<boolean> {
  try {
    toast(await fn());
    await resync();
    return true;
  } catch (e) {
    toast(t("rm.failed", { error: errMsg(e) }), "error");
    return false;
  }
}

function nameOf(tg: Target) {
  return tg.kind === "agent" ? tg.agent.name : tg.kind === "channel" ? tg.meta.title || tg.meta.id : tg.name;
}

type DialogKind = "rename" | "move" | "delete" | "create" | "add";

/** Opens a folder's 「添加已有…」 picker. */
export function openAddToFolder(folder: string) {
  adder?.(folder);
}
let adder: ((folder: string) => void) | null = null;

/** 把已有的 Agent / 频道 / 对话放进文件夹: tick several, move them at once. */
function AddToFolder({ folder, onClose }: { folder: string; onClose: () => void }) {
  const agents = useStore((s) => s.agents);
  const sessions = useStore((s) => s.sessions);
  const team = useStore((s) => s.team);
  const summaries = useStore((s) => s.summaries);
  const [pick, setPick] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const rows = [
    ...Object.values(agents)
      .filter((a) => !a.primary && teamOf(a) === team && (a.folder ?? "") !== folder)
      .map((a) => ({ id: "a:" + a.id, name: a.kind === "chat" ? chatTitle(a, summaries[a.session]?.topic) : a.name, sub: a.folder || t("rm.topLevel"), agent: a })),
    ...Object.values(sessions)
      .filter((m) => m.kind === "channel" && teamOf(m) === team && (m.folder ?? "") !== folder)
      .map((m) => ({ id: "c:" + m.id, name: "# " + (m.title || m.id), sub: m.folder || t("rm.topLevel"), agent: undefined })),
  ];
  const toggle = (id: string) =>
    setPick((p) => {
      const n = new Set(p);
      if (n.has(id)) n.delete(id);
      else n.add(id);
      return n;
    });
  const save = async () => {
    if (busy) return;
    setBusy(true);
    try {
      for (const id of pick) {
        if (id.startsWith("a:")) await API.patchAgent(id.slice(2), { folder });
        else await API.updateChannel(id.slice(2), { folder });
      }
      toast(t("rm.addedToFolder", { n: pick.size, folder }));
      await resync();
      onClose();
    } catch (e) {
      toast(t("rm.failed", { error: errMsg(e) }), "error");
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Dialog onClose={onClose} className="rmd" label={t("rm.addTitle", { folder })}>
        <div className="mhd">
          <b>{t("rm.addTitle", { folder })}</b>
        </div>
        <div className="mbd">
          {rows.length === 0 ? (
            <p className="small">{t("rm.addNone")}</p>
          ) : (
            <div className="mpick" role="listbox" aria-multiselectable="true">
              {rows.map((r) => (
                <button key={r.id} type="button" role="option" aria-selected={pick.has(r.id)} className="mopt" onClick={() => toggle(r.id)}>
                  {r.agent ? <Avatar agent={r.agent} size={22} /> : <Hash size={16} className="muted" />}
                  <span className="g">
                    <b>{r.name}</b>
                    <span className="small">{r.sub}</span>
                  </span>
                  <span className="ck">{pick.has(r.id) && <Check size={14} />}</span>
                </button>
              ))}
            </div>
          )}
        </div>
        <div className="mft">
          <button className="btn ghost" type="button" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button className="btn pri" type="button" disabled={busy || pick.size === 0} onClick={() => void save()}>
            {t("rm.addBtn", { n: pick.size })}
          </button>
        </div>
      </Dialog>
    </>
  );
}

function RowDialog({ d, folders, onClose }: { d: { kind: DialogKind; target: Target }; folders: string[]; onClose: () => void }) {
  const tg = d.target;
  const current = tg.kind === "agent" ? tg.agent.folder ?? "" : tg.kind === "channel" ? tg.meta.folder ?? "" : tg.name;
  const [val, setVal] = useState(d.kind === "move" ? current : d.kind === "create" ? "" : nameOf(tg));
  const [newFolder, setNewFolder] = useState("");
  const [busy, setBusy] = useState(false);
  // 移到: a folder from the list (or a new one), never typed blind
  const NEW = "\u0000new";
  const [dest, setDest] = useState<string>(current);
  const input = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (d.kind === "move") listRef.current?.querySelector<HTMLElement>('[aria-checked="true"]')?.focus();
    else input.current?.select();
  }, [d.kind]);
  useEffect(() => {
    if (dest === NEW) setTimeout(() => input.current?.focus(), 0);
  }, [dest]);

  const submit = async () => {
    if (busy) return;
    // an unchanged name is not a rename: nothing to save, and a default name
    // shown in the reader's language must not be written back as a real one
    if (d.kind === "rename" && val.trim() === nameOf(tg)) return onClose();
    setBusy(true);
    const ok = await act(async () => {
      const v = val.trim();
      if (d.kind === "create") {
        if (!v) throw new Error(t("rm.needName"));
        if (folders.includes(v)) throw new Error(t("rm.folderExists", { name: v }));
        await API.createFolder(v);
        return t("rm.folderCreated", { name: v });
      }
      if (d.kind === "rename") {
        if (!v) throw new Error(t("rm.needName"));
        if (tg.kind === "agent") await API.patchAgent(tg.agent.id, { name: v });
        else if (tg.kind === "channel") await API.updateChannel(tg.meta.id, { title: v });
        else await API.renameFolder(tg.name, v);
        return t("rm.renamed", { name: v });
      }
      if (d.kind === "move") {
        const v = dest === NEW ? newFolder.trim() : dest;
        if (dest === NEW && !v) throw new Error(t("rm.needName"));
        if (tg.kind === "agent") await API.patchAgent(tg.agent.id, { folder: v });
        else if (tg.kind === "channel") await API.updateChannel(tg.meta.id, { folder: v });
        return v ? t("rm.moved", { folder: v }) : t("rm.movedTop");
      }
      // delete
      if (tg.kind === "agent") {
        await API.deleteAgent(tg.agent.id);
        forgetAgent(tg.agent.id);
        return isChat(tg.agent) ? t("rm.deletedChat") : t("rm.deletedAgent", { name: tg.agent.name });
      }
      if (tg.kind === "channel") {
        await API.deleteChannel(tg.meta.id);
        forgetSession(tg.meta.id);
        return t("rm.deletedChannel", { name: nameOf(tg) });
      }
      await API.dissolveFolder(tg.name);
      return t("rm.dissolved", { name: tg.name });
    });
    setBusy(false);
    if (ok) onClose();
  };

  const title =
    d.kind === "create"
      ? t("list.newFolder")
      : d.kind === "rename"
      ? tg.kind === "folder"
        ? t("rm.renameFolder")
        : t("rm.rename")
      : d.kind === "move"
        ? t("rm.moveTitle", { name: nameOf(tg) })
        : tg.kind === "agent"
          ? isChat(tg.agent)
            ? t("rm.deleteChatQ")
            : t("rm.deleteAgentQ", { name: nameOf(tg) })
          : tg.kind === "channel"
            ? t("rm.deleteChannelQ", { name: nameOf(tg) })
            : t("rm.dissolveQ", { name: nameOf(tg) });

  const note =
    d.kind !== "delete"
      ? ""
      : tg.kind === "agent"
        ? isChat(tg.agent)
          ? t("rm.deleteChatNote")
          : t("rm.deleteAgentNote")
        : tg.kind === "channel"
          ? t("rm.deleteChannelNote")
          : t("rm.dissolveNote");

  return (
    <>
      <Dialog onClose={onClose} scrim="overlay" className="sm" label={title}>
        <div className="mhd">
          <h3>{title}</h3>
        </div>
        <div className="mbd">
        {note && <p className="small rmnote">{note}</p>}
        {d.kind === "move" && (
          <div
            className="fpick"
            role="radiogroup"
            aria-label={title}
            ref={listRef}
            onKeyDown={(e) => {
              if (isComposing(e) || e.target instanceof HTMLInputElement) return;
              const opts = ["", ...folders, NEW];
              const i = opts.indexOf(dest);
              if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                const n = opts[(i + (e.key === "ArrowDown" ? 1 : opts.length - 1)) % opts.length];
                setDest(n);
                setTimeout(() => listRef.current?.querySelector<HTMLElement>('[aria-checked="true"]')?.focus(), 0);
              } else if (e.key === "Enter" && dest !== NEW) {
                e.preventDefault();
                void submit();
              }
            }}
          >
            {["", ...folders].map((f) => (
              <button key={f || "_top"} type="button" role="radio" aria-checked={dest === f} tabIndex={dest === f ? 0 : -1} className="fpo" onClick={() => setDest(f)} onDoubleClick={() => void submit()}>
                {f ? <Folder size={14} /> : <ArrowUpToLine size={14} />}
                <span className="g">{f || t("rm.top")}</span>
                {f === current && <span className="small muted">{t("rm.here")}</span>}
                {dest === f && <Check size={14} className="ck" />}
              </button>
            ))}
            <button type="button" role="radio" aria-checked={dest === NEW} tabIndex={dest === NEW ? 0 : -1} className="fpo" onClick={() => setDest(NEW)}>
              <FolderPlus size={14} />
              <span className="g">{t("list.newFolder")}…</span>
              {dest === NEW && <Check size={14} className="ck" />}
            </button>
            {dest === NEW && (
              <input
                ref={input}
                className="fi"
                value={newFolder}
                placeholder={t("rm.newFolderPh")}
                onChange={(e) => setNewFolder(e.target.value)}
                onKeyDown={(e) => {
                  if (isComposing(e)) return;
                  if (e.key === "Enter") void submit();
                }}
              />
            )}
          </div>
        )}
        {d.kind !== "delete" && d.kind !== "move" && (
          <>
            <input
              ref={input}
              className="fi"
              value={val}
              placeholder={d.kind === "create" ? t("rm.newFolderPh") : ""}
              onChange={(e) => setVal(e.target.value)}
              onKeyDown={(e) => {
                if (isComposing(e)) return;
                if (e.key === "Enter") void submit();
                if (e.key === "Escape") {
                  e.preventDefault();
                  onClose();
                }
              }}
            />
          </>
        )}
        <div className="mft">
          <button className="btn" type="button" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button className={"btn " + (d.kind === "delete" ? "dngfill" : "pri")} type="button" disabled={busy} onClick={() => void submit()}>
            {d.kind === "delete" ? (tg.kind === "folder" ? t("rm.dissolveBtn") : t("rm.deleteBtn")) : d.kind === "create" ? t("rm.create") : t("common.save")}
          </button>
        </div>
        </div>
      </Dialog>
    </>
  );
}
