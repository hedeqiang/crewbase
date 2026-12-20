// Mirror features/channel/routing.go. The server recomputes this plan and
// checks it against the preview before enqueuing anything.
// serverName: the name the daemon knows when the interface shows another one.
type Member = { id: string; name: string; serverName?: string };
type Handles = Map<string, string | null>;

export function memberHandles(members: Member[]): Handles {
  const handles: Handles = new Map();
  for (const a of members) {
    const name = (a.serverName ?? a.name).toLowerCase();
    handles.set(name, handles.has(name) ? null : a.id);
  }
  for (const a of members) handles.set(a.id.toLowerCase(), a.id);
  return handles;
}

export function mentionHandle(a: Member, handles: Handles): string {
  // a name only this interface shows is not a handle the daemon resolves
  if (a.serverName) return a.id;
  return /^[\p{L}\p{N}_-]+$/u.test(a.name) && handles.get(a.name.toLowerCase()) === a.id ? a.name : a.id;
}

export function* channelMentions(text: string) {
  if (!text.includes("@")) return;
  let fence = "";
  let offset = 0;
  for (const line of text.split("\n")) {
    const base = offset;
    offset += line.length + 1;
    const trimmed = line.trim();
    if (fence) {
      if (trimmed.startsWith(fence) && (fence[0] === "`" ? /^`+$/.test(trimmed) : /^~+$/.test(trimmed))) fence = "";
      continue;
    }
    if (trimmed.startsWith(">")) continue;
    fence = /^(?:`{3,}|~{3,})/.exec(trimmed)?.[0] ?? "";
    if (fence) continue;
    let ticks = 0;
    // An empty handle is useful only while completing the draft.
    for (const m of line.matchAll(/`+|"[^"]*"|“[^”]*”|「[^」]*」|『[^』]*』|(?:^|[\s\p{Script=Han}([（【，,。;；:：!！?？、])@([\p{L}\p{N}_-]*)/gu)) {
      if (m[0][0] === "`") {
        if (!ticks) ticks = m[0].length;
        else if (ticks === m[0].length) ticks = 0;
        continue;
      }
      if (ticks || m[1] === undefined) continue;
      const end = m.index + m[0].length;
      if (/^(?:\/|\.[\p{L}\p{N}_-])/u.test(line.slice(end))) continue;
      yield { start: base + end - m[1].length - 1, end: base + end, handle: m[1] };
    }
  }
}

export function channelMentionAt(text: string, caret: number) {
  for (const m of channelMentions(text)) {
    // The suffix can be the existing draft (including adjacent Chinese
    // characters), not part of the handle the user just typed.
    if (m.start < caret && caret <= m.end) return { start: m.start, end: caret, q: text.slice(m.start + 1, caret).toLowerCase() };
  }
  return null;
}

/** Display bare addresses separately from routable @mentions. Don't link
 * credentials inside URLs, query parameters or a trailing sentence mark. */
export function* channelEmails(text: string) {
  const address = /(?:^|[\s(（<，,、。:：“「])([\w+-]+(?:\.[\w+-]+)*@[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.[a-z]{2,})(?![\w@/-]|\.[\w-])/gi;
  for (const m of text.matchAll(address)) {
    const end = m.index + m[0].length;
    yield { email: m[1], start: end - m[1].length, end };
  }
}

/** The recipient button can replace a leading mention. If the picker was
 * dismissed mid-word, preserve everything to the right of that caret. */
export function recipientRange(text: string, typedEnd?: number, handles?: Handles) {
  const mentions = channelMentions(text);
  const first = mentions.next().value;
  if (!first || text.slice(0, first.start).trim()) return;
  // An email address, quoted example or scoped package isn't a second
  // recipient. Use the same grammar as the dispatch preview.
  for (const other of mentions) if (other.handle) return;
  if (typedEnd && typedEnd > first.start && typedEnd < first.end) return typedEnd;
  // A pasted or restored draft has no caret history. Chinese prose can be
  // contiguous with the handle. Only replace the recognizable prefix.
  const token = first.handle.toLowerCase();
  if (handles && !handles.has(token) && /\p{Script=Han}/u.test(token)) {
    let length = /^[\w-]*/.exec(token)![0].length;
    for (const handle of handles.keys()) {
      if (token.startsWith(handle) || handle.startsWith(token)) length = Math.max(length, Math.min(handle.length, token.length));
    }
    return first.start + 1 + length;
  }
  return first.end + (text[first.end] === " " ? 1 : 0);
}

export function channelPlan(text: string, handles: Handles, owner: string, replyAuthor?: string, topicAgents?: string[]) {
  const targets = new Set<string>();
  const unknown = new Set<string>();
  for (const { handle } of channelMentions(text)) {
    if (!handle) continue;
    const id = handles.get(handle.toLowerCase());
    if (id === null) return { targets: [], ambiguous: handle, unknown: [], fallback: false };
    if (id) targets.add(id);
    else unknown.add(handle);
  }
  const fallback = replyAuthor ? [replyAuthor] : topicAgents?.length ? topicAgents : [owner];
  return { targets: targets.size ? [...targets] : fallback, fallback: !targets.size, unknown: [...unknown], ambiguous: "" };
}

/** Preview exactly what Tab inserts. Continue with the author of the
 * answer, never let generated text silently select another recipient. */
export function channelSuggestion(text: string, author: Member | undefined, handles: Handles, defaults: string[]) {
  if (!text || !author || handles.get(author.id.toLowerCase()) !== author.id) return "";
  const plan = channelPlan(text, handles, "", undefined, defaults);
  if (plan.ambiguous || plan.unknown.length || /^@(?:\s|$)/u.test(text)) return "";
  if (plan.targets.length === 1 && plan.targets[0] === author.id) return text;
  if (!plan.fallback) return "";
  return "@" + mentionHandle(author, handles) + " " + text;
}
