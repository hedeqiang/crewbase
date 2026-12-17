import { API } from "../api";
import { draftKey } from "./machines";
import { remoteDrafts, type Remote, type RemoteDraft } from "./ssh";

// Serialize local snapshots so a slow update cannot resurrect a discarded draft.
const pending = new Map<string, Promise<void>>();
export function queueDraft(remote: Remote, session: string, tab: string, draft: RemoteDraft | null, onError: () => void) {
  // The daemon owns the draft even after its SSH transport has failed.
  if (!tab) return;
  const id = remote.id;
  const prev = pending.get(id) ?? Promise.resolve();
  const next = prev.then(async () => {
    if (pending.get(id) === next) await API.sshDraft(remote, session, tab, draft);
  }).catch(() => {
    if (draft && pending.get(id) === next && remoteDrafts.get(draftKey(session, remote)) === draft) {
      onError();
    }
  }).finally(() => { if (pending.get(id) === next) pending.delete(id); });
  pending.set(id, next);
}

export async function restoreDraft(remote: Remote, session: string, tab: string) {
  await pending.get(remote.id);
  return API.sshDraft(remote, session, tab);
}
