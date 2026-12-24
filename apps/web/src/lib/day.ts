// Compute both boundaries in the viewer's timezone, including DST changes.
export function localDay(now: Date) {
  const from = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const until = new Date(from);
  until.setDate(until.getDate() + 1);
  return { from: from.toISOString(), until: until.toISOString() };
}

export type DayEntry = {
  kind: "file" | "review" | "reply" | "routine";
  agent: string;
  at: string;
  session?: string;
  seq?: number;
  title?: string;
  summary?: string;
  release?: string;
  status?: string;
  file?: number;
  review?: string;
};

export function dayGroups(entries: DayEntry[]) {
  const visible: DayEntry[] = [], quiet: DayEntry[] = [];
  for (const row of entries) {
    if (row.kind === "routine" && row.status === "quiet") quiet.push(row);
    else visible.push(row);
  }
  return { visible, quiet };
}
