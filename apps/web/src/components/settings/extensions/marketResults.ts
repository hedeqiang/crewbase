export type MarketKind = "mcp" | "skill" | "plugin";

/** Count every matching card before narrowing the results to a tab. */
export function marketResults<T extends { kind: MarketKind; rows: readonly unknown[] }>(
  sections: T[], kind: MarketKind | "all",
) {
  const counts = { all: 0, mcp: 0, skill: 0, plugin: 0 };
  for (const section of sections) {
    counts[section.kind] += section.rows.length;
    counts.all += section.rows.length;
  }
  const shown = sections.filter((x) => x.rows.length > 0 && (kind === "all" || x.kind === kind));
  return { counts, shown };
}
