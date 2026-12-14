import { Suspense, useId, useImperativeHandle, useLayoutEffect, useRef, useState, type Ref } from "react";
import { ChevronDown, Database } from "lucide-react";
import { t } from "../../i18n";
import { lazyRetry } from "../../lib/chunks";
import { querySelection, resultRowsLabel, type QueryCard } from "../../lib/dataResults";
import { DriverBadge } from "../DriverBadge";
import { useResultState } from "../results/useResultState";

const QueryBrowser = lazyRetry(() => import("../results/QueryBrowser"));

export interface QueryResultsHandle {
  inspect: () => void;
}

/** One summary per turn. Loading the viewer, projecting the rows and rendering
 *  cells are deferred until the first time someone asks to see the result. */
export function ChatQueryResults({ cards, defaultQuestion, ref }: {
  cards: QueryCard[];
  defaultQuestion?: string;
  ref?: Ref<QueryResultsHandle>;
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
  useImperativeHandle(ref, () => ({ inspect: () => setLarge(true) }), []);

  // Scroll on explicit expansion only. Switching results must not move
  // the navigation buttons under the user's pointer.
  useLayoutEffect(() => {
    if (open) group.current?.scrollIntoView({ block: "nearest" });
  }, [open]);

  if (!cards.length) return null;
  const count = cards.length;
  const sourceCount = new Set(cards.map(({ res }) => res.datasourceId || res.datasourceName)).size;
  const truncated = cards.filter(({ res }) => res.truncated).length;
  const masked = cards.some(({ res }) => res.maskedColumns?.length);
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
        {!open && (
          <>
            <span className="ds-turn-source" title={source}>{source}</span>
            {count === 1 && <span className="ds-res-pill">{resultRowsLabel(first)}</span>}
            {masked && <span className="ds-res-pill ok">{t("ds.res.hasMasks")}</span>}
            {truncated > 0 && <span className="ds-res-pill warn">{count === 1 ? t("ds.res.truncated") : t("ds.res.truncatedCount", { n: truncated })}</span>}
          </>
        )}
        <ChevronDown className="ds-turn-chevron" size={15} />
      </button>
      <div id={bodyId} className="ds-turn-body" hidden={!open}>
        {(open || large) && (
          <Suspense fallback={<div className="ds-loading">{t("common.loading")}</div>}>
            <QueryBrowser count={count} selection={selection} term={term} search={search} select={setSelected} large={large} setLarge={setLarge}
              state={state} defaultQuestion={defaultQuestion} />
          </Suspense>
        )}
      </div>
    </div>
  );
}
