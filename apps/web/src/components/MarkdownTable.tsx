import { memo, Suspense, useRef, type ReactNode } from "react";
import { t } from "../i18n";
import { lazyRetry } from "../lib/chunks";
import type { Align, Block } from "../lib/markdown";
import { tableAlignment } from "../lib/tableColumns";
import "../styles/markdown-table.css";

const TableTools = lazyRetry(() => import("./MarkdownTableTools"));
type Table = Extract<Block, { t: "table" }>;
type RenderCell = (value: string, id: string, streaming: boolean) => ReactNode;
type RowProps = { cells: string[]; align: Align[]; render: RenderCell; head?: boolean; streaming?: boolean };
const equal = <T,>(a: T[], b: T[]) => a.length === b.length && a.every((c, i) => c === b[i]);

// The parser returns fresh arrays as a table grows. Keep unchanged rows
// mounted and only tokenize the row that is still being written.
const Row = memo(function Row({ cells, align, render, head, streaming }: RowProps) {
  const Cell = head ? "th" : "td";
  return <tr>{cells.map((cell, i) => (
    <Cell key={i} scope={head ? "col" : undefined} style={{ textAlign: align[i] }}>
      {render(cell, String(i), !!streaming)}
    </Cell>
  ))}</tr>;
}, (a, b) => a.head === b.head && a.render === b.render && a.streaming === b.streaming && equal(a.align, b.align) && equal(a.cells, b.cells));

export default function MarkdownTable({ table, render, streaming }: { table: Table; render: RenderCell; streaming: boolean }) {
  const viewport = useRef<HTMLDivElement>(null);
  const { head, rows } = table;
  const align = tableAlignment(table.align, rows);
  const size = t("msg.tableSize", { rows: rows.length, cols: head.length });
  const contents = (
    <table className={head.length >= 4 ? "mdwide" : undefined}>
      <thead><Row head cells={head} align={align} render={render} /></thead>
      <tbody>{rows.map((cells, i) => (
        <Row key={i} cells={cells} align={align} render={render} streaming={streaming && i === rows.length - 1} />
      ))}</tbody>
    </table>
  );
  const grid = <div ref={viewport} className="mdtable" role="region" aria-label={size} tabIndex={0}>{contents}</div>;
  return (
    <div className="mdgrid" data-inline>
      <Suspense fallback={<><div className="mdtools" aria-hidden />{grid}</>}>
        <TableTools table={table} viewport={viewport} size={size} grid={grid}>{contents}</TableTools>
      </Suspense>
    </div>
  );
}
