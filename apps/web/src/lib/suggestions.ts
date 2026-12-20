// 预测下一句: after an agent finishes a turn the daemon (features/suggest)
// guesses the person's next message with a cheap model. The composer shows
// it as grey ghost text in the empty box: Tab (or →) puts it in the box to
// edit or send, Esc or typing anything dismisses it. Like Claude Code's
// prompt suggestions, accepting never sends: Enter on the empty box does
// nothing new.
//
// One suggestion per composer: a conversation's, or a channel topic's
// (topicKey). The daemon drops it when a new turn starts or a message is
// posted there, and says so with an empty text.

import { topicKey } from "./topics";

/** As the daemon sends it ("suggestion" events, GET …/suggestions). */
export interface Suggestion {
  session: string;
  /** the channel topic's root seq; absent = the conversation */
  thread?: number;
  /** the answer it follows */
  seq: number;
  agent?: string;
  /** "" = dropped */
  text: string;
}

/** What a composer keeps: the latest suggestion, and whether the person
 *  already took or dismissed it (reading the same one again, when the
 *  conversation is opened again, must not bring it back). */
export interface HeldSuggestion {
  seq: number;
  /** The author of the answer, even if the channel owner is someone else. */
  agent?: string;
  text: string;
  done?: boolean;
}

export type Suggestions = Record<string, HeldSuggestion>;

/** The composer key a suggestion belongs to. */
export const suggestionKey = (s: Pick<Suggestion, "session" | "thread">) => (s.thread ? topicKey(s.session, s.thread) : s.session);

/** Applies one suggestion from the daemon; returns the same object when
 *  nothing changes. */
export function applySuggestion(cur: Suggestions, s: Suggestion): Suggestions {
  const key = suggestionKey(s);
  const held = cur[key];
  // Keep the seq after a drop, even when it arrived before the guess.
  // A late snapshot or event must never revive a withdrawn answer.
  if (held && held.seq > s.seq) return cur;
  if (held?.seq === s.seq && (!held.text || held.text === s.text)) return cur;
  if (!s.text) return { ...cur, [key]: { seq: s.seq, text: "" } };
  return { ...cur, [key]: { seq: s.seq, text: s.text, ...(s.agent && { agent: s.agent }) } };
}

/** GET is a complete session snapshot. An absent key means its drop was
 * missed while offline. Only expire answers present when the read began. */
export function syncSuggestions(cur: Suggestions, before: Suggestions, session: string, items: Suggestion[]): Suggestions {
  let next = cur;
  const seen = new Set<string>();
  for (const s of items) {
    if (s.session !== session) continue;
    seen.add(suggestionKey(s));
    next = applySuggestion(next, s);
  }
  for (const [key, held] of Object.entries(before)) {
    if (key !== session && !key.startsWith(session + "#t")) continue;
    if (held.text && !seen.has(key) && cur[key]?.seq === held.seq) {
      if (next === cur) next = { ...cur };
      next[key] = { seq: held.seq, text: "" };
    }
  }
  return next;
}

/** Marks a composer's suggestion taken or dismissed. */
export function settleSuggestion(cur: Suggestions, key: string): Suggestions {
  const held = cur[key];
  if (!held || held.done) return cur;
  return { ...cur, [key]: { ...held, done: true } };
}

/** What the composer is doing; any of it hides the ghost text. */
export interface ComposerState {
  /** the setting (Settings › 通用) */
  enabled: boolean;
  draft: string;
  /** the @ or / picker is open */
  picker: boolean;
  /** an IME composition is in progress */
  composing: boolean;
  /** the agent is working (or waiting) */
  busy: boolean;
  sending: boolean;
  /** goal, plan or arena mode, an archived channel, a paused send */
  special: boolean;
  /** picks, attachments: the person has started a message */
  extras: boolean;
}

/** The ghost text to show, or "" for none. */
export function ghostText(held: HeldSuggestion | undefined, c: ComposerState): string {
  if (!held || held.done || !held.text || !c.enabled) return "";
  if (c.draft !== "" || c.picker || c.composing || c.busy || c.sending || c.special || c.extras) return "";
  return held.text;
}

type KeyLike = { key: string; shiftKey?: boolean; altKey?: boolean; metaKey?: boolean; ctrlKey?: boolean };

/** Whether a key takes the ghost text: plain Tab or →. */
export function acceptsSuggestion(e: KeyLike): boolean {
  if (e.shiftKey || e.altKey || e.metaKey || e.ctrlKey) return false;
  return e.key === "Tab" || e.key === "ArrowRight";
}
