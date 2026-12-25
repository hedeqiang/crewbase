import { useContext, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { Check, ChevronLeft, ChevronRight, Code2, Copy, Maximize2, X } from "lucide-react";
import { useCopy } from "../clipboard";
import { t } from "../i18n";
import { inlineText, parseInline, type Block } from "../lib/markdown";
import { reducedMotion } from "../lib/motion";
import { tableTSV } from "../lib/tableCopy";
import { columnOffset, columnPage } from "../lib/tableColumns";
import { toast } from "../store";
import { useScrollEdges } from "./useScrollEdges";
import { Dialog } from "./Dialog";
import { ReplyAgentCtx, SessionCtx } from "./conversation/context";
import "../styles/markdown-table-tools.css";

type Props = {
  table: Extract<Block, { t: "table" }>;
  viewport: RefObject<HTMLDivElement | null>;
  size: string;
};

type Controls = Omit<Props, "size"> & { expanded: boolean; toggle: () => void; pinned: boolean; opener?: RefObject<HTMLButtonElement | null> };

// A completed reply replaces the live DOM. Preserve the reader's place
// through that handoff and through the version pager, only within this feed.
type Reading = { x: number; y: number; expanded: boolean; time: number };
const positions = new WeakMap<Element, Map<string, Reading>>();

function syncPosition(from: HTMLDivElement | null, to: HTMLDivElement | null, pinned: boolean) {
  if (!from || !to) return;
  const x = from.scrollWidth - from.clientWidth;
  const y = from.scrollHeight - from.clientHeight;
  // When all columns/rows fit the larger view, keep the original position.
  if (x > 0) {
    // Preserve the visible column boundary across font and width changes.
    const max = to.scrollWidth - to.clientWidth;
    // offsetWidth rounds every column. The dialog entrance transform
    // affects bounding rects, so use fractional, pre-transform CSS widths.
    const widths = (el: HTMLElement) => Array.from(el.querySelectorAll<HTMLElement>("thead th"), (h) => parseFloat(getComputedStyle(h).width) || h.offsetWidth);
    to.scrollLeft = x - from.scrollLeft <= 1 ? max : columnOffset(widths(from), widths(to), from.scrollLeft, pinned);
  }
  if (y > 0) to.scrollTop = (to.scrollHeight - to.clientHeight) * from.scrollTop / y;
}

function Toolbar({ table, viewport, expanded, toggle, pinned, opener }: Controls) {
  const sheet = useCopy();
  const source = useCopy();
  const edges = useScrollEdges(viewport);
  const spaceAbove = useRef<HTMLSpanElement>(null);
  const [below, setBelow] = useState(false);
  useLayoutEffect(() => {
    const probe = spaceAbove.current;
    if (!probe) return;
    // Measure a fixed point so moving the toolbar cannot trigger a flip back.
    const observer = new IntersectionObserver(([entry]) => setBelow(!entry.isIntersecting));
    observer.observe(probe);
    return () => observer.disconnect();
  }, []);
  const { head, rows } = table;
  const scroll = (direction: -1 | 1) => {
    const box = viewport.current;
    if (!box) return;
    const widths = Array.from(box.querySelectorAll("thead th"), (c) => c.getBoundingClientRect().width);
    const frozen = pinned ? widths.shift() ?? 0 : 0;
    const left = columnPage(widths, box.scrollLeft, box.clientWidth - frozen, direction);
    box.scrollTo({ left, behavior: reducedMotion() ? "instant" : "smooth" });
  };
  const copy = (markdown: boolean) => {
    const text = markdown ? table.raw : tableTSV(head, rows, (s) => inlineText(parseInline(s)));
    void (markdown ? source : sheet).copy(text).then((ok) => ok || toast(t("msg.copyFailed")));
  };
  const toggleLabel = t(expanded ? "common.close" : "msg.tableExpand");
  const sheetLabel = t(sheet.copied ? "msg.copied" : "msg.copyTable");
  const sourceLabel = t(source.copied ? "msg.copied" : "msg.copyMarkdown");
  return (
    <div className="mdtools">
      {!expanded && <span ref={spaceAbove} className="mdprobe" aria-hidden />}
      <div className="mdbar" data-below={below || undefined}>
        {edges !== 0 && (
          <div className="mdnav">
            <button type="button" disabled={!(edges & 1)} title={t("msg.tablePrev")} aria-label={t("msg.tablePrev")}
              onClick={() => scroll(-1)}><ChevronLeft size={16} /></button>
            <button type="button" disabled={!(edges & 2)} title={t("msg.tableNext")} aria-label={t("msg.tableNext")}
              onClick={() => scroll(1)}><ChevronRight size={16} /></button>
          </div>
        )}
        <button type="button" title={sheetLabel} aria-label={sheetLabel} onClick={() => copy(false)}>
          {sheet.copied ? <Check className="mdcopied" size={16} /> : <Copy size={16} />}
        </button>
        <button type="button" title={sourceLabel} aria-label={sourceLabel} onClick={() => copy(true)}>
          {source.copied ? <Check className="mdcopied" size={16} /> : <Code2 size={16} />}
        </button>
        <button type="button" ref={opener} aria-label={toggleLabel} title={toggleLabel} onClick={toggle}>
          {expanded ? <X size={18} /> : <Maximize2 size={15} />}
        </button>
        <span className="sr-only" role="status">{(sheet.copied || source.copied) && t("msg.copied")}</span>
      </div>
    </div>
  );
}

export default function MarkdownTableTools({ children, grid, ...props }: Props & { children: ReactNode; grid: ReactNode }) {
  const [expanded, setExpanded] = useState(false);
  const pinned = props.table.head.length >= 4;
  const large = useRef<HTMLDivElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const { viewport } = props;
  const session = useContext(SessionCtx);
  const agent = useContext(ReplyAgentCtx)?.id;
  const head = JSON.stringify(props.table.head);
  const activeModal = useRef<HTMLDivElement | null>(null);
  useLayoutEffect(() => {
    activeModal.current = expanded ? large.current : null;
    if (expanded) syncPosition(viewport.current, large.current, pinned);
  }, [expanded, viewport, pinned]);
  useLayoutEffect(() => {
    const box = viewport.current;
    const reply = box?.closest(".mt");
    const feed = reply?.closest(".feed");
    if (!box || !feed || !reply || !agent || !session) return;
    const live = reply.classList.contains("streaming");
    const seq = reply.closest<HTMLElement>("[data-seq]")?.dataset.seq;
    if (!live && !seq) return;
    const index = Array.from(reply.querySelectorAll(".mdtable")).indexOf(box);
    const id = JSON.stringify([session, agent, index, head]);
    const key = live ? id : seq + id;
    const cache = positions.get(feed) ?? new Map<string, Reading>();
    positions.set(feed, cache);
    const handoff = cache.get(id);
    const resume = !live && handoff && Date.now() - handoff.time < 3000;
    const saved = resume ? handoff : cache.get(key);
    if (saved) {
      box.scrollLeft = saved.x;
      box.scrollTop = saved.y;
      if (resume && saved.expanded) {
        opener.current?.focus({ preventScroll: true });
        setExpanded(true);
      }
    }
    cache.delete(id);
    return () => {
      const modal = activeModal.current;
      const expanded = !!modal;
      if (modal) syncPosition(modal, box, pinned);
      const x = box.scrollLeft, y = box.scrollTop;
      cache.delete(key);
      if (!x && !y && !expanded) return;
      if (cache.size >= 64) cache.delete(cache.keys().next().value!);
      cache.set(key, { x, y, expanded, time: Date.now() });
    };
  }, [viewport, agent, session, head, pinned]);

  const close = () => {
    syncPosition(large.current, viewport.current, pinned);
    setExpanded(false);
  };
  return (
    <>
      <Toolbar {...props} opener={opener} expanded={false} toggle={() => setExpanded(true)} pinned={pinned} />
      {grid}
      {expanded && (
        <Dialog portal className="mdtable-dialog" label={props.size} initialFocus={large} onClose={close}>
          <div className="mdgrid mt">
            <Toolbar {...props} viewport={large} expanded toggle={close} pinned={pinned} />
            <div ref={large} className="mdtable" role="region" aria-label={props.size} tabIndex={0}>{children}</div>
          </div>
        </Dialog>
      )}
    </>
  );
}
