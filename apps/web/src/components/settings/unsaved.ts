import { useLayoutEffect } from "react";
import { t } from "../../i18n";
import { confirmDialog } from "../Confirm";
import { registerEditorGuard } from "../../lib/editorGuard";

export function useUnsavedSettings(dirty: boolean) {
  useLayoutEffect(() => {
    if (!dirty) return;
    const unregister = registerEditorGuard(() => confirmDialog({
      text: t("files.discard"), ok: t("wf.discard"), danger: true,
    }));
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = true;
    };
    window.addEventListener("beforeunload", warn);
    return () => {
      unregister();
      window.removeEventListener("beforeunload", warn);
    };
  }, [dirty]);
}
