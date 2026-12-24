import { useEffect, useRef, useState } from "react";
import { API, type RememberedChoice } from "../../api";
import { t, uiLocale } from "../../i18n";
import { setState, toast, toastError, useStore } from "../../store";
import { Avatar } from "../Avatar";
import { confirmDialog } from "../Confirm";
import { catLabel } from "./labels";

const VISIBLE = 3;

/** The desktop's per-agent “Always allow” choices. Pending requests stay in chat. */
export function AgentPermissions() {
  const agents = useStore((s) => s.agents);
  const pending = useStore((s) => s.approvals.length);
  const locate = useStore((s) => s.settingsTab === "permissions");
  const heading = useRef<HTMLDivElement>(null);
  const [choices, setChoices] = useState<RememberedChoice[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [expanded, setExpanded] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!locate) return;
    heading.current?.scrollIntoView({ block: "start" });
    setState({ settingsTab: null });
  }, [locate]);

  useEffect(() => {
    let live = true;
    API.remembered().then(({ remembered }) => {
      if (!live) return;
      setChoices((remembered ?? []).sort((a, b) => Date.parse(b.at) - Date.parse(a.at)));
      setFailed(false);
    }, () => {
      if (live) setFailed(true);
    });
    return () => { live = false; };
  }, [pending, refresh]);

  const revoke = async (choice: RememberedChoice) => {
    const agent = agents[choice.agent]?.name || choice.agent;
    const category = catLabel(choice.category);
    if (!(await confirmDialog({ text: t("set.revokeConfirm", { agent, category }), ok: t("set.revoke"), danger: true }))) return;
    setBusy(true);
    try {
      await API.forget(choice.agent, choice.category);
      setChoices((list) => list?.filter((c) => c.agent !== choice.agent || c.category !== choice.category) ?? null);
      setRefresh((v) => v + 1);
      toast(t("set.revoked", { agent, category }));
    } catch (e) {
      toastError(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="vsec" id="agent-permissions" ref={heading}>{t("set.agentPermissions")}</div>
      <div className="sbox agent-permissions" aria-labelledby="agent-permissions" role="group">
        {failed ? (
          <div className="srow">
            <span className="g small" role="alert">{t("set.permissionsFailed")}</span>
            <button type="button" className="btn sm" onClick={() => setRefresh((v) => v + 1)}>{t("common.retry")}</button>
          </div>
        ) : !choices?.length ? (
          <div className="srow small muted">{choices ? t("set.rememberedNone") : t("common.loading")}</div>
        ) : (
          <>
            {(expanded ? choices : choices.slice(0, VISIBLE)).map((choice) => {
              const agent = agents[choice.agent];
              const category = catLabel(choice.category);
              const name = agent?.name || choice.agent;
              const date = new Date(choice.at).toLocaleDateString(uiLocale());
              return (
                <div className="srow" key={choice.agent + "/" + choice.category}>
                  <Avatar agent={agent} size={28} />
                  <div className="g">
                    <b>{name} · {category}</b>
                    <span>{t("set.rememberedAt", { date })}{choice.overridden && ` · ${t("set.overridden")}`}</span>
                  </div>
                  <button className="btn sm" type="button" disabled={busy} aria-label={t("set.revokeLabel", { agent: name, category })}
                    onClick={() => void revoke(choice)}>{t("set.revoke")}</button>
                </div>
              );
            })}
            {choices.length > VISIBLE && (
              <div className="srow">
                <button className="linkbtn small" type="button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
                  {expanded ? t("msg.collapse") : t("set.showPermissions", { n: choices.length })}
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </>
  );
}
