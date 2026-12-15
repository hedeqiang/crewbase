import type { PersonalItem, PersonalShelf } from "../api";

/** Keep filter counts stable while searching. Follow-ups lead the list,
 * earliest first, followed by durable records in reverse save order. */
export function personalView(
  shelves: PersonalShelf[],
  team: string,
  selected: string,
  filter: string,
  pending: boolean,
  label: (kind: PersonalItem["kind"]) => string,
  turn?: string,
) {
  const available = shelves.filter((s) => s.primary || s.team === team)
    .sort((a, b) => b.items.length - a.items.length || a.name.localeCompare(b.name));
  const focus = available.length === 1 ? available[0] : available.find((s) => s.agent === selected);
  const scope = focus ? [focus] : available;
  const q = filter.trim().toLowerCase();
  const all = scope.flatMap((shelf) => shelf.items.filter((item) => !turn || item.input === turn).map((item) => ({ item, shelf })));
  const waiting = all.filter((x) => x.item.due);
  const matches = (pending ? waiting : all).filter(({ item, shelf }) =>
    !q || [item.text, item.progress, label(item.kind), shelf.name].some((v) => v?.toLowerCase().includes(q)),
  );
  matches.sort(({ item: a }, { item: b }) => {
    if (a.due && b.due) return Date.parse(a.due) - Date.parse(b.due);
    if (a.due || b.due) return a.due ? -1 : 1;
    return Date.parse(b.saved) - Date.parse(a.saved);
  });
  return { available, focus, matches, total: all.length, waiting: waiting.length, searching: !!q };
}
