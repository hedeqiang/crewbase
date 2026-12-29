import { useEffect, useState } from "react";
import { ArrowUpRight, ChevronRight, Clock3, FileText, GitPullRequest, MessageSquare } from "lucide-react";
import { openExternal } from "../api";
import { api } from "../api/client";
import { hhmm, plainPreview } from "../format";
import { t, type Key } from "../i18n";
import { dayGroups, localDay, type DayEntry } from "../lib/day";
import { openLibrary, openSession, setState, useStore } from "../store";

type Day = { entries: DayEntry[]; partial?: boolean };

export function TodayWork({ team, tick, onClose }: { team: string; tick: number; onClose: () => void }) {
  const [day, setDay] = useState<Day>();
  const [error, setError] = useState(false);
  const [reload, refresh] = useState(0);
  useEffect(() => {
    let cancel: AbortController | undefined;
    const load = () => {
      if (document.hidden) return;
      cancel?.abort();
      cancel = new AbortController();
      const { signal } = cancel;
      const params = new URLSearchParams({ team, ...localDay(new Date()) });
      api<Day>("GET", "/api/primary?" + params, undefined, signal).then(
        (data) => {
          if (signal.aborted) return;
          setError(false);
          setDay(data);
        },
        () => {
          if (!signal.aborted) setError(true);
        },
      );
    };
    load();
    const timer = window.setInterval(load, 60000);
    document.addEventListener("visibilitychange", load);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", load);
      cancel?.abort();
    };
  }, [team, tick, reload]);
  if (error) return <button className="linkbtn" type="button" onClick={() => refresh((n) => n + 1)}>{t("pilot.dayError")} · {t("common.retry")}</button>;
  if (!day) return <div className="pilot-empty">{t("common.loading")}</div>;
  const { visible, quiet } = dayGroups(day.entries);
  const rows = (items: DayEntry[]) => items.map((row) => (
    <DayRow key={JSON.stringify([row.kind, row.session, row.seq, row.review, row.file, row.at])} row={row} close={onClose} />
  ));
  return (
    <div className="pilot-today">
      {day.partial && <div className="pilot-warning">{t("pilot.partialDay")}</div>}
      {!visible.length && !day.partial && <div className="pilot-empty">{t(quiet.length ? "pilot.onlyQuiet" : "pilot.emptyDay")}</div>}
      {rows(visible)}
      {quiet.length > 0 && (
        <details>
          <summary>{t("pilot.quiet", { n: quiet.length })}</summary>
          {rows(quiet)}
        </details>
      )}
    </div>
  );
}

const icons = { file: FileText, review: GitPullRequest, reply: MessageSquare, routine: Clock3 };

function DayRow({ row, close }: { row: DayEntry; close: () => void }) {
  const agent = useStore((s) => s.agents[row.agent]);
  const Icon = icons[row.kind];
  const summary = row.summary && (plainPreview(row.summary) || row.summary);
  const chat = () => {
    if (!row.session) return;
    close();
    openSession(row.session);
    if (row.seq) setState({ jump: { session: row.session, seq: row.seq } });
  };
  const open = () => {
    if (row.file) {
      close();
      openLibrary(row.file);
    } else if (row.review && row.session) {
      close();
      openSession(row.session);
      setState({ panelOpen: true, panelTab: "code", reviewTarget: { agent: row.agent, id: row.review } });
    } else chat();
  };
  const status = row.kind === "review" ? t(("git.rv." + row.status) as Key)
    : row.kind === "file" ? t("pilot.dayFile")
    : row.kind === "routine" ? t(row.status === "failed" ? "pilot.failed" : row.status === "incomplete" ? "auto.st.incomplete" : row.status === "quiet" ? "pilot.dayQuiet" : "pilot.dayWatch")
    : "";
  return (
    <article>
      <button type="button" className="pilot-trigger" onClick={open}>
        <Icon size={16} />
        <span>
          <span className="pilot-conclusion">{summary || row.title}</span>
          <small>{[agent?.name, row.summary && row.title, status].filter(Boolean).join(" · ")}</small>
        </span>
        <small>{hhmm(row.at)}</small>
        <ChevronRight size={15} />
      </button>
      {row.file && row.session && <button type="button" className="linkbtn" onClick={chat}>{t("pilot.daySource")}</button>}
      {row.release && <button type="button" className="linkbtn" onClick={() => openExternal(row.release!)}>{t("pilot.releasePage")} <ArrowUpRight size={14} /></button>}
    </article>
  );
}
