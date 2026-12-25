import { Suspense, useId, useLayoutEffect, useRef, useState } from "react";
import { ChevronDown, Database, Maximize2 } from "lucide-react";
import { t } from "../../i18n";
import { lazyRetry } from "../../lib/chunks";
import { querySelection, resultRowsLabel, type QueryCard } from "../../lib/dataResults";
import { DriverBadge } from "../DriverBadge";
import { useResultState } from "../results/useResultState";

const QueryBrowser = lazyRetry(() => import("../results/QueryBrowser"));

/** One summary per turn. Loading the viewer, projecting the rows and rendering
 *  cells are deferred until the first time someone asks to see the result. */
export function ChatQueryResults({ cards, defaultQuestion }: {
  cards: QueryCard[];
  defaultQuestion?: string;
}) {
  const [open, setOpen] = useState(false);
  const [large, setLarge] = useState(false);
  const [selected, setSelected] = useState("");
  const [term, setTerm] = useState("");
  const group = useRef<HTMLDivElement>(null);
  const bodyId = useId();
  const selection = querySelection(cards, selected, term);
  const current = selection.current?.card;
  function search(value: string) {
    setTerm(value);
    const next = querySelection(cards, selected, value).current;
    if (next) setSelected(next.card.id);
  }
  const state = useResultState(current?.id ?? "", current?.res);

  // Scroll on explicit expansion only. Switching results must not move
  // the navigation buttons under the user's pointer.
  useLayoutEffect(() => {
    if (open) group.current?.scrollIntoView({ block: "nearest" });
  }, [open]);

  if (!cards.length) return null;
  const count = cards.length;
  const sourceCount = new Set(cards.map(({ res }) => res.datasourceId || res.datasourceName)).size;
  const truncated = cards.filter(({ res }) => res.truncated).length;
  const first = cards[0].res;
  const sameScope = cards.every(({ res }) => res.project === first.project && res.database === first.database);
  const sameIndex = sameScope && cards.every(({ res }) => res.index === first.index);
  const source = sourceCount > 1
    ? t("ds.res.sources", { n: sourceCount })
    : [first.datasourceName, sameScope && (first.project || first.database), sameIndex && first.index].filter(Boolean).join(" · ");
  const title = count > 1 ? t("ds.res.group", { n: count }) : t("ds.res.single");

  return (
    <div className={"ds-turn-cards" + (count > 1 ? " multi" : "")} ref={group}>
      <button type="button" className="ds-turn-toggle" aria-expanded={open} aria-controls={bodyId} onClick={() => setOpen(!open)}>
        {sourceCount === 1 ? <DriverBadge driver={first.driver} size="sm" /> : <Database size={16} />}
        <b>{title}</b>
        <ChevronDown className="ds-turn-chevron" size={15} aria-hidden />
        {!open && (
          <>
            {source && <span className="ds-turn-source" title={source}>{source}</span>}
            {count === 1 && first.rows.length < first.rowCount && <span className="ds-res-pill">{resultRowsLabel(first)}</span>}
            {truncated > 0 && <span className="ds-res-pill warn">{count === 1 ? t("ds.res.truncated") : t("ds.res.truncatedCount", { n: truncated })}</span>}
          </>
        )}
      </button>
      <button type="button" className="ib ds-turn-enlarge" aria-haspopup="dialog"
        aria-label={t("ds.res.inspect")} title={t("ds.res.inspect")} onClick={() => setLarge(true)}>
        <Maximize2 size={15} aria-hidden />
      </button>
      <div id={bodyId} className="ds-turn-body" hidden={!open}>
        {(open || large) && (
          <Suspense fallback={<div className="ds-loading">{t("common.loading")}</div>}>
            <QueryBrowser count={count} selection={selection} term={term} search={search} select={setSelected} large={large} onClose={() => setLarge(false)}
              state={state} defaultQuestion={defaultQuestion} />
          </Suspense>
        )}
      </div>
    </div>
  );
}
