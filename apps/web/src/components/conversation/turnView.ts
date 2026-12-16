import { stepImages } from "../../lib/stepImages.ts";
import type { AgentItem, Step, TurnPart } from "../../projection";

export type TlItem =
  | { k: "think"; id: string; text: string; agent: string; ms?: number }
  | { k: "narr"; id: string; it: AgentItem }
  | { k: "step"; id: string; s: Step };

export type Piece = TurnPart | { k: "seg"; id: string; items: TlItem[] };

/** Narration shorter than this is part of the work; longer, it is said
 *  to the person and stays in view. */
const SHORT_NARR = 240;

/** A turn's parts as rendered: runs of thinking, short narration and steps
 *  become segments; answers, long narration and cards stay as they are. */
export function turnView(parts: TurnPart[], open: boolean) {
  const opened: string[] = [];
  let shown: Set<string> | undefined;
  for (const p of parts) {
    if (p.k === "preview") opened.push(p.p.url);
    if (p.k !== "media") continue;
    shown ??= new Set();
    if (p.m.call) shown.add(p.m.call);
    for (const id of p.m.calls ?? []) shown.add(id);
  }

  // Keep the agent's narration visible on either side of visual work.
  // Otherwise short status updates collapse into the same header as the shots.
  const visual = parts.some((part) => {
    if (part.k === "viewed") return true;
    if (part.k !== "steps") return false;
    const { images, pdfs } = stepImages(part.steps);
    return images.length > 0 || pdfs.length > 0;
  });
  const pieces: Piece[] = [];
  let firstMedia = -1;
  let last: AgentItem | undefined;
  let answer: AgentItem | undefined;
  const add = (item: TlItem) => {
    const tail = pieces[pieces.length - 1];
    if (tail?.k === "seg") tail.items.push(item);
    else pieces.push({ k: "seg", id: item.id, items: [item] });
  };
  for (const p of parts) {
    if (p.k === "steps") {
      for (const s of p.steps) {
        // Pictures replace successful tool steps. Keep failures visible.
        if (shown?.has(s.call.id) && s.result && !s.result.isError) continue;
        add({ k: "step", id: s.call.id, s });
      }
      continue;
    }
    if (p.k !== "msg") {
      if (p.k === "media" && firstMedia < 0) firstMedia = pieces.length;
      pieces.push(p);
      continue;
    }
    const it = p.it;
    last = it;
    if (it.thinking) add({ k: "think", id: it.id + ":t", text: it.thinking, agent: it.agent, ms: it.tookMs });
    if (!p.narration) {
      if (it.stats) answer ??= it;
      pieces.push(p);
    } else if (it.text || it.searches.length) {
      if ((it.text && (visual || (firstMedia >= 0 && !open))) || (it.text ?? "").length >= SHORT_NARR) pieces.push(p);
      else add({ k: "narr", id: it.id, it });
    }
  }
  return { pieces, opened, last, answer, firstMedia };
}
