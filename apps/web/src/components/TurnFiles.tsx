import { useEffect, useMemo, useState, type ReactNode } from "react";
import { BookUp, History, Undo2 } from "lucide-react";
import { API, type TurnChanges } from "../api";
import { dayLabel } from "../format";
import { t } from "../i18n";
import { turnOrigins } from "../lib/turnFiles";
import { useAsync } from "../lib/useAsync";
import { project } from "../projection";
import { toast, toastError, useStore } from "../store";
import { confirmDialog } from "./Confirm";
import { publishFile, usePublished } from "./Publish";
import { Skeleton } from "./Skeleton";

type Source = { session: string; seq?: number };
type RenderChanges = (snapshot?: TurnChanges, seq?: number) => ReactNode;
type Props = { agent: string; session: string; tick: number; onRestore: () => void; children: RenderChanges };

/** Only mounted in the desktop Files > Changes panel. The workspace is
 *  always available, even if history is empty or a snapshot expired. */
export function TurnFiles({ agent, session, tick, onRestore, children }: Props) {
  const events = useStore((s) => s.events[session]);
  const origins = useMemo(() => turnOrigins(project(events ?? []).items, agent), [events, agent]);
  const [turn, select] = useState("");
  const { data, error, reload } = useAsync(() => API.turnSummaries(agent, session), [agent, session, tick]);
  const latest = Array.from(origins.values()).at(-1)?.ended;
  useEffect(() => {
    // The daemon finishes writing the snapshot just after the end event.
    if (!latest || Date.now() - Date.parse(latest) > 3000) return;
    const id = setTimeout(reload, 1200);
    return () => clearTimeout(id);
  }, [latest, reload]);

  const turns = (data ?? []).filter((s) => s.files && origins.has(s.turn));
  const selected = turns.find((s) => s.turn === turn);
  return (
    <>
      {turns.length > 0 && (
        <label className="fx-history">
          <History size={15} aria-hidden />
          {t("tf.range")}
          <select value={selected?.turn ?? ""} onChange={(e) => select(e.target.value)}>
            <option value="">{t("tf.workspace")}</option>
            <optgroup label={t("tf.history")}>
              {turns.map((s) => (
                <option key={s.turn} value={s.turn}>
                  {dayLabel(origins.get(s.turn)!.ended)} · {t("fx.nFiles", { n: s.files })} {s.undone ? t("tf.undoneTag") : `+${s.added} −${s.removed}`}
                </option>
              ))}
            </optgroup>
          </select>
        </label>
      )}
      {error && <HistoryError error={error} retry={reload} />}
      {selected ? (
        <Snapshot key={turn} agent={agent} turn={turn} tick={tick} from={{ session, seq: origins.get(turn)?.seq }}
          onRestore={() => { select(""); onRestore(); }}>
          {children}
        </Snapshot>
      ) : children()}
    </>
  );
}

function HistoryError({ error, retry }: { error: string; retry: () => void }) {
  return <div className="fxmsg small errt" role="status">{error} <button type="button" className="linkbtn" onClick={retry}>{t("common.retry")}</button></div>;
}

function Snapshot({ agent, turn, tick, from, onRestore, children }: Omit<Props, "session"> & { turn: string; from: Source }) {
  const { data, error, loading, reload } = useAsync(() => API.turnChanges(agent, turn), [agent, turn, tick]);
  if (loading) return <div className="fxmsg"><Skeleton kind="code" /></div>;
  if (!data || error) return <HistoryError error={error} retry={reload} />;
  if (!data.files.length) return <div className="fxmsg small muted">{t("tf.none")}</div>;
  return (
    <>
      {data.partial && <div className="fxmsg small amber-t">{t("tf.partial")}</div>}
      {children(data, from.seq)}
      {!data.undone && <TurnActions agent={agent} changes={data} from={from} onRestore={onRestore} />}
    </>
  );
}

function TurnActions({ agent, changes, from, onRestore }: { agent: string; changes: TurnChanges; from: Source; onRestore: () => void }) {
  const published = usePublished(agent);
  const [busy, setBusy] = useState(false);
  const unpublished = changes.files.filter((f) => f.status !== "deleted" && !published.has(f.path));
  const publishAll = async () => {
    setBusy(true);
    let n = 0;
    try {
      for (const f of unpublished) if (await publishFile(agent, f.path, from)) n++;
      if (n) toast(t("pub.publishedN", { n }));
    } finally {
      setBusy(false);
    }
  };
  const undo = async () => {
    setBusy(true);
    try {
      const n = changes.files.length;
      const later = changes.later?.length;
      const text = later ? t("tf.undoLater", { n, later }) : t("tf.undoQ", { n });
      if (!(await confirmDialog({ text, ok: t("tf.undo"), danger: true }))) return;
      const r = await API.restoreTurn(agent, changes.turn);
      toast(t("tf.undone", { n: r.restored }));
      onRestore();
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <footer className="fx-turn-actions">
      <button type="button" className="btn sm ghost fx-undo" disabled={busy || !changes.restorable} onClick={undo} title={t(changes.restorable ? "tf.undoTitle" : "tf.cannot")}>
        <Undo2 size={14} />{t("tf.undo")}
      </button>
      {!changes.restorable ? <span className="small muted">{t("tf.cannot")}</span> :
        !!changes.later?.length && <span className="small amber-t">{t("tf.later", { n: changes.later.length })}</span>}
      {unpublished.length > 1 && (
        <button type="button" className="btn sm" disabled={busy} onClick={publishAll} title={t("pub.publishTitle")}>
          <BookUp size={14} />{t("pub.publishAll")}
        </button>
      )}
    </footer>
  );
}
