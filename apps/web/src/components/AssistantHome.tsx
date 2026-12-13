import { ArrowUpRight, Brain, ChartColumn, Clock3, LayoutDashboard, ListChecks } from "lucide-react";
import type { AgentView } from "../api";
import { t } from "../i18n";
import { getState, openDesk, setDraftState, useStore } from "../store";
import { Avatar } from "./Avatar";

// A shortcut only appends to a local draft. Sending stays a separate action.
function suggest(id: string, text: string) {
  const current = getState().drafts[id];
  setDraftState(id, current ? current + "\n" + text : text);
  requestAnimationFrame(() => {
    if (getState().current !== id) return;
    const input = document.querySelector<HTMLTextAreaElement>(".composer textarea");
    input?.focus();
    input?.setSelectionRange(input.value.length, input.value.length);
  });
}

export function AssistantHome({ agent, session }: { agent: AgentView; session: string }) {
  const desktop = useStore((s) => s.tier === "desktop");
  const choices = [
    { icon: ListChecks, title: t("companion.plan"), hint: t("companion.planHint"), text: t("companion.planText") },
    { icon: ChartColumn, title: t("companion.query"), hint: t("companion.queryHint"), text: t("companion.queryText") },
    { icon: Clock3, title: t("companion.follow"), hint: t("companion.followHint"), text: t("companion.followText") },
  ];
  return <section className="assistant-home">
    <div className="voyage">
      <svg viewBox="0 0 380 170" fill="none" aria-hidden>
        <circle cx="270" cy="72" r="49" fill="var(--owner)" opacity=".63" />
        <path d="M16 66H93M59 58H110M214 50H257M324 88H364" stroke="currentColor" opacity=".42" strokeWidth="4" strokeLinecap="round" />
        <path d="M20 122Q76 94 119 111C161 129 191 103 243 110S325 128 390 97V170H0Z" fill="var(--sky)" opacity=".22"/>
        <path d="M-5 146Q59 113 112 130C190 152 238 113 305 130Q348 142 390 118V170H-5Z" fill="var(--accent)" opacity=".19" />
        <path d="M-5 156Q62 131 126 146T262 147T390 149V170H-5Z" fill="var(--accent)" opacity=".25" />
        <path d="M111 151H155M180 143H227M254 155H277M32 137H77M299 139H309" stroke="currentColor" strokeLinecap="round" strokeWidth="3" opacity=".7" />
        <path d="M112 40q9 -2 14 6q2 -8 11 -9M149 25q7 0 9 6q3 -7 9 -7" stroke="var(--voyage-ink)" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round"/>
      </svg>
      <Avatar agent={agent} size={102} />
    </div>
    <h1>{t("companion.title", { name: agent.name })}</h1>
    <p>{t("companion.subtitle")}</p>
    <div className="assistant-prompts">
      {choices.map(({ icon: Icon, title, hint, text }) =>
        <button key={title} type="button" title={t("companion.draft")} onClick={() => suggest(session, text)}>
          <span><Icon size={19}/></span><ArrowUpRight size={16} aria-hidden />
          <strong>{title}</strong><small>{hint}</small>
        </button>)}
    </div>
    <div className="assistant-links">
      <button type="button" onClick={() => openDesk("work")}><LayoutDashboard size={15} />{t("jobs.title")}</button>
      {desktop && <button type="button" onClick={() => openDesk("memory")}><Brain size={15}/>{t("companion.saved")}</button>}
    </div>
  </section>;
}
