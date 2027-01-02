// Lightweight slash-command helpers kept in the boot chunk so the full
// SlashMenu popup and its API loaders only load when the user types "/".

import type { ReactNode } from "react";
import type { PromptInfo } from "../api";
import { t } from "../i18n";

export interface SlashItem {
  key: string;
  kind: "skill" | "prompt" | "tools" | "cmd";
  /** what is typed after / to find it */
  name: string;
  /** sent as the pick's name when it differs from name ("server/prompt") */
  ref?: string;
  desc?: string;
  icon?: ReactNode;
  hint?: string;
  run?: () => void;
  args?: PromptInfo["args"];
}

export interface SlashNavHandle {
  move: (delta: number) => void;
  accept: () => boolean;
}

/** The query when the message starts with "/" and the caret is still in
 *  that first word ("/rel" → "rel"); null otherwise. */
export function slashAt(text: string, caret: number): string | null {
  const m = /^\/([^\s/]*)$/u.exec(text.slice(0, caret));
  return m ? m[1] : null;
}

const pickLabel = (p: { kind: string; name: string }) => (p.kind === "prompt" ? p.name.slice(p.name.indexOf("/") + 1) : p.name);

/** The commands a message used (/skill, /tools, a prompt), at the start of
 *  its bubble as they were typed: one token each, no chip outside it. */
export function UsedCmds({ use }: { use?: { kind: string; name: string }[] }) {
  if (!use?.length) return null;
  const tip = (u: { kind: string; name: string }) =>
    u.kind === "skill" ? t("slash.usedSkill", { name: u.name }) : u.kind === "prompt" ? t("slash.usedPrompt", { name: u.name }) : u.kind === "plan" ? t("slash.usedPlan") : t("slash.usedTools", { name: u.name });
  return (
    <>
      {use.map((u) => (
        <span key={u.kind + u.name} className="bubcmd" title={tip(u)}>
          /{pickLabel(u)}
        </span>
      ))}{" "}
    </>
  );
}
