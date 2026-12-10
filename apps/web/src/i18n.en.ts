// English UI strings, loaded only when the UI is in English (see loadLang).
import type { Key } from "./i18n";
import { enCore } from "./i18n/en/core";
import { enConversation } from "./i18n/en/conversation";
import { enAgents } from "./i18n/en/agents";
import { enSettings } from "./i18n/en/settings";
import { enGit } from "./i18n/en/git";
import { enWebhooks } from "./i18n/en/webhooks";
import { enAutomation } from "./i18n/en/automation";
import { enMarket } from "./i18n/en/market";
import { enIm } from "./i18n/en/im";
import { enLibrary } from "./i18n/en/library";
import { enAchievements } from "./i18n/en/achievements";
import { enDatasources } from "./i18n/en/datasources";

export const en: Partial<Record<Key, string>> = {
  ...enCore,
  ...enConversation,
  ...enAgents,
  ...enSettings,
  ...enGit,
  ...enWebhooks,
  ...enAutomation,
  ...enMarket,
  ...enIm,
  ...enLibrary,
  ...enAchievements,
  ...enDatasources,
};
