import { leaveEditor } from "../lib/editorGuard";
import "../styles/05-settings.css";
import "../styles/07e-settings-extras.css";
import "../styles/07h-add-provider.css";
import "../styles/07i-notify-settings.css";
import "../styles/08d-hosts-members-board.css";
import "../styles/08h-teams.css";
import "../styles/09b-im.css";
import "../styles/09d-market.css";
import "../styles/09e-im-groups.css";
import "../styles/10-preview-files.css";
import "../styles/11-library.css";
import "../styles/14-settings-layout.css";
import "../styles/16-webhooks.css";
import "../styles/18-proxy.css";
import "../styles/23-quota-accounts.css";
import "../styles/24-add-provider-page.css";
import "../styles/26-hooks.css";
import { useEffect, useRef, useState } from "react";
import { ChevronLeft } from "lucide-react";
import { FilterSearch } from "./FilterSearch";
import { availableSections, sectionKeywords, NAV, SECTION_ICONS } from "./settings/nav";
import { Head, Row } from "./settings/Head";
import { catLabel } from "./settings/labels";
import { t, type Key } from "../i18n";
import { setState, useStore, type SettingsSection } from "../store";
import { Webhooks } from "./settings/Webhooks";
import { DataSourcesPage } from "./settings/DataSources";
import { ProxyPage } from "./settings/Proxy";
import { GitPage } from "./settings/Git";
import { Extensions } from "./settings/Extensions";
import { Profile } from "./settings/Profile";
import { Vault } from "./settings/Vault";
import { Hosts } from "./settings/Hosts";
import { Team } from "./settings/Team";
import { Teams } from "./settings/Teams";
import { Computer } from "./settings/Computer";
import { BrowserSettingsPage } from "./settings/BrowserSettings";
import { Notify } from "./settings/Notify";
import { Im } from "./settings/Im";
import { DocsPage } from "./settings/AgentDocs";
import { ArtifactPage } from "./settings/ArtifactApps";
import { leaveTo } from "../router";
export { Head, Row, catLabel };
// moved to settings/GeneralPage (still importable from here)
export { useSettingsData } from "./settings/GeneralPage";
import { Keys } from "./settings/KeysPage";
import { General } from "./settings/GeneralPage";
import { Models } from "./settings/ModelsPage";
import { Approvals } from "./settings/ApprovalsPage";
import { HooksPage } from "./settings/Hooks";



export function Settings() {
  const sec = useStore((s) => s.settings);
  const list = useStore((s) => s.settingsList);
  const n = useStore((s) => s.approvals.length);
  const nUpd = useStore((s) => s.addonUpdates);
  const docsOn = useStore((s) => !!s.agentDocs);
  const oaOn = useStore((s) => s.openArtifact);
  const adkOn = useStore((s) => s.artideck);
  // apps set up under 插件与技能 get a section once they are there
  const manage = useStore((s) => s.tier === "desktop");
  const [q, setQ] = useState("");
  const page = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = page.current;
    if (list || !el || el.contains(document.activeElement)) return;
    // After keyboard navigation, Tab should enter the new settings page.
    el.focus({ preventScroll: true });
    el.scrollTop = 0;
  }, [sec, list]);
  const ql = q.trim().toLowerCase();
  const sections = availableSections(manage, docsOn, oaOn, adkOn);
  const matches = sections.filter((id) =>
    !ql || [t(`set.${id}` as Key), ...sectionKeywords(id)].some((word) => word.toLowerCase().includes(ql)));
  const select = (id: SettingsSection) => {
    const open = () => setState({ settings: id, settingsList: false });
    if (id === sec) open();
    else leaveEditor(open);
  };
  const submit = () => {
    const first = matches.find((id) => id === ql || t(`set.${id}` as Key).toLowerCase() === ql) ?? matches[0];
    if (first) select(first);
  };
  return (
    <div className={"setwrap" + (list ? " slist" : " spage")}>
      <nav className="snav" aria-label={t("tb.settings")}>
        <div className="snav-top">
          <button className="back" type="button" onClick={() => leaveTo("chat")}>
            <ChevronLeft size={16} />
            {t("set.back")}
          </button>
          <FilterSearch className="search sset" label={t("set.search")} value={q} onChange={setQ} onSubmit={submit} />
        </div>
        {NAV.map((g) => {
          const items = g.items.filter((i) => matches.includes(i.id));
          if (!items.length) return null;
          return (
            <div key={g.group} className="sgrp">
              <div className="sh">{t(g.group)}</div>
              {items.map((i) => (
                <button key={i.id} type="button" aria-current={sec === i.id && !list} onClick={() => select(i.id)}>
                  {i.icon}
                  {t(`set.${i.id}` as Key)}
                  {i.id === "approvals" && n > 0 && <span className="sn">{n}</span>}
                  {i.id === "market" && nUpd > 0 && <span className="sn upd" title={t("aup.dot", { n: nUpd })}>{nUpd}</span>}
                </button>
              ))}
            </div>
          );
        })}
        {ql && !matches.length && (
          <p className="small muted snomatch">{t("set.searchNone")}</p>
        )}
      </nav>
      {/* a phone: from a section back to the list of sections */}
      <button className="sback" type="button" onClick={() => setState({ settingsList: true })}>
        <ChevronLeft size={16} />
        {t("tb.settings")}
      </button>
      <div ref={page} className="vw" role="region" aria-label={t(`set.${sec}` as Key)} tabIndex={-1} data-sec={sec} data-width={FULL_SECTIONS.has(sec) ? "full" : WIDE_SECTIONS.has(sec) ? "wide" : undefined}>
        {!manage && <p className="tiernote">{t("tier.mobileNote")}</p>}
        {(sec === "general" || (!manage && !sections.includes(sec))) && <General />}
        {manage && sec === "models" && <Models />}
        {sec === "approvals" && <Approvals />}
        {manage && sec === "hooks" && <HooksPage />}
        {manage && sec === "webhooks" && <Webhooks />}
        {manage && sec === "datasources" && <DataSourcesPage />}
        {manage && sec === "proxy" && <ProxyPage />}
        {manage && sec === "git" && <GitPage />}
        {manage && sec === "market" && <Extensions />}
        {manage && sec === "docs" && <DocsPage />}
        {manage && sec === "artifacts" && <ArtifactPage key="openArtifact" id="openArtifact" />}
        {manage && sec === "artideck" && <ArtifactPage key="artideck" id="artideck" />}
        {manage && sec === "profile" && <Profile />}
        {manage && sec === "vault" && <Vault />}
        {sec === "keys" && <Keys />}
        {manage && sec === "notify" && <Notify />}
        {manage && sec === "hosts" && <Hosts />}
        {manage && sec === "team" && <Team />}
        {manage && sec === "teams" && <Teams />}
        {manage && sec === "im" && <Im />}
        {manage && sec === "computer" && <Computer />}
        {manage && sec === "browser" && <BrowserSettingsPage />}
        {manage && !["general", "models", "approvals", "hooks", "webhooks", "datasources", "proxy", "git", "market", "docs", "artifacts", "artideck", "profile", "vault", "keys", "notify", "hosts", "team", "teams", "im", "computer", "browser"].includes(sec) && <Soon sec={sec} />}
      </div>
    </div>
  );
}

/** pages laid out wider (tables, grids, a file browser); the others read
 *  in one column of about 760px */
const WIDE_SECTIONS = new Set<string>(["market", "profile"]);
/** pages with their own panes (a list beside details, a file browser) */
const FULL_SECTIONS = new Set<string>(["models", "docs", "artifacts", "artideck", "datasources"]);


function Soon({ sec }: { sec: SettingsSection }) {
  return (
    <>
      <Head title={t(`set.${sec}` as Key)} />
      <div className="vb">
        <div className="soon">
          <div className="chico">{SECTION_ICONS[sec]}</div>
          <b>{t("common.soon")}</b>
          <span className="small">{t("common.soonDesc")}</span>
        </div>
      </div>
    </>
  );
}
