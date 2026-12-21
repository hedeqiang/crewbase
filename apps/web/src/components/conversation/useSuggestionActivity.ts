import { useEffect } from "react";
import { API } from "../../api";

const view = Math.random().toString(36).slice(2);
let revision = 0;

// Only transmit eligibility, never the draft. Renew while visible so that
// a lost pagehide (e.g. a killed WebView) leaves a short-lived lease.
export function useSuggestionActivity(session: string, thread: number, enabled: boolean, empty: boolean) {
  useEffect(() => {
    if (!enabled || !session) return;
    let pending: ReturnType<typeof setTimeout> | undefined;
    let heartbeat: ReturnType<typeof setInterval> | undefined;
    function send(ready: boolean) {
      void API.composerActivity(session, { thread, view, revision: ++revision, ready }).catch(() => {});
    }
    function hide() {
      clearTimeout(pending);
      clearInterval(heartbeat);
      send(false);
    }
    function update() {
      if (!empty || document.hidden) return hide();
      clearTimeout(pending);
      clearInterval(heartbeat);
      pending = setTimeout(() => send(true), 100);
      heartbeat = setInterval(() => send(!document.hidden), 35000);
    }
    update();
    document.addEventListener("visibilitychange", update);
    window.addEventListener("pagehide", hide);
    window.addEventListener("pageshow", update);
    return () => {
      document.removeEventListener("visibilitychange", update);
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", update);
      hide();
    };
  }, [session, thread, enabled, empty]);
}
