import { useCallback, useEffect, useState } from "react";
import { getLang, loadLang, setLang, t } from "../../i18n";
import { Office } from "./Office";
import { createStage } from "./stage";
import type { StudioScene, StudioState } from "./studio";

export default function StudioWindow() {
  const bridge = window.crewbaseStudio!;
  const [state, setState] = useState<StudioState>();
  const [scene, setScene] = useState<StudioScene>();
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    document.title = t("office.title") + " · Crewbase";
  }, [scene?.lang]);
  const request = useCallback((action: "ready" | "pin") => {
    void bridge.command(action).then(setState, () => setFailed(true));
  }, [bridge]);
  const remember = useCallback((view: string) => { void bridge.command("view", "", view); }, [bridge]);
  useEffect(() => {
    let active = true;
    let seq = 0;
    const offState = bridge.onState(setState);
    const offScene = bridge.onScene(async update => {
      const turn = ++seq;
      if (update.lang !== getLang()) {
        try { await loadLang(update.lang); } catch { if (active) setFailed(true); return; }
        if (!active || seq !== turn) return;
        setLang(update.lang);
      }
      setScene(update);
    });
    request("ready");
    return () => { active = false; offState(); offScene(); };
  }, [bridge, request]);
  const ready = !!state && !!scene;
  useEffect(() => {
    if (ready) return;
    const timeout = setTimeout(() => setFailed(true), 8000);
    return () => clearTimeout(timeout);
  }, [ready]);
  if (!state || !scene) return <div className="of-loading drag">
    {failed ? <button className="btn nodrag" onClick={() => request("ready")}>{t("office.reconnect")}</button> : t("office.title")}
  </div>;
  return <Office key={scene.team} createStage={createStage} connected={scene.connected} members={scene.members}
    sidebar={null} completed={scene.completed}
    controls={{ ...state, remember, togglePin: () => request("pin") }}
    onCreate={() => void bridge.command("create")} onOpen={id => void bridge.command("open", id)}
    onDraft={(id, text) => void bridge.command("draft", id, text)} />;
}
