import { useState } from "react";
import { BookOpen, ChevronRight } from "lucide-react";
import { API, teamOf, type AgentView, type LibraryEvidence, type LibraryReference } from "../../api";
import { t } from "../../i18n";
import type { TurnPart } from "../../projection";
import { libraryRefs } from "./libraryRefs";

export function LibrarySources({ parts, agent }: { parts: TurnPart[]; agent: AgentView }) {
  const { refs, conflict } = libraryRefs(parts, teamOf(agent));
  if (!refs.size) return null;
  return (
    <section className="library-sources">
      <div className="small muted">{t("sources.read")}</div>
      {conflict && <div className="small errc">{t("sources.conflict")}</div>}
      {Array.from(refs, ([key, source]) => <Source key={key} source={source} />)}
    </section>
  );
}

function Source({ source }: { source: LibraryReference }) {
  const [state, setState] = useState<LibraryEvidence | "loading" | "failed" | null>(null);
  async function toggle() {
    if (state && state !== "failed") {
      setState(null);
      return;
    }
    setState("loading");
    try {
      const evidence = await API.libraryEvidence(source);
      setState(evidence);
    } catch {
      setState("failed");
    }
  }
  const expanded = state !== null && typeof state === "object";
  return (
    <div>
      <button type="button" className="tlrow" onClick={toggle} disabled={state === "loading"} aria-expanded={expanded}>
        <BookOpen className="tlic" size={15} />
        <span className="source-name">[{source.id}] {source.name}{source.heading && " · " + source.heading}</span>
        <code title={source.sha256}>{source.sha256.slice(0, 10)}</code>
        <span className="tlmeta">{state === "loading" ? t("sources.checking") : expanded ? t("sources.range", { start: source.from + 1, end: source.to }) : t("sources.check")}</span>
        <ChevronRight className="ch" size={14} />
      </button>
      <div role="status" className="small">
        {state === "failed" && <span className="errc">{t("sources.failed")}</span>}
        {expanded && (state.archived ? <span className="errc">{t("sources.archived")}</span> : t("sources.current"))}
      </div>
      {expanded && <pre className="codeblk tlpre" tabIndex={0}>{state.text}</pre>}
    </div>
  );
}
