import { useEffect, useState } from "react";
import { API } from "../api";
import { usePolling } from "../lib/usePolling";
import { useStore } from "../store";
import { missedItems } from "./missed";

// Refresh on schedule changes and after reconnect, without sending prompts
// or decision tokens in a broadcast. Each route checks its own access rules.
export function useMissed(enabled: boolean) {
  const tick = useStore((s) => s.scheduleTick);
  const [result, setResult] = useState<ReturnType<typeof missedItems>>([]);
  const [failed, setFailed] = useState(false);
  const refresh = usePolling(async () => {
    const [rt, wf, fu] = await Promise.allSettled([API.routines(), API.workflows(), API.missedFollowups()]);
    setFailed([rt, wf, fu].some((r) => r.status === "rejected"));
    setResult(missedItems(rt.status === "fulfilled" ? rt.value.routines ?? [] : [],
      wf.status === "fulfilled" ? wf.value.workflows ?? [] : [], fu.status === "fulfilled" ? fu.value.followups ?? [] : []));
  }, 120_000, { enabled });
  useEffect(() => refresh(), [tick, refresh]);
  return { items: enabled ? result : [], failed, refresh };
}

export function useMissedCount(enabled: boolean) {
  return useMissed(enabled).items.length;
}
