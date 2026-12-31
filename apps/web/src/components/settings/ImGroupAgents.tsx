import { ChevronDown, Search, Sparkles } from "lucide-react";
import { useState } from "react";
import type { AgentView, ImGateway } from "../../api";
import type { ImGroupAgents } from "../../api/admin";
import { t } from "../../i18n";
import { Avatar } from "../Avatar";
import { confirmDialog } from "../Confirm";
import { groupDefault, groupRouting, toggleGroupAgent } from "./imGroups";

type Props = {
  g: ImGateway;
  agents: AgentView[];
  rule: ImGroupAgents;
  focus?: string;
  disabled: boolean;
  onChange: (rule: ImGroupAgents) => void;
};

export function GroupAgentPicker({ g, agents, rule, focus, disabled, onChange }: Props) {
  const [search, setSearch] = useState("");
  const needle = search.trim().toLowerCase();
  const visible = agents.filter((a) => !needle || [a.name, a.id, a.folder].some((s) => s?.toLowerCase().includes(needle)))
    .sort((a, b) => Number(b.id === focus) - Number(a.id === focus));
  const allowed = new Set(rule.allowed ?? agents.map((a) => a.id));
  const { mode, count, agent } = groupRouting(g, rule, agents);
  const current = groupDefault(g, rule, agents);
  const inherited = groupDefault(g, { allowed: rule.allowed }, agents);
  const only = async (a: AgentView) => {
    if (await confirmDialog({ text: t("imx.onlyAgentConfirm", { name: a.name }), ok: t("imx.onlyAgent") })) {
      onChange({ defaultAgent: a.id, allowed: [a.id] });
    }
  };
  return (
    <div className="im-agents im-members im-live">
      {mode === "smart" && <div className="im-smart">
        <Sparkles size={14} aria-hidden />
        <b>{t("imx.smartRoute")}</b>
        <span>{agent ? t("imx.smartFallback", { name: agent.name }) : t("imx.smartAsk")}</span>
      </div>}
      <label className="im-routing">
        <span>{t("imx.roomDefault")}</span>
        <span className="im-role">
          <select disabled={disabled} value={rule.defaultAgent ?? "*"} onChange={(e) => {
            const id = e.target.value;
            onChange(id === "*" ? { allowed: rule.allowed } : { ...rule, defaultAgent: id });
          }}>
            <option value="*">{inherited ? t("imx.inheritAgent", { name: inherited.name }) : t("imx.inheritNone")}</option>
            <option value="">{t("imx.requireMention")}</option>
            {rule.defaultAgent && !current && <option disabled value={rule.defaultAgent}>{t("imx.agentUnavailable")}</option>}
            {agents.map((a) => <option key={a.id} value={a.id} disabled={!allowed.has(a.id)}>{a.name} (@{a.id})</option>)}
          </select>
          <ChevronDown size={14} />
        </span>
      </label>
      <label className="im-routing">
        <span>{t("imx.roomAgents")}</span>
        <span className="im-role">
          <select disabled={disabled} value={rule.allowed ? "custom" : "all"} onChange={(e) =>
            onChange({ ...rule, allowed: e.target.value === "all" ? null : agents.map((a) => a.id) })}>
            <option value="all">{t("imx.allAgents")}</option>
            <option value="custom">{t("imx.selectedAgents", { n: count })}</option>
          </select>
          <ChevronDown size={14} />
        </span>
      </label>
      <div className="im-search-bar">
        <label className="img-search"><Search size={15} />
          <input type="search" placeholder={t("imx.searchAgent")} aria-label={t("imx.searchAgent")} value={search} onChange={(e) => setSearch(e.target.value)} />
        </label>
      </div>
      <div className="imglist">
        {visible.map((a) => (
          <div className={"im-member" + (a.id === focus ? " im-agent-focus" : "")} key={a.id}>
            <label className="im-identity">
              <input type="checkbox" checked={allowed.has(a.id)} disabled={disabled} aria-label={t("imx.allowAgent", { name: a.name })}
                onChange={() => onChange(toggleGroupAgent(rule, agents, a.id))} />
              <Avatar agent={a} size={28} animated={false} />
              <span className="g"><b>{a.name}</b><span className="small muted imch">{a.folder && a.folder + " · "}@{a.id}</span></span>
            </label>
            {current?.id === a.id && <span className="im-agent-default">{t("imx.defaultBadge")}</span>}
            <button className="linkbtn small im-only" type="button" disabled={disabled || (current?.id === a.id && rule.allowed?.length === 1)}
              onClick={() => void only(a)}>{t("imx.onlyAgent")}</button>
          </div>
        ))}
        {!visible.length && <span className="small muted tempty">{t("imx.noAgentMatch")}</span>}
      </div>
      <span className="small muted imhint">
        {mode === "empty" ? t("imx.noAgentAccess") : mode === "single" && agent ? t("imx.singleRoute", { name: agent.name }) : t("imx.addressAgent")}
        {!rule.allowed && count > 0 && " " + t("imx.allAgentHint")}
      </span>
    </div>
  );
}
