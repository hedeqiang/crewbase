import { useCallback, useEffect, useState } from "react";
import { API, type AgentView, type Followup, type Routine } from "../api";
import { t, type Key } from "../i18n";
import { openDesk } from "../store";

export type AutomationTab = "routines" | "workflows" | "goals" | "heartbeat";

export interface ScheduleData {
  routines: Routine[] | null;
  followups: Followup[] | null;
  reload: () => void;
}

/** This agent's routines and follow-ups, refreshed while the panel is open
 *  (and whenever the agent's status changes: follow-ups are set and come
 *  back in its turns). */
export function useSchedule(agent: AgentView | undefined): ScheduleData {
  const [routines, setRoutines] = useState<Routine[] | null>(null);
  const [followups, setFollowups] = useState<Followup[] | null>(null);
  const id = agent && agent.kind !== "chat" ? agent.id : "";
  const reload = useCallback(() => {
    if (!id) return;
    API.routines().then(
      (r) => setRoutines((r.routines ?? []).filter((x) => x.agent === id)),
      () => setRoutines([]),
    );
    API.followups(id).then(
      (r) => setFollowups(r.followups ?? []),
      () => setFollowups([]),
    );
  }, [id]);
  useEffect(() => {
    setRoutines(null);
    setFollowups(null);
    reload();
  }, [reload]);
  useEffect(() => {
    reload();
  }, [agent?.status]);
  useEffect(() => {
    const h = setInterval(() => document.visibilityState === "visible" && reload(), 30_000);
    return () => clearInterval(h);
  }, [reload]);
  return { routines, followups, reload };
}

/** How many things are scheduled (the tab's count). */
export function scheduleCount(d: ScheduleData): number {
  return (d.routines?.filter((r) => r.enabled).length ?? 0) + (d.followups?.length ?? 0);
}

export function scheduleLabel(s: string): string {
  if (!s || s === "manual") return t("auto.manual");
  if (s === "webhook") return t("auto.webhook");
  let m = /^daily (\d\d?:\d\d)$/i.exec(s);
  if (m) return t("auto.daily", { time: m[1] });
  m = /^every (\S+)$/i.exec(s);
  if (m) return t("auto.every", { d: m[1].replace(/h$/, t("auto.hour")).replace(/m$/, t("auto.minute")) });
  m = /^weekly (\w+) (\d\d?:\d\d)$/i.exec(s);
  if (m) return t("auto.weekly", { day: t(`auto.wd.${m[1].slice(0, 3).toLowerCase()}` as Key), time: m[2] });
  return s;
}

/** Opens 自动化 on a tab, with one routine or workflow brought into view
 *  (the link after creating one from a conversation). */
let focusNext: { tab: AutomationTab; id: string } | null = null;
export function openAutomation(tab: AutomationTab, id: string) {
  focusNext = { tab, id };
  openDesk("auto");
}

export function consumeAutomationFocus(): { tab: AutomationTab; id: string } | null {
  const f = focusNext;
  focusNext = null;
  return f;
}
