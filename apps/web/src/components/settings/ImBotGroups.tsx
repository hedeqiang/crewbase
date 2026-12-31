import { Bell, Check, CheckCheck, ChevronDown, ChevronRight, Globe2, Loader2, MoreHorizontal, Plus, RefreshCw, Search, Trash2, Users } from "lucide-react";
import { useEffect, useEffectEvent, useId, useRef, useState, type ReactNode } from "react";
import type { ImGroupAgents } from "../../api/admin";
import { API, type AgentView, type ImGateway } from "../../api";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { errMsg } from "../../lib/errors";
import { toast, useStore } from "../../store";
import { AvatarRaw, channelColor } from "../Avatar";
import { Popover, useMenu } from "../Popover";
import { confirmDialog } from "../Confirm";
import { ImMemberPicker } from "./ImMemberPicker";
import { GroupAgentPicker } from "./ImGroupAgents";
import { eligibleAgents, groupRouting, groupAccessPatch, groupIds, groupMembers, removeGroupPatch, unrestricted, validGroupId } from "./imGroups";

type Directory = Awaited<ReturnType<typeof API.imChats>>;
type Query = Parameters<typeof API.imChats>[0];

function useDirectory(query: Query, active: boolean, onOnly?: (id: string) => void) {
  const [list, setList] = useState<Directory>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const load = async () => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const result = await API.imChats(query);
      setList(result);
      if (result.chats.length === 1) onOnly?.(result.chats[0].id);
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setBusy(false);
    }
  };
  // A status poll should not generate another request to the open platform.
  const first = useEffectEvent(() => void load());
  useEffect(() => {
    if (active) first();
  }, [active]);
  return { list, busy, error, load };
}

type PickerProps = { mainOnly?: boolean; value: string; onChange: (id: string) => void; placeholder: string };

export function FirstGroupPicker({ query, ...props }: PickerProps & { query: Query }) {
  const directory = useDirectory(query, true, (id) => { if (!props.value) props.onChange(id); });
  return <GroupPicker {...props} directory={directory} />;
}

function GroupPicker({ value, onChange, placeholder, directory, exclude, mainOnly }: PickerProps & {
  directory: ReturnType<typeof useDirectory>;
  exclude?: string[];
}) {
  const { list, busy, error, load } = directory;
  const radioName = useId();
  const first = useRef<HTMLInputElement>(null);
  const [manual, setManual] = useState(false);
  const [search, setSearch] = useState("");
  const choices = (list?.chats ?? []).filter((c) => !exclude?.includes(c.id));
  const needle = search.trim().toLowerCase();
  const visible = choices.filter((c) => !needle || (c.name + " " + c.id).toLowerCase().includes(needle));
  const typing = manual || (!busy && !choices.length) || (!!value && !choices.some((c) => c.id === value));
  return (
    <div className="imgroups">
      <div className="img-picker-tools">
        <span>{t(exclude ? "imx.pickGroup" : mainOnly ? "imx.mainGroup" : "imx.notifyGroup")}</span>
        {choices.length > 0 && (
          <button className="linkbtn small" type="button" onClick={() => { onChange(""); setManual(!typing); setSearch(""); }}>
            {t(typing ? "imx.groupList" : "imx.groupPaste")}
          </button>
        )}
        <button className="ix" type="button" disabled={busy} aria-label={t("imx.groupsRetry")} title={t("imx.groupsRetry")} onClick={() => void load()}>
          <RefreshCw size={14} className={busy ? "spin" : ""} />
        </button>
      </div>
      {busy && !list && <span className="small muted" role="status">{t("imx.groupsLoading")}</span>}
      {!typing && choices.length > 0 && (
        <div className="img-picker">
          <label className="img-search">
            <Search size={15} />
            <input type="search" value={search} placeholder={t("imx.searchGroups")} aria-label={t("imx.searchGroups")}
              onChange={(e) => setSearch(e.target.value)}
              onKeyDown={(e) => {
                if (e.key !== "Enter" && e.key !== "ArrowDown") return;
                if (isComposing(e)) return;
                e.preventDefault();
                first.current?.focus();
                if (e.key === "Enter") first.current?.click();
              }} />
          </label>
          <div className="imglist" role="radiogroup" aria-label={t("imx.group")}>
            {visible.map((c, i) => (
              <label key={c.id} className={"imgrow" + (value === c.id ? " on" : "")} title={c.id}>
                <span className="img-symbol"><Users size={16} /></span>
                <span className="g">
                  <b>{c.name || c.id}</b>
                  {c.name && <span className="small muted mono">{c.id}</span>}
                </span>
                {c.external && <span className="pill sm amber">{t("imx.groupExternal")}</span>}
                <span className="img-check">
                  <input ref={i === 0 ? first : undefined} type="radio" name={radioName} value={c.id} checked={value === c.id} onChange={() => onChange(c.id)} />
                  <Check size={12} strokeWidth={2.6} />
                </span>
              </label>
            ))}
            {!visible.length && <span className="small muted tempty">{t("imx.noMatchingGroups")}</span>}
          </div>
        </div>
      )}
      {error && <span className="small errt">{error}</span>}
      {list?.hint && <span className="small muted imhint">{t(`imx.groupsHint.${list.hint}`)}</span>}
      {!busy && list && !list.hint && !choices.length && <span className="small muted">{t("imx.noMoreGroups")}</span>}
      {typing && (
        <input className="fi sm mono" value={value} placeholder={placeholder} onChange={(e) => { setManual(true); onChange(e.target.value); }} aria-label={t("imx.group")} />
      )}
      {!exclude && <span className="small muted imhint">{t(typing ? "imx.chHint.feishu" : mainOnly ? "imx.mainHint" : "imx.notifyHint")}</span>}
    </div>
  );
}

export function BotAvatar({ g }: { g: ImGateway }) {
  return <AvatarRaw color={channelColor(g.appId || g.id)} shape="sq" face="eyes" size={34} animated={false} />;
}

export type BotHeader = { name: string; mainName?: string; count: number; busy: boolean };

type BotProps = {
  g: ImGateway;
  placeholder: string;
  onChanged: (updated: ImGateway) => Promise<void>;
  initiallyOpen: boolean;
  children: (bot: BotHeader) => ReactNode;
};

function routeLabel({ mode, agent, count }: ReturnType<typeof groupRouting>) {
  if (mode === "empty") return t("imx.noAgents");
  if (mode === "manual") return t("imx.requireMention");
  if (mode === "smart") return t("imx.smartCount", { n: count });
  return agent?.name ?? t("imx.noAgents");
}

function sendsToGroup(g: ImGateway) { return !g.briefOnly && (!g.notifyTarget || g.notifyTarget === "group"); }

export function FeishuBot({ g, placeholder, onChanged, children, initiallyOpen }: BotProps) {
  const roster = useStore((s) => s.agents);
  const agents = eligibleAgents(g, Object.values(roster));
  const tab = useStore((s) => s.settingsTab);
  const focus = !g.briefOnly && tab?.startsWith("agent/") ? tab.slice(6) : undefined;
  const pinned = agents.find((a) => a.id === focus);
  const [open, setOpen] = useState(initiallyOpen || !!pinned);
  const [showAgents, setShowAgents] = useState(!!pinned);
  const [pending, setPending] = useState<ImGroupAgents>();
  const directory = useDirectory({ id: g.id }, g.chatMode !== "private" && g.hasToken && (g.enabled || open));
  const [active, setActive] = useState(() =>
    (pinned && groupIds(g).find((chat) => g.chatAgents?.[chat]?.defaultAgent === pinned.id)) || g.channel);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");
  const menu = useMenu();
  const panelId = useId();
  const bot = directory.list?.bot || g.botName || g.appId || g.id;
  if (g.chatMode === "private") return <div className="imbot">{children({ name: bot, count: 0, busy })}</div>;

  const chats = new Map(directory.list?.chats.map((c) => [c.id, c]));
  const groups = groupIds(g);
  const id = active && !groups.includes(active) ? g.channel : active;
  const label = (chat: string) => chats.get(chat)?.name || chat;
  const main = id === g.channel;
  const notify = sendsToGroup(g);
  const selected = groupMembers(g, id);
  const approvers = main && notify && g.approvals ? (g.approvers ?? g.allowUsers).filter((user) => selected.includes(user)) : undefined;
  const select = (chat: string) => {
    menu.close();
    setActive(chat);
    setSaved(false);
    setError("");
    if (!chat) void directory.load();
  };

  const save = async (patch: Partial<ImGateway>, next?: string) => {
    if (busy) return;
    setBusy(true);
    setPending(patch.chatAgents?.[id]);
    setError("");
    setSaved(false);
    try {
      // Removing a group already confirms the scope change in changeGroup.
      if (unrestricted(g) && patch.allowChats && (!id || patch.allowChats.includes(id))) {
        const names = patch.allowChats.map(label).join(" · ");
        if (!(await confirmDialog({ text: t("imx.limitConfirm", { groups: names }), ok: t("common.save") }))) return;
      }
      const updated = await API.saveIm(g.id, patch);
      await onChanged(updated);
      if (next !== undefined) {
        setActive(next);
        toast(t("imx.savedEdit"));
      } else {
        setSaved(true);
      }
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setPending(undefined);
      setBusy(false);
    }
  };
  const changeGroup = async (remove: boolean) => {
    menu.close();
    const name = label(id);
    const text = t(remove ? "imx.removeGroupConfirm" : notify ? "imx.notifyConfirm" : "imx.mainConfirm", { name });
    if (!(await confirmDialog({
      text: text + (remove && unrestricted(g) ? " " + t("imx.limitChats") : ""),
      danger: remove,
      ok: t(remove ? "imx.removeGroup" : notify ? "imx.makeNotify" : "imx.makeMain"),
    }))) return;
    await save(remove ? removeGroupPatch(g, id) : { channel: id }, remove ? g.channel : id);
  };
  const changeAccess = (members: string[], nextApprovers?: string[]) => {
    if (g.primaryGroups?.includes(id) && !members.length) {
      setSaved(false);
      setError(t("imx.primaryMembers"));
      return;
    }
    const patch = groupAccessPatch(g, id, members);
    if (nextApprovers) patch.approvers = nextApprovers;
    void save(patch);
  };
  const add = (
    <button className="ix" type="button" disabled={busy || !id} title={t("imx.addBotGroup")} aria-label={t("imx.addBotGroup")} onClick={() => select("")}>
      <Plus size={16} />
    </button>
  );
  return (
    <div className="imbot">
      {children({ name: bot, mainName: chats.get(g.channel)?.name, count: groups.length, busy })}
      {!open && <button type="button" className="imbot-expand" onClick={() => setOpen(true)}>
        <Users size={15} />{t("imx.groupAccess")}<ChevronRight size={14} />
      </button>}
      {open && <div className="imbot-groups">
        <div className="imbot-rail">
          <div className="imbot-heading"><span>{t("imx.groupAccess")}</span>{add}</div>
          <div className="imbot-choices" role="group" aria-label={t("imx.groupAccess")}>
            {groups.map((chat) => {
              const Icon = chat === g.channel && notify ? Bell : chats.get(chat)?.external ? Globe2 : Users;
              const n = groupMembers(g, chat).length;
              const route = groupRouting(g, (chat === id && pending) || g.chatAgents?.[chat] || {}, agents);
              return (
                <button type="button" className="imbot-row" key={chat} aria-pressed={chat === id} aria-controls={panelId} title={label(chat) + " · " + chat}
                  disabled={busy} onClick={() => select(chat)}>
                  <span className="im-room-icon" style={{ color: channelColor(chat) }}><Icon size={15} /></span>
                  <span className="im-room-label">
                    <span className="imch">{label(chat)}</span>
                    {!g.briefOnly && <span className="small muted imch">{routeLabel(route)}</span>}
                  </span>
                  <span className="small muted" aria-label={t("imx.allowN", { n })}>{n}</span>
                </button>
              );
            })}
          </div>
        </div>
        <div className="im-group-panel" id={panelId} role="region" aria-label={id ? label(id) : t("imx.addBotGroup")}>
          <div className="im-group-head">
            <b className="imch" title={id}>{id ? label(id) : t("imx.addBotGroup")}</b>
            <div className="im-room-switch">
              <select value={id} disabled={busy} aria-label={t("imx.pickGroup")} onChange={(e) => select(e.target.value)}>
                {!id && <option value="">{t("imx.addBotGroup")}</option>}
                {groups.map((chat) => <option key={chat} value={chat}>{label(chat)}</option>)}
              </select>
              <ChevronDown size={14} />
            </div>
            {id && <>
              {main && <span className="im-room-status">{notify && <Bell size={12} />}{t(notify ? "imx.notifyGroup" : "imx.mainGroup")}</span>}
              {chats.get(id)?.external && <span className="pill sm amber">{t("imx.groupExternal")}</span>}
              <span className="small muted im-group-count">{t("imx.allowN", { n: selected.length })}</span>
              <span className="im-save-state" role="status">
                {busy ? <><Loader2 className="spin" size={13} />{t("run.saving")}</> : !error && <><CheckCheck size={15} />{t(saved ? "imx.savedEdit" : "imx.autoSave")}</>}
              </span>
            </>}
            <span className="im-room-add">{add}</span>
            {id && !main && <>
              <button className="ix" type="button" ref={menu.ref} disabled={busy} onClick={menu.toggle} aria-label={t("imx.groupActions")} title={t("imx.groupActions")}>
                <MoreHorizontal size={16} />
              </button>
              <Popover open={menu.open} anchor={menu.anchor} onClose={menu.close} width={196} align="end">
                <button className="mi" type="button" onClick={() => void changeGroup(false)}><Bell size={14} />{t(notify ? "imx.makeNotify" : "imx.makeMain")}</button>
                <button className="mi dng" type="button" onClick={() => void changeGroup(true)}><Trash2 size={14} />{t("imx.removeGroup")}</button>
              </Popover>
            </>}
          </div>
          {error && <div className="ferr" role="alert">{error}</div>}
          {id && !g.briefOnly && <div className="im-group-tabs">
            <button type="button" disabled={busy} aria-pressed={!showAgents} onClick={() => setShowAgents(false)}>
              {t("imx.groupPeople")}
            </button>
            <button type="button" disabled={busy} aria-pressed={showAgents} onClick={() => setShowAgents(true)}>
              {t("imx.agentRouting")}
            </button>
          </div>}
          {id && showAgents && !g.briefOnly ? (
            <GroupAgentPicker key={id} g={g} agents={agents} rule={pending ?? g.chatAgents?.[id] ?? {}} focus={focus} disabled={busy}
              onChange={(rule) => void save({ chatAgents: { [id]: rule } })} />
          ) : id ? (
            <ImMemberPicker query={{ id: g.id }} chatId={id} known={g.allowUsers} live disabled={busy}
              value={selected} approvers={approvers} onChange={changeAccess} title={t("imx.accessTitle")} />
          ) : (
            <AddGroup g={g} agents={agents} focus={focus} placeholder={placeholder} directory={directory} busy={busy} onClose={() => select(g.channel)}
              onSave={(chat, members, rule) => void save({
                ...groupAccessPatch(g, chat, members),
                ...(rule && { chatAgents: { [chat]: rule } }),
              }, chat)} />
          )}
        </div>
      </div>}
      {unrestricted(g) && <span className="small muted imscope">{t("imx.openScope")}</span>}
    </div>
  );
}

function AddGroup({ g, agents, focus, placeholder, directory, busy, onClose, onSave }: {
  g: ImGateway; placeholder: string; directory: ReturnType<typeof useDirectory>;
  agents: AgentView[]; focus?: string;
  busy: boolean; onClose: () => void; onSave: (chat: string, members: string[], rule?: ImGroupAgents) => void;
}) {
  const [value, setValue] = useState("");
  const [members, setMembers] = useState<string[]>([]);
  const [rule, setRule] = useState<ImGroupAgents>();
  const chat = value.trim();
  const message = groupIds(g).includes(chat) ? t("imx.alreadyAdded") : chat && !validGroupId(chat) ? t("imx.invalidGroup") : "";
  return (
    <div className="im-group-editor" onKeyDown={(e) => {
      if (e.key === "Escape" && !busy && !isComposing(e)) {
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }
    }}>
      <GroupPicker value={value} onChange={(next) => {
        if (next.trim() !== chat) { setMembers([]); setRule(undefined); }
        setValue(next);
      }} directory={directory} placeholder={placeholder} exclude={groupIds(g)} />
      {message ? <div className="ferr" role="alert">{message}</div> : <ImMemberPicker query={{ id: g.id }} chatId={chat}
        known={g.allowUsers} value={members} onChange={setMembers} disabled={busy} title={t("imx.accessTitle")}
        hint={t(members.length ? "imx.groupMembersHint" : "imx.emptyAccess")} />}
      {chat && !message && !g.briefOnly && <details className="im-extended" key={chat}>
        <summary>{t("imx.agentRouting")} · {routeLabel(groupRouting(g, rule ?? {}, agents))}</summary>
        <GroupAgentPicker g={g} agents={agents} rule={rule ?? {}} focus={focus} disabled={busy} onChange={setRule} />
      </details>}
      {unrestricted(g) && <span className="small imscope-warning">{t("imx.limitChats")}</span>}
      <div className="im-group-submit">
        <button className="btn sm ghost" type="button" disabled={busy} onClick={onClose}>{t("common.cancel")}</button>
        <button className="btn sm pri" type="button" disabled={busy || !chat || !!message} onClick={() => onSave(chat, members, rule)}>
          {busy && <Loader2 size={13} className="spin" />}{t("imx.addBotGroup")}
        </button>
      </div>
    </div>
  );
}
