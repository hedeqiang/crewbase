import "../styles/new-channel.css";
import { useMemo, useRef, useState } from "react";
import { Crown, Folder, Hash, Search, ShieldCheck, X } from "lucide-react";
import { API, type AgentView } from "../api";
import { t } from "../i18n";
import { modeLabel } from "../format";
import { isComposing } from "../ime";
import { getState, openNewAgent, openSession, refreshChannels, refreshSessions, setState, toast, useFolders, useStore } from "../store";
import { eligibleMembers, makeOwner, toggleMember } from "../lib/channelMembers";
import { errMsg } from "../lib/errors";
import { Avatar } from "./Avatar";
import { Dialog, DialogTitle } from "./Dialog";

function MemberPicker({ agents, selected, onChange }: { agents: AgentView[]; selected: string[]; onChange: (ids: string[]) => void }) {
  const [query, setQuery] = useState("");
  const q = query.trim().toLowerCase();
  const matches = agents.filter((a) => [a.name, a.id, a.role].some((x) => x?.toLowerCase().includes(q)));
  return (
    <div className="nc-roster">
      <label className="nc-search">
        <Search size={15} />
        <input type="search" aria-label={t("nc.search")} placeholder={t("nc.search")} value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== "Enter" || isComposing(e)) return;
            e.preventDefault();
            if (q && matches.length === 1) onChange(toggleMember(selected, matches[0].id));
          }} />
      </label>
      <div className="nc-results" key={q}>
        {!matches.length && <div className="nc-empty">{t("nc.noMatch")}</div>}
        {matches.map((a) => {
          const owner = selected[0] === a.id;
          const label = t(owner ? "ch.owner" : "nc.makeOwner");
          return (
            <div className="nc-row" key={a.id}>
              <label>
                <input type="checkbox" checked={selected.includes(a.id)} onChange={() => onChange(toggleMember(selected, a.id))} />
                <Avatar agent={a} size={30} />
                <span className="nc-person"><b>{a.name}</b><small>{a.role ? a.role + " · " : ""}{a.id} · {modeLabel(a.mode)}</small></span>
              </label>
              {selected.includes(a.id) && (
                <button type="button" className="nc-lead" aria-pressed={owner} aria-label={a.name + " · " + label}
                  title={label} onClick={() => onChange(makeOwner(selected, a.id))}>
                  <Crown size={14} /><span>{label}</span>
                </button>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function NewChannel() {
  const agents = useStore((s) => s.agents);
  const team = useStore((s) => s.team);
  const list = useMemo(() => eligibleMembers(agents, team), [agents, team]);
  const folders = useFolders();
  const [name, setName] = useState("");
  const [folder, setFolder] = useState(() => getState().createIn);
  const [selected, setSelected] = useState<string[]>([]);
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const nameRef = useRef<HTMLInputElement>(null);
  // Preserve selection order (the lead comes first), even when searching.
  const eligible = useMemo(() => new Set(list.map((a) => a.id)), [list]);
  const members = selected.filter((id) => eligible.has(id));
  const title = name.trim();

  const close = () => {
    if (!busy) setState({ newChannel: false, createIn: "" });
  };
  const create = async () => {
    if (busy || !members.length) return;
    if (!title) {
      setErr(t("nc.needName"));
      nameRef.current?.focus();
      return;
    }
    setBusy(true);
    try {
      const ch = await API.createChannel({
        name: title, members, folder: folder.trim() || undefined, handoverConfirm: confirm || undefined,
      });
      setState((s) => ({
        channels: { ...s.channels, [ch.id]: ch },
        sessions: { ...s.sessions, [ch.id]: ch },
        newChannel: false, createIn: "", panelTab: "task",
      }));
      openSession(ch.id);
      toast(t("nc.created", { name: title }));
    } catch (e) {
      setErr(errMsg(e));
      setBusy(false);
    } finally {
      void Promise.allSettled([refreshSessions(), refreshChannels()]);
    }
  };

  return (
    <Dialog onClose={close} className="nc-dialog" initialFocus={nameRef}>
      <div className="nc-top">
        <DialogTitle>{t("list.newChannel")}</DialogTitle>
        <button className="ix" type="button" disabled={busy} aria-label={t("common.close")} onClick={close}><X size={17} /></button>
      </div>
      {!list.length ? (
        <div className="nc-empty">
          <p>{t("nc.noAgentsHint")}</p>
          <button type="button" className="btn pri" onClick={() => { close(); openNewAgent(folder); }}>{t("list.newAgent")}</button>
        </div>
      ) : (
        <form onKeyDown={(e) => { if (isComposing(e) && e.key === "Enter") e.preventDefault(); }}
          onChange={() => setErr(null)} onSubmit={(e) => { e.preventDefault(); void create(); }}>
          <div inert={busy} className="nc-body">
            <div className="nc-fields">
              <label>{t("nc.name")}
                <span><Hash size={15} /><input id="ncName" ref={nameRef} value={name} aria-required placeholder={t("nc.namePh")} onChange={(e) => setName(e.target.value.replace(/^(?:\s*#)+\s*/, ""))} /></span>
              </label>
              <label>{t("nc.folder")}
                <span><Folder size={15} /><input id="ncFolder" list="ncFolders" value={folder} placeholder={t("nc.folderPh")} onChange={(e) => setFolder(e.target.value)} /></span>
                <datalist id="ncFolders">{folders.map((x) => <option key={x} value={x} />)}</datalist>
              </label>
            </div>
            <div className="nc-heading">
              <b>{t("ch.members", { n: members.length })}</b>
              <small>{t("nc.leadHint")}</small>
            </div>
            <MemberPicker agents={list} selected={members} onChange={setSelected} />
            <div className="nc-approval">
              <ShieldCheck size={18} />
              <div><b>{t("nc.approval")}</b><small>{t("nc.approvalHint")}</small></div>
              <button className="tg" type="button" role="switch" aria-checked={confirm} aria-label={t("nc.approval")} onClick={() => setConfirm(!confirm)} />
            </div>
          </div>
          <div className="nc-bottom">
            <div aria-live="polite">
              {err ? <span role="alert">{err}</span> : !members.length && t("nc.needMember")}
            </div>
            <button className="btn ghost" type="button" disabled={busy} onClick={close}>{t("common.cancel")}</button>
            <button className="btn pri" type="submit" disabled={busy || !members.length}>
              {busy ? t("na.creating") : t("nc.create")}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
