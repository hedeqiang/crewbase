import type { AgentView, ChannelView } from "../../api";
import { t, type Key } from "../../i18n";

export const ARENA_MIN = 2;
export const ARENA_MAX = 4;

const CATS = ["code", "writing", "analysis", "translate", "qa", "other"] as const;
/** A task category's name (写代码 / 写作 / …). */
export function catName(c: string): string {
  return t(`arena.cat.${(CATS as readonly string[]).includes(c) ? c : "other"}` as Key);
}

const KEY = "crewbase.arenaModels";

export function rememberedArena(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(KEY) || "[]");
    return Array.isArray(v) ? v.filter((x) => typeof x === "string") : [];
  } catch {
    return [];
  }
}

/** Keeps the models of the last arena for the next one. */
export function rememberArena(refs: string[]) {
  try {
    localStorage.setItem(KEY, JSON.stringify(refs));
  } catch {
    /* private window: the next arena starts from the defaults */
  }
}

/** A 模型圆桌: a channel whose members each wear their model's mark. */
export function isRoundtable(channel: ChannelView | undefined, agents: Record<string, AgentView>): boolean {
  if (!channel || channel.members.length < 2) return false;
  return channel.members.every((id) => agents[id]?.avatar === "vendor" && (agents[id]?.models?.length ?? 0) > 0);
}
