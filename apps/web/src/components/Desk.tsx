import "../styles/05-settings.css";
import "../styles/07e-settings-extras.css";
import "../styles/08d-hosts-members-board.css";
import "../styles/11-library.css";
import "../styles/14-settings-layout.css";
import "../styles/22c-memory-profile.css";
import { lazyRetry } from "../lib/chunks";
import { desktop } from "../api";
import { useStore } from "../store";
import { t } from "../i18n";
import { LibraryPage } from "./Library";
import { Automation } from "./settings/Automation";
import { ListToggle } from "./Header";
import { MemoryPage } from "./Memory";
import { AchievementsPage } from "./Achievements";

// Fetch the renderer and the React controls together, only when the studio opens.
const OfficePage = lazyRetry(async () => {
  const [{ default: Studio }, { createStage }] = await Promise.all([import("./office/OfficePage"), import("./office/stage")]);
  return { default: () => <Studio createStage={createStage} /> };
});

/** 工作台: the pages used every day (文档库, 自动化, 记忆), in the main
 *  column beside the conversation list instead of inside settings. */
export function Desk() {
  const page = useStore((s) => s.desk);
  const listOpen = useStore((s) => s.listOpen);
  const manage = useStore((s) => s.tier === "desktop");
  // the library, memory, and achievements pages bring their own headers and full-height shells
  if (page === "office" && manage) return <OfficePage />;
  if (page === "library" && manage) return <LibraryPage />;
  if (page === "memory" && manage) return <MemoryPage />;
  if (page === "achievements" && manage) return <AchievementsPage />;
  return (
    <div className="center desk" data-desk={page}>
      {(!listOpen || !desktop()) && (
        <div className={"chead deskhead" + (desktop() ? "" : " web")}>
          <ListToggle />
        </div>
      )}
      <div className="vw">
        {page === "auto" && manage && <Automation />}
        {!manage && <p className="tiernote">{t("tier.mobileNote")}</p>}
      </div>
    </div>
  );
}
