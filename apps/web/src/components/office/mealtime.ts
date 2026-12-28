import type { Group } from "three";
import type { Occupant } from "./layout";
import { lunchBeat, meal, type Lunch, type LunchBeat } from "./lunch";
import { delivery } from "./delivery";
import { group, type Models } from "./models";

export function mealtime(m: Models, parent: Group, table: (t: number | null, seats: ReadonlySet<number>) => void) {
  const courier = delivery(m, group(parent));
  const plates = new Set<number>();
  const actions = new Map<string, LunchBeat>();
  let lunch: Lunch | undefined;
  let start = 0, sync = -1;
  let seconds = -1;

  // Re-sync the animation to the same foreground clock that reserves the seats.
  function update(next: Lunch | undefined, elapsed: number, time: number, reset: boolean) {
    if (reset || lunch?.start !== next?.start || elapsed !== sync) {
      start = time - elapsed;
      sync = elapsed;
    }
    lunch = next;
  }
  function prepare(time: number, reduced: boolean) {
    seconds = lunch ? reduced ? sync + 2 : time - start : -1;
    actions.clear();
    if (lunch) for (const guest of lunch.guests) {
      const beat = lunchBeat(guest, seconds);
      if (beat) actions.set(guest.id, beat);
    }
    return seconds;
  }
  function serve(arrived: Occupant[]) {
    courier.animate(seconds >= meal.delivery ? seconds - meal.delivery : null);
    plates.clear();
    if (seconds >= meal.eat && seconds < meal.clear) {
      for (const p of arrived) if (p.zone === "meet" && actions.get(p.id)?.kind === "eat") plates.add(p.seat);
    }
    table(plates.size ? seconds - meal.eat : null, plates);
    return plates;
  }
  return { courier, update, prepare, serve, actions, guests: () => lunch?.guests };
}
