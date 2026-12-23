import "../styles/08d-hosts-members-board.css";
// 任务板 (A-7): the task DAG shared by a conversation and its sub-agents.
// Shown in the right panel's 任务 tab; agents edit it with task_* tools,
// people here. Live via SSE "board.changed".

import { CircleCheck, CircleDashed, CircleDot, ListChecks, Loader2, OctagonAlert, Plus, Trash2, X } from "lucide-react";
import { PanelLabel } from "./PanelLabel";
import { useEffect, useMemo, useState } from "react";
import { API, type BoardView, type TaskView } from "../api";
import { t, type Key } from "../i18n";
import { isComposing } from "../ime";
import { project } from "../projection";
import { deliveryChains, reviewState } from "../lib/delivery";
import { openSubRun, toastError, useStore } from "../store";
import { Avatar } from "./Avatar";
import { confirmDialog } from "./Confirm";

const ICON: Record<string, React.ReactNode> = {
  todo: <CircleDashed size={16} />,
  doing: <CircleDot size={16} />,
  blocked: <OctagonAlert size={16} />,
  done: <CircleCheck size={16} />,
};

export function TaskBoard({ session, children }: { session: string; children?: (board: BoardView | null) => React.ReactNode }) {
  const [board, setBoard] = useState<BoardView | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [title, setTitle] = useState("");
  const [busy, setBusy] = useState(false);
  const [blocking, setBlocking] = useState<{ id: string; note: string } | null>(null);
  const agents = useStore((s) => s.agents);
  const events = useStore((s) => s.events[session]);
  const deliveries = useMemo(() => deliveryChains(project(events ?? []).subruns)
    .map((chain) => chain[chain.length - 1])
    .filter((run) => run.taskId && run.parentSession === session && run.boardRoot === board?.root), [events, session, board?.root]);
  const tier = useStore((s) => s.tier);
  const tick = useStore((s) => (board ? s.boardTick[board.root] ?? 0 : 0));
  const edit = tier !== "viewer";

  useEffect(() => {
    let live = true;
    API.board(session).then(
      (b) => live && setBoard(b),
      () => live && setBoard(null),
    );
    return () => {
      live = false;
    };
  }, [session, tick]);

  const owners = useMemo(() => Object.values(agents).filter((a) => a.kind !== "chat"), [agents]);
  const byId = useMemo(() => Object.fromEntries((board?.tasks ?? []).map((x) => [x.id, x])), [board]);

  if (!board) return children?.(null) ?? null;
  const done = board.tasks.filter((x) => x.status === "done").length;

  const change = async (task: TaskView, b: Record<string, unknown>) => {
    if (busy) return;
    setBusy(true);
    try {
      const v = await API.updateTask(session, task.id, b);
      setBoard((bd) => (bd ? { ...bd, tasks: bd.tasks.map((x) => (x.id === v.id ? v : x)) } : bd));
      // readiness of others may change
      setBoard(await API.board(session));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  const add = async () => {
    if (busy || !title.trim()) return;
    setBusy(true);
    try {
      await API.addTask(session, { title: title.trim() });
      setTitle("");
      setAdding(false);
      setBoard(await API.board(session));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  const remove = async (task: TaskView) => {
    if (busy) return;
    if (!(await confirmDialog({ text: t("board.removeConfirm", { title: task.title }), danger: true }))) return;
    setBusy(true);
    try {
      await API.removeTask(session, task.id);
      setOpen(null);
      setBlocking(null);
      setBoard(await API.board(session));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  const ownerLabel = (o?: string) => {
    if (!o) return t("board.unassigned");
    if (o.startsWith("member:")) return o.slice(7) === "owner" ? t("board.you") : o.slice(7);
    return agents[o]?.name ?? o;
  };

  return (
    <>
      {children?.(board)}
      <div className="psec boardhead">
        <PanelLabel icon={ListChecks}>{board.tasks.length ? t("board.title", { done, n: board.tasks.length }) : t("board.titleEmpty")}</PanelLabel>
        {edit && (
          <button className="ix" type="button" aria-expanded={adding} aria-label={t(adding ? "common.cancel" : "board.add")} title={t(adding ? "common.cancel" : "board.add")} onClick={() => setAdding((v) => !v)}>
            {adding ? <X size={17} /> : <Plus size={18} />}
          </button>
        )}
      </div>
      {board.tasks.length > 0 && (
        <div className="bprog" aria-hidden>
          <i style={{ width: `${(done / board.tasks.length) * 100}%` }} />
        </div>
      )}
      {adding && (
        <form
          className="badd"
          onKeyDown={(e) => {
            if (isComposing(e) && e.key === "Enter") e.preventDefault();
          }}
          onSubmit={(e) => {
            e.preventDefault();
            void add();
          }}
        >
          <input
            className="fi sm"
            autoFocus
            value={title}
            maxLength={120}
            placeholder={t("board.addPh")}
            onChange={(e) => setTitle(e.target.value)}
            onKeyDown={(e) => {
              if (isComposing(e)) {
                if (e.key === "Enter") e.preventDefault();
                return;
              }
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                setTitle("");
                setAdding(false);
              }
            }}
          />
          <button className="btn pri sm" type="submit" aria-label={t("common.add")} disabled={busy || !title.trim()}>
            {busy ? <Loader2 size={12} className="spin" /> : t("common.add")}
          </button>
        </form>
      )}
      {board.tasks.length === 0 && !adding && <p className="small boardempty">{t("board.empty")}</p>}
      <ul className="board">
        {board.tasks.map((x) => {
          const ag = x.owner ? agents[x.owner] : undefined;
          return (
            <li key={x.id} className={"btask s-" + x.status + (x.ready ? " ready" : "")}>
              <button type="button" className="bt" aria-expanded={open === x.id} onClick={() => setOpen(open === x.id ? null : x.id)}>
                <span className="bi" title={t(`board.st.${x.ready ? "ready" : x.status}` as Key)}>
                  {ICON[x.status]}
                </span>
                <span className="bg">
                  <b>
                    <span className="bid">#{x.id}</span> {x.title}
                  </b>
                  <span>
                    {ag ? <Avatar agent={ag} size={14} /> : null} {ownerLabel(x.owner)}
                    {x.waiting?.length ? ` · ${t("board.waits", { ids: x.waiting.map((d) => "#" + d).join(" ") })}` : ""}
                    {x.ready ? ` · ${t("board.st.ready")}` : ""}
                  </span>
                </span>
              </button>
              {open === x.id && (
                <div className="bdet">
                  {deliveries.filter((run) => run.taskId === x.id).map((run) => (
                    <button className="linkbtn small board-delivery" key={run.session} type="button" onClick={() => openSubRun(run.session)}>
                      {t("sub.viewDelivery")} · {agents[run.child]?.name ?? run.child} · {run.stop === "completed" ? t(`sub.review.${reviewState(run)}`) : t(run.finished ? "sub.failed" : "sub.running")}
                    </button>
                  ))}
                  {x.detail && <p className="small">{x.detail}</p>}
                  {x.note && <p className={"small bnote" + (x.status === "blocked" ? " blk" : "")}>{x.note}</p>}
                  {!!x.affected?.length && <p className="small errt">{t("sub.affected", { tasks: x.affected.map((id) => "#" + id + " " + (byId[id]?.title ?? "")).join(", ") })}</p>}
                  {x.deps?.length ? (
                    <p className="small">
                      {t("board.after")}{" "}
                      {x.deps.map((d) => (
                        <span key={d} className={"bdep" + (byId[d]?.status === "done" ? " ok" : "")}>
                          #{d} {byId[d]?.title ?? ""}
                        </span>
                      ))}
                    </p>
                  ) : null}
                  {x.scope?.length ? (
                    <p className="small" title={t("board.scopeHint")}>
                      {t("board.scope")} <span className="mono">{x.scope.join(", ")}</span>
                    </p>
                  ) : null}
                  <p className="small bmeta">{t("board.by", { by: x.by.replace(/^person:/, "") })}</p>
                  {edit && (
                    <>
                      <div className="bacts">
                        <span className="ssel sm">
                          <select
                            value={blocking?.id === x.id ? "blocked" : x.status}
                            disabled={busy}
                            aria-label={t("board.status")}
                            onChange={(e) => {
                              const next = e.target.value;
                              if (next === "blocked" && !x.note) {
                                setBlocking({ id: x.id, note: "" });
                                return;
                              }
                              setBlocking(null);
                              void change(x, { status: next });
                            }}
                          >
                            {["todo", "doing", "blocked", "done"].map((s) => (
                              <option key={s} value={s}>
                                {t(`board.st.${s}` as Key)}
                              </option>
                            ))}
                          </select>
                        </span>
                        <span className="ssel sm">
                          <select value={x.owner ?? ""} disabled={busy} aria-label={t("board.owner")} onChange={(e) => void change(x, { owner: e.target.value })}>
                            <option value="">{t("board.unassigned")}</option>
                            <option value="member:owner">{t("board.you")}</option>
                            {owners.map((a) => (
                              <option key={a.id} value={a.id}>
                                {a.name}
                              </option>
                            ))}
                          </select>
                        </span>
                        <button className="ix dng" type="button" disabled={busy} title={t("board.remove")} aria-label={t("board.remove")} onClick={() => void remove(x)}>
                          <Trash2 size={16} />
                        </button>
                        <button className="ix" type="button" aria-label={t("common.close")} onClick={() => (setBlocking(null), setOpen(null))}>
                          <X size={16} />
                        </button>
                      </div>
                      {blocking?.id === x.id && (
                        <div className="badd bblock">
                          <input
                            className="fi sm"
                            autoFocus
                            value={blocking.note}
                            maxLength={200}
                            placeholder={t("board.blockedWhy")}
                            aria-label={t("board.blockedWhy")}
                            onChange={(e) => setBlocking({ id: x.id, note: e.target.value })}
                            onKeyDown={(e) => {
                              if (isComposing(e)) return;
                              if (e.key === "Enter") {
                                e.preventDefault();
                                const note = blocking.note.trim();
                                setBlocking(null);
                                void change(x, { status: "blocked", note });
                              } else if (e.key === "Escape") {
                                e.preventDefault();
                                setBlocking(null);
                              }
                            }}
                          />
                          <button
                            className="btn pri sm"
                            type="button"
                            disabled={busy}
                            onClick={() => {
                              const note = blocking.note.trim();
                              setBlocking(null);
                              void change(x, { status: "blocked", note });
                            }}
                          >
                            {t("common.ok")}
                          </button>
                          <button className="btn ghost sm" type="button" onClick={() => setBlocking(null)}>
                            {t("common.cancel")}
                          </button>
                        </div>
                      )}
                    </>
                  )}
                </div>
              )}
            </li>
          );
        })}
      </ul>
    </>
  );
}
