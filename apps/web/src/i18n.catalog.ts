import channels from "./i18n/channels.ts";
import core from "./i18n/core.ts";
import conversation from "./i18n/conversation.ts";
import templates from "./i18n/templates.ts";
import agents from "./i18n/agents.ts";
import settings from "./i18n/settings.ts";
import git from "./i18n/git.ts";
import webhooks from "./i18n/webhooks.ts";
import automation from "./i18n/automation.ts";
import market from "./i18n/market.ts";
import im from "./i18n/im.ts";
import library from "./i18n/library.ts";
import achievements from "./i18n/achievements.ts";
import office from "./i18n/office.ts";
import datasources from "./i18n/datasources.ts";

// Each row keeps a key and both translations together. Widen the rows only
// when iterating so callers still get a precise union of valid keys.
export const features = {
  channels,
  core,
  conversation,
  agents,
  templates,
  settings,
  git,
  webhooks,
  automation,
  market,
  im,
  library,
  achievements,
  office,
  datasources,
};

export type Key = (typeof features)[keyof typeof features][number][0];
type Row = readonly [key: Key, zh: string, en: string];

export function catalog(lang: "zh" | "en") {
  const result: Partial<Record<Key, string>> = {};
  const groups: readonly (readonly Row[])[] = Object.values(features);
  for (const rows of groups) {
    for (const [key, zh, en] of rows) result[key] = lang === "zh" ? zh : en;
  }
  return result;
}
