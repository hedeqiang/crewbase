import { useSyncExternalStore } from "react";
import { sshProfile, type Machine } from "./machines";

export type Remote = Extract<Machine, { kind: "ssh" }> & { id: string; agent: string; revision?: number; state?: "reconnecting" | "failed" };
export type RemoteEntry = { name: string; dir: boolean; size: number };
export type RemoteFile = { content: string; version: string };
export type RemoteResult = RemoteFile & { entries?: RemoteEntry[]; code: number };

export type RemoteDraft = RemoteFile & { path: string; text: string };
// Retain unsaved edits when the panel is hidden, never store file content on disk.
export const remoteDrafts = new Map<string, RemoteDraft>();

const key = (session: string) => "crewbase.ssh." + session;
const bindings = new Map<string, Remote | null>();
const listeners = new Set<() => void>();

export function getSSH(session: string) {
  if (!bindings.has(session)) {
    let value: Remote | null = null;
    try {
      const saved = JSON.parse(localStorage.getItem(key(session)) || "null");
      if (saved?.kind === "ssh" && saved.id && saved.agent && saved.dir) value = saved;
    } catch { /* Private browsing can disable local storage. */ }
    bindings.set(session, value);
  }
  return bindings.get(session) ?? null;
}

export function setSSH(session: string, remote: Remote | null) {
  bindings.set(session, remote);
  try {
    if (remote) localStorage.setItem(key(session), JSON.stringify({ ...sshProfile(remote), agent: remote.agent, id: remote.id, revision: remote.revision }));
    else localStorage.removeItem(key(session));
  } catch { /* The in-memory binding still applies. */ }
  listeners.forEach((notify) => notify());
}

function subscribe(notify: () => void) {
  listeners.add(notify);
  return () => { listeners.delete(notify); };
}

if (typeof window !== "undefined") window.addEventListener?.("storage", (e) => {
  if (!e.key?.startsWith(key(""))) return;
  bindings.delete(e.key.slice(key("").length));
  listeners.forEach((notify) => notify());
});

export function useSSH(session: string) {
  return useSyncExternalStore(subscribe, () => getSSH(session));
}
