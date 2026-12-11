// Polling done once, properly: while the window is hidden nothing is asked
// (and coming back asks at once), a request still running is never doubled,
// and failures back off instead of hammering a daemon that is down. Prefer a
// server event (the *Tick counters in the store) when one exists for the data.
import { useCallback, useEffect, useRef } from "react";

/** The wait before the next poll: ms, doubled per failure in a row, at most max. */
export function nextDelay(ms: number, failures: number, max = 60_000): number {
  if (failures <= 0) return ms;
  return Math.min(Math.max(ms, max), ms * 2 ** Math.min(failures, 16));
}

export type PollingOptions = {
  /** false: not polling (default true) */
  enabled?: boolean;
  /** also run once right away (default true) */
  immediate?: boolean;
  /** the longest wait after failures (default 60 s) */
  maxBackoff?: number;
};

/** Calls fn every ms while enabled and the page is visible; returns a
 *  function that polls now (skipped while a call is still running). */
export function usePolling(fn: () => unknown, ms: number, { enabled = true, immediate = true, maxBackoff = 60_000 }: PollingOptions = {}): () => void {
  const fnRef = useRef(fn);
  fnRef.current = fn;
  const now = useRef<() => void>(() => {});

  useEffect(() => {
    if (!enabled) return;
    let timer = 0;
    let running = false;
    let failures = 0;
    let gone = false;
    const hidden = () => typeof document !== "undefined" && document.visibilityState === "hidden";
    const schedule = () => {
      clearTimeout(timer);
      if (gone || hidden()) return;
      timer = window.setTimeout(run, nextDelay(ms, failures, maxBackoff));
    };
    const run = async () => {
      if (gone || running) return;
      clearTimeout(timer);
      running = true;
      try {
        await fnRef.current();
        failures = 0;
      } catch {
        failures++;
      } finally {
        running = false;
      }
      schedule();
    };
    now.current = () => void run();
    const vis = () => {
      if (hidden()) clearTimeout(timer);
      else void run();
    };
    document.addEventListener("visibilitychange", vis);
    if (immediate && !hidden()) void run();
    else schedule();
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", vis);
      now.current = () => {};
    };
  }, [enabled, ms, immediate, maxBackoff]);

  return useCallback(() => now.current(), []);
}
