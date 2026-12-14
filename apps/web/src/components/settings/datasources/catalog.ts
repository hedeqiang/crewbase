import { DataSourcesAPI, type CatalogRequest, type TargetOptions } from "../../../api";

export interface CatalogSource extends CatalogRequest {
  sourceId: string;
}

type Preferences = { favorites: string[]; recent: string[] };
export type CatalogAction = "favorite" | "recent";

export function catalogKey(q: CatalogSource) {
  return "crewbase.catalog." + JSON.stringify([q.sourceId, q.kind, q.database, q.project, q.schema]);
}

export function preferences(key: string): Preferences {
  if (key) {
    try {
      const p = JSON.parse(localStorage.getItem(key) ?? "null");
      if (Array.isArray(p?.favorites) && Array.isArray(p.recent)) return p;
    } catch { /* Local storage may be disabled. */ }
  }
  return { favorites: [], recent: [] };
}

export function updateTargets(p: Preferences, name: string, action: CatalogAction): Preferences {
  if (action === "recent") return { ...p, recent: [name, ...p.recent.filter((n) => n !== name)].slice(0, 6) };
  const favorites = p.favorites.includes(name) ? p.favorites.filter((n) => n !== name) : [name, ...p.favorites];
  return { ...p, favorites };
}

// Preferences only change ordering. Never reintroduce targets absent from
// the current authorized list, even when a connection has been edited.
export function rankTargets(names: string[], p: Preferences) {
  const visible = new Set(names);
  const first = [...p.favorites, ...p.recent].filter((name) => visible.delete(name));
  return [...first, ...visible];
}

export function filterTargets(names: string[], text: string, keywords?: Record<string, string[]>) {
  const search = text.trim().toLowerCase();
  if (!search) return names;
  const literal: string[] = [], related: string[] = [];
  for (const name of names) {
    if (name.toLowerCase().includes(search)) literal.push(name);
    else if (keywords && Object.hasOwn(keywords, name) && keywords[name].some((term) => term.toLowerCase().includes(search))) related.push(name);
  }
  return literal.concat(related);
}

export async function catalogOptions(source: CatalogSource, refresh: boolean, signal: AbortSignal): Promise<TargetOptions> {
  const { sourceId, ...scope } = source;
  const names: string[] = [];
  const keywords: Record<string, string[]> = Object.create(null);
  let offset = 0;
  // The same pages the agent sees, up to the console's 10k name budget.
  while (!signal.aborted && names.length < 10000) {
    const page = await DataSourcesAPI.catalog(sourceId, { ...scope, limit: 200, offset, refresh: refresh && !offset }, signal);
    names.push(...(page.names ?? []));
    Object.assign(keywords, page.keywords);
    if (!page.nextOffset || page.nextOffset <= offset) return { names, keywords, issue: page.issue };
    offset = page.nextOffset;
  }
  return { names, keywords, issue: "partial" };
}
