import { useLayoutEffect, useRef, useState } from "react";
import { ChevronDown, ChevronLeft, ChevronRight, Maximize2, Search, X } from "lucide-react";
import { t } from "../../i18n";
import { queryTitle, resultRowsLabel, type querySelection } from "../../lib/dataResults";
import { Dialog, DialogTitle } from "../Dialog";
import { ResultPanel } from "../DataResultView";
import type { ResultState } from "./useResultState";

interface Selection {
  selection: ReturnType<typeof querySelection>;
  term: string;
  search: (term: string) => void;
  select: (id: string) => void;
}

function QueryList({ selection, term, search, select }: Selection) {
  const { matches, current } = selection;
  const pos = current?.index;
  const active = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    active.current?.scrollIntoView({ block: "nearest" });
  }, [pos, term]);

  return (
    <div className="ds-query-list">
      <label className="ds-find">
        <Search size={15} />
        <input type="search" value={term} onChange={(e) => search(e.target.value)}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return;
            if (e.key === "Enter" && current) { e.preventDefault(); select(current.card.id); }
            if (e.key === "ArrowDown") { e.preventDefault(); active.current?.focus(); }
            if (e.key === "Escape" && term) { e.preventDefault(); e.stopPropagation(); search(""); }
          }}
          placeholder={t("ds.res.find")} aria-label={t("ds.res.find")} />
      </label>
      <div className="ds-choices" ref={list} onKeyDown={(e) => {
        if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
        const buttons = Array.from(list.current?.querySelectorAll("button") ?? []);
        const i = buttons.findIndex((el) => el === e.target);
        if (i < 0) return;
        e.preventDefault();
        buttons[i + (e.key === "ArrowDown" ? 1 : -1)]?.focus();
      }}>
        {!matches.length && <div className="ds-empty">{t("ds.res.noQuery")}</div>}
        {matches.map(({ card, index }) => {
          const { id, res } = card;
          return (
            <button type="button" key={id} ref={index === pos ? active : undefined} aria-current={index === pos || undefined}
              className="ds-choice" onClick={() => select(id)}>
              <span className="ds-order">{index + 1}</span>
              <span>
                <b>{queryTitle(card)}</b>
                <small>{[res.datasourceName, res.database, res.project, res.index, resultRowsLabel(res), res.truncated && t("ds.res.truncated")].filter(Boolean).join(" · ")}</small>
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

interface BrowserProps extends Selection {
  count: number;
  large: boolean;
  setLarge: (show: boolean) => void;
  state: ResultState;
  defaultQuestion?: string;
}

export default function QueryBrowser({ count, large, setLarge, state, defaultQuestion, ...list }: BrowserProps) {
  const { selection, select, search, term } = list;
  const { position, matches } = selection;
  const current = selection.current?.card;
  const filtered = !!term.trim();
  const [choosing, setChoosing] = useState(false);
  const many = count > 1;
  const title = current ? (filtered ? "#" + (selection.current.index + 1) + " · " : "") + queryTitle(current) : t("ds.res.noQuery");
  const nav = (full: boolean) => (
    <div className="ds-turn-nav">
      {many ? (
        <>
          {full && <b className="ds-current-title" title={title}>{title}</b>}
          <button type="button" className="ds-choose" aria-label={t("ds.res.choose")} aria-haspopup="dialog"
            title={title} onClick={() => setChoosing(true)}>
            <span>{title}</span><ChevronDown size={14} />
          </button>
          {filtered && (
            <button type="button" className="ds-clear-query" aria-label={t("ds.res.clearQuery")} title={term} onClick={() => search("")}>
              <Search size={12} />{position + 1}/{matches.length}<X size={12} />
            </button>
          )}
          {!filtered && <span className="ds-counter" aria-live="polite">{position + 1} / {count}</span>}
          <button type="button" className="ib" aria-label={t("ds.res.prev")} title={t("ds.res.prev")} disabled={position <= 0} onClick={() => select(matches[position - 1].card.id)}>
            <ChevronLeft size={16} />
          </button>
          <button type="button" className="ib" aria-label={t("ds.res.next")} title={t("ds.res.next")} disabled={position >= matches.length - 1} onClick={() => select(matches[position + 1].card.id)}>
            <ChevronRight size={16} />
          </button>
        </>
      ) : <b className="ds-only-title">{title}</b>}
      {!full && (
        <button type="button" className="ib ds-enlarge" aria-label={t("ds.res.enlarge")} title={t("ds.res.enlarge")} onClick={() => setLarge(true)}>
          <Maximize2 size={15} />
        </button>
      )}
    </div>
  );
  const panel = current
    ? <ResultPanel key={current.id} res={current.res} preview={!large} state={state} defaultQuestion={defaultQuestion} />
    : <div className="ds-res"><div className="ds-empty">{t("ds.res.noQuery")}<button type="button" className="btn sm" onClick={() => search("")}>{t("ds.res.clearQuery")}</button></div></div>;

  return (
    <>
      {nav(false)}
      {large ? <div className="ds-loading" aria-hidden="true" /> : panel}
      {large && (
        <Dialog className="ds-viewer" portal onClose={() => setLarge(false)}>
          <div className="ds-viewer-head">
            <DialogTitle as="b">{many ? t("ds.res.group", { n: count }) : t("ds.res.single")}</DialogTitle>
            {nav(true)}
            <button type="button" data-autofocus className="ib" aria-label={t("common.close")} onClick={() => setLarge(false)}><X size={18} /></button>
          </div>
          <div className="ds-viewer-main">
            {many && <QueryList {...list} />}
            {panel}
          </div>
        </Dialog>
      )}
      {choosing && (
        <Dialog portal scrimClassName="ds-dialog-scrim" className="ds-modal ds-picker" onClose={() => setChoosing(false)}>
          <div className="ds-mhead">
            <DialogTitle as="b">{t("ds.res.choose")}</DialogTitle>
            <button type="button" className="ib" aria-label={t("common.close")} onClick={() => setChoosing(false)}><X size={16} /></button>
          </div>
          <QueryList {...list} select={(id) => { select(id); setChoosing(false); }} />
        </Dialog>
      )}
    </>
  );
}
