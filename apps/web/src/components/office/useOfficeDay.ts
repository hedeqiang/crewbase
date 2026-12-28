import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { advanceDay, morning, reconcile, visiting, type Light } from "./life";
import { lunchPhase, type LunchMode } from "./lunch";
import type { Occupant } from "./layout";

export function useOfficeDay(base: Occupant[], key: string, floor: number, light: Light, enabled: boolean, mode: LunchMode) {
  const clock = useRef(0);
  const [frame, setFrame] = useState(() => ({ key, seconds: 0, routine: morning() }));
  if (key !== frame.key) setFrame({ key, seconds: 0, routine: morning() });
  else {
    // A short task can both start and finish between two clock ticks.
    const routine = reconcile(frame.routine, base, frame.seconds);
    if (routine !== frame.routine) setFrame({ ...frame, routine });
  }

  // Keep the React tree and WebGL roster stable between actual changes.
  const tick = useEffectEvent(() => {
    if (document.hidden) return;
    const seconds = ++clock.current;
    const now = new Date();
    const routine = advanceDay(frame.routine, base, seconds, floor, light, false, mode, now.getHours() * 60 + now.getMinutes());
    const lunch = routine.lunch;
    const changed = lunch && (lunch.guests.some(g => g.depart === seconds - lunch.start || g.back === seconds - lunch.start)
      || lunchPhase(seconds - lunch.start) !== lunchPhase(frame.seconds - lunch.start));
    if (changed || routine !== frame.routine || routine.visits.some(v => v.depart === seconds)) {
      setFrame({ key, seconds, routine });
    }
  });
  useEffect(() => { clock.current = 0; }, [key]);
  useEffect(() => {
    if (!enabled) return;
    const timer = setInterval(() => tick(), 1000);
    return () => clearInterval(timer);
  }, [enabled]);

  const people = useMemo(() => enabled && frame.key === key ? visiting(base, frame.routine, frame.seconds) : base,
    [base, enabled, frame, key]);
  const invite = useCallback(() => {
    if (!enabled) return false;
    const seconds = clock.current;
    const routine = advanceDay(frame.routine, base, seconds, floor, light, true);
    if (routine.round === frame.routine.round) return false;
    setFrame({ key, seconds, routine });
    return true;
  }, [enabled, frame, base, floor, light, key]);

  const lunch = enabled && frame.key === key ? frame.routine.lunch : undefined;
  const elapsed = lunch ? frame.seconds - lunch.start : 0;
  return { people, invite, lunch, elapsed, phase: lunch && lunchPhase(elapsed) };
}
