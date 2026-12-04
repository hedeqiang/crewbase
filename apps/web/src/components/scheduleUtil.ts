import { t, type Key } from "../i18n";
import { openDesk } from "../store";

export type AutomationTab = "routines" | "workflows";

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
