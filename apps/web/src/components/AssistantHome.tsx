import { ChartColumn, Clock3, ListChecks } from "lucide-react";
import type { AgentView } from "../api";
import { t } from "../i18n";
import { getState, setDraftState, useStore } from "../store";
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

export function AssistantHome({ agent }: { agent: AgentView }) {
  return <div className="assistant-home">
    <Avatar agent={agent} size={44} />
    <h1>{t("companion.title", { name: agent.name })}</h1>
  </div>;
}

export function AssistantPrompts({ session }: { session: string }) {
  const viewer = useStore((s) => s.tier === "viewer");
  if (viewer) return null;
  const choices = [
    { icon: ListChecks, title: t("companion.plan"), text: t("companion.planText") },
    { icon: ChartColumn, title: t("companion.query"), text: t("companion.queryText") },
    { icon: Clock3, title: t("companion.follow"), text: t("companion.followText") },
  ];
  return <div className="assistant-prompts">
    {choices.map(({ icon: Icon, title, text }) =>
      <button key={title} type="button" className="btn" title={t("companion.draft")} onClick={() => suggest(session, text)}>
        <Icon size={15}/>{title}
      </button>)}
  </div>;
}
