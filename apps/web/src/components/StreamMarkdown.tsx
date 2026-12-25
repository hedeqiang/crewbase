// A reply as it streams in, smoothly:
//  - the text is cut into its top-level Markdown blocks (lib/markdown.ts:
//    a numbered list across blank lines, a table, a fenced block each stay
//    one); every finished block is rendered once (memoised) and never
//    again, and only the text after the finished ones is parsed again, so
//    a long answer stays cheap; only the block being written re-renders
//  - the text shown advances at a steady pace each frame instead of in the
//    lumps the network delivers, faster the further it is behind, so it
//    never lags far; when the reply ends the rest shows at once
//  - a block that has just finished fades in, softly
// The finished message renders with <Markdown> as before.

import { memo, useEffect, useMemo, useRef, useState } from "react";
import { reducedMotion } from "../lib/motion";
import { Markdown } from "./Markdown";
import { settleStreaming, topLevelBlocks } from "../lib/markdown";

export { reducedMotion };

const Block = memo(function Block({ text, fresh, last }: { text: string; fresh: boolean; last: boolean }) {
  return (
    <div className={"smblk" + (fresh ? " smnew" : "") + (last ? " smlast" : "")}>
      <Markdown text={text} streaming={last} />
    </div>
  );
});

/** The characters to reveal this frame: a steady pace, faster when far
 *  behind (so a big chunk drains within about a third of a second; catchUp
 *  sets how fast: 3 drains a backlog in ~1/3 s, 1.5 in ~2/3 s). */
function step(behind: number, dtMs: number, catchUp = 3): number {
  const base = 90; // chars per second at least: reading speed and then some
  const perSec = Math.max(base, behind * catchUp);
  return Math.max(1, Math.round((perSec * dtMs) / 1000));
}

/** How much of a growing text to show now: advances at a steady pace each
 *  frame (see step) toward the text's length; all of it at once with
 *  reduced motion. Shared by the reply and the thinking window. */
export function usePacedLength(text: string, catchUp = 3, on = true): number {
  const [shown, setShown] = useState(() => text.length);
  const shownRef = useRef(text.length);
  const target = useRef(text);
  const prevPrefix = useRef(text.slice(0, 64));
  const catchUpRef = useRef(catchUp);
  const last = useRef(0);
  const raf = useRef(0);
  const reduce = reducedMotion() || !on;
  target.current = text;
  catchUpRef.current = catchUp;

  useEffect(() => {
    const prev = prevPrefix.current;
    const isNew = prev.length > 0 && !text.startsWith(prev);
    if (isNew) {
      shownRef.current = reduce ? text.length : 0;
      last.current = 0;
      setShown(shownRef.current);
    }
    prevPrefix.current = text.slice(0, 64);

    if (reduce) {
      if (raf.current) {
        cancelAnimationFrame(raf.current);
        raf.current = 0;
      }
      last.current = 0;
      if (shownRef.current !== text.length) {
        shownRef.current = text.length;
        setShown(text.length);
      }
      return;
    }

    if (shownRef.current > text.length) {
      shownRef.current = text.length;
      setShown(text.length);
    }

    if (raf.current === 0 && shownRef.current < target.current.length) {
      const tick = (now: number) => {
        raf.current = 0;
        const goal = target.current.length;
        const cur = shownRef.current;
        if (cur >= goal) {
          last.current = 0;
          if (cur > goal) {
            shownRef.current = goal;
            setShown(goal);
          }
          return;
        }
        const dt = last.current ? Math.min(64, now - last.current) : 16;
        last.current = now;
        const next = Math.min(goal, cur + step(goal - cur, dt, catchUpRef.current));
        shownRef.current = next;
        setShown(next);
        if (next < target.current.length) {
          raf.current = requestAnimationFrame(tick);
        } else {
          last.current = 0;
        }
      };
      raf.current = requestAnimationFrame(tick);
    }
  }, [text, reduce]);

  useEffect(() => {
    return () => {
      if (raf.current) {
        cancelAnimationFrame(raf.current);
        raf.current = 0;
      }
    };
  }, []);

  const end = Math.min(shown, text.length);
  // Don't reveal half a surrogate pair on a frame boundary.
  return end < text.length && end > 0 && /[\uD800-\uDBFF]/.test(text[end - 1]) ? end - 1 : end;
}

interface Settled {
  /** the text's start and the 64 characters before end, to tell it is the same text */
  head: string;
  edge: string;
  /** where the blocks still open start */
  end: number;
  /** the finished blocks' sources */
  blocks: string[];
}

const NONE: Settled = { head: "", edge: "", end: 0, blocks: [] };

/** The blocks of a growing text: the finished ones from the last call are
 *  kept, only the text after them is parsed. */
function growBlocks(visible: string, prev: Settled, isNew: boolean): { blocks: string[]; settled: Settled } {
  const reuse = !isNew && prev.end > 0 && visible.length >= prev.end && visible.startsWith(prev.head) && visible.slice(prev.end - prev.edge.length, prev.end) === prev.edge;
  const base = reuse ? prev.end : 0;
  const kept = reuse ? prev.blocks : [];
  const fresh = topLevelBlocks(visible.slice(base));
  // the blocks before one whose first line is complete are final
  const last = fresh.length - 1;
  const k = last < 1 ? 0 : fresh[last].sealed ? last : last - 1;
  const settled =
    k > 0
      ? {
          head: visible.slice(0, 64),
          end: base + fresh[k].start,
          edge: visible.slice(Math.max(0, base + fresh[k].start - 64), base + fresh[k].start),
          blocks: [...kept, ...fresh.slice(0, k).map((b) => b.src)],
        }
      : reuse
        ? prev
        : NONE;
  return { blocks: [...kept, ...fresh.map((b) => b.src)], settled };
}

/** tail: render only the last n blocks (a window that shows the end);
 *  catchUp: how fast a backlog drains (see step); paced false: the text
 *  is already paced by the caller (usePacedLength), show it as it is. */
export function StreamMarkdown({ text, tail, catchUp, paced = true }: { text: string; tail?: number; catchUp?: number; paced?: boolean }) {
  const shown = usePacedLength(text, catchUp, paced);
  const cut = text.slice(0, shown);
  // a marker line not yet saying what it starts ("-", "1.", "|") waits
  const visible = settleStreaming(cut.includes("\r") ? cut.replace(/\r\n?/g, "\n") : cut);
  const settledRef = useRef<Settled>(NONE);
  const prevPrefixRef = useRef(visible.slice(0, 64));
  const seen = useRef(0);

  const isNew = prevPrefixRef.current.length > 0 && !visible.startsWith(prevPrefixRef.current);
  const { blocks, settled } = useMemo(() => growBlocks(visible, settledRef.current, isNew), [visible, isNew]);

  const freshFrom = isNew ? 0 : seen.current;

  useEffect(() => {
    settledRef.current = settled;
    prevPrefixRef.current = visible.slice(0, 64);
    if (isNew || blocks.length > seen.current) seen.current = blocks.length;
  }, [visible, blocks.length, settled, isNew]);

  const from = tail ? Math.max(0, blocks.length - tail) : 0;
  return (
    <>
      {blocks.slice(from).map((b, j) => {
        const i = from + j;
        const last = i === blocks.length - 1;
        return <Block key={i} text={b} fresh={i >= freshFrom && !last} last={last} />;
      })}
    </>
  );
}
