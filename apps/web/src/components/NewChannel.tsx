import "../styles/new-channel.css";
import { useMemo, useRef, useState } from "react";
import { Check, Crown, Folder, FolderOpen, Hash, Plus, Search, ShieldCheck, Users, X } from "lucide-react";
import { desktop, teamOf, type AgentView } from "../api";
import { t } from "../i18n";
import { modeLabel } from "../format";
import { isComposing } from "../ime";
import { currentTeam, getState, openSession, refreshAgents, refreshChannels, refreshSessions, setState, toast, useFolders, useStore } from "../store";
import { availableName, channelTemplates, makeOwner, toggleMember, type ChannelRole, type ChannelTemplate } from "../lib/channelTemplates";
import { assignLooks } from "../lib/avatarLooks";
import { createWithMembers, eligibleMembers, type MemberChoice } from "../lib/channelMembers";
import { errMsg } from "../lib/errors";
import { Avatar, AvatarRaw } from "./Avatar";
import { ChannelIcon } from "./ChannelIcon";
import { Dialog, DialogTitle } from "./Dialog";

function Lead({ active, name, onClick }: { active: boolean; name: string; onClick: () => void }) {
  const label = t(active ? "ch.owner" : "nc.makeOwner");
  return (
    <button type="button" className="nc-lead" aria-pressed={active} aria-label={name + " · " + label} title={label} onClick={onClick}>
      <Crown size={14} />
      <span>{label}</span>
    </button>
  );
}

function MemberPicker({ agents, selected, onChange }: { agents: AgentView[]; selected: string[]; onChange: (ids: string[]) => void }) {
  const [query, setQuery] = useState("");
  const q = query.trim().toLowerCase();
  const matches = agents.filter((a) => [a.name, a.id, a.role].some((x) => x?.toLowerCase().includes(q)));
  if (!agents.length) return <div className="nc-empty">{t("nc.noAgentsHint")}</div>;
  return (
    <div className="nc-roster">
      <label className="nc-search">
        <Search size={15} />
        <input type="search" aria-label={t("nc.search")} placeholder={t("nc.search")} value={query} onChange={(e) => setQuery(e.target.value)} />
      </label>
      <div className="nc-results">
        {!matches.length && <div className="nc-empty">{t("nc.noMatch")}</div>}
        {matches.map((a) => (
          <div className="nc-row" key={a.id}>
            <label>
              <input type="checkbox" checked={selected.includes(a.id)} onChange={() => onChange(toggleMember(selected, a.id))} />
              <Avatar agent={a} size={30} />
              <span className="nc-person"><b>{a.name}</b><small>{a.role ? a.role + " · " : ""}{a.id} · {modeLabel(a.mode)}</small></span>
            </label>
            {selected.includes(a.id) && <Lead active={selected[0] === a.id} name={a.name} onClick={() => onChange(makeOwner(selected, a.id))} />}
          </div>
        ))}
      </div>
    </div>
  );
}

function templateName(tpl: ChannelTemplate | undefined) {
  return tpl ? t(`nc.${tpl.id}.name`) : t("nc.custom");
}

export function NewChannel() {
  const agents = useStore((s) => s.agents);
  const team = useStore((s) => s.team);
  const list = useMemo(() => eligibleMembers(agents, team), [agents, team]);
  const channels = useStore((s) => s.channels);
  const titles = useMemo(() => new Set(Object.values(channels).filter((c) => teamOf(c) === team).map((c) => c.title?.toLowerCase() ?? "")), [channels, team]);
  const taken = useMemo(() => new Set(list.flatMap((a) => [a.name.toLowerCase(), a.id.toLowerCase()])), [list]);
  const roleName = (role: ChannelRole) => availableName(t(`tpl.${role}.name`), taken);
  const folders = useFolders();
  const teamMode = useStore((s) => s.teams.find((x) => x.id === s.team)?.defaultMode);
  const canShare = useStore((s) => s.tier === "desktop");
  const [directory, setDirectory] = useState("");
  const pickFolder = desktop()?.pickFolder;
  const [looks] = useState(() => assignLooks<ChannelRole>(channelTemplates.flatMap((x) => [...x.roles]), list));
  const [tpl, setTemplate] = useState<ChannelTemplate | undefined>(channelTemplates[0]);
  const [roles, setRoles] = useState<ChannelRole[]>([...channelTemplates[0].roles]);
  const [assigned, setAssigned] = useState<Partial<Record<ChannelRole, string>>>({});
  const [members, setMembers] = useState<string[]>([]);
  const [customName, setCustomName] = useState<string>();
  const [folder, setFolder] = useState(() => getState().createIn);
  const [confirm, setConfirm] = useState(false);
  const [progress, setProgress] = useState<number | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const nameRef = useRef<HTMLInputElement>(null);
  const busy = progress !== null;
  const name = customName ?? (tpl ? availableName(templateName(tpl), titles) : "");
  const choices: MemberChoice[] = tpl
    ? roles.map((role) => assigned[role] ? { id: assigned[role] } : { role, name: roleName(role), look: looks[role] })
    : members.map((id) => ({ id }));
  const count = choices.filter((x) => "role" in x).length;

  const close = () => {
    if (!busy) setState({ newChannel: false, createIn: "" });
  };
  const pick = (next?: ChannelTemplate) => {
    if (tpl === next) return;
    setTemplate(next);
    setRoles(next ? [...next.roles] : []);
    setAssigned({});
    if (!name.trim()) setCustomName(undefined);
    setErr(null);
  };

  const create = async () => {
    if (busy) return;
    const n = name.trim().replace(/^#+/, "").trim();
    if (!n) {
      setErr(t("nc.needName"));
      nameRef.current?.focus();
      return;
    }
    if (!choices.length || choices.some((x) => "id" in x && !list.some((a) => a.id === x.id))) {
      setErr(t("nc.needMember"));
      return;
    }
    setProgress(0);
    try {
      const { result: ch, created } = await createWithMembers(
        { name: n, template: tpl?.id, folder: folder.trim() || undefined, handoverConfirm: confirm || undefined },
        choices, { team: currentTeam(), sharedWorkspace: canShare ? directory.trim() || undefined : undefined }, setProgress,
      );
      setState((s) => ({
        agents: { ...s.agents, ...Object.fromEntries(created.map((a) => [a.id, a])) },
        channels: { ...s.channels, [ch.id]: ch },
        sessions: { ...s.sessions, [ch.id]: ch },
        newChannel: false, createIn: "", panelTab: "task",
      }));
      openSession(ch.id);
      toast(t("nc.created", { name: n }));
    } catch (e) {
      setErr(errMsg(e));
      setProgress(null);
    } finally {
      void Promise.allSettled([refreshSessions(), refreshChannels(), ...(count ? [refreshAgents()] : [])]);
    }
  };

  return (
    <Dialog onClose={close} className="nc-dialog" initialFocus={nameRef}>
      <div className="nc-top">
        <DialogTitle>{t("list.newChannel")}</DialogTitle>
        <button className="ix" type="button" disabled={busy} aria-label={t("common.close")} onClick={close}><X size={17} /></button>
      </div>
      <form onKeyDown={(e) => { if (isComposing(e) && e.key === "Enter") e.preventDefault(); }}
        onChange={() => setErr(null)} onSubmit={(e) => { e.preventDefault(); void create(); }}>
        <div inert={busy} className="nc-body">
          <div className="nc-templates" role="group" aria-label={t("nc.templates")}>
            <div className="nc-section">{t("nc.templates")}</div>
            {[...channelTemplates, undefined].map((item) => (
              <button type="button" key={item?.id ?? "custom"} data-template={item?.id ?? "custom"} aria-pressed={tpl === item}
                onClick={(e) => {
                  e.currentTarget.scrollIntoView({ block: "nearest", inline: "nearest" });
                  pick(item);
                }}>
                <span className="nc-icon">{item ? <ChannelIcon template={item} size={18} /> : <Plus size={18} />}</span>
                {templateName(item)}
                {tpl === item && <Check className="nc-check" size={15} />}
              </button>
            ))}
          </div>
          <div className="nc-main">
            <div className="nc-banner" data-template={tpl?.id}>
              <div>
                <h4>{templateName(tpl)}</h4>
                <p>{tpl ? t(`nc.${tpl.id}.desc`) : t("nc.customDesc")}</p>
              </div>
              <div className="nc-art" aria-hidden>
                {tpl ? tpl.roles.slice(0, 3).map((key, i) => <AvatarRaw key={key} {...looks[key]} size={i ? 42 : 56} />) : <Users size={42} />}
              </div>
            </div>
            <div className="nc-fields">
              <label>{t("nc.name")}
                <span><Hash size={15} /><input id="ncName" ref={nameRef} value={name} aria-required placeholder={t("nc.namePh")} onChange={(e) => setCustomName(e.target.value)} /></span>
              </label>
              <label>{t("nc.folder")}
                <span><Folder size={15} /><input id="ncFolder" list="ncFolders" value={folder} placeholder={t("nc.folderPh")} onChange={(e) => setFolder(e.target.value)} /></span>
                <datalist id="ncFolders">{folders.map((x) => <option key={x} value={x} />)}</datalist>
              </label>
              {canShare && count > 0 && (
                <label className="nc-directory">
                  {t("nc.directory")} <small>{t("nc.directoryHint")}</small>
                  <span>
                    <FolderOpen size={15} />
                    <input id="ncDirectory" value={directory} spellCheck={false} placeholder={t("dir.pathPh")} onChange={(e) => setDirectory(e.target.value)} />
                    {pickFolder && (
                      <button type="button" onClick={async () => {
                        const path = await pickFolder(directory.trim() || undefined).catch(() => "");
                        if (path) setDirectory(path);
                      }}>{t("dir.pick")}</button>
                    )}
                  </span>
                </label>
              )}
            </div>
            <div className="nc-heading">
              <b>{t("ch.members", { n: choices.length })}</b>
              <small>{t("nc.leadHint")}</small>
            </div>
            {tpl ? (
              <div className="nc-roster">
                {tpl.roles.map((role) => {
                  const checked = roles.includes(role);
                  const id = assigned[role];
                  const agent = id ? agents[id] : undefined;
                  const title = agent ? t(`tpl.${role}.name`) : roleName(role);
                  return (
                    <div className="nc-row" key={role}>
                      <label>
                        <input type="checkbox" checked={checked} onChange={() => {
                          setRoles(toggleMember(roles, role));
                          if (checked && id) setAssigned({ ...assigned, [role]: undefined });
                        }} />
                        {agent ? <Avatar agent={agent} size={30} /> : <AvatarRaw {...looks[role]} size={30} />}
                        <b>{title}</b>
                      </label>
                      {checked && (
                        <>
                          <Lead active={roles[0] === role} name={title} onClick={() => setRoles(makeOwner(roles, role))} />
                          {list.length ? (
                            <select title={agent ? agent.name + " · " + agent.id + " · " + modeLabel(agent.mode) : t("nc.new")} aria-label={t("nc.assign", { role: title })} value={id ?? ""} onChange={(e) => setAssigned({ ...assigned, [role]: e.target.value })}>
                              <option value="">{t("nc.new")}</option>
                              <optgroup label={t("nc.existing")}>
                                {list.map((a) => (
                                  <option key={a.id} value={a.id} disabled={a.id !== id && Object.values(assigned).includes(a.id)}>{a.name}{a.id === id ? "" : " · " + a.id + " · " + modeLabel(a.mode)}</option>
                                ))}
                              </optgroup>
                            </select>
                          ) : <small>{t("nc.new")}</small>}
                        </>
                      )}
                    </div>
                  );
                })}
              </div>
            ) : <MemberPicker agents={list} selected={members} onChange={setMembers} />}
            <div className="nc-approval">
              <ShieldCheck size={18} />
              <div><b>{t("nc.approval")}</b><small>{t("nc.approvalHint")}</small></div>
              <button className="tg" type="button" role="switch" aria-checked={confirm} aria-label={t("nc.approval")} onClick={() => setConfirm(!confirm)} />
            </div>
          </div>
        </div>
        <div className="nc-bottom">
          <div aria-live="polite">
            {err ? <span role="alert">{err}</span> : count ? t("nc.newCount", { n: count, mode: modeLabel(teamMode) }) : choices.length ? t("nc.reuse") : t("nc.needMember")}
          </div>
          <button className="btn ghost" type="button" disabled={busy} onClick={close}>{t("common.cancel")}</button>
          <button className="btn pri" type="submit" disabled={busy || !choices.length}>
            {busy ? (progress ? t("nc.progress", { n: progress, total: count }) : t("na.creating")) : t("nc.create")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
