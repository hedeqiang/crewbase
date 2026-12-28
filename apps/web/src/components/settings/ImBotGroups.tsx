import { Bell, Check, ChevronDown, Loader2, Plus, RefreshCw, Search, Trash2, Users } from "lucide-react";
import { useEffect, useEffectEvent, useId, useRef, useState, type ReactNode } from "react";
import { API, type ImGateway } from "../../api";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { errMsg } from "../../lib/errors";
import { toast, toastError } from "../../store";
import { AvatarRaw, channelColor } from "../Avatar";
import { confirmDialog } from "../Confirm";
import { groupIds, groupMembers, groupPatch, perGroup, removeGroupPatch, unrestricted, validGroupId } from "./imGroups";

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
              onChange={(e) => { setSearch(e.target.value); onChange(""); }}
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

export type BotHeader = { name: string; count: number; busy: boolean };

type BotProps = {
  g: ImGateway;
  placeholder: string;
  onChanged: () => Promise<void>;
  editing: string | null;
  onEdit: (id: string | null) => void;
  children: (bot: BotHeader) => ReactNode;
};

function sendsToGroup(g: ImGateway) { return !g.briefOnly && (!g.notifyTarget || g.notifyTarget === "group"); }

export function FeishuBot({ g, placeholder, onChanged, children, editing, onEdit }: BotProps) {
  const directory = useDirectory({ id: g.id }, g.enabled && g.hasToken && g.chatMode !== "private");
  const opener = useRef<HTMLButtonElement | null>(null);
  const panelId = useId();
  const close = () => {
    onEdit(null);
    opener.current?.focus({ preventScroll: true });
  };
  const toggle = (chat: string, button: HTMLButtonElement) => {
    opener.current = button;
    if (editing === chat) return close();
    onEdit(chat);
    if (!chat) void directory.load();
  };
  const [busy, setBusy] = useState(false);
  const bot = directory.list?.bot || g.botName || g.appId || g.id;
  if (g.chatMode === "private") return <div className="imbot">{children({ name: bot, count: 0, busy })}</div>;
  const chats = new Map(directory.list?.chats.map((c) => [c.id, c]));
  const groups = groupIds(g);
  const label = (id: string) => chats.get(id)?.name || id;
  const save = async (patch: Partial<ImGateway>) => {
    setBusy(true);
    try {
      await API.saveIm(g.id, patch);
      close();
      toast(t("imx.savedEdit"));
      await onChanged();
    } finally {
      setBusy(false);
    }
  };
  const changeGroup = async (id: string, remove: boolean) => {
    const name = label(id);
    const text = remove ? t("imx.removeGroupConfirm", { name }) : t(sendsToGroup(g) ? "imx.notifyConfirm" : "imx.mainConfirm", { name });
    if (!(await confirmDialog({
      text: text + (remove && unrestricted(g) ? " " + t("imx.limitChats") : ""),
      danger: remove,
      ok: t(remove ? "imx.removeGroup" : sendsToGroup(g) ? "imx.makeNotify" : "imx.makeMain"),
    }))) return;
    await save(remove ? removeGroupPatch(g, id) : { channel: id });
  };
  return (
    <div className="imbot" onKeyDown={(e) => {
      if (editing !== null && e.key === "Escape" && !isComposing(e) && !busy) {
        e.preventDefault();
        e.stopPropagation();
        close();
      }
    }}>
      {children({ name: bot, count: groups.length, busy })}
      <div className="imbot-groups">
        {groups.map((id) => {
          const main = id === g.channel;
          const n = groupMembers(g, id).length;
          const external = chats.get(id)?.external;
          const details = [label(id), main && t(sendsToGroup(g) ? "imx.notifyGroup" : "imx.mainGroup"), external && t("imx.groupExternal"), t("imx.allowN", { n })].filter(Boolean).join(" · ");
          return (
            <button type="button" className="imbot-chip" key={id} disabled={busy} onClick={(e) => toggle(id, e.currentTarget)}
              aria-expanded={editing === id} aria-controls={editing === id ? panelId : undefined}
              aria-label={details} title={details + " · " + id}>
              {main && sendsToGroup(g) && <Bell className="imbot-bell" size={13} />}
              <span className="imch">{label(id)}</span>
              {external && <span className="pill sm amber">{t("imx.groupExternal")}</span>}
              <span className="imbot-count"><Users size={12} />{n}</span>
            </button>
          );
        })}
        <button type="button" className="imbot-add" disabled={busy} aria-expanded={editing === ""}
          aria-controls={editing === "" ? panelId : undefined} onClick={(e) => toggle("", e.currentTarget)}>
          <Plus size={14} />{t("imx.addBotGroup")}
        </button>
      </div>
      {unrestricted(g) && editing === null && <span className="small muted imscope">{t("imx.openScope")}</span>}
      {editing !== null && (!editing || groups.includes(editing)) && (
        <GroupEditor key={editing} g={g} id={editing} name={label(editing)} panelId={panelId} placeholder={placeholder}
          directory={directory} busy={busy} onClose={close} onSave={save}
          onChange={(remove) => void changeGroup(editing, remove).catch(toastError)} />
      )}
    </div>
  );
}

function GroupEditor({ g, id, name, panelId, placeholder, directory, busy, onClose, onSave, onChange }: {
  g: ImGateway; id: string; name: string; panelId: string; placeholder: string; directory: ReturnType<typeof useDirectory>;
  busy: boolean; onClose: () => void; onSave: (patch: Partial<ImGateway>) => Promise<void>; onChange: (remove: boolean) => void;
}) {
  const adding = !id;
  const panel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = panel.current;
    if (!el) return;
    el.querySelector<HTMLElement>('input[type="search"],input[type="checkbox"],input[type="text"]')?.focus({ preventScroll: true });
    el.scrollIntoView({ block: "nearest" });
  }, []);
  const [value, setValue] = useState(id);
  const [members, setMembers] = useState(() => groupMembers(g, id));
  const [expanded, setExpanded] = useState(!adding || perGroup(g));
  const [error, setError] = useState("");
  const chat = value.trim();
  const selected = g.allowUsers.filter((user) => members.includes(user));
  const all = selected.length === g.allowUsers.length;
  const inherit = !perGroup(g) && all;
  const current = groupMembers(g, id);
  const unchanged = !adding && selected.length === current.length && current.every((user) => selected.includes(user));
  const duplicated = adding && groupIds(g).includes(chat);
  const primary = g.primaryGroups?.includes(chat);
  const invalid = adding && !!chat && !validGroupId(chat);
  const message = duplicated ? t("imx.alreadyAdded") : invalid ? t("imx.invalidGroup") : primary && !selected.length ? t("imx.primaryMembers") : "";
  const patch = groupPatch(g, chat, inherit ? null : selected);
  const restrict = unrestricted(g) && !!patch.allowChats;
  const save = async () => {
    if (restrict && patch.allowChats) {
      const groups = patch.allowChats.map((chat) => directory.list?.chats.find((c) => c.id === chat)?.name || chat);
      if (!(await confirmDialog({ text: t("imx.limitConfirm", { groups: groups.join(" · ") }), ok: t("common.save") }))) return;
    }
    setError("");
    try {
      await onSave(patch);
    } catch (e) {
      setError(errMsg(e));
    }
  };
  return (
    <div className="im-group-editor" ref={panel} id={panelId} role="region" aria-label={adding ? t("imx.addBotGroup") : t("imx.groupAccess") + " · " + name}>
      {adding && <GroupPicker value={value} onChange={setValue} directory={directory} placeholder={placeholder} exclude={groupIds(g)} />}
      <div className="imaccess">
        <button type="button" className="imaccess-title" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
          <b>{t("imx.accessTitle")}</b>
          <span className="small muted">
            {inherit && selected.length ? t("imx.followBot", { n: selected.length }) : t("imx.memberCount", { n: selected.length, total: g.allowUsers.length })}
          </span>
          <ChevronDown size={14} />
        </button>
        {expanded && !!g.allowUsers.length && (
          <>
            <div className="imaccess-actions">
              <span className="small muted">{t("imx.groupMembersHint")}</span>
              <button type="button" className="linkbtn small" onClick={() => setMembers(all ? [] : g.allowUsers)}>
                {t(all ? "imx.selectNone" : "imx.selectAll")}
              </button>
            </div>
            <div className="im-members">
              {g.allowUsers.map((user) => (
                <label key={user}>
                  <span className="img-check">
                    <input type="checkbox" checked={members.includes(user)}
                      onChange={(e) => setMembers(e.target.checked ? [...members, user] : members.filter((v) => v !== user))} />
                    <Check size={12} strokeWidth={2.6} />
                  </span>
                  <span className="mono">{user}</span>
                </label>
              ))}
            </div>
          </>
        )}
        {!selected.length && <span className="small muted imhint">{t(g.allowUsers.length ? "imx.emptyAccess" : "imx.noBotMembers")}</span>}
      </div>
      {restrict && <span className="small imscope-warning">{t("imx.limitChats")}</span>}
      {(message || error) && <div className="ferr" role="alert">{message || error}</div>}
      <div className="im-editor-foot">
        {!adding && (id === g.channel ? (
          <span className="small muted im-current">{sendsToGroup(g) && <Bell size={13} />}{t(sendsToGroup(g) ? "imx.notifyGroup" : "imx.mainGroup")}</span>
        ) : (
          <div className="im-group-tools">
            <button type="button" disabled={busy || !unchanged} onClick={() => onChange(false)}>{sendsToGroup(g) && <Bell size={13} />}{t(sendsToGroup(g) ? "imx.makeNotify" : "imx.makeMain")}</button>
            <button type="button" disabled={busy || !unchanged} onClick={() => onChange(true)}><Trash2 size={13} />{t("imx.removeGroup")}</button>
          </div>
        ))}
        <div className="im-group-submit">
          <button className="btn sm ghost" type="button" disabled={busy} onClick={onClose}>{t("common.cancel")}</button>
          <button className="btn sm pri" type="button" disabled={busy || unchanged || !chat || !!message} onClick={() => void save()}>
            {busy && <Loader2 size={13} className="spin" />}{t(adding ? "imx.addBotGroup" : "common.save")}
          </button>
        </div>
      </div>
    </div>
  );
}
