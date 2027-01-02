import { MoreHorizontal } from "lucide-react";
import { Suspense, useEffect, useState, type MouseEvent } from "react";
import type { AgentView, SessionMeta } from "../api";
import { t } from "../i18n";
import { lazyRetry } from "../lib/chunks";

export type RowMenuTarget =
  | { kind: "agent"; agent: AgentView }
  | { kind: "channel"; meta: SessionMeta }
  | { kind: "folder"; name: string };

export type RowMenuRequest =
  | { kind: "menu"; x: number; y: number; target: RowMenuTarget; from: HTMLElement | null }
  | { kind: "create" }
  | { kind: "add"; folder: string };

const LazyRowMenuHost = lazyRetry(() => import("./RowMenu").then((m) => ({ default: m.RowMenuHostImpl })));

let onMount: (() => void) | null = null;
let onDeliver: ((req: RowMenuRequest) => void) | null = null;
let queued: RowMenuRequest | null = null;

function dispatch(req: RowMenuRequest) {
  if (onDeliver) {
    onDeliver(req);
  } else {
    queued = req;
    onMount?.();
  }
}

export function attachRowMenuHost(deliver: (req: RowMenuRequest) => void): () => void {
  onDeliver = deliver;
  if (queued) {
    const req = queued;
    queued = null;
    deliver(req);
  }
  return () => {
    if (onDeliver === deliver) onDeliver = null;
  };
}

/** Opens the 新建文件夹 dialog (list ＋ menu). */
export function openNewFolder() {
  dispatch({ kind: "create" });
}

/** Opens the 添加到文件夹 dialog. */
export function openAddToFolder(folder: string) {
  dispatch({ kind: "add", folder });
}

/** Opens the row menu for a target at the pointer (right click) or below an
 *  element (the ⋯ button, keyboard). */
export function openRowMenu(e: MouseEvent, target: RowMenuTarget) {
  e.preventDefault();
  e.stopPropagation();
  const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
  const fromButton = e.type === "click";
  const from = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  dispatch({
    kind: "menu",
    x: fromButton ? r.right - 4 : e.clientX,
    y: fromButton ? r.bottom + 4 : e.clientY,
    target,
    from,
  });
}

/** The ⋯ button shown on hover at the end of a list row. */
export function RowMenuButton({ target }: { target: RowMenuTarget }) {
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

/** Lightweight shell mounted once in the session list; loads RowMenu on first interaction. */
export function RowMenuHost() {
  const [mounted, setMounted] = useState(false);
  useEffect(() => {
    onMount = () => setMounted(true);
    if (queued) setMounted(true);
    return () => {
      onMount = null;
      queued = null;
    };
  }, []);
  if (!mounted) return null;
  return (
    <Suspense fallback={null}>
      <LazyRowMenuHost />
    </Suspense>
  );
}
