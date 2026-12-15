import { openDesk } from "../../store";

// Opening the Achievements Hall from anywhere (a toast, a profile) without
// loading the page itself: it lives in the Desk's lazy chunk, with the
// sheets it needs.

let presetScope = "";
let presetBadgeId = "";

/** Navigate to the Achievements Hall, optionally scoped to one agent or opening one badge modal. */
export function openAchievements(opts?: { agent?: string; badgeId?: string }) {
  presetScope = opts?.agent ? `agent:${opts.agent}` : "";
  presetBadgeId = opts?.badgeId ?? "";
  openDesk("achievements");
}

/** The scope and badge the last openAchievements asked for (the page reads
 *  them while it mounts, then clears them). */
export const achievementsPreset = () => ({ scope: presetScope, badgeId: presetBadgeId });

export function clearAchievementsPreset() {
  presetScope = "";
  presetBadgeId = "";
}

/** The rank tier (1–5) a level belongs to. */
export function rankTier(level: number): number {
  return Math.min(5, 1 + Math.floor((level - 1) / 4));
}
