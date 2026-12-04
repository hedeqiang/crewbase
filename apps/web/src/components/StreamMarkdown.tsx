// A reply as it streams in, smoothly:
//  - the text is cut into blocks at blank lines outside code fences; every
//    finished block is rendered once (memoised) and never again, so a long
//    answer does not re-parse hundreds of paragraphs at every chunk; only
//    the block still being written renders as it grows
//  - the text shown advances at a steady pace each frame instead of in the
//    lumps the network delivers, faster the further it is behind, so it
//    never lags far; when the reply ends the rest shows at once
//  - a block that has just finished fades in, softly
// The finished message renders with <Markdown> as before.

import { memo, useEffect, useMemo, useRef, useState } from "react";
import { Markdown } from "./Markdown";

/** Splits normalized (LF) text into blocks at blank lines outside code fences,
 *  also returning the character offset after the last settled blank line
 *  (one followed by a newline so further appended characters cannot alter it). */
function splitBlocksWithSettled(norm: string): { blocks: string[]; settledCount: number; settledLen: number } {
  const lines = norm.split("\n");
  const out: string[] = [];
  let cur: string[] = [];
  let fence: string | null = null;
  let offset = 0;
  let settledCount = 0;
  let settledLen = 0;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const nextOffset = offset + line.length + (i < lines.length - 1 ? 1 : 0);
    const f = line.match(/^\s*(`{3,}|~{3,})/);
    if (f) {
      if (fence === null) fence = f[1];
      else if (f[1][0] === fence[0] && f[1].length >= fence.length && /^\s*(`{3,}|~{3,})\s*$/.test(line)) fence = null;
    }
    if (fence === null && !line.trim() && cur.length && cur.some((l) => l.trim())) {
      out.push(cur.join("\n"));
      cur = [];
      if (i < lines.length - 1) {
        settledCount = out.length;
        settledLen = nextOffset;
      }
      offset = nextOffset;
      continue;
    }
    cur.push(line);
    offset = nextOffset;
  }
  if (cur.length) out.push(cur.join("\n"));
  // a list or a table split by a blank line between its items stays one
  // block's worth of look either way: each part is valid Markdown on its own
  return { blocks: out, settledCount, settledLen };
}

/** Where text can be cut: at a blank line, outside a code fence. */
export function splitBlocks(text: string): string[] {
  return splitBlocksWithSettled(text.replace(/\r\n/g, "\n")).blocks;
}

const Block = memo(function Block({ text, fresh, last }: { text: string; fresh: boolean; last: boolean }) {
  return (
    <div className={"smblk" + (fresh ? " smnew" : "") + (last ? " smlast" : "")}>
      <Markdown text={text} />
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

/** prefers-reduced-motion, read once per render */
export function reducedMotion(): boolean {
  return typeof window !== "undefined" && !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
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

  return Math.min(shown, text.length);
}

/** tail: render only the last n blocks (a window that shows the end);
 *  catchUp: how fast a backlog drains (see step); paced false: the text
 *  is already paced by the caller (usePacedLength), show it as it is. */
export function StreamMarkdown({ text, tail, catchUp, paced = true }: { text: string; tail?: number; catchUp?: number; paced?: boolean }) {
  const shown = usePacedLength(text, catchUp, paced);
  const visible = text.slice(0, shown);
  const settledRef = useRef<{ prefix: string; blocks: string[] }>({ prefix: "", blocks: [] });
  const prevPrefixRef = useRef(visible.slice(0, 64));
  const seen = useRef(0);

  const isNew = prevPrefixRef.current.length > 0 && !visible.startsWith(prevPrefixRef.current);

  const { blocks, nextSettled } = useMemo(() => {
    const norm = visible.replace(/\r\n/g, "\n");
    const cached = settledRef.current;
    if (!isNew && cached.prefix.length > 0 && norm.startsWith(cached.prefix)) {
      const tailRes = splitBlocksWithSettled(norm.slice(cached.prefix.length));
      const combined = tailRes.blocks.length ? [...cached.blocks, ...tailRes.blocks] : cached.blocks;
      const next =
        tailRes.settledLen > 0
          ? {
              prefix: norm.slice(0, cached.prefix.length + tailRes.settledLen),
              blocks: [...cached.blocks, ...tailRes.blocks.slice(0, tailRes.settledCount)],
            }
          : cached;
      return { blocks: combined, nextSettled: next };
    }
    const res = splitBlocksWithSettled(norm);
    const next =
      res.settledLen > 0
        ? { prefix: norm.slice(0, res.settledLen), blocks: res.blocks.slice(0, res.settledCount) }
        : { prefix: "", blocks: [] };
    return { blocks: res.blocks, nextSettled: next };
  }, [visible, isNew]);

  const freshFrom = isNew ? 0 : seen.current;

  useEffect(() => {
    settledRef.current = nextSettled;
    const prev = prevPrefixRef.current;
    const reset = prev.length > 0 && !visible.startsWith(prev);
    prevPrefixRef.current = visible.slice(0, 64);
    if (reset) {
      seen.current = Math.max(0, blocks.length - 1);
    } else if (blocks.length - 1 > seen.current) {
      seen.current = blocks.length - 1;
    }
  }, [visible, blocks.length, nextSettled]);

  const from = tail ? Math.max(0, blocks.length - tail) : 0;
  return (
    <>
      {blocks.slice(from).map((b, j) => {
        const i = from + j;
        return <Block key={i} text={b} fresh={i >= freshFrom && i < blocks.length - 1} last={i === blocks.length - 1} />;
      })}
    </>
  );
}
