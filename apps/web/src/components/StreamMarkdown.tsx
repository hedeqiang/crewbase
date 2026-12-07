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
import { reducedMotion } from "../lib/motion";
import { Markdown } from "./Markdown";

export { reducedMotion };

const FENCE_START_RE = /^\s*(`{3,}|~{3,})/;
const FENCE_END_RE = /^\s*(`{3,}|~{3,})\s*$/;

/** Splits raw text (LF or CRLF) into blocks at blank lines outside code fences,
 *  also returning the raw character offset after the last settled blank line
 *  (one followed by a newline so further appended characters cannot alter it). */
function splitBlocksWithSettled(raw: string): { blocks: string[]; settledCount: number; settledRawLen: number } {
  const out: string[] = [];
  let cur: string[] = [];
  let fence: string | null = null;
  let settledCount = 0;
  let settledRawLen = 0;
  let pos = 0;
  const len = raw.length;
  while (pos <= len) {
    const nl = raw.indexOf("\n", pos);
    const hasNl = nl >= 0;
    const lineEnd = hasNl ? (nl > pos && raw.charCodeAt(nl - 1) === 13 ? nl - 1 : nl) : len;
    const line = raw.slice(pos, lineEnd);
    const nextPos = hasNl ? nl + 1 : len + 1;
    const f = FENCE_START_RE.exec(line);
    if (f) {
      if (fence === null) fence = f[1];
      else if (f[1][0] === fence[0] && f[1].length >= fence.length && FENCE_END_RE.test(line)) fence = null;
    }
    if (fence === null && !line.trim() && cur.length && cur.some((l) => l.trim())) {
      out.push(cur.join("\n"));
      cur = [];
      if (hasNl) {
        settledCount = out.length;
        settledRawLen = nextPos;
      }
      pos = nextPos;
      if (!hasNl) break;
      continue;
    }
    cur.push(line);
    pos = nextPos;
    if (!hasNl) break;
  }
  if (cur.length) out.push(cur.join("\n"));
  // a list or a table split by a blank line between its items stays one
  // block's worth of look either way: each part is valid Markdown on its own
  return { blocks: out, settledCount, settledRawLen };
}

/** Where text can be cut: at a blank line, outside a code fence. */
export function splitBlocks(text: string): string[] {
  return splitBlocksWithSettled(text).blocks;
}

const Block = memo(function Block({ text, fresh, last, animate }: { text: string; fresh: boolean; last: boolean; animate: boolean }) {
  return (
    <div className={"smblk" + (fresh ? " smnew" : "") + (last ? " smlast" : "")}>
      <Markdown text={text} streaming={animate} />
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

  return Math.min(shown, text.length);
}

/** tail: render only the last n blocks (a window that shows the end);
 *  catchUp: how fast a backlog drains (see step); paced false: the text
 *  is already paced by the caller (usePacedLength), show it as it is. */
export function StreamMarkdown({ text, tail, catchUp, paced = true }: { text: string; tail?: number; catchUp?: number; paced?: boolean }) {
  const shown = usePacedLength(text, catchUp, paced);
  const visible = text.slice(0, shown);
  const settledRef = useRef<{ rawOffset: number; head: string; tail: string; blocks: string[] }>({ rawOffset: 0, head: "", tail: "", blocks: [] });
  const prevPrefixRef = useRef(visible.slice(0, 64));
  const seen = useRef(0);

  const isNew = prevPrefixRef.current.length > 0 && !visible.startsWith(prevPrefixRef.current);

  const { blocks, nextSettled } = useMemo(() => {
    const cached = settledRef.current;
    const canReuse =
      !isNew &&
      cached.rawOffset > 0 &&
      visible.length >= cached.rawOffset &&
      visible.startsWith(cached.head) &&
      visible.slice(Math.max(0, cached.rawOffset - 64), cached.rawOffset) === cached.tail;
    if (canReuse) {
      const tailRes = splitBlocksWithSettled(visible.slice(cached.rawOffset));
      const combined = tailRes.blocks.length ? [...cached.blocks, ...tailRes.blocks] : cached.blocks;
      if (tailRes.settledRawLen > 0) {
        const nextOff = cached.rawOffset + tailRes.settledRawLen;
        return {
          blocks: combined,
          nextSettled: {
            rawOffset: nextOff,
            head: visible.slice(0, Math.min(64, nextOff)),
            tail: visible.slice(Math.max(0, nextOff - 64), nextOff),
            blocks: [...cached.blocks, ...tailRes.blocks.slice(0, tailRes.settledCount)],
          },
        };
      }
      return { blocks: combined, nextSettled: cached };
    }
    const res = splitBlocksWithSettled(visible);
    const next =
      res.settledRawLen > 0
        ? {
            rawOffset: res.settledRawLen,
            head: visible.slice(0, Math.min(64, res.settledRawLen)),
            tail: visible.slice(Math.max(0, res.settledRawLen - 64), res.settledRawLen),
            blocks: res.blocks.slice(0, res.settledCount),
          }
        : { rawOffset: 0, head: "", tail: "", blocks: [] };
    return { blocks: res.blocks, nextSettled: next };
  }, [visible, isNew]);

  const reduce = reducedMotion();
  const freshFrom = isNew ? 0 : seen.current;

  useEffect(() => {
    settledRef.current = nextSettled;
    const prev = prevPrefixRef.current;
    const reset = prev.length > 0 && !visible.startsWith(prev);
    prevPrefixRef.current = visible.slice(0, 64);
    if (reset) {
      seen.current = blocks.length;
    } else if (blocks.length > seen.current) {
      seen.current = blocks.length;
    }
  }, [visible, blocks.length, nextSettled]);

  const from = tail ? Math.max(0, blocks.length - tail) : 0;
  return (
    <>
      {blocks.slice(from).map((b, j) => {
        const i = from + j;
        const last = i === blocks.length - 1;
        return <Block key={i} text={b} fresh={i >= freshFrom && !last} last={last} animate={last && !reduce} />;
      })}
    </>
  );
}
