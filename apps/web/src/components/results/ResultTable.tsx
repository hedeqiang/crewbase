import { useLayoutEffect, useRef, useState, type FocusEvent, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight } from "lucide-react";
import type { DataSourceQueryResult } from "../../api";
import { t } from "../../i18n";
import { cellText, displayCell } from "../../lib/resultRows";
import { ResultTextDialog } from "./ResultTextDialog";
import type { ResultState } from "./useResultState";

interface TableProps {
  res: DataSourceQueryResult;
  rows: unknown[][];
  numeric: number[];
  state: ResultState;
  more: ReactNode;
}

/** Native scrollbars are often hidden. Keep horizontal controls outside the
 * grid so they never obstruct a cell or require scrolling to the last row. */
function TableFooter({ grid, more }: { grid: RefObject<HTMLTableElement | null>; more: ReactNode }) {
  const [position, setPosition] = useState("fit");
  useLayoutEffect(() => {
    const table = grid.current!;
    const wrap = table.parentElement!;
    function update() {
      const max = wrap.scrollWidth - wrap.clientWidth;
      setPosition(max <= 1 ? "fit" : wrap.scrollLeft <= 1 ? "left" : max - wrap.scrollLeft <= 1 ? "right" : "middle");
    }
    const observer = new ResizeObserver(update);
    observer.observe(table);
    observer.observe(wrap);
    wrap.addEventListener("scroll", update);
    update();
    return () => {
      observer.disconnect();
      wrap.removeEventListener("scroll", update);
    };
  }, [grid]);

  function move(direction: number) {
    const table = grid.current!;
    const wrap = table.parentElement!;
    const pinned = wrap.classList.contains("pinned") ? table.rows[0].cells[0].offsetWidth : 0;
    wrap.scrollLeft += direction * Math.max(1, wrap.clientWidth - pinned - 12);
  }
  if (position === "fit") return more ? <div className="ds-res-more">{more}</div> : null;
  return (
    <div className="ds-res-more ds-scroll-cols">
      <button type="button" className="ib" disabled={position === "left"} aria-label={t("ds.res.left")} title={t("ds.res.left")} onClick={() => move(-1)}><ChevronLeft size={15} /></button>
      {more || <span>{t("ds.res.scroll")}</span>}
      <button type="button" className="ib" disabled={position === "right"} aria-label={t("ds.res.right")} title={t("ds.res.right")} onClick={() => move(1)}><ChevronRight size={15} /></button>
    </div>
  );
}

// Keep a single tab stop even for a large grid. Move focus directly so a
// keypress does not re-render every cell or change the result selection.
function moveInTable(e: KeyboardEvent<HTMLTableElement>) {
  if (e.altKey || e.shiftKey || e.nativeEvent.isComposing) return;
  const cell = (e.target as HTMLElement).closest("td,th") as HTMLTableCellElement | null;
  if (!cell) return;
  const table = e.currentTarget;
  let r = (cell.parentElement as HTMLTableRowElement).rowIndex;
  let c = cell.cellIndex;
  switch (e.key) {
    case "ArrowRight": c++; break;
    case "ArrowLeft": c--; break;
    case "ArrowDown": r++; break;
    case "ArrowUp": r--; break;
    case "Home":
      if (e.ctrlKey || e.metaKey) r = 0;
      c = 0;
      break;
    case "End":
      if (e.ctrlKey || e.metaKey) r = table.rows.length - 1;
      c = table.rows[r].cells.length - 1;
      break;
    default: return;
  }
  e.preventDefault();
  e.stopPropagation();
  table.rows[r]?.cells[c]?.querySelector("button")?.focus({ preventScroll: true });
}

function revealCell(e: FocusEvent<HTMLTableElement>) {
  const table = e.currentTarget;
  const button = e.target;
  if (!(button instanceof HTMLButtonElement)) return;
  const previous = table.querySelector<HTMLButtonElement>('button[tabindex="0"]');
  if (previous) previous.tabIndex = -1;
  button.tabIndex = 0;
  if (!button.matches(":focus-visible")) return;

  // Native focus scrolling doesn't account for a sticky column or header.
  const wrap = table.parentElement!;
  const rect = button.getBoundingClientRect();
  const box = wrap.getBoundingClientRect();
  const head = table.tHead!;
  const first = head.rows[0].cells[0];
  const pinned = wrap.classList.contains("pinned") && !button.closest(":is(th,td):first-child");
  const left = pinned ? first.getBoundingClientRect().right : box.left;
  const top = head.contains(button) ? box.top : first.getBoundingClientRect().bottom;
  if (rect.left < left) wrap.scrollLeft += rect.left - left;
  else if (rect.right > box.left + wrap.clientWidth) wrap.scrollLeft += rect.right - box.left - wrap.clientWidth;
  if (rect.top < top) wrap.scrollTop += rect.top - top;
  else if (rect.bottom > box.top + wrap.clientHeight) wrap.scrollTop += rect.bottom - box.top - wrap.clientHeight;
}

export function ResultTable({ res, rows, numeric, state, more }: TableProps) {
  const { options, change } = state;
  const { sortCol, ascending } = options;
  const [detail, setDetail] = useState<{ title: string; text: string } | null>(null);
  const { columns } = res;
  const pinned = columns.length > 1;
  const single = res.rows.length === 1;
  const grid = useRef<HTMLTableElement>(null);
  // Sorting replaces the preview rows. Their widths can change by hundreds
  // of pixels, so preserve the clicked header's position, not just scrollLeft.
  const sortAnchor = useRef<{ column: number; left: number } | null>(null);
  function sort(column: number) {
    const table = grid.current!;
    const left = pinned && column === 0 ? table.parentElement!.scrollLeft : table.rows[0].cells[column].getBoundingClientRect().left;
    sortAnchor.current = { column, left };
    change({ sortCol: sortCol === column && !ascending ? -1 : column, ascending: sortCol !== column || !ascending });
  }
  useLayoutEffect(() => {
    const table = grid.current;
    if (!table || !sortAnchor.current) return;
    const { column, left } = sortAnchor.current;
    sortAnchor.current = null;
    const wrap = table.parentElement!;
    if (pinned && column === 0) wrap.scrollLeft = left;
    else wrap.scrollLeft += table.rows[0].cells[column].getBoundingClientRect().left - left;
    state.remember(wrap);
  }, [pinned, state]);

  // Filtering can remove the last focused row.
  useLayoutEffect(() => {
    const table = grid.current;
    if (!table || table.querySelector('button[tabindex="0"]')) return;
    const first = table.querySelector("button");
    if (first) first.tabIndex = 0;
  }, [rows]);
  const scrollProps = {
    ref: state.restore,
    onScroll: (e: React.UIEvent<HTMLElement>) => state.remember(e.currentTarget),
  };

  function cell(value: unknown, col: number) {
    const text = displayCell(value);
    return (
      <button type="button" className="ds-cell" tabIndex={single ? undefined : -1} title={text} aria-haspopup="dialog" onClick={() => setDetail({ title: columns[col].name, text: cellText(value) })}>
        {text || t("ds.res.blank")}
      </button>
    );
  }

  // Use the unfiltered row count so filtering a table down to one row
  // never replaces its sortable headers with a different layout.
  return (
    <>
      {single && columns.length === 1 && numeric.includes(0) ? (
        <div className="ds-scalar">
          <span>{columns[0].name}</span>
          <strong>{displayCell(rows[0][0])}</strong>
        </div>
      ) : single ? (
        <dl className="ds-fields" {...scrollProps}>
          {columns.map((c, i) => (
            <div key={i}>
              <dt>{c.name}</dt>
              <dd className={rows[0][i] == null ? "null" : undefined}>{cell(rows[0][i], i)}</dd>
            </div>
          ))}
        </dl>
      ) : (
        <div className={"ds-tblwrap" + (pinned ? " pinned" : "")} {...scrollProps}>
          <table className="ds-dtbl" ref={grid} role="grid" aria-label={t("ds.res.tableKeys")} onKeyDown={moveInTable} onFocus={revealCell}>
            <thead>
              <tr>
                {columns.map((c, i) => (
                  <th key={i} scope="col" className={numeric.includes(i) ? "num" : ""}
                    aria-sort={sortCol === i ? (ascending ? "ascending" : "descending") : "none"}>
                    <button type="button" tabIndex={-1} title={c.name} onClick={() => sort(i)}>
                      <span>{c.name}</span>
                      {sortCol === i && (ascending ? <ArrowUp size={12} /> : <ArrowDown size={12} />)}
                    </button>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, r) => (
                <tr key={r}>
                  {columns.map((_, c) => (
                    <td key={c} className={[numeric.includes(c) && "num", row[c] == null && "null"].filter(Boolean).join(" ")}>
                      {cell(row[c], c)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {!single && <TableFooter grid={grid} more={more} />}
      {detail && <ResultTextDialog {...detail} onClose={() => setDetail(null)} />}
    </>
  );
}
