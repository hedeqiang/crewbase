// Chinese catalog, split into its own chunk alongside i18n.en.ts.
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
import { zhAchievements } from "./i18n/zh/achievements";
import { zhDatasources } from "./i18n/zh/datasources";

export const zh = {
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
  ...zhAchievements,
  ...zhDatasources,
} as const;
