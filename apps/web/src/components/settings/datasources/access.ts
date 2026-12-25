import type { AgentView, DataSourceView } from "../../../api";

type SourceAccess = Pick<DataSourceView, "agents" | "excludedAgents" | "disableAgentAccess">;

// Store exceptions to the default so a single revocation never freezes the
// whole roster. A fixed, empty selection is explicit manual-only access.
export interface AccessDraft {
  automatic: boolean;
  exceptions: string[];
}

export function accessDraft(source: SourceAccess): AccessDraft {
  if (source.disableAgentAccess) return { automatic: false, exceptions: [] };
  if (source.agents?.length) return { automatic: false, exceptions: [...new Set(source.agents)] };
  return { automatic: true, exceptions: [...new Set(source.excludedAgents)] };
}

export function accessPatch(draft: AccessDraft): Required<SourceAccess> {
  return {
    agents: draft.automatic ? [] : draft.exceptions,
    excludedAgents: draft.automatic ? draft.exceptions : [],
    disableAgentAccess: !draft.automatic && !draft.exceptions.length,
  };
}

export function allowed(source: SourceAccess & Pick<DataSourceView, "enabled">, id: string) {
  return source.enabled && !!id && !source.disableAgentAccess && !source.excludedAgents?.includes(id)
    && (!source.agents?.length || source.agents.includes(id));
}

export function selectedMembers(draft: AccessDraft, roster: string[]) {
  if (!draft.automatic) return new Set(draft.exceptions);
  const excluded = new Set(draft.exceptions);
  return new Set(roster.filter((id) => !excluded.has(id)));
}

export function changeMembers(draft: AccessDraft, ids: string[], checked: boolean): AccessDraft {
  const next = new Set(draft.exceptions);
  for (const id of ids) {
    if (checked === draft.automatic) next.delete(id);
    else next.add(id);
  }
  return { ...draft, exceptions: [...next] };
}

// Changing the rule for future agents must leave the current selection intact.
export function toggleAutomatic(draft: AccessDraft, roster: string[]): AccessDraft {
  const exceptions = new Set(draft.exceptions);
  return { automatic: !draft.automatic, exceptions: roster.filter((id) => !exceptions.has(id)) };
}

export function accessChanges(before: AccessDraft, after: AccessDraft, roster: string[]) {
  const ids = [...new Set([...roster, ...before.exceptions, ...after.exceptions])];
  const oldSet = selectedMembers(before, ids);
  const newSet = selectedMembers(after, ids);
  const added = [...newSet].filter((id) => !oldSet.has(id));
  const removed = [...oldSet].filter((id) => !newSet.has(id));
  return { added, removed, changed: before.automatic !== after.automatic || !!added.length || !!removed.length };
}

export type RosterEntry = Pick<AgentView, "id" | "name" | "folder" | "role"> & { agent?: AgentView };

export function rosterFor(agents: AgentView[], keep: string[] = []): RosterEntry[] {
  const byId = new Map<string, RosterEntry>();
  for (const agent of agents) {
    const { id, name, role, folder } = agent;
    byId.set(id, { id, name, role, folder, agent });
  }
  for (const id of keep) if (!byId.has(id)) byId.set(id, { id, name: "" });
  return [...byId.values()];
}

export type MemberFilter = "all" | "selected" | "unselected";
export function filterRoster(rows: RosterEntry[], query: string, folder: string, filter: MemberFilter, selected: Set<string>) {
  const needle = query.trim().replace(/^@/, "").toLowerCase();
  return rows.filter((r) => (!folder || r.folder === folder)
    && (filter === "all" || selected.has(r.id) === (filter === "selected"))
    && (!needle || [r.name, r.id, r.role].some((s) => s?.toLowerCase().includes(needle))));
}
