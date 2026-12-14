import { useEffect, useState } from "react";
import { MemAPI, type PersonalSummary } from "../api";
import { useStore } from "../store";

/** A single request per conversation, never one request per reply. */
export function usePersonalSummary(agent?: string, session = "") {
  const tick = useStore((s) => s.memoryTick);
  const [value, setValue] = useState<PersonalSummary | null>(null);
  useEffect(() => {
    if (!agent) return;
    let active = true;
    MemAPI.personalSummary(agent, session).then(
      (v) => { if (active) setValue(v); },
      () => { if (active) setValue(null); },
    );
    return () => { active = false; };
  }, [agent, session, tick]);
  return value?.agent === agent && value?.session === session ? value : null;
}
