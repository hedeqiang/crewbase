import { useLayoutEffect, useRef, useState, type FocusEvent, type KeyboardEvent } from "react";
import { ArrowDown, ArrowUp, ShieldAlert } from "lucide-react";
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

export function ResultTable({ res, rows, numeric, state }: TableProps) {
  const { options, change } = state;
  const { sortCol, ascending, pinned } = options;
  const [detail, setDetail] = useState<{ title: string; text: string } | null>(null);
  const { columns } = res;
  const single = res.rows.length === 1;
  const grid = useRef<HTMLTableElement>(null);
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
      <button type="button" className="ds-cell" tabIndex={single ? undefined : -1} title={text} onClick={() => setDetail({ title: columns[col].name, text: cellText(value) })}>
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
              <dt>{c.name} {c.masked && <ShieldAlert size={12} />}</dt>
              <dd className={c.masked ? "masked" : ""}>{cell(rows[0][i], i)}</dd>
            </div>
          ))}
        </dl>
      ) : (
        <div className={"ds-tblwrap" + (pinned && columns.length > 1 ? " pinned" : "")} {...scrollProps}>
          <table className="ds-dtbl" ref={grid} role="grid" aria-label={t("ds.res.tableKeys")} onKeyDown={moveInTable} onFocus={revealCell}>
            <thead>
              <tr>
                {columns.map((c, i) => (
                  <th key={i} scope="col" className={numeric.includes(i) ? "num" : ""}
                    aria-sort={sortCol === i ? (ascending ? "ascending" : "descending") : "none"}>
                    <button type="button" tabIndex={-1} title={c.name} onClick={() => change({ sortCol: i, ascending: sortCol !== i || !ascending })}>
                      <span>{c.name}</span>
                      {c.masked && <ShieldAlert size={11} />}
                      {sortCol === i && (ascending ? <ArrowUp size={12} /> : <ArrowDown size={12} />)}
                    </button>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, r) => (
                <tr key={r}>
                  {columns.map((col, c) => (
                    <td key={c} className={[(numeric.includes(c) && "num"), col.masked && "masked", row[c] == null && "null"].filter(Boolean).join(" ")}>
                      {cell(row[c], c)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {detail && <ResultTextDialog {...detail} onClose={() => setDetail(null)} />}
    </>
  );
}
