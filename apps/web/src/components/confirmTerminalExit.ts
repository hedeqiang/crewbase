import { API } from "../api";
import { ApiError } from "../api/client";
import { t } from "../i18n";
import type { Remote } from "../lib/ssh";
import { confirmDialog } from "./Confirm";

// A disconnected daemon has no remaining processes for this binding.
export async function confirmTerminalExit(remote: Remote, session: string) {
  if (remote.persistent) return true;
  try {
    const live = await API.sshTerminals(remote, session);
    return !Object.keys(live).length || confirmDialog(t("term.leave"));
  } catch (error) {
    if (error instanceof ApiError && error.status === 409) return true;
    throw error;
  }
}
