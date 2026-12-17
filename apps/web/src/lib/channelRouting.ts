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
    if (m.start < caret && caret <= m.end) return { start: m.start, end: m.end, q: text.slice(m.start + 1, caret).toLowerCase() };
  }
  return null;
}

export function channelPlan(text: string, handles: Handles, owner: string) {
  const targets = new Set<string>();
  const unknown = new Set<string>();
  for (const { handle } of channelMentions(text)) {
    if (!handle) continue;
    const id = handles.get(handle.toLowerCase());
    if (id === null) return { targets: [], ambiguous: handle, unknown: [], fallback: false };
    if (id) targets.add(id);
    else unknown.add(handle);
  }
  return { targets: targets.size ? [...targets] : [owner], fallback: !targets.size, unknown: [...unknown], ambiguous: "" };
}
