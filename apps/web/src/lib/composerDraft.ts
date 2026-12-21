import type { PromptInfo, SlashPick } from "../api";

// These options belong to the draft, but prompt arguments may be sensitive.
// Keep them in the session store only, never in persisted text drafts.
export interface ComposerDraft {
  mode: "goal" | "plan" | string[] | null;
  picks: SlashPick[];
  args: Record<string, PromptInfo["args"]>;
  sending: boolean;
  checks?: string;
}

export const emptyComposer: ComposerDraft = { mode: null, picks: [], args: {}, sending: false };

export function updatePicks(draft: ComposerDraft, picks: SlashPick[], addedArgs?: PromptInfo["args"]): ComposerDraft {
  const args: ComposerDraft["args"] = {};
  for (const p of picks) {
    if (p.kind === "prompt") args[p.name] = draft.args[p.name] ?? addedArgs;
  }
  return { ...draft, picks, args };
}

// An acknowledgement can arrive after the user switched sessions, added a
// chip, edited its arguments or chose another mode. Only retire sent picks.
export function acknowledgeComposer(current: ComposerDraft, sent: ComposerDraft): ComposerDraft {
  const next = updatePicks(current, current.picks.filter((p) => !sent.picks.includes(p)));
  if (current.checks === sent.checks) delete next.checks;
  return { ...next, mode: current.mode === sent.mode && current.checks === sent.checks ? null : current.mode };
}
