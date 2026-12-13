import type { LibraryReference } from "../../api/types";
import type { TurnPart } from "../../projection";

function valid(value: unknown): value is LibraryReference {
  if (!value || typeof value !== "object") return false;
  const r = value as LibraryReference;
  return Number.isSafeInteger(r.id) && r.id > 0 && typeof r.team === "string" && typeof r.created === "string" &&
    typeof r.name === "string" && (r.heading === undefined || typeof r.heading === "string") &&
    [r.sha256, r.digest].every((s) => typeof s === "string" && /^[a-f0-9]{64}$/.test(s)) &&
    Number.isSafeInteger(r.from) && r.from >= 0 && Number.isSafeInteger(r.to) && r.to > r.from;
}

export function libraryRefs(parts: TurnPart[], team: string) {
  const refs = new Map<string, LibraryReference>();
  const versions = new Map<string, string>();
  let conflict = false;
  for (const part of parts) {
    if (part.k !== "steps") continue;
    for (const { call, result } of part.steps) {
      if (call.name !== "library_read" || result?.name !== call.name || result.isError || result.callId !== call.id) continue;
      const ref = result.data;
      if (!valid(ref) || ref.team !== team) continue;
      const doc = JSON.stringify([ref.team, ref.id, ref.created]);
      if (versions.has(doc) && versions.get(doc) !== ref.sha256) conflict = true;
      versions.set(doc, ref.sha256);
      refs.set(JSON.stringify([doc, ref.sha256, ref.from, ref.to, ref.digest]), ref);
    }
  }
  return { refs, conflict };
}
