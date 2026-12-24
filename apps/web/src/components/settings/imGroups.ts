import type { ImGateway } from "../../api";

export function validGroupId(id: string) {
  return /^oc_[a-zA-Z0-9_-]+$/.test(id);
}

export function unrestricted(g: ImGateway) {
  return !g.briefOnly && !g.allowChats?.length;
}

// The platform directory is for names and discovery only. A bot being in
// a chat does not mean that chat is authorized to use this gateway.
export function groupIds(g: ImGateway): string[] {
  const others = unrestricted(g) ? Object.keys(g.chatUsers ?? {}) : g.allowChats ?? [];
  return [...new Set([g.channel, ...others])];
}

export function perGroup(g: ImGateway) {
  return Object.keys(g.chatUsers ?? {}).length > 0;
}

export function groupMembers(g: ImGateway, id: string): string[] {
  if (!perGroup(g)) return g.allowUsers;
  const allowed = new Set(g.chatUsers?.[id] ?? []);
  return g.allowUsers.filter((user) => allowed.has(user));
}

// The first explicit member rule switches ALL groups to deny-by-default.
// Preserve the existing grants in every other group when making that switch.
export function groupPatch(g: ImGateway, id: string, members: string[] | null) {
  const groups = groupIds(g);
  const adding = !groups.includes(id);
  const patch: Pick<ImGateway, "allowChats" | "chatUsers"> = {};
  if (adding) patch.allowChats = [...groups, id];
  const explicit = perGroup(g);
  if (explicit || members !== null) {
    if (!adding && !explicit && unrestricted(g)) patch.allowChats = groups;
    const chatUsers = explicit ? { ...g.chatUsers } : Object.fromEntries(groups.map((chat) => [chat, g.allowUsers]));
    chatUsers[id] = (members ?? []).filter((member) => g.allowUsers.includes(member));
    patch.chatUsers = chatUsers;
  }
  return patch;
}

export function removeGroupPatch(g: ImGateway, id: string) {
  if (id === g.channel || !groupIds(g).includes(id)) throw new Error("Invalid group removal");
  const patch: Pick<ImGateway, "allowChats" | "chatUsers" | "primaryGroups"> = {
    allowChats: groupIds(g).filter((chat) => chat !== id),
  };
  if (perGroup(g)) {
    const chatUsers = { ...g.chatUsers };
    delete chatUsers[id];
    // An empty map would grant everyone on the bot's list access again.
    patch.chatUsers = Object.keys(chatUsers).length ? chatUsers : { [g.channel]: [] };
  }
  if (g.primaryGroups?.includes(id)) patch.primaryGroups = g.primaryGroups.filter((chat) => chat !== id);
  return patch;
}
