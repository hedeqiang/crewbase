import { type AgentItem, type FeedItem, type Rewind } from "../../projection";

class BoundedMap<K, V> extends Map<K, V> {
  private readonly max: number;
  constructor(max: number) {
    super();
    this.max = max;
  }
  override set(k: K, v: V): this {
    if (!this.has(k) && this.size >= this.max) {
      const oldest = this.keys().next().value;
      if (oldest !== undefined) this.delete(oldest);
    }
    return super.set(k, v);
  }
}

/** How far from the bottom each conversation was left (only when not at
 *  the bottom), so going back to it returns to the same place. */
export const scrollMemo = new BoundedMap<string, number>(200);

/** Messages and turns of a conversation rendered at first (and added per
 *  显示更早的). */
export const FEED_WINDOW = 80;

type Block = { kind: "rows"; items: FeedItem[] } | { kind: "versions"; older: FeedItem[][]; current: FeedItem[] };

const question = (items: FeedItem[]) => items.find((it) => it.k === "user");

// A failed retry can contain only a copy of the question and a notice.
// Keep actual work (including tools and generated media) and edited drafts.
function hasOutput(items: FeedItem[]) {
  return items.some((it) => it.k !== "time" && it.k !== "user" && it.k !== "sys" && (it.k !== "turn" || it.parts.length > 0));
}

/** End at the next question, even if the latest attempt got no answer.
 *  A regenerate can resend several inputs that were queued together. */
function leadTurn(items: FeedItem[], inputs: number) {
  let asked = 0;
  let replied = false;
  for (let i = 0; i < items.length; i++) {
    const k = items[i].k;
    if (k === "user") {
      if (asked >= inputs || replied) return items[i - 1]?.k === "time" ? i - 1 : i;
      asked++;
    }
    if (k === "agent" || k === "turn") replied = true;
  }
  return items.length;
}

/** One inline pager per chain of rewinds. Never render a standalone history
 *  notice, including between the rewind and its replacement input. */
export function blocks(items: FeedItem[]): Block[] {
  const segs = segments(items);
  const out: Block[] = [];
  for (let i = 0; i < segs.length; i++) {
    const first = segs[i];
    if (!first.sup) {
      out.push({ kind: "rows", items: first.items });
      continue;
    }
    const older: FeedItem[][] = [];
    let inputs = 1;
    while (segs[i].sup && segs[i + 1]) {
      const { items: prior, sup } = segs[i];
      const before = question(prior);
      const after = question(segs[i + 1].items);
      const retry = sup?.reason === "regenerate";
      // A rewind can be followed by a failed enqueue and an unrelated send.
      if (!before || !after || (retry && before.text !== after.text)) break;
      if (!retry || hasOutput(prior)) older.push(prior);
      inputs = retry ? prior.filter((it) => it.k === "user").length : 1;
      i++;
    }
    const next = segs[i].items;
    const end = older.length ? leadTurn(next, inputs) : next.length;
    const current = next.slice(0, end);
    // Keep the pager at the same height on every page. A date divider can
    // belong to a hidden retry, or only one of several otherwise equal pages.
    if (first.items[0].k === "time" || current[0].k === "time" || older.some((page) => page[0].k === "time")) {
      for (const page of [...older, current]) {
        const prompt = question(page);
        if (page[0].k !== "time" && prompt) page.unshift({ k: "time", id: "t" + prompt.id, time: prompt.time });
      }
    }
    out.push(older.length ? { kind: "versions", older, current } : { kind: "rows", items: current });
    if (end < next.length) out.push({ kind: "rows", items: next.slice(end) });
  }
  return out;
}

/** The feed split into runs the model still sees and runs it does not. */
function segments(items: FeedItem[]): { sup?: Rewind; items: FeedItem[] }[] {
  const out: { sup?: Rewind; items: FeedItem[] }[] = [];
  for (const it of items) {
    const last = out[out.length - 1];
    if (last && last.sup?.at === it.superseded?.at) last.items.push(it);
    else out.push({ sup: it.superseded, items: [it] });
  }
  return out;
}

const SYS_KINDS = new Set<FeedItem["k"]>(["compact", "handover", "owner", "sys"]);

function isSysItem(it: FeedItem): boolean {
  return SYS_KINDS.has(it.k) || (it.k === "approval" && !!it.decided);
}

/** Split the feed into runs; consecutive system lines become one compact group.
 *  Agent messages show their model only when it differs from the previous one. */
type Row = { it: FeedItem; showModel?: boolean };

export function groupFeed(items: FeedItem[]): { sys: boolean; items: Row[] }[] {
  const out: { sys: boolean; items: Row[] }[] = [];
  let prev = "";
  for (const it of items) {
    const sys = isSysItem(it);
    let showModel: boolean | undefined;
    const m = it.k === "turn" ? lastMsg(it)?.model : it.k === "agent" ? it.model : undefined;
    if (m) {
      const key = m.provider + "/" + m.model + "@" + (m.effort ?? "");
      showModel = key !== prev;
      prev = key;
    }
    const last = out[out.length - 1];
    if (last && sys && last.sys) last.items.push({ it });
    else out.push({ sys, items: [{ it, showModel }] });
  }
  return out;
}

export const lastMsg = (t: Extract<FeedItem, { k: "turn" }>): AgentItem | undefined => {
  for (let i = t.parts.length - 1; i >= 0; i--) {
    const p = t.parts[i];
    if (p.k === "msg") return p.it;
  }
  return undefined;
};
