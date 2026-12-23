import "../styles/08d-hosts-members-board.css";
import { Check, CheckCircle2, ChevronDown, ChevronRight, CircleDashed, ListChecks, Loader2, OctagonAlert, X } from "lucide-react";
import { SidebarIcon } from "./SidebarIcon";
import { useEffect, useMemo, useRef, useState } from "react";
import { API, type BoardView, type TaskView } from "../api";
import { t, type Key } from "../i18n";
import { setState, toastError, useStore } from "../store";

/* Live collapsible task checklist anchored directly above the composer.
 * Backed by the session's shared taskboard (SSE "board.changed") so agent
 * updates via task_plan / task_add / task_update and manual edits stay in
 * complete sync with the right panel's TaskBoard. */

export function TodoBar({ sessionId }: { sessionId: string }) {
  const [board, setBoard] = useState<BoardView | null>(null);
  const [open, setOpen] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [dismissedSig, setDismissedSig] = useState<string | null>(null);
  const agents = useStore((s) => s.agents);
  const tier = useStore((s) => s.tier);
  const tick = useStore((s) => s.boardTick[board?.root ?? sessionId] ?? 0);
  const canEdit = tier !== "viewer";
  const prevLenRef = useRef(0);

  useEffect(() => {
    let live = true;
    API.board(sessionId).then(
      (b) => live && setBoard(b),
      () => live && setBoard(null),
    );
    return () => {
      live = false;
    };
  }, [sessionId, tick]);

  const boardTasks = board?.tasks;
  const tasks = useMemo(() => boardTasks ?? [], [boardTasks]);
  const sig = useMemo(() => tasks.map((x) => `${x.id}:${x.status}:${x.title}`).join("|"), [tasks]);

  // Auto-reopen when tasks transition from empty -> active? Stay compact collapsed by default,
  // and always clear a prior "all done" dismissal whenever new/open work appears.
  useEffect(() => {
    const hasOpen = tasks.some((x) => x.status !== "done");
    if (hasOpen && dismissedSig !== null) setDismissedSig(null);
    prevLenRef.current = tasks.length;
  }, [tasks, dismissedSig]);

  const ownersCount = useMemo(() => {
    const set = new Set<string>();
    for (const x of tasks) if (x.owner) set.add(x.owner);
    return set.size;
  }, [tasks]);

  if (!tasks.length) return null;

  const done = tasks.filter((x) => x.status === "done").length;
  const doing = tasks.find((x) => x.status === "doing");
  const blocked = tasks.find((x) => x.status === "blocked");
  const nextTodo = tasks.find((x) => x.status === "todo");
  const allDone = done === tasks.length;

  if (allDone && dismissedSig === sig) return null;

  const pct = Math.round((done / tasks.length) * 100);
  const stateCls = doing ? "doing" : blocked ? "blocked" : allDone ? "done" : "todo";
  const headline = open
    ? t("todo.title")
    : doing
      ? doing.title
      : blocked
        ? blocked.title
        : allDone
          ? t("todo.allDone")
          : (nextTodo?.title ?? t("todo.title"));

  const toggleTask = async (task: TaskView) => {
    if (!canEdit || busyId) return;
    const next = task.status === "done" ? "todo" : "done";
    setBusyId(task.id);
    try {
      await API.updateTask(sessionId, task.id, { status: next });
      setBoard(await API.board(sessionId));
    } catch (e) {
      toastError(e);
    } finally {
      setBusyId(null);
    }
  };

  const ownerLabel = (o?: string) => {
    if (!o) return "";
    if (o.startsWith("member:")) return o.slice(7) === "owner" ? t("board.you") : o.slice(7);
    return agents[o]?.name ?? o;
  };

  return (
    <div className={`todobar s-${stateCls}`} role="region" aria-label={t("todo.title")}>
      <div className="todobar-head">
        <button type="button" className="todobar-toggle" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          <span className={`todobar-ic ${stateCls}`} aria-hidden>
            {doing ? (
              <Loader2 size={14} className="spin" />
            ) : blocked ? (
              <OctagonAlert size={14} />
            ) : allDone ? (
              <CheckCircle2 size={14} />
            ) : (
              <ListChecks size={14} />
            )}
          </span>
          <span className="todobar-lbl">{headline}</span>
          <span className={`todobar-cnt ${allDone ? "ok" : ""}`}>
            {done}/{tasks.length}
          </span>
          <span className="todobar-chev" aria-hidden>
            {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
          </span>
        </button>
        <div className="todobar-acts">
          <button
            type="button"
            className="todobar-btn"
            title={t("todo.openBoard")}
            aria-label={t("todo.openBoard")}
            onClick={() => setState({ panelOpen: true, panelTab: "task" })}
          >
            <SidebarIcon side="right" size={14} />
          </button>
          {allDone && (
            <button
              type="button"
              className="todobar-btn"
              title={t("todo.dismiss")}
              aria-label={t("todo.dismiss")}
              onClick={() => setDismissedSig(sig)}
            >
              <X size={13} />
            </button>
          )}
        </div>
      </div>

      {open && (
        <ul className="todobar-list">
          {tasks.map((task) => {
            const isBusy = busyId === task.id;
            const isDone = task.status === "done";
            const owner = ownersCount > 1 ? ownerLabel(task.owner) : "";
            return (
              <li key={task.id} className={`todobar-row s-${task.status}`}>
                <button
                  type="button"
                  className="todobar-chk"
                  disabled={!canEdit || !!busyId}
                  title={t(isDone ? "todo.markTodo" : "todo.markDone")}
                  aria-label={`${task.title} — ${t(isDone ? "todo.markTodo" : "todo.markDone")}`}
                  onClick={() => void toggleTask(task)}
                >
                  {isBusy ? (
                    <Loader2 size={13} className="spin" />
                  ) : isDone ? (
                    <Check size={13} />
                  ) : task.status === "doing" ? (
                    <Loader2 size={13} className="spin" />
                  ) : task.status === "blocked" ? (
                    <OctagonAlert size={13} />
                  ) : (
                    <CircleDashed size={13} />
                  )}
                </button>
                <div className="todobar-body">
                  <div className="todobar-line">
                    <span className="todobar-t">{task.title}</span>
                    {(task.status === "doing" || task.status === "blocked") && (
                      <span className={`todobar-tag ${task.status}`}>{t(`board.st.${task.status}` as Key)}</span>
                    )}
                    {owner && <span className="todobar-owner">{owner}</span>}
                  </div>
                  {task.note && <div className={`todobar-note${task.status === "blocked" ? " blk" : ""}`}>{task.note}</div>}
                </div>
              </li>
            );
          })}
        </ul>
      )}

      <div className="todobar-prog" aria-hidden>
        <i style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}
