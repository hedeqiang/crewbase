import { t } from "../i18n";
import { getSSH, useSSH } from "../lib/ssh";
import { agentOfSession, getState, setState, useStore } from "../store";
import { confirmDialog } from "./Confirm";

/** The Files panel belongs to the selected desktop workspace. It may have
 * changed while a preview or discard confirmation was open. */
export function useOpenWorkspace(agent?: string, sourceSession?: string) {
  const session = useStore((s) => s.tier === "desktop" && agentOfSession(s.current, s)?.id === agent ? s.current : null);
  const remote = useSSH(session ?? "");
  if (!session || !agent || remote || (sourceSession !== undefined && session !== sourceSession)) return;
  return async (path: string, preview?: () => Promise<unknown>) => {
    const { fileDirty, fileOpen } = getState();
    if (fileDirty && (preview || fileOpen !== path) && !(await confirmDialog(t("files.discard")))) return false;
    const s = getState();
    if (s.current !== session || s.tier !== "desktop" || getSSH(session) || agentOfSession(session, s)?.id !== agent) return false;
    if (preview) await preview();
    else setState({ fileOpen: path, fileOpenN: s.fileOpenN + 1, panelOpen: true, panelTab: "files" });
    return true;
  };
}
