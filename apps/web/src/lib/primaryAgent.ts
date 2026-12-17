// The daemon seeds the primary assistant with a Chinese name and role
// (features/primary/primary.go). Until the person renames it, an English
// interface shows its own wording, the way the default team's name does.
export const PRIMARY_SEED = { name: "主助理", role: "规划、协调与验收" } as const;

type Seeded = { primary?: boolean; name: string; role?: string; serverName?: string };

/** Returns a itself unless it is a primary agent still carrying a seeded
 *  value and words is given (the English wording; null in a Chinese
 *  interface). A replaced name keeps the daemon's in serverName: channel
 *  mentions resolve against that one. */
export function localizePrimary<T extends Seeded>(a: T, words: { name: string; role: string } | null): T {
  if (!words || !a.primary) return a;
  const name = a.name === PRIMARY_SEED.name;
  const role = a.role === PRIMARY_SEED.role;
  if (!name && !role) return a;
  return { ...a, ...(name ? { name: words.name, serverName: a.name } : null), ...(role ? { role: words.role } : null) };
}

/** The same for a map of agents; the map itself when nothing changes. */
export function localizePrimaries<T extends Seeded>(agents: Record<string, T>, words: { name: string; role: string } | null): Record<string, T> {
  if (!words) return agents;
  let out = agents;
  for (const id in agents) {
    const next = localizePrimary(agents[id], words);
    if (next === agents[id]) continue;
    if (out === agents) out = { ...agents };
    out[id] = next;
  }
  return out;
}
