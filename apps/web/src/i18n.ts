// UI strings. zh is the default and complete; en is partial and falls back
// to zh. Use t("key", {var}) with {var} placeholders.
//
// The strings live by feature in i18n/zh/*.ts and i18n/en/*.ts (the same
// files in both): add a key next to its kind, in both languages.

import { zhCore } from "./i18n/zh/core";
import { zhConversation } from "./i18n/zh/conversation";
import { zhAgents } from "./i18n/zh/agents";
import { zhSettings } from "./i18n/zh/settings";
import { zhGit } from "./i18n/zh/git";
import { zhWebhooks } from "./i18n/zh/webhooks";
import { zhAutomation } from "./i18n/zh/automation";
import { zhMarket } from "./i18n/zh/market";
import { zhIm } from "./i18n/zh/im";
import { zhLibrary } from "./i18n/zh/library";

const zh = {
  ...zhCore,
  ...zhConversation,
  ...zhAgents,
  ...zhSettings,
  ...zhGit,
  ...zhWebhooks,
  ...zhAutomation,
  ...zhMarket,
  ...zhIm,
  ...zhLibrary,
} as const;

export type Key = keyof typeof zh;

let en: Partial<Record<Key, string>> = {};
let enLoaded = false;

/** Loads the catalog for l (English is its own chunk); call before setLang. */
export async function loadLang(l: Lang): Promise<void> {
  if (l === "en" && !enLoaded) {
    en = (await import("./i18n.en")).en;
    enLoaded = true;
  }
}

export type Lang = "zh" | "en";
const LANG_KEY = "crewbase.lang";

// the person's choice; otherwise the system's language (Chinese systems get
// Chinese, everything else English)
let lang: Lang = (() => {
  try {
    const v = localStorage.getItem(LANG_KEY);
    if (v === "zh" || v === "en") return v;
  } catch {
    /* ignore */
  }
  const sys = (typeof navigator !== "undefined" && (navigator.languages?.[0] || navigator.language)) || "zh";
  return /^zh\b/i.test(sys) ? "zh" : "en";
})();

export function getLang(): Lang {
  return lang;
}

export function setLang(l: Lang) {
  lang = l;
  try {
    localStorage.setItem(LANG_KEY, l);
  } catch {
    /* ignore */
  }
  document.documentElement.lang = l === "zh" ? "zh-CN" : "en";
  // the desktop shell's menus and tray follow
  try {
    (window as { crewbaseDesktop?: { setLanguage?: (l: string) => void } }).crewbaseDesktop?.setLanguage?.(l);
  } catch {
    /* not in the desktop app */
  }
}

export function t(key: Key, vars?: Record<string, string | number>): string {
  let s: string = (lang === "en" && en[key]) || zh[key] || key;
  if (vars) s = s.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m));
  return s;
}
