import { Check, ChevronDown, Fingerprint, ListFilter, Loader2, Plus, RefreshCw, Search, UserRound } from "lucide-react";
import { useEffect, useState } from "react";
import { API } from "../../api";
import { t } from "../../i18n";
import { isComposing } from "../../ime";
import { channelColor } from "../Avatar";
import { changeMemberRole, splitMemberIds, validGroupId, type MemberRole } from "./imGroups";

type Result = Awaited<ReturnType<typeof API.imMembers>>;
type Query = Parameters<typeof API.imChats>[0];
type Props = {
  query: Query;
  chatId: string;
  value: string[];
  known?: string[];
  onChange: (ids: string[], approvers?: string[]) => void;
  approvers?: string[];
  live?: boolean;
  disabled?: boolean;
  title: string;
  hint?: string;
  mine?: string;
};

// Keep directory data local to the open picker. Polling the gateway status
// must not fetch another page or replace the user's draft selection.
function useMembers({ id, platform, appId, region, botToken }: Query, chatId: string) {
  const [request, setRequest] = useState<{ pageToken?: string }>({});
  const [result, setResult] = useState<Result>();
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState(true);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const timer = window.setTimeout(async () => {
      try {
        const page = await API.imMembers({ id, platform, appId, region, botToken, chatId, ...request }, signal);
        if (signal.aborted) return;
        setResult((prev) => request.pageToken && prev ? { ...page, members: [...prev.members, ...page.members] } : page);
      } catch {
        if (!signal.aborted) setFailed(true);
      } finally {
        if (!signal.aborted) setBusy(false);
      }
    }, request.pageToken ? 0 : 200);
    return () => { clearTimeout(timer); controller.abort(); };
  }, [id, platform, appId, region, botToken, chatId, request]);
  const load = (pageToken?: string) => {
    setFailed(false);
    setBusy(true);
    setRequest({ pageToken });
  };
  return { result, busy, failed, load };
}

export function ImMemberPicker(props: Props) {
  const { chatId, query } = props;
  if (!validGroupId(chatId)) return <span className="small muted imhint">{t("imx.pickGroupFirst")}</span>;
  return <MemberList key={[query.id, query.region, query.appId, chatId].join("/")} {...props} />;
}

function MemberList({ query, chatId, value, known = [], onChange, approvers, title, hint, mine, live, disabled }: Props) {
  const { result, busy, failed, load } = useMembers(query, chatId);
  const [search, setSearch] = useState("");
  const [selectedOnly, setSelectedOnly] = useState(false);
  const [showIds, setShowIds] = useState(false);
  const selected = new Set(value);
  const directory = new Map(result?.members.map((m) => [m.id, m.name]));
  // Keep previously configured IDs editable even when the bot cannot see
  // them, or when a later page has not been loaded yet.
  const ids = new Set([...directory.keys(), ...value, ...(failed || result?.hint ? known : [])]);
  const needle = search.trim().toLowerCase();
  const pasted = splitMemberIds(search);
  const openIds = pasted.length > 0 && pasted.every((id) => /^ou_[a-zA-Z0-9_-]+$/.test(id));
  const visible = [...ids].filter((id) => {
    if (selectedOnly && !selected.has(id)) return false;
    if (openIds && pasted.length > 1) return pasted.includes(id);
    return !needle || (id + " " + (directory.get(id) ?? "")).toLowerCase().includes(needle);
  });
  // A partial ID used for search should not offer to grant a new account.
  const additions = openIds && (pasted.length > 1 || !visible.length || ids.has(pasted[0]))
    ? pasted.filter((id) => !selected.has(id)) : [];
  const names = new Set<string>();
  const duplicates = new Set<string>();
  for (const name of directory.values()) {
    if (names.has(name)) duplicates.add(name);
    names.add(name);
  }
  const change = (id: string, role: MemberRole) => {
    const next = changeMemberRole(value, approvers, id, role);
    onChange(next.users, next.approvers);
    if (!next.users.length) setSelectedOnly(false);
  };
  const add = (next: string[]) => {
    if (disabled) return;
    onChange([...value, ...next], approvers);
    if (!live) setSearch("");
    setSelectedOnly(true);
  };
  const warning = failed ? t("imx.membersFailed") : result?.hint ? t(`imx.memberHint.${result.hint}`) : "";
  return (
    <div className={"imaccess" + (live ? " im-live" : "")} role="group" aria-label={title}>
      {!live && <div className="img-picker-tools">
        <span>{title}</span>
        {mine && !selected.has(mine) && <button type="button" className="linkbtn small" onClick={() => add([mine])}>{t("imx.useMyOpenId")}</button>}
        <span className="small muted">{t("imx.memberCount", { n: value.length })}</span>
      </div>}
      {warning && <span className="small imscope-warning" role="status">{warning}</span>}
      <div className="im-members">
        <div className="im-search-bar">
          <label className="img-search">
            <Search size={15} />
            <input type="search" aria-label={t("imx.searchMembers")} placeholder={t("imx.searchMembers")} value={search}
              onChange={(e) => setSearch(e.target.value)} onKeyDown={(e) => {
                if (e.key !== "Enter" || isComposing(e)) return;
                e.preventDefault();
                if (!live && additions.length) add(additions);
              }} />
          </label>
          <button className="ix" type="button" aria-pressed={showIds} aria-label={t("imx.showIds")}
            title={t(showIds ? "imx.hideIds" : "imx.showIds")} onClick={() => setShowIds(!showIds)}><Fingerprint size={16} /></button>
          <button className="ix" type="button" aria-pressed={selectedOnly} aria-label={t("imx.selectedOnly")}
            title={t(selectedOnly ? "imx.showAllMembers" : "imx.selectedOnly")} onClick={() => setSelectedOnly(!selectedOnly)}><ListFilter size={16} /></button>
          <button type="button" className="ix" disabled={busy} aria-label={t("imx.refreshMembers")} title={t("imx.refreshMembers")} onClick={() => load()}>
            <RefreshCw size={14} className={busy ? "spin" : ""} />
          </button>
        </div>
        {additions.length > 0 && <button type="button" className="im-add-ids" disabled={disabled} onClick={() => add(additions)}>
          <Plus size={14} />{t(live ? "imx.grantChat" : "imx.addIds", { n: additions.length })}
        </button>}
        <div className="imglist">
          {visible.map((id) => {
            const checked = selected.has(id);
            const name = directory.get(id);
            const role = !checked ? "none" : approvers?.includes(id) ? "approve" : "chat";
            const identity = <>
              <span className="im-member-pic" style={{ color: channelColor(id) }} aria-hidden>
                {name ? <span>{Array.from(name)[0]}</span> : <UserRound size={15} />}
              </span>
              <span className="g">
                {name && <b>{name}</b>}
                {(!name || showIds || duplicates.has(name)) && <span className="mono muted">{id}</span>}
              </span>
            </>;
            return (
              <div className={"im-member" + (checked ? " on" : "")} key={id}>
                {live ? <>
                  <span className="im-identity" title={id}>{identity}</span>
                  <span className="im-role" data-role={role}>
                    <select aria-label={t("imx.memberRole", { name: name && !duplicates.has(name) ? name : id })}
                      disabled={disabled} value={role} onChange={(e) => change(id, e.target.value as MemberRole)}>
                      <option value="none">{t("imx.roleNone")}</option>
                      <option value="chat">{t("imx.roleChat")}</option>
                      {approvers && <option value="approve">{t("imx.roleApprove")}</option>}
                    </select>
                    <ChevronDown size={13} />
                  </span>
                </> : <>
                  <label className="imgrow" title={id}>
                    <span className="img-check">
                      <input type="checkbox" disabled={disabled} checked={checked} onChange={() => change(id, checked ? "none" : "chat")} />
                      <Check size={12} strokeWidth={2.6} />
                    </span>
                    {identity}
                  </label>
                  {approvers && checked && <label className="im-approve">
                    <input type="checkbox" disabled={disabled} checked={role === "approve"} aria-label={t("imx.approveMember", { name: name || id })}
                      onChange={(e) => change(id, e.target.checked ? "approve" : "chat")} />
                    {t("imx.canApprove")}
                  </label>}
                </>}
              </div>
            );
          })}
          {busy && <span className="small muted im-read" role="status"><Loader2 className="spin" size={14} />{t("imx.membersLoading")}</span>}
          {!busy && !visible.length && !additions.length && <span className="small muted im-read">{t(needle ? "imx.noMatchingMembers" : selectedOnly ? "imx.emptyAccess" : "imx.noMembers")}</span>}
        </div>
        {!busy && result?.nextPageToken && !selectedOnly && <button type="button" className="im-more-members" onClick={() => load(result.nextPageToken)}>
          {t("imx.moreMembers", { n: directory.size })}
        </button>}
      </div>
      {!live && <div className="imaccess-actions">
        <span className="small muted">{hint}</span>
        {!!value.length && <button type="button" className="linkbtn small" disabled={disabled} onClick={() => {
          onChange([], approvers && []);
          setSelectedOnly(false);
        }}>{t("imx.selectNone")}</button>}
      </div>}
    </div>
  );
}
